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
	dataDir := flag.String("data", defaultDataDir, "Data directory for SQLite DB and AES master key")
	noBrowser := flag.Bool("no-browser", false, "Do not auto-open browser on startup")
	enableTUN := flag.Bool("tun", false, "Auto-start Clash-safe TUN virtual interface on startup (requires root/admin)")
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
	go apiSrv.StartBroadcaster(ctx)

	httpSrv := &http.Server{
		Addr:    *uiAddr,
		Handler: apiSrv.Handler(),
	}

	go func() {
		log.Printf("PhantomRelay Web Console  -> http://%s", *uiAddr)
		log.Printf("PhantomRelay Mixed Proxy  -> http://%s  |  socks5://%s (TCP + UDP ASSOCIATE)", gw.ListenAddr(), gw.ListenAddr())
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
