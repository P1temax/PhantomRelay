package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"phantomrelay/internal/api"
	"phantomrelay/internal/cloud"
	"phantomrelay/internal/crypto"
	"phantomrelay/internal/gateway"
	"phantomrelay/internal/pool"
	"phantomrelay/internal/store"
	"phantomrelay/web"
)

func main() {
	defaultDataDir := filepath.Join(userHomeDir(), ".phantomrelay")

	uiAddr := flag.String("ui", "127.0.0.1:8080", "Web control plane listen address")
	gwAddr := flag.String("gateway", "", "Override mixed HTTP/SOCKS5 gateway listen address (default from DB: 127.0.0.1:1080)")
	dataDir := flag.String("data", defaultDataDir, "Data directory for SQLite DB, AES master key, and ui_password.txt")
	noBrowser := flag.Bool("no-browser", false, "Do not auto-open browser on startup")
	enableTUN := flag.Bool("tun", false, "Auto-start Clash-safe TUN virtual interface on startup (requires root/admin)")
	uiPassword := flag.String("ui-password", "", "Override Web console startup password for this run (or set PHANTOMRELAY_UI_PASSWORD)")
	setUIPassword := flag.String("set-ui-password", "", "Persistently set/recover a fixed Web console password in SQLite and exit")
	resetUIPassword := flag.Bool("reset-ui-password", false, "Clear fixed Web console password (revert to auto-generated startup password) and exit")
	flag.Parse()

	km, err := crypto.NewKeyManager(*dataDir)
	if err != nil {
		log.Fatalf("init key manager: %v", err)
	}
	st, err := store.NewSQLiteStore(*dataDir, km)
	if err != nil {
		log.Fatalf("init sqlite store: %v", err)
	}
	defer st.Close()

	// Offline/background password recovery commands (safe local recovery if password is forgotten)
	if *resetUIPassword {
		if err := api.ResetPasswordInStore(st, *dataDir); err != nil {
			log.Fatalf("reset ui password: %v", err)
		}
		fmt.Printf("[PhantomRelay] 控制台固定密码已重置。下次启动将自动生成随机启动密码并写入 %s\n", filepath.Join(*dataDir, api.UIPasswordFilename))
		return
	}
	if *setUIPassword != "" {
		if err := api.SetFixedPasswordInStore(st, *dataDir, *setUIPassword); err != nil {
			log.Fatalf("set ui password: %v", err)
		}
		fmt.Println("[PhantomRelay] 控制台固定访问密码已更新并加密保存（请重启运行中的服务使其生效）。")
		return
	}

	effectiveUIPass := *uiPassword
	if effectiveUIPass == "" {
		effectiveUIPass = os.Getenv("PHANTOMRELAY_UI_PASSWORD")
	}
	authMgr, err := api.NewAuthManager(st, *dataDir, effectiveUIPass, os.Getenv("PHANTOMRELAY_INTERNAL_TOKEN"))
	if err != nil {
		log.Fatalf("init console auth manager: %v", err)
	}
	defer authMgr.Cleanup()

	cfg, err := st.GetPoolConfig()
	if err != nil {
		log.Fatalf("load pool config: %v", err)
	}
	if *gwAddr != "" {
		cfg.GatewayListenAddr = *gwAddr
		_ = st.SavePoolConfig(cfg)
	}

	localSim := cloud.NewLocalSimProvider()
	defer localSim.CloseAll()

	registry := cloud.NewRegistry(
		localSim,
		cloud.NewAliyunProvider(),
		cloud.NewTencentProvider(),
		cloud.NewAWSProvider(),
	)

	obPool := gateway.NewOutboundPool(cfg)
	defer obPool.CloseAll()

	gw := gateway.NewMixedGateway(obPool, cfg)
	if err := gw.Start(cfg.GatewayListenAddr); err != nil {
		log.Printf("[PhantomRelay] warning: bind %s failed (%v), falling back to random local port", cfg.GatewayListenAddr, err)
		if fbErr := gw.Start("127.0.0.1:0"); fbErr != nil {
			log.Fatalf("start mixed proxy gateway: %v (fallback: %v)", err, fbErr)
		}
		cfg.GatewayListenAddr = gw.ListenAddr()
		_ = st.SavePoolConfig(cfg)
	}
	defer gw.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mgr := pool.NewManager(st, registry, obPool, gw, nil)
	mgr.Start(ctx)

	tunMgr := gateway.NewTUNManager(gw, obPool)
	defer tunMgr.Stop()
	if *enableTUN {
		if err := tunMgr.Start(); err != nil {
			log.Printf("warning: auto-start TUN failed: %v", err)
		} else {
			st := tunMgr.Status()
			log.Printf("PhantomRelay TUN Active   -> %s (%s)", st.InterfaceName, st.Config.Subnet)
		}
	}

	distFS, err := web.DistFS()
	if err != nil {
		log.Printf("warning: embedded web/dist not available: %v", err)
	}
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	apiSrv := api.NewServer(st, mgr, gw, tunMgr, distFS, func() {
		select {
		case sigCh <- syscall.SIGTERM:
		default:
		}
	})
	apiSrv.SetAuthManager(authMgr)
	go apiSrv.StartBroadcaster(ctx)

	httpSrv := &http.Server{
		Addr:    *uiAddr,
		Handler: apiSrv.Handler(),
	}

	go func() {
		log.Printf("PhantomRelay Web Console  -> http://%s", *uiAddr)
		log.Printf("PhantomRelay Mixed Proxy  -> http://%s  |  socks5://%s (TCP + UDP ASSOCIATE)", gw.ListenAddr(), gw.ListenAddr())
		authMode, startupPlain, pwFile := authMgr.StartupBannerInfo()
		switch authMode {
		case api.AuthModeEphemeral:
			fmt.Println("============================================================")
			fmt.Printf("  PhantomRelay Console Startup Password: %s\n", startupPlain)
			fmt.Printf("  Saved to (0600): %s\n", pwFile)
			fmt.Println("============================================================")
		case api.AuthModeFixed:
			log.Printf("PhantomRelay Console Auth -> Fixed Password (recover via --set-ui-password / --reset-ui-password)")
		case api.AuthModeOverride:
			log.Printf("PhantomRelay Console Auth -> Enabled (CLI/ENV override)")
		}
		if !*noBrowser {
			time.Sleep(400 * time.Millisecond)
			openBrowser("http://" + *uiAddr)
		}
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("http server error: %v", err)
		}
	}()

	<-sigCh

	fmt.Println("\n[PhantomRelay] 正在优雅退出并释放本地仿真节点...")
	cancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	_ = httpSrv.Shutdown(shutdownCtx)
}

func userHomeDir() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return h
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}
