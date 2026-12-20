package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"phantomrelay/internal/cloud"
	"phantomrelay/internal/crypto"
	"phantomrelay/internal/gateway"
	"phantomrelay/internal/model"
	"phantomrelay/internal/pool"
	"phantomrelay/internal/provision"
	"phantomrelay/internal/store"
)

type Server struct {
	store      *store.Store
	manager    *pool.Manager
	gw         *gateway.MixedGateway
	tunMgr     *gateway.TUNManager
	auth       *AuthManager
	staticFS   fs.FS
	onShutdown func()

	wsMu      sync.Mutex
	wsClients map[*websocket.Conn]struct{}
	upgrader  websocket.Upgrader
}

func NewServer(st *store.Store, mgr *pool.Manager, gw *gateway.MixedGateway, tunMgr *gateway.TUNManager, staticFS fs.FS, onShutdown func()) *Server {
	return &Server{
		store:      st,
		manager:    mgr,
		gw:         gw,
		tunMgr:     tunMgr,
		staticFS:   staticFS,
		onShutdown: onShutdown,
		wsClients:  make(map[*websocket.Conn]struct{}),
		upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool { return true },
		},
	}
}

func (s *Server) SetAuthManager(auth *AuthManager) {
	s.auth = auth
}

func (s *Server) StartBroadcaster(ctx context.Context) {
	ticker := time.NewTicker(800 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.broadcastSnapshot()
		}
	}
}

func (s *Server) broadcastSnapshot() {
	s.wsMu.Lock()
	if len(s.wsClients) == 0 {
		s.wsMu.Unlock()
		return
	}
	clients := make([]*websocket.Conn, 0, len(s.wsClients))
	for c := range s.wsClients {
		clients = append(clients, c)
	}
	s.wsMu.Unlock()

	snap := s.manager.Snapshot()
	payload, err := json.Marshal(map[string]any{
		"type": "snapshot",
		"data": snap,
	})
	if err != nil {
		return
	}

	for _, c := range clients {
		_ = c.SetWriteDeadline(time.Now().Add(2 * time.Second))
		if err := c.WriteMessage(websocket.TextMessage, payload); err != nil {
			s.wsMu.Lock()
			delete(s.wsClients, c)
			s.wsMu.Unlock()
			_ = c.Close()
		}
	}
}

func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Use(s.corsMiddleware)

	r.With(s.requireAuth).Get("/ws", s.handleWS)

	r.Route("/api/v1", func(r chi.Router) {
		// Public auth endpoints (status never exposes secrets or business data)
		r.Get("/auth/status", s.handleAuthStatus)
		r.Post("/auth/login", s.handleAuthLogin)

		// All operational endpoints require valid session token or Tauri internal token
		r.Group(func(r chi.Router) {
			r.Use(s.requireAuth)

			r.Post("/auth/logout", s.handleAuthLogout)
			r.Put("/auth/password", s.handleAuthPassword)

			r.Get("/snapshot", s.handleGetSnapshot)

			// Pool config & desired replicas
			r.Get("/config", s.handleGetConfig)
			r.Put("/config", s.handleUpdateConfig)
			r.Post("/pool/scale", s.handleScalePool)
			r.Post("/pool/emergency-destroy", s.handleEmergencyDestroy)
			r.Post("/pool/reaper", s.handleRunReaper)
			r.Post("/security/sync", s.handleSyncSecurityGroups)

			// Nodes lifecycle & drag-and-drop reordering
			r.Get("/nodes", s.handleListNodes)
			r.Post("/nodes", s.handleCreateNodes)
			r.Post("/nodes/reorder", s.handleReorderNodes)
			r.Post("/nodes/{id}/swap-ip", s.handleSwapNodeIP)
			r.Post("/nodes/{id}/ban-rotate", s.handleBanRotateNode)
			r.Delete("/nodes/{id}", s.handleDeleteNode)

			// Cloud accounts (multi-cloud credentials)
			r.Get("/accounts", s.handleListAccounts)
			r.Post("/accounts", s.handleUpsertAccount)
			r.Put("/accounts/{id}", s.handleUpsertAccount)
			r.Post("/accounts/regions", s.handleListAccountRegions)
			r.Post("/accounts/spot-check", s.handleCheckAccountSpot)
			r.Post("/accounts/{id}/check", s.handleCheckAccount)
			r.Delete("/accounts/{id}", s.handleDeleteAccount)

			// Provisioning template preview, live audit control, TUN transparent proxy & scan lab
			r.Get("/provision/preview", s.handleProvisionPreview)
			r.Post("/tools/probe", s.handleToolsProbe)
			r.Post("/traffic/clear", s.handleClearTraffic)
			r.Get("/events", s.handleListEvents)

			// Used exit IP history (SQLite persisted)
			r.Get("/ip-history", s.handleListIPHistory)
			r.Delete("/ip-history/{id}", s.handleDeleteIPHistory)
			r.Post("/ip-history/clear", s.handleClearIPHistory)

			// Billing & cost statistics (SQLite persisted + live counters + cloud sync)
			r.Get("/billing/summary", s.handleBillingSummary)
			r.Put("/billing/budget", s.handleUpdateBillingBudget)
			r.Post("/billing/clear", s.handleClearBillingHistory)
			r.Post("/billing/sync-cloud", s.handleSyncCloudBilling)
			r.Get("/billing/export", s.handleExportBillingCSV)

			// TUN transparent virtual NIC control
			r.Get("/tun/status", s.handleGetTUNStatus)
			r.Put("/tun/config", s.handleUpdateTUNConfig)
			r.Post("/tun/start", s.handleStartTUN)
			r.Post("/tun/stop", s.handleStopTUN)

			// Loopback-only graceful shutdown hook for Tauri desktop shell (incl. elevated sidecar)
			r.Post("/system/shutdown", s.handleSystemShutdown)
		})
	})

	// Embedded SPA static UI
	if s.staticFS != nil {
		fileServer := http.FileServer(http.FS(s.staticFS))
		r.NotFound(func(w http.ResponseWriter, req *http.Request) {
			path := strings.TrimPrefix(req.URL.Path, "/")
			if path == "" {
				path = "index.html"
			}
			if _, err := fs.Stat(s.staticFS, path); err == nil {
				fileServer.ServeHTTP(w, req)
				return
			}
			// SPA fallback
			req.URL.Path = "/"
			fileServer.ServeHTTP(w, req)
		})
	}

	return r
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	s.wsMu.Lock()
	s.wsClients[conn] = struct{}{}
	s.wsMu.Unlock()

	// Send immediate snapshot
	snap := s.manager.Snapshot()
	if payload, err := json.Marshal(map[string]any{"type": "snapshot", "data": snap}); err == nil {
		_ = conn.WriteMessage(websocket.TextMessage, payload)
	}

	go func() {
		defer func() {
			s.wsMu.Lock()
			delete(s.wsClients, conn)
			s.wsMu.Unlock()
			_ = conn.Close()
		}()
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()
}

func (s *Server) handleGetSnapshot(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.manager.Snapshot())
}

func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.store.GetPoolConfig()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

func normalizeGatewayAddr(raw, fallback string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		if strings.TrimSpace(fallback) != "" {
			s = strings.TrimSpace(fallback)
		} else {
			s = "127.0.0.1:1080"
		}
	}
	// Allow bare port number like "7890" -> "127.0.0.1:7890"
	if !strings.Contains(s, ":") {
		p, err := strconv.Atoi(s)
		if err != nil || p < 1 || p > 65535 {
			return "", fmt.Errorf("无效的网关监听端口: %q（范围 1-65535）", raw)
		}
		return fmt.Sprintf("127.0.0.1:%d", p), nil
	}
	host, portStr, err := net.SplitHostPort(s)
	if err != nil {
		return "", fmt.Errorf("无效的网关监听地址 %q（示例 127.0.0.1:1080）", raw)
	}
	p, err := strconv.Atoi(portStr)
	if err != nil || p < 1 || p > 65535 {
		return "", fmt.Errorf("无效的网关监听端口 %q（范围 1-65535）", portStr)
	}
	if host == "" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, strconv.Itoa(p)), nil
}

func (s *Server) handleUpdateConfig(w http.ResponseWriter, r *http.Request) {
	var cfg model.PoolConfig
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if cfg.DesiredReplicas < 0 {
		cfg.DesiredReplicas = 0
	}
	if cfg.DesiredReplicas > 100 {
		cfg.DesiredReplicas = 100
	}
	switch cfg.RotationMode {
	case model.RotationModeAuto, model.RotationModeSwapEIP, model.RotationModeRecreateVM:
	default:
		cfg.RotationMode = model.RotationModeAuto
	}
	if cfg.RotationIntervalMinutes < 5 {
		cfg.RotationIntervalMinutes = 5
	}
	if cfg.RotationIntervalMinutes > 10080 { // max 7 days
		cfg.RotationIntervalMinutes = 10080
	}
	if cfg.RotationDrainTimeoutSec < 5 {
		cfg.RotationDrainTimeoutSec = 5
	}
	if cfg.RotationDrainTimeoutSec > 600 {
		cfg.RotationDrainTimeoutSec = 600
	}

	prevCfg, _ := s.store.GetPoolConfig()
	// Normalize and validate extra allowed CIDRs
	var cleanedCIDRs []string
	for _, raw := range cfg.ExtraAllowedCIDRs {
		for _, part := range strings.Split(raw, ",") {
			p := strings.TrimSpace(part)
			if p == "" {
				continue
			}
			norm, _, ok := cloud.NormalizeIngressCIDR(p)
			if !ok {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("无效的白名单 IP/CIDR: %q（仅允许公网 IPv4/IPv6 地址或合法网段）", p))
				return
			}
			cleanedCIDRs = append(cleanedCIDRs, norm)
		}
	}
	cfg.ExtraAllowedCIDRs = cleanedCIDRs
	switch cfg.BudgetGuardAction {
	case "warn", "block-scale", "auto-destroy":
	default:
		if prevCfg.BudgetGuardAction != "" {
			cfg.BudgetGuardAction = prevCfg.BudgetGuardAction
		} else {
			cfg.BudgetGuardAction = "warn"
		}
	}
	normAddr, err := normalizeGatewayAddr(cfg.GatewayListenAddr, prevCfg.GatewayListenAddr)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	cfg.GatewayListenAddr = normAddr

	rebound := false
	prevAddr := s.gw.ListenAddr()
	if normAddr != prevAddr {
		if err := s.gw.Rebind(normAddr); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		cfg.GatewayListenAddr = s.gw.ListenAddr()
		rebound = true
	}

	if err := s.store.SavePoolConfig(cfg); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.gw.UpdateConfig(cfg)
	if rebound {
		s.manager.Emit("success", "gateway", "", fmt.Sprintf("本地混合代理网关监听地址已热切换: %s -> %s", prevAddr, cfg.GatewayListenAddr))
	} else {
		s.manager.Emit("info", "reconciler", "", "代理池全局策略已更新")
	}
	go s.manager.ReconcileOnce(context.Background())
	go s.manager.SyncRotationSchedules()
	if cfg.AutoSyncPublicIP && (cfg.SyncIPv6Ingress != prevCfg.SyncIPv6Ingress || strings.Join(cfg.ExtraAllowedCIDRs, ",") != strings.Join(prevCfg.ExtraAllowedCIDRs, ",")) {
		go func() {
			syncCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			s.manager.SyncAllSecurityGroups(syncCtx, false)
		}()
	}
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) handleScalePool(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DesiredReplicas int    `json:"desired_replicas"`
		Region          string `json:"region"`
		AccountID       string `json:"account_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if body.DesiredReplicas < 0 {
		body.DesiredReplicas = 0
	}
	if body.DesiredReplicas > 100 {
		body.DesiredReplicas = 100
	}
	cfg, err := s.store.GetPoolConfig()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	delta := body.DesiredReplicas - cfg.DesiredReplicas
	if delta != 0 {
		s.manager.QueueScaleIntents(body.AccountID, body.Region, delta)
	}
	cfg.DesiredReplicas = body.DesiredReplicas
	if err := s.store.SavePoolConfig(cfg); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.gw.UpdateConfig(cfg)
	msg := "期望节点规模已调整为 " + strconvItoa(cfg.DesiredReplicas) + " 台，触发 Reconciler 调谐"
	if delta > 0 && strings.TrimSpace(body.Region) != "" {
		msg = fmt.Sprintf("期望节点规模已调整为 %d 台（新增 %d 台指定地域: %s），触发 Reconciler 调谐", cfg.DesiredReplicas, delta, strings.TrimSpace(body.Region))
	}
	s.manager.Emit("info", "reconciler", "", msg)
	go s.manager.ReconcileOnce(context.Background())
	go s.manager.SyncRotationSchedules()
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) handleEmergencyDestroy(w http.ResponseWriter, r *http.Request) {
	count, err := s.manager.EmergencyDestroyAll(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"destroyed": count})
}

func (s *Server) handleRunReaper(w http.ResponseWriter, r *http.Request) {
	includeDisabled := strings.EqualFold(r.URL.Query().Get("include_disabled"), "true") || r.URL.Query().Get("include_disabled") == "1"
	reaped, err := s.manager.RunReaperWithOptions(r.Context(), includeDisabled)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"reaped": reaped})
}

func (s *Server) handleSyncSecurityGroups(w http.ResponseWriter, r *http.Request) {
	report := s.manager.SyncAllSecurityGroups(r.Context(), true)
	writeJSON(w, http.StatusOK, report)
}

func (s *Server) handleListNodes(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.manager.Snapshot().Nodes)
}

func (s *Server) handleCreateNodes(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AccountID string `json:"account_id"`
		Region    string `json:"region"`
		Count     int    `json:"count"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if body.Count <= 0 {
		body.Count = 1
	}
	added, region, desired, err := s.manager.AddNodes(r.Context(), body.AccountID, body.Region, body.Count)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"added":            added,
		"region":           region,
		"desired_replicas": desired,
	})
}

func (s *Server) handleReorderNodes(w http.ResponseWriter, r *http.Request) {
	var body struct {
		OrderedIDs []string `json:"ordered_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.manager.ReorderNodes(body.OrderedIDs); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSwapNodeIP(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	node, err := s.manager.SwapNodeIP(r.Context(), id, false)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, node)
}

func (s *Server) handleBanRotateNode(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	node, err := s.manager.SwapNodeIP(r.Context(), id, true)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, node)
}

func (s *Server) handleDeleteNode(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	shrinkParam := strings.TrimSpace(r.URL.Query().Get("shrink"))
	shrink := shrinkParam == "1" || strings.EqualFold(shrinkParam, "true")
	var err error
	if shrink {
		err = s.manager.RemoveNodeAndShrink(r.Context(), id)
	} else {
		err = s.manager.DeleteNodeAndPreserveRegion(r.Context(), id)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "shrunk": shrink})
}

func (s *Server) handleListAccounts(w http.ResponseWriter, r *http.Request) {
	accs, err := s.store.ListAccounts(false)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, accs)
}

func (s *Server) handleUpsertAccount(w http.ResponseWriter, r *http.Request) {
	var acc model.CloudAccount
	if err := json.NewDecoder(r.Body).Decode(&acc); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if idParam := chi.URLParam(r, "id"); idParam != "" {
		acc.ID = idParam
	}
	if acc.ID == "" {
		acc.ID = "acc-" + uuid.NewString()[:8]
	}
	if acc.Weight <= 0 {
		acc.Weight = 10
	}
	if acc.MaxInstances <= 0 {
		acc.MaxInstances = 10
	}
	if acc.BandwidthLimitMbps <= 0 {
		acc.BandwidthLimitMbps = 10
	}
	if err := s.store.UpsertAccount(acc); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.manager.Emit("info", "cloud", "", "云账号配置已保存: "+acc.Name+" ("+string(acc.Provider)+")")
	saved, _ := s.store.GetAccount(acc.ID, false)
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleDeleteAccount(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := s.store.DeleteAccount(id); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleCheckAccount(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	res, err := s.manager.CheckAccount(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleProvisionPreview(w http.ResponseWriter, r *http.Request) {
	cfg, _ := s.store.GetPoolConfig()
	params := provision.NodeBootstrapParams{
		NodeName:         "rp-preview-01",
		Protocol:         cfg.Protocol,
		ListenPort:       38421,
		Credential:       crypto.GenerateSS2022PSK(),
		MultiplexEnabled: cfg.MultiplexEnabled,
		UoTEnabled:       cfg.UoTEnabled,
		MirrorURL:        cfg.SingBoxMirrorURL,
		TTLMinutes:       cfg.DefaultTTLMinutes,
	}
	if cfg.Protocol == model.ProtocolVLESSTLS {
		params.Credential = crypto.GenerateUUID()
	}
	sbCfg, _ := provision.RenderSingBoxServerConfig(params)
	cloudInit, _ := provision.RenderCloudInit(params)
	writeJSON(w, http.StatusOK, map[string]any{
		"protocol":       cfg.Protocol,
		"singbox_config": sbCfg,
		"cloud_init":     cloudInit,
	})
}

func (s *Server) handleToolsProbe(w http.ResponseWriter, r *http.Request) {
	var req model.ProbeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	res := s.RunProxyProbe(r.Context(), req)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleClearTraffic(w http.ResponseWriter, r *http.Request) {
	s.gw.ClearConnections()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleListAccountRegions(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID              string             `json:"id"`
		Provider        model.ProviderType `json:"provider"`
		AccessKeyID     string             `json:"access_key_id"`
		AccessKeySecret string             `json:"access_key_secret"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	regions, err := s.manager.ListProviderRegions(ctx, model.CloudAccount{
		ID:              body.ID,
		Provider:        body.Provider,
		AccessKeyID:     strings.TrimSpace(body.AccessKeyID),
		AccessKeySecret: strings.TrimSpace(body.AccessKeySecret),
	})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"regions": regions})
}

func (s *Server) handleCheckAccountSpot(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID              string             `json:"id"`
		Provider        model.ProviderType `json:"provider"`
		AccessKeyID     string             `json:"access_key_id"`
		AccessKeySecret string             `json:"access_key_secret"`
		Regions         []string           `json:"regions"`
		Region          string             `json:"region"`
		InstanceType    string             `json:"instance_type"`
		ImageID         string             `json:"image_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	res, err := s.manager.CheckAccountSpot(ctx, model.CloudAccount{
		ID:              body.ID,
		Provider:        body.Provider,
		AccessKeyID:     strings.TrimSpace(body.AccessKeyID),
		AccessKeySecret: strings.TrimSpace(body.AccessKeySecret),
		Regions:         body.Regions,
		InstanceType:    strings.TrimSpace(body.InstanceType),
		ImageID:         strings.TrimSpace(body.ImageID),
	}, strings.TrimSpace(body.Region))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetTUNStatus(w http.ResponseWriter, r *http.Request) {
	if s.tunMgr == nil {
		writeJSON(w, http.StatusOK, model.TUNStatus{})
		return
	}
	writeJSON(w, http.StatusOK, s.tunMgr.Status())
}

func (s *Server) handleUpdateTUNConfig(w http.ResponseWriter, r *http.Request) {
	if s.tunMgr == nil {
		writeErr(w, http.StatusServiceUnavailable, context.Canceled)
		return
	}
	var cfg model.TUNConfig
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.tunMgr.UpdateConfig(cfg); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.manager.Emit("info", "gateway", "", "TUN 虚拟网卡配置已更新")
	writeJSON(w, http.StatusOK, s.tunMgr.Status())
}

func (s *Server) handleStartTUN(w http.ResponseWriter, r *http.Request) {
	if s.tunMgr == nil {
		writeErr(w, http.StatusServiceUnavailable, context.Canceled)
		return
	}
	if err := s.tunMgr.Start(); err != nil {
		status := s.tunMgr.Status()
		code := http.StatusInternalServerError
		if status.NeedsElevation {
			code = http.StatusForbidden
		}
		writeJSON(w, code, map[string]any{
			"error":           err.Error(),
			"needs_elevation": status.NeedsElevation,
			"status":          status,
		})
		return
	}
	st := s.tunMgr.Status()
	s.manager.Emit("success", "gateway", "", "TUN 透明代理已启动 ("+st.InterfaceName+", 子网 "+st.Config.Subnet+")")
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleStopTUN(w http.ResponseWriter, r *http.Request) {
	if s.tunMgr == nil {
		writeJSON(w, http.StatusOK, model.TUNStatus{})
		return
	}
	if err := s.tunMgr.Stop(); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.manager.Emit("info", "gateway", "", "TUN 透明代理已停止，系统路由表已清理")
	writeJSON(w, http.StatusOK, s.tunMgr.Status())
}

func (s *Server) handleSystemShutdown(w http.ResponseWriter, r *http.Request) {
	// Only permit graceful shutdown from localhost
	host := r.RemoteAddr
	if !strings.HasPrefix(host, "127.0.0.1:") && !strings.HasPrefix(host, "[::1]:") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "loopback only"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	if s.onShutdown != nil {
		go func() {
			time.Sleep(120 * time.Millisecond)
			s.onShutdown()
		}()
	}
}

func (s *Server) handleListEvents(w http.ResponseWriter, r *http.Request) {
	events, err := s.store.ListEvents(200)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, events)
}

func (s *Server) handleListIPHistory(w http.ResponseWriter, r *http.Request) {
	list, err := s.manager.ListIPHistory(500)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleDeleteIPHistory(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.store.DeleteIPHistory(id); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleClearIPHistory(w http.ResponseWriter, r *http.Request) {
	if err := s.store.ClearIPHistory(); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleBillingSummary(w http.ResponseWriter, r *http.Request) {
	days := 14
	limit := 200
	if v := r.URL.Query().Get("days"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			days = n
		}
	}
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	summary, err := s.manager.BillingSummary(days, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

func (s *Server) handleUpdateBillingBudget(w http.ResponseWriter, r *http.Request) {
	var body struct {
		BudgetDailyCNY       *float64 `json:"budget_daily_cny"`
		BudgetMonthlyCNY     *float64 `json:"budget_monthly_cny"`
		TrafficPriceCNYPerGB *float64 `json:"traffic_price_cny_per_gb"`
		BudgetGuardAction    *string  `json:"budget_guard_action"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	cfg, err := s.store.GetPoolConfig()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if body.BudgetDailyCNY != nil && *body.BudgetDailyCNY >= 0 {
		cfg.BudgetDailyCNY = *body.BudgetDailyCNY
	}
	if body.BudgetMonthlyCNY != nil && *body.BudgetMonthlyCNY >= 0 {
		cfg.BudgetMonthlyCNY = *body.BudgetMonthlyCNY
	}
	if body.TrafficPriceCNYPerGB != nil && *body.TrafficPriceCNYPerGB >= 0 {
		cfg.TrafficPriceCNYPerGB = *body.TrafficPriceCNYPerGB
	}
	if body.BudgetGuardAction != nil {
		switch *body.BudgetGuardAction {
		case "warn", "block-scale", "auto-destroy":
			cfg.BudgetGuardAction = *body.BudgetGuardAction
		}
	}
	if err := s.store.SavePoolConfig(cfg); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.manager.Emit("info", "billing", "", fmt.Sprintf("已更新计费预算: 日预算 ¥%.2f / 月预算 ¥%.2f / 流量单价 ¥%.2f/GB / 保护策略=%s", cfg.BudgetDailyCNY, cfg.BudgetMonthlyCNY, cfg.TrafficPriceCNYPerGB, cfg.BudgetGuardAction))
	go s.manager.ReconcileOnce(context.Background())
	summary, err := s.manager.BillingSummary(14, 200)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

func (s *Server) handleClearBillingHistory(w http.ResponseWriter, r *http.Request) {
	if err := s.store.ClearFinishedBillingRecords(); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.manager.Emit("info", "billing", "", "已清空历史已结束的计费账单记录（运行中节点保留）")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSyncCloudBilling(w http.ResponseWriter, r *http.Request) {
	if _, err := s.manager.SyncCloudBilling(r.Context()); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	summary, err := s.manager.BillingSummary(14, 200)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

func (s *Server) handleExportBillingCSV(w http.ResponseWriter, r *http.Request) {
	summary, err := s.manager.BillingSummary(30, 1000)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"phantomrelay-billing-%s.csv\"", time.Now().Format("20060102-150405")))
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{
		"node_id", "node_name", "provider", "region", "account_name", "instance_id", "public_ip",
		"is_spot", "status", "started_at", "ended_at", "duration_sec",
		"bytes_tx", "bytes_rx", "hourly_cost_cny", "traffic_price_cny_per_gb",
		"compute_cost_cny", "traffic_cost_cny", "total_cost_cny", "end_reason",
	})
	for _, rec := range summary.Records {
		ended := ""
		if rec.EndedAt != nil {
			ended = rec.EndedAt.Format(time.RFC3339)
		}
		_ = cw.Write([]string{
			rec.NodeID,
			rec.NodeName,
			string(rec.Provider),
			rec.Region,
			rec.AccountName,
			rec.InstanceID,
			rec.PublicIP,
			strconv.FormatBool(rec.IsSpot),
			rec.Status,
			rec.StartedAt.Format(time.RFC3339),
			ended,
			strconv.FormatInt(rec.DurationSec, 10),
			strconv.FormatInt(rec.BytesTx, 10),
			strconv.FormatInt(rec.BytesRx, 10),
			fmt.Sprintf("%.4f", rec.HourlyCostCNY),
			fmt.Sprintf("%.4f", rec.TrafficPriceCNYPerGB),
			fmt.Sprintf("%.6f", rec.ComputeCostCNY),
			fmt.Sprintf("%.6f", rec.TrafficCostCNY),
			fmt.Sprintf("%.6f", rec.TotalCostCNY),
			rec.EndReason,
		})
	}
	cw.Flush()
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.auth == nil || s.auth.ValidateRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"error": "未授权访问，请先输入控制台启动密码解锁",
		})
	})
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil {
		writeJSON(w, http.StatusOK, AuthStatus{
			Enabled:       false,
			Authenticated: true,
			Mode:          "disabled",
			CanChange:     false,
		})
		return
	}
	authed := s.auth.ValidateRequest(r)
	writeJSON(w, http.StatusOK, s.auth.Status(authed))
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil {
		writeJSON(w, http.StatusOK, map[string]any{"token": "", "status": AuthStatus{Enabled: false, Authenticated: true}})
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	ip := clientIPFromRequest(r)
	tok, retryAfter, err := s.auth.Login(ip, body.Password)
	if err != nil {
		if s.manager != nil {
			s.manager.Emit("warn", "security", "", fmt.Sprintf("控制台登录失败 (来源 %s): %v", ip, err))
		}
		status := http.StatusUnauthorized
		if retryAfter > 0 {
			status = http.StatusTooManyRequests
		}
		writeJSON(w, status, map[string]any{
			"error":           err.Error(),
			"retry_after_sec": retryAfter,
		})
		return
	}
	if s.manager != nil {
		s.manager.Emit("info", "security", "", fmt.Sprintf("控制台密码解锁成功 (来源 %s)", ip))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"token":  tok,
		"status": s.auth.Status(true),
	})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if s.auth != nil {
		s.auth.Logout(r)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAuthPassword(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("控制台鉴权未启用"))
		return
	}
	var body struct {
		Action          string `json:"action"` // set-fixed | reset-random
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	keepTok := extractRequestToken(r)
	switch body.Action {
	case "reset-random":
		plain, err := s.auth.SwitchToEphemeral(body.CurrentPassword, keepTok)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if s.manager != nil {
			s.manager.Emit("warn", "security", "", "控制台已切回「每次启动随机密码」模式，并重新生成启动密码写入数据目录")
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":           true,
			"new_password": plain,
			"status":       s.auth.Status(true),
		})
	default:
		if err := s.auth.SetFixedPassword(body.CurrentPassword, body.NewPassword, keepTok); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if s.manager != nil {
			s.manager.Emit("success", "security", "", "控制台已更新为固定访问密码（数据库仅存加盐 scrypt 哈希，明文文件已清理）")
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"status": s.auth.Status(true),
		})
	}
}

func isAllowedOrigin(origin, reqHost string) bool {
	if origin == "" {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(origin))
	if lower == "tauri://localhost" || lower == "http://tauri.localhost" || lower == "https://tauri.localhost" {
		return true
	}
	if strings.HasPrefix(lower, "http://127.0.0.1") || strings.HasPrefix(lower, "http://localhost") ||
		strings.HasPrefix(lower, "https://127.0.0.1") || strings.HasPrefix(lower, "https://localhost") {
		return true
	}
	if reqHost != "" && (lower == "http://"+strings.ToLower(reqHost) || lower == "https://"+strings.ToLower(reqHost)) {
		return true
	}
	return false
}

func (s *Server) corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if s.auth == nil {
			w.Header().Set("Access-Control-Allow-Origin", "*")
		} else if isAllowedOrigin(origin, r.Host) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Internal-Token")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func strconvItoa(n int) string {
	return strconv.Itoa(n)
}
