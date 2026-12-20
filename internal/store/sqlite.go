package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"phantomrelay/internal/crypto"
	"phantomrelay/internal/model"
)

type Store struct {
	db *sql.DB
	km *crypto.KeyManager
	mu sync.RWMutex
}

func NewSQLiteStore(dataDir string, km *crypto.KeyManager) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	dbPath := filepath.Join(dataDir, "phantomrelay.db")
	db, err := sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)")
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1) // SQLite WAL optimal for single-writer local engine

	s := &Store{db: db, km: km}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := s.seedDefaults(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) migrate() error {
	schema := `
CREATE TABLE IF NOT EXISTS pool_config (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	pool_name TEXT NOT NULL,
	desired_replicas INTEGER NOT NULL,
	protocol TEXT NOT NULL,
	multiplex_enabled INTEGER NOT NULL,
	multiplex_max_conns INTEGER NOT NULL,
	multiplex_min_streams INTEGER NOT NULL,
	uot_enabled INTEGER NOT NULL,
	default_ttl_minutes INTEGER NOT NULL,
	lease_renew_minutes INTEGER NOT NULL,
	max_active_conn_per_node INTEGER NOT NULL,
	max_dial_per_sec_per_node INTEGER NOT NULL,
	max_udp_pps_per_node INTEGER NOT NULL,
	default_routing_mode TEXT NOT NULL,
	gateway_listen_addr TEXT NOT NULL,
	gateway_auth_enabled INTEGER NOT NULL,
	gateway_token TEXT NOT NULL,
	auto_sync_public_ip INTEGER NOT NULL,
	sync_ipv6_ingress INTEGER NOT NULL DEFAULT 0,
	extra_allowed_cidrs_json TEXT NOT NULL DEFAULT '[]',
	swap_eip_first INTEGER NOT NULL,
	rotation_enabled INTEGER NOT NULL DEFAULT 0,
	rotation_mode TEXT NOT NULL DEFAULT 'auto',
	rotation_interval_minutes INTEGER NOT NULL DEFAULT 60,
	rotation_drain_timeout_sec INTEGER NOT NULL DEFAULT 30,
	dial_timeout_sec INTEGER NOT NULL,
	udp_timeout_sec INTEGER NOT NULL,
	singbox_mirror_url TEXT NOT NULL,
	budget_daily_cny REAL NOT NULL DEFAULT 0,
	budget_monthly_cny REAL NOT NULL DEFAULT 0,
	budget_guard_action TEXT NOT NULL DEFAULT 'warn',
	traffic_price_cny_per_gb REAL NOT NULL DEFAULT 0.8,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS cloud_accounts (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	provider TEXT NOT NULL,
	access_key_id TEXT NOT NULL,
	access_key_secret_enc TEXT NOT NULL,
	regions_json TEXT NOT NULL,
	enabled INTEGER NOT NULL,
	weight INTEGER NOT NULL,
	max_instances INTEGER NOT NULL,
	spot_enabled INTEGER NOT NULL,
	bandwidth_limit_mbps INTEGER NOT NULL,
	instance_type TEXT NOT NULL,
	image_id TEXT NOT NULL,
	security_group_id TEXT NOT NULL,
	vswitch_id TEXT NOT NULL,
	hourly_cost_cny REAL NOT NULL,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS nodes (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	account_id TEXT NOT NULL,
	provider TEXT NOT NULL,
	region TEXT NOT NULL,
	instance_id TEXT NOT NULL,
	eip_allocation_id TEXT NOT NULL,
	public_ip TEXT NOT NULL,
	dial_host TEXT NOT NULL,
	listen_port INTEGER NOT NULL,
	protocol TEXT NOT NULL,
	credential_enc TEXT NOT NULL,
	status TEXT NOT NULL,
	priority INTEGER NOT NULL,
	latency_ms INTEGER NOT NULL,
	active_conns INTEGER NOT NULL,
	total_conns INTEGER NOT NULL,
	bytes_tx INTEGER NOT NULL,
	bytes_rx INTEGER NOT NULL,
	udp_packets INTEGER NOT NULL,
	errors_count INTEGER NOT NULL,
	ban_count INTEGER NOT NULL,
	is_spot INTEGER NOT NULL,
	hourly_cost_cny REAL NOT NULL,
	auto_release_at TEXT NOT NULL,
	next_rotate_at TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	last_health_at TEXT NOT NULL,
	last_error TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS audit_events (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	timestamp TEXT NOT NULL,
	level TEXT NOT NULL,
	category TEXT NOT NULL,
	node_id TEXT NOT NULL,
	message TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_audit_ts ON audit_events(id DESC);

CREATE TABLE IF NOT EXISTS ip_history (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	ip TEXT NOT NULL,
	provider TEXT NOT NULL,
	region TEXT NOT NULL,
	account_id TEXT NOT NULL,
	node_id TEXT NOT NULL,
	node_name TEXT NOT NULL,
	instance_id TEXT NOT NULL,
	status TEXT NOT NULL,
	first_seen_at TEXT NOT NULL,
	last_used_at TEXT NOT NULL,
	released_at TEXT NOT NULL,
	total_conns INTEGER NOT NULL,
	bytes_tx INTEGER NOT NULL,
	bytes_rx INTEGER NOT NULL,
	note TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_ip_history_ts ON ip_history(id DESC);
CREATE INDEX IF NOT EXISTS idx_ip_history_ip ON ip_history(ip);

CREATE TABLE IF NOT EXISTS billing_records (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	node_id TEXT NOT NULL UNIQUE,
	node_name TEXT NOT NULL,
	account_id TEXT NOT NULL,
	account_name TEXT NOT NULL,
	provider TEXT NOT NULL,
	region TEXT NOT NULL,
	instance_id TEXT NOT NULL,
	public_ip TEXT NOT NULL,
	is_spot INTEGER NOT NULL DEFAULT 0,
	hourly_cost_cny REAL NOT NULL DEFAULT 0,
	traffic_price_cny_per_gb REAL NOT NULL DEFAULT 0,
	price_source TEXT NOT NULL DEFAULT 'config-estimate',
	started_at TEXT NOT NULL,
	ended_at TEXT NOT NULL DEFAULT '',
	duration_sec INTEGER NOT NULL DEFAULT 0,
	bytes_tx INTEGER NOT NULL DEFAULT 0,
	bytes_rx INTEGER NOT NULL DEFAULT 0,
	compute_cost_cny REAL NOT NULL DEFAULT 0,
	traffic_cost_cny REAL NOT NULL DEFAULT 0,
	total_cost_cny REAL NOT NULL DEFAULT 0,
	status TEXT NOT NULL DEFAULT 'running',
	end_reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_billing_started ON billing_records(started_at DESC);
CREATE INDEX IF NOT EXISTS idx_billing_status ON billing_records(status);

CREATE TABLE IF NOT EXISTS cloud_billing_snapshots (
	account_id TEXT PRIMARY KEY,
	account_name TEXT NOT NULL,
	provider TEXT NOT NULL,
	currency TEXT NOT NULL DEFAULT 'CNY',
	available_balance REAL,
	cash_balance REAL,
	freeze_amount REAL,
	billing_cycle TEXT NOT NULL,
	month_official_cost REAL NOT NULL DEFAULT 0,
	month_official_cost_cny REAL NOT NULL DEFAULT 0,
	today_official_cost_cny REAL NOT NULL DEFAULT 0,
	source TEXT NOT NULL DEFAULT '',
	synced_at TEXT NOT NULL,
	error TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS app_settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
`
	if _, err := s.db.Exec(schema); err != nil {
		return err
	}
	// Idempotent column migrations for existing databases
	alters := []struct {
		table, col, def string
	}{
		{"pool_config", "rotation_enabled", "INTEGER NOT NULL DEFAULT 0"},
		{"pool_config", "rotation_mode", "TEXT NOT NULL DEFAULT 'auto'"},
		{"pool_config", "rotation_interval_minutes", "INTEGER NOT NULL DEFAULT 60"},
		{"pool_config", "rotation_drain_timeout_sec", "INTEGER NOT NULL DEFAULT 30"},
		{"pool_config", "budget_daily_cny", "REAL NOT NULL DEFAULT 0"},
		{"pool_config", "budget_monthly_cny", "REAL NOT NULL DEFAULT 0"},
		{"pool_config", "budget_guard_action", "TEXT NOT NULL DEFAULT 'warn'"},
		{"pool_config", "sync_ipv6_ingress", "INTEGER NOT NULL DEFAULT 0"},
		{"pool_config", "extra_allowed_cidrs_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"pool_config", "traffic_price_cny_per_gb", "REAL NOT NULL DEFAULT 0.8"},
		{"nodes", "next_rotate_at", "TEXT NOT NULL DEFAULT ''"},
		{"billing_records", "price_source", "TEXT NOT NULL DEFAULT 'config-estimate'"},
	}
	for _, a := range alters {
		if err := s.ensureColumn(a.table, a.col, a.def); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ensureColumn(table, col, colDef string) error {
	rows, err := s.db.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err == nil && name == col {
			return nil
		}
	}
	_, err = s.db.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, col, colDef))
	return err
}

func (s *Store) seedDefaults() error {
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM pool_config WHERE id = 1`).Scan(&count); err != nil {
		return err
	}
	if count == 0 {
		cfg := model.PoolConfig{
			ID:                   1,
			PoolName:             "redteam-cn-pool",
			DesiredReplicas:      0,
			Protocol:             model.ProtocolSS2022,
			MultiplexEnabled:     true,
			MultiplexMaxConns:    4,
			MultiplexMinStreams:  4,
			UoTEnabled:           true,
			DefaultTTLMinutes:    120,
			LeaseRenewMinutes:    30,
			MaxActiveConnPerNode: 150,
			MaxDialPerSecPerNode: 40,
			MaxUDPPPSPerNode:     250,
			DefaultRoutingMode:   model.RouteRoundRobin,
			GatewayListenAddr:    "127.0.0.1:1080",
			GatewayAuthEnabled:   false,
			GatewayToken:         "rp_" + crypto.GenerateRandomToken(8),
			AutoSyncPublicIP:        true,
			SyncIPv6Ingress:         false,
			ExtraAllowedCIDRs:       []string{},
			SwapEIPFirst:            true,
			RotationEnabled:         false,
			RotationMode:            model.RotationModeAuto,
			RotationIntervalMinutes: 60,
			RotationDrainTimeoutSec: 30,
			DialTimeoutSec:          4,
			UDPTimeoutSec:           25,
			SingBoxMirrorURL:        "https://gh-proxy.com/https://github.com/SagerNet/sing-box/releases/download/v1.9.7/sing-box-1.9.7-linux-amd64.tar.gz",
			BudgetDailyCNY:          0,
			BudgetMonthlyCNY:        0,
			BudgetGuardAction:       "warn",
			TrafficPriceCNYPerGB:    0.8,
			UpdatedAt:               time.Now(),
		}
		if err := s.SavePoolConfig(cfg); err != nil {
			return err
		}
	} else {
		_, _ = s.db.Exec(
			`UPDATE pool_config SET singbox_mirror_url = ? WHERE id = 1 AND singbox_mirror_url LIKE '%mirror.ghproxy.com%'`,
			"https://gh-proxy.com/https://github.com/SagerNet/sing-box/releases/download/v1.9.7/sing-box-1.9.7-linux-amd64.tar.gz",
		)
	}
	return nil
}

func (s *Store) GetPoolConfig() (model.PoolConfig, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var cfg model.PoolConfig
	var muxEn, uotEn, authEn, autoSync, syncIPv6, swapFirst, rotEn int
	var extraCIDRsJSON, updatedStr string
	err := s.db.QueryRow(`
		SELECT id, pool_name, desired_replicas, protocol, multiplex_enabled, multiplex_max_conns,
		       multiplex_min_streams, uot_enabled, default_ttl_minutes, lease_renew_minutes,
		       max_active_conn_per_node, max_dial_per_sec_per_node, max_udp_pps_per_node,
		       default_routing_mode, gateway_listen_addr, gateway_auth_enabled, gateway_token,
		       auto_sync_public_ip, sync_ipv6_ingress, extra_allowed_cidrs_json, swap_eip_first, rotation_enabled, rotation_mode,
		       rotation_interval_minutes, rotation_drain_timeout_sec, dial_timeout_sec, udp_timeout_sec,
		       singbox_mirror_url, budget_daily_cny, budget_monthly_cny, budget_guard_action, traffic_price_cny_per_gb, updated_at
		FROM pool_config WHERE id = 1
	`).Scan(
		&cfg.ID, &cfg.PoolName, &cfg.DesiredReplicas, &cfg.Protocol, &muxEn, &cfg.MultiplexMaxConns,
		&cfg.MultiplexMinStreams, &uotEn, &cfg.DefaultTTLMinutes, &cfg.LeaseRenewMinutes,
		&cfg.MaxActiveConnPerNode, &cfg.MaxDialPerSecPerNode, &cfg.MaxUDPPPSPerNode,
		&cfg.DefaultRoutingMode, &cfg.GatewayListenAddr, &authEn, &cfg.GatewayToken,
		&autoSync, &syncIPv6, &extraCIDRsJSON, &swapFirst, &rotEn, &cfg.RotationMode,
		&cfg.RotationIntervalMinutes, &cfg.RotationDrainTimeoutSec, &cfg.DialTimeoutSec, &cfg.UDPTimeoutSec,
		&cfg.SingBoxMirrorURL, &cfg.BudgetDailyCNY, &cfg.BudgetMonthlyCNY, &cfg.BudgetGuardAction, &cfg.TrafficPriceCNYPerGB, &updatedStr,
	)
	if err != nil {
		return cfg, err
	}
	cfg.MultiplexEnabled = muxEn == 1
	cfg.UoTEnabled = uotEn == 1
	cfg.GatewayAuthEnabled = authEn == 1
	cfg.AutoSyncPublicIP = autoSync == 1
	cfg.SyncIPv6Ingress = syncIPv6 == 1
	cfg.SwapEIPFirst = swapFirst == 1
	cfg.RotationEnabled = rotEn == 1
	if extraCIDRsJSON != "" {
		_ = json.Unmarshal([]byte(extraCIDRsJSON), &cfg.ExtraAllowedCIDRs)
	}
	if cfg.ExtraAllowedCIDRs == nil {
		cfg.ExtraAllowedCIDRs = []string{}
	}
	if cfg.BudgetGuardAction == "" {
		cfg.BudgetGuardAction = "warn"
	}
	if cfg.RotationMode == "" {
		cfg.RotationMode = model.RotationModeAuto
	}
	if cfg.RotationIntervalMinutes <= 0 {
		cfg.RotationIntervalMinutes = 60
	}
	if cfg.RotationDrainTimeoutSec <= 0 {
		cfg.RotationDrainTimeoutSec = 30
	}
	cfg.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedStr)
	return cfg, nil
}

func (s *Store) SavePoolConfig(cfg model.PoolConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	cfg.ID = 1
	cfg.UpdatedAt = time.Now()
	if cfg.RotationMode == "" {
		cfg.RotationMode = model.RotationModeAuto
	}
	if cfg.RotationIntervalMinutes <= 0 {
		cfg.RotationIntervalMinutes = 60
	}
	if cfg.RotationDrainTimeoutSec <= 0 {
		cfg.RotationDrainTimeoutSec = 30
	}
	switch cfg.BudgetGuardAction {
	case "warn", "block-scale", "auto-destroy":
	default:
		cfg.BudgetGuardAction = "warn"
	}
	if cfg.ExtraAllowedCIDRs == nil {
		cfg.ExtraAllowedCIDRs = []string{}
	}
	extraCIDRsBytes, _ := json.Marshal(cfg.ExtraAllowedCIDRs)
	_, err := s.db.Exec(`
		INSERT INTO pool_config (
			id, pool_name, desired_replicas, protocol, multiplex_enabled, multiplex_max_conns,
			multiplex_min_streams, uot_enabled, default_ttl_minutes, lease_renew_minutes,
			max_active_conn_per_node, max_dial_per_sec_per_node, max_udp_pps_per_node,
			default_routing_mode, gateway_listen_addr, gateway_auth_enabled, gateway_token,
			auto_sync_public_ip, sync_ipv6_ingress, extra_allowed_cidrs_json, swap_eip_first, rotation_enabled, rotation_mode,
			rotation_interval_minutes, rotation_drain_timeout_sec, dial_timeout_sec, udp_timeout_sec,
			singbox_mirror_url, budget_daily_cny, budget_monthly_cny, budget_guard_action, traffic_price_cny_per_gb, updated_at
		) VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			pool_name=excluded.pool_name,
			desired_replicas=excluded.desired_replicas,
			protocol=excluded.protocol,
			multiplex_enabled=excluded.multiplex_enabled,
			multiplex_max_conns=excluded.multiplex_max_conns,
			multiplex_min_streams=excluded.multiplex_min_streams,
			uot_enabled=excluded.uot_enabled,
			default_ttl_minutes=excluded.default_ttl_minutes,
			lease_renew_minutes=excluded.lease_renew_minutes,
			max_active_conn_per_node=excluded.max_active_conn_per_node,
			max_dial_per_sec_per_node=excluded.max_dial_per_sec_per_node,
			max_udp_pps_per_node=excluded.max_udp_pps_per_node,
			default_routing_mode=excluded.default_routing_mode,
			gateway_listen_addr=excluded.gateway_listen_addr,
			gateway_auth_enabled=excluded.gateway_auth_enabled,
			gateway_token=excluded.gateway_token,
			auto_sync_public_ip=excluded.auto_sync_public_ip,
			sync_ipv6_ingress=excluded.sync_ipv6_ingress,
			extra_allowed_cidrs_json=excluded.extra_allowed_cidrs_json,
			swap_eip_first=excluded.swap_eip_first,
			rotation_enabled=excluded.rotation_enabled,
			rotation_mode=excluded.rotation_mode,
			rotation_interval_minutes=excluded.rotation_interval_minutes,
			rotation_drain_timeout_sec=excluded.rotation_drain_timeout_sec,
			dial_timeout_sec=excluded.dial_timeout_sec,
			udp_timeout_sec=excluded.udp_timeout_sec,
			singbox_mirror_url=excluded.singbox_mirror_url,
			budget_daily_cny=excluded.budget_daily_cny,
			budget_monthly_cny=excluded.budget_monthly_cny,
			budget_guard_action=excluded.budget_guard_action,
			traffic_price_cny_per_gb=excluded.traffic_price_cny_per_gb,
			updated_at=excluded.updated_at
	`,
		cfg.PoolName, cfg.DesiredReplicas, cfg.Protocol, boolToInt(cfg.MultiplexEnabled),
		cfg.MultiplexMaxConns, cfg.MultiplexMinStreams, boolToInt(cfg.UoTEnabled),
		cfg.DefaultTTLMinutes, cfg.LeaseRenewMinutes, cfg.MaxActiveConnPerNode,
		cfg.MaxDialPerSecPerNode, cfg.MaxUDPPPSPerNode, cfg.DefaultRoutingMode,
		cfg.GatewayListenAddr, boolToInt(cfg.GatewayAuthEnabled), cfg.GatewayToken,
		boolToInt(cfg.AutoSyncPublicIP), boolToInt(cfg.SyncIPv6Ingress), string(extraCIDRsBytes), boolToInt(cfg.SwapEIPFirst),
		boolToInt(cfg.RotationEnabled), cfg.RotationMode,
		cfg.RotationIntervalMinutes, cfg.RotationDrainTimeoutSec,
		cfg.DialTimeoutSec, cfg.UDPTimeoutSec, cfg.SingBoxMirrorURL,
		cfg.BudgetDailyCNY, cfg.BudgetMonthlyCNY, cfg.BudgetGuardAction, cfg.TrafficPriceCNYPerGB,
		cfg.UpdatedAt.Format(time.RFC3339Nano),
	)
	return err
}

func (s *Store) UpsertAccount(acc model.CloudAccount) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	if acc.CreatedAt.IsZero() {
		acc.CreatedAt = now
	}
	acc.UpdatedAt = now
	if len(acc.Regions) == 0 {
		acc.Regions = []string{"cn-hangzhou"}
	}
	regionsJSON, _ := json.Marshal(acc.Regions)

	// Preserve existing secret if UI left AccessKeySecret empty on edit.
	secretEnc := ""
	if acc.AccessKeySecret != "" {
		var err error
		secretEnc, err = s.km.Encrypt(acc.AccessKeySecret)
		if err != nil {
			return err
		}
	} else {
		_ = s.db.QueryRow(`SELECT access_key_secret_enc FROM cloud_accounts WHERE id = ?`, acc.ID).Scan(&secretEnc)
	}

	_, err := s.db.Exec(`
		INSERT INTO cloud_accounts (
			id, name, provider, access_key_id, access_key_secret_enc, regions_json,
			enabled, weight, max_instances, spot_enabled, bandwidth_limit_mbps,
			instance_type, image_id, security_group_id, vswitch_id, hourly_cost_cny,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name,
			provider=excluded.provider,
			access_key_id=excluded.access_key_id,
			access_key_secret_enc=excluded.access_key_secret_enc,
			regions_json=excluded.regions_json,
			enabled=excluded.enabled,
			weight=excluded.weight,
			max_instances=excluded.max_instances,
			spot_enabled=excluded.spot_enabled,
			bandwidth_limit_mbps=excluded.bandwidth_limit_mbps,
			instance_type=excluded.instance_type,
			image_id=excluded.image_id,
			security_group_id=excluded.security_group_id,
			vswitch_id=excluded.vswitch_id,
			hourly_cost_cny=excluded.hourly_cost_cny,
			updated_at=excluded.updated_at
	`,
		acc.ID, acc.Name, acc.Provider, acc.AccessKeyID, secretEnc, string(regionsJSON),
		boolToInt(acc.Enabled), acc.Weight, acc.MaxInstances, boolToInt(acc.SpotEnabled),
		acc.BandwidthLimitMbps, acc.InstanceType, acc.ImageID, acc.SecurityGroupID,
		acc.VSwitchID, acc.HourlyCostCNY,
		acc.CreatedAt.Format(time.RFC3339Nano), acc.UpdatedAt.Format(time.RFC3339Nano),
	)
	return err
}

func (s *Store) ListAccounts(includeSecrets bool) ([]model.CloudAccount, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rows, err := s.db.Query(`
		SELECT id, name, provider, access_key_id, access_key_secret_enc, regions_json,
		       enabled, weight, max_instances, spot_enabled, bandwidth_limit_mbps,
		       instance_type, image_id, security_group_id, vswitch_id, hourly_cost_cny,
		       created_at, updated_at
		FROM cloud_accounts ORDER BY created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []model.CloudAccount
	for rows.Next() {
		var a model.CloudAccount
		var secretEnc, regionsJSON, createdStr, updatedStr string
		var enabled, spot int
		if err := rows.Scan(
			&a.ID, &a.Name, &a.Provider, &a.AccessKeyID, &secretEnc, &regionsJSON,
			&enabled, &a.Weight, &a.MaxInstances, &spot, &a.BandwidthLimitMbps,
			&a.InstanceType, &a.ImageID, &a.SecurityGroupID, &a.VSwitchID, &a.HourlyCostCNY,
			&createdStr, &updatedStr,
		); err != nil {
			return nil, err
		}
		a.Enabled = enabled == 1
		a.SpotEnabled = spot == 1
		a.HasSecret = secretEnc != ""
		if includeSecrets && secretEnc != "" {
			dec, err := s.km.Decrypt(secretEnc)
			if err == nil {
				a.AccessKeySecret = dec
			}
		}
		_ = json.Unmarshal([]byte(regionsJSON), &a.Regions)
		a.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr)
		a.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedStr)
		result = append(result, a)
	}
	return result, nil
}

func (s *Store) GetAccount(id string, includeSecrets bool) (model.CloudAccount, error) {
	accounts, err := s.ListAccounts(includeSecrets)
	if err != nil {
		return model.CloudAccount{}, err
	}
	for _, a := range accounts {
		if a.ID == id {
			return a, nil
		}
	}
	return model.CloudAccount{}, sql.ErrNoRows
}

func (s *Store) DeleteAccount(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM cloud_accounts WHERE id = ?`, id)
	return err
}

func (s *Store) UpsertNode(n model.Node) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	if n.CreatedAt.IsZero() {
		n.CreatedAt = now
	}
	n.UpdatedAt = now
	credEnc, err := s.km.Encrypt(n.Credential)
	if err != nil {
		return err
	}
	nextRotateStr := ""
	if n.NextRotateAt != nil && !n.NextRotateAt.IsZero() {
		nextRotateStr = n.NextRotateAt.Format(time.RFC3339Nano)
	}
	_, err = s.db.Exec(`
		INSERT INTO nodes (
			id, name, account_id, provider, region, instance_id, eip_allocation_id,
			public_ip, dial_host, listen_port, protocol, credential_enc, status, priority,
			latency_ms, active_conns, total_conns, bytes_tx, bytes_rx, udp_packets,
			errors_count, ban_count, is_spot, hourly_cost_cny, auto_release_at,
			next_rotate_at, created_at, updated_at, last_health_at, last_error
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name,
			instance_id=excluded.instance_id,
			eip_allocation_id=excluded.eip_allocation_id,
			public_ip=excluded.public_ip,
			dial_host=excluded.dial_host,
			listen_port=excluded.listen_port,
			protocol=excluded.protocol,
			credential_enc=excluded.credential_enc,
			status=excluded.status,
			priority=excluded.priority,
			latency_ms=excluded.latency_ms,
			active_conns=excluded.active_conns,
			total_conns=excluded.total_conns,
			bytes_tx=excluded.bytes_tx,
			bytes_rx=excluded.bytes_rx,
			udp_packets=excluded.udp_packets,
			errors_count=excluded.errors_count,
			ban_count=excluded.ban_count,
			is_spot=excluded.is_spot,
			hourly_cost_cny=excluded.hourly_cost_cny,
			auto_release_at=excluded.auto_release_at,
			next_rotate_at=excluded.next_rotate_at,
			updated_at=excluded.updated_at,
			last_health_at=excluded.last_health_at,
			last_error=excluded.last_error
	`,
		n.ID, n.Name, n.AccountID, n.Provider, n.Region, n.InstanceID, n.EIPAllocationID,
		n.PublicIP, n.DialHost, n.ListenPort, n.Protocol, credEnc, n.Status, n.Priority,
		n.LatencyMs, n.ActiveConns, n.TotalConns, n.BytesTx, n.BytesRx, n.UDPPackets,
		n.ErrorsCount, n.BanCount, boolToInt(n.IsSpot), n.HourlyCostCNY,
		n.AutoReleaseAt.Format(time.RFC3339Nano),
		nextRotateStr,
		n.CreatedAt.Format(time.RFC3339Nano),
		n.UpdatedAt.Format(time.RFC3339Nano),
		n.LastHealthAt.Format(time.RFC3339Nano),
		n.LastError,
	)
	return err
}

func (s *Store) ListNodes(includeDestroyed bool) ([]model.Node, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	q := `
		SELECT id, name, account_id, provider, region, instance_id, eip_allocation_id,
		       public_ip, dial_host, listen_port, protocol, credential_enc, status, priority,
		       latency_ms, active_conns, total_conns, bytes_tx, bytes_rx, udp_packets,
		       errors_count, ban_count, is_spot, hourly_cost_cny, auto_release_at,
		       next_rotate_at, created_at, updated_at, last_health_at, last_error
		FROM nodes
	`
	if !includeDestroyed {
		q += ` WHERE status != 'destroyed'`
	}
	q += ` ORDER BY priority ASC, created_at ASC`

	rows, err := s.db.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var nodes []model.Node
	for rows.Next() {
		var n model.Node
		var credEnc, relStr, nextRotStr, createdStr, updatedStr, healthStr string
		var spot int
		if err := rows.Scan(
			&n.ID, &n.Name, &n.AccountID, &n.Provider, &n.Region, &n.InstanceID, &n.EIPAllocationID,
			&n.PublicIP, &n.DialHost, &n.ListenPort, &n.Protocol, &credEnc, &n.Status, &n.Priority,
			&n.LatencyMs, &n.ActiveConns, &n.TotalConns, &n.BytesTx, &n.BytesRx, &n.UDPPackets,
			&n.ErrorsCount, &n.BanCount, &spot, &n.HourlyCostCNY, &relStr,
			&nextRotStr, &createdStr, &updatedStr, &healthStr, &n.LastError,
		); err != nil {
			return nil, err
		}
		n.IsSpot = spot == 1
		if credEnc != "" {
			if dec, err := s.km.Decrypt(credEnc); err == nil {
				n.Credential = dec
			}
		}
		n.AutoReleaseAt, _ = time.Parse(time.RFC3339Nano, relStr)
		if nextRotStr != "" {
			if t, err := time.Parse(time.RFC3339Nano, nextRotStr); err == nil {
				n.NextRotateAt = &t
			}
		}
		n.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr)
		n.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedStr)
		n.LastHealthAt, _ = time.Parse(time.RFC3339Nano, healthStr)
		nodes = append(nodes, n)
	}
	return nodes, nil
}

func (s *Store) UpdateNodePriorities(orderedIDs []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	for idx, id := range orderedIDs {
		if _, err := tx.Exec(`UPDATE nodes SET priority = ?, updated_at = ? WHERE id = ?`, idx, time.Now().Format(time.RFC3339Nano), id); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) AppendEvent(level, category, nodeID, message string) (model.AuditEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	res, err := s.db.Exec(
		`INSERT INTO audit_events (timestamp, level, category, node_id, message) VALUES (?, ?, ?, ?, ?)`,
		now.Format(time.RFC3339Nano), level, category, nodeID, message,
	)
	if err != nil {
		return model.AuditEvent{}, err
	}
	id, _ := res.LastInsertId()
	// Retain last 2000 events
	_, _ = s.db.Exec(`DELETE FROM audit_events WHERE id NOT IN (SELECT id FROM audit_events ORDER BY id DESC LIMIT 2000)`)
	return model.AuditEvent{
		ID:        id,
		Timestamp: now,
		Level:     level,
		Category:  category,
		NodeID:    nodeID,
		Message:   message,
	}, nil
}

func (s *Store) ListEvents(limit int) ([]model.AuditEvent, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.Query(`SELECT id, timestamp, level, category, node_id, message FROM audit_events ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []model.AuditEvent
	for rows.Next() {
		var ev model.AuditEvent
		var ts string
		if err := rows.Scan(&ev.ID, &ts, &ev.Level, &ev.Category, &ev.NodeID, &ev.Message); err != nil {
			return nil, err
		}
		ev.Timestamp, _ = time.Parse(time.RFC3339Nano, ts)
		list = append(list, ev)
	}
	return list, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Store) RecordIPStart(node model.Node, note string) error {
	if node.PublicIP == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().Format(time.RFC3339Nano)
	// Avoid duplicate active record for the same (node_id, ip)
	var existingID int64
	err := s.db.QueryRow(
		`SELECT id FROM ip_history WHERE node_id = ? AND ip = ? AND status = 'active' ORDER BY id DESC LIMIT 1`,
		node.ID, node.PublicIP,
	).Scan(&existingID)
	if err == nil && existingID > 0 {
		_, err = s.db.Exec(
			`UPDATE ip_history SET last_used_at = ?, instance_id = ?, region = ? WHERE id = ?`,
			now, node.InstanceID, node.Region, existingID,
		)
		return err
	}

	_, err = s.db.Exec(`
INSERT INTO ip_history (
	ip, provider, region, account_id, node_id, node_name, instance_id,
	status, first_seen_at, last_used_at, released_at,
	total_conns, bytes_tx, bytes_rx, note
) VALUES (?, ?, ?, ?, ?, ?, ?, 'active', ?, ?, '', ?, ?, ?, ?)`,
		node.PublicIP, string(node.Provider), node.Region, node.AccountID,
		node.ID, node.Name, node.InstanceID,
		now, now,
		node.TotalConns, node.BytesTx, node.BytesRx, note,
	)
	return err
}

func (s *Store) SyncActiveIPStats(nodeID, ip string, totalConns, bytesTx, bytesRx int64) error {
	if nodeID == "" || ip == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().Format(time.RFC3339Nano)
	_, err := s.db.Exec(`
UPDATE ip_history
SET last_used_at = ?, total_conns = ?, bytes_tx = ?, bytes_rx = ?
WHERE id = (
	SELECT id FROM ip_history WHERE node_id = ? AND ip = ? AND status = 'active' ORDER BY id DESC LIMIT 1
)`, now, totalConns, bytesTx, bytesRx, nodeID, ip)
	return err
}

func (s *Store) FinishIPRecord(node model.Node, ip, status, note string, totalConns, bytesTx, bytesRx int64) error {
	if ip == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().Format(time.RFC3339Nano)
	res, err := s.db.Exec(`
UPDATE ip_history
SET status = ?, last_used_at = ?, released_at = ?, total_conns = ?, bytes_tx = ?, bytes_rx = ?, note = CASE WHEN ? != '' THEN ? ELSE note END
WHERE id = (
	SELECT id FROM ip_history WHERE node_id = ? AND ip = ? AND status = 'active' ORDER BY id DESC LIMIT 1
)`, status, now, now, totalConns, bytesTx, bytesRx, note, note, node.ID, ip)
	if err != nil {
		return err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		// Insert a finalized record even if start wasn't captured earlier
		_, err = s.db.Exec(`
INSERT INTO ip_history (
	ip, provider, region, account_id, node_id, node_name, instance_id,
	status, first_seen_at, last_used_at, released_at,
	total_conns, bytes_tx, bytes_rx, note
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			ip, string(node.Provider), node.Region, node.AccountID,
			node.ID, node.Name, node.InstanceID,
			status, now, now, now,
			totalConns, bytesTx, bytesRx, note,
		)
		return err
	}
	return nil
}

func (s *Store) ListIPHistory(limit int) ([]model.IPHistoryRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 {
		limit = 500
	}
	rows, err := s.db.Query(`
SELECT id, ip, provider, region, account_id, node_id, node_name, instance_id,
       status, first_seen_at, last_used_at, released_at,
       total_conns, bytes_tx, bytes_rx, note
FROM ip_history
ORDER BY id DESC
LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]model.IPHistoryRecord, 0)
	for rows.Next() {
		var r model.IPHistoryRecord
		var prov, firstAt, lastAt, relAt string
		if err := rows.Scan(
			&r.ID, &r.IP, &prov, &r.Region, &r.AccountID, &r.NodeID, &r.NodeName, &r.InstanceID,
			&r.Status, &firstAt, &lastAt, &relAt,
			&r.TotalConns, &r.BytesTx, &r.BytesRx, &r.Note,
		); err != nil {
			return nil, err
		}
		r.Provider = model.ProviderType(prov)
		r.FirstSeenAt, _ = time.Parse(time.RFC3339Nano, firstAt)
		r.LastUsedAt, _ = time.Parse(time.RFC3339Nano, lastAt)
		if relAt != "" {
			if t, err := time.Parse(time.RFC3339Nano, relAt); err == nil {
				r.ReleasedAt = &t
			}
		}
		list = append(list, r)
	}
	return list, nil
}

func (s *Store) DeleteIPHistory(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM ip_history WHERE id = ?`, id)
	return err
}

func (s *Store) ClearIPHistory() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM ip_history`)
	return err
}

const bytesPerGiB = 1024.0 * 1024.0 * 1024.0

// ComputeBillingCosts calculates compute, traffic, and total CNY costs for a billing record.
func ComputeBillingCosts(durationSec int64, hourlyCostCNY float64, bytesTx, bytesRx int64, trafficPricePerGB float64) (computeCost, trafficCost, totalCost float64) {
	if durationSec < 0 {
		durationSec = 0
	}
	if hourlyCostCNY < 0 {
		hourlyCostCNY = 0
	}
	if trafficPricePerGB < 0 {
		trafficPricePerGB = 0
	}
	computeCost = (float64(durationSec) / 3600.0) * hourlyCostCNY
	totalBytes := bytesTx + bytesRx
	if totalBytes < 0 {
		totalBytes = 0
	}
	trafficCost = (float64(totalBytes) / bytesPerGiB) * trafficPricePerGB
	totalCost = computeCost + trafficCost
	return computeCost, trafficCost, totalCost
}

func (s *Store) StartBillingRecord(rec model.BillingRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec.StartedAt.IsZero() {
		rec.StartedAt = time.Now()
	}
	if rec.Status == "" {
		rec.Status = "running"
	}
	if rec.PriceSource == "" {
		rec.PriceSource = "config-estimate"
	}
	_, err := s.db.Exec(`
INSERT INTO billing_records (
	node_id, node_name, account_id, account_name, provider, region,
	instance_id, public_ip, is_spot, hourly_cost_cny, traffic_price_cny_per_gb, price_source,
	started_at, ended_at, duration_sec, bytes_tx, bytes_rx,
	compute_cost_cny, traffic_cost_cny, total_cost_cny, status, end_reason
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', 0, 0, 0, 0, 0, 0, ?, '')
ON CONFLICT(node_id) DO UPDATE SET
	node_name=excluded.node_name,
	instance_id=CASE WHEN excluded.instance_id != '' THEN excluded.instance_id ELSE billing_records.instance_id END,
	public_ip=CASE WHEN excluded.public_ip != '' THEN excluded.public_ip ELSE billing_records.public_ip END,
	hourly_cost_cny=excluded.hourly_cost_cny,
	traffic_price_cny_per_gb=excluded.traffic_price_cny_per_gb,
	price_source=excluded.price_source
`,
		rec.NodeID, rec.NodeName, rec.AccountID, rec.AccountName, string(rec.Provider), rec.Region,
		rec.InstanceID, rec.PublicIP, boolToInt(rec.IsSpot), rec.HourlyCostCNY, rec.TrafficPriceCNYPerGB, rec.PriceSource,
		rec.StartedAt.Format(time.RFC3339Nano), rec.Status,
	)
	return err
}

func (s *Store) UpdateBillingRecordIP(nodeID, publicIP string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE billing_records SET public_ip = ? WHERE node_id = ?`, publicIP, nodeID)
	return err
}

func (s *Store) FinishBillingRecord(nodeID string, endedAt time.Time, bytesTx, bytesRx int64, status, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if endedAt.IsZero() {
		endedAt = time.Now()
	}
	if status == "" {
		status = "finished"
	}
	var startedStr string
	var hourlyCost, trafficPrice float64
	err := s.db.QueryRow(`
SELECT started_at, hourly_cost_cny, traffic_price_cny_per_gb
FROM billing_records WHERE node_id = ?`, nodeID).Scan(&startedStr, &hourlyCost, &trafficPrice)
	if err != nil {
		return nil // No billing record started (e.g., failed before cloud creation)
	}
	startedAt, _ := time.Parse(time.RFC3339Nano, startedStr)
	durSec := int64(endedAt.Sub(startedAt).Seconds())
	if durSec < 0 {
		durSec = 0
	}
	computeCost, trafficCost, totalCost := ComputeBillingCosts(durSec, hourlyCost, bytesTx, bytesRx, trafficPrice)
	_, err = s.db.Exec(`
UPDATE billing_records
SET ended_at = ?, duration_sec = ?, bytes_tx = ?, bytes_rx = ?,
    compute_cost_cny = ?, traffic_cost_cny = ?, total_cost_cny = ?,
    status = ?, end_reason = ?
WHERE node_id = ?`,
		endedAt.Format(time.RFC3339Nano), durSec, bytesTx, bytesRx,
		computeCost, trafficCost, totalCost,
		status, reason, nodeID,
	)
	return err
}

func (s *Store) ListBillingRecords(limit int) ([]model.BillingRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 {
		limit = 500
	}
	rows, err := s.db.Query(`
SELECT id, node_id, node_name, account_id, account_name, provider, region,
       instance_id, public_ip, is_spot, hourly_cost_cny, traffic_price_cny_per_gb, price_source,
       started_at, ended_at, duration_sec, bytes_tx, bytes_rx,
       compute_cost_cny, traffic_cost_cny, total_cost_cny, status, end_reason
FROM billing_records
ORDER BY started_at DESC, id DESC
LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]model.BillingRecord, 0)
	for rows.Next() {
		var r model.BillingRecord
		var prov, startedStr, endedStr string
		var isSpot int
		if err := rows.Scan(
			&r.ID, &r.NodeID, &r.NodeName, &r.AccountID, &r.AccountName, &prov, &r.Region,
			&r.InstanceID, &r.PublicIP, &isSpot, &r.HourlyCostCNY, &r.TrafficPriceCNYPerGB, &r.PriceSource,
			&startedStr, &endedStr, &r.DurationSec, &r.BytesTx, &r.BytesRx,
			&r.ComputeCostCNY, &r.TrafficCostCNY, &r.TotalCostCNY, &r.Status, &r.EndReason,
		); err != nil {
			return nil, err
		}
		r.Provider = model.ProviderType(prov)
		r.IsSpot = isSpot == 1
		r.StartedAt, _ = time.Parse(time.RFC3339Nano, startedStr)
		if endedStr != "" {
			if t, err := time.Parse(time.RFC3339Nano, endedStr); err == nil {
				r.EndedAt = &t
			}
		}
		list = append(list, r)
	}
	return list, nil
}

func (s *Store) ClearFinishedBillingRecords() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM billing_records WHERE status != 'running'`)
	return err
}

func (s *Store) UpsertCloudBillSnapshot(snap model.CloudBillSnapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if snap.SyncedAt.IsZero() {
		snap.SyncedAt = time.Now()
	}
	var avail, cash, freeze sql.NullFloat64
	if snap.AvailableBalance != nil {
		avail = sql.NullFloat64{Float64: *snap.AvailableBalance, Valid: true}
	}
	if snap.CashBalance != nil {
		cash = sql.NullFloat64{Float64: *snap.CashBalance, Valid: true}
	}
	if snap.FreezeAmount != nil {
		freeze = sql.NullFloat64{Float64: *snap.FreezeAmount, Valid: true}
	}
	_, err := s.db.Exec(`
INSERT INTO cloud_billing_snapshots (
	account_id, account_name, provider, currency,
	available_balance, cash_balance, freeze_amount,
	billing_cycle, month_official_cost, month_official_cost_cny, today_official_cost_cny,
	source, synced_at, error
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(account_id) DO UPDATE SET
	account_name=excluded.account_name,
	provider=excluded.provider,
	currency=excluded.currency,
	available_balance=excluded.available_balance,
	cash_balance=excluded.cash_balance,
	freeze_amount=excluded.freeze_amount,
	billing_cycle=excluded.billing_cycle,
	month_official_cost=excluded.month_official_cost,
	month_official_cost_cny=excluded.month_official_cost_cny,
	today_official_cost_cny=excluded.today_official_cost_cny,
	source=excluded.source,
	synced_at=excluded.synced_at,
	error=excluded.error
`,
		snap.AccountID, snap.AccountName, string(snap.Provider), snap.Currency,
		avail, cash, freeze,
		snap.BillingCycle, snap.MonthOfficialCost, snap.MonthOfficialCostCNY, snap.TodayOfficialCostCNY,
		snap.Source, snap.SyncedAt.Format(time.RFC3339Nano), snap.Error,
	)
	return err
}

func (s *Store) ListCloudBillSnapshots() ([]model.CloudBillSnapshot, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`
SELECT account_id, account_name, provider, currency,
       available_balance, cash_balance, freeze_amount,
       billing_cycle, month_official_cost, month_official_cost_cny, today_official_cost_cny,
       source, synced_at, error
FROM cloud_billing_snapshots
ORDER BY provider ASC, account_name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]model.CloudBillSnapshot, 0)
	for rows.Next() {
		var r model.CloudBillSnapshot
		var prov, syncedStr string
		var avail, cash, freeze sql.NullFloat64
		if err := rows.Scan(
			&r.AccountID, &r.AccountName, &prov, &r.Currency,
			&avail, &cash, &freeze,
			&r.BillingCycle, &r.MonthOfficialCost, &r.MonthOfficialCostCNY, &r.TodayOfficialCostCNY,
			&r.Source, &syncedStr, &r.Error,
		); err != nil {
			return nil, err
		}
		r.Provider = model.ProviderType(prov)
		if avail.Valid {
			v := avail.Float64
			r.AvailableBalance = &v
		}
		if cash.Valid {
			v := cash.Float64
			r.CashBalance = &v
		}
		if freeze.Valid {
			v := freeze.Float64
			r.FreezeAmount = &v
		}
		r.SyncedAt, _ = time.Parse(time.RFC3339Nano, syncedStr)
		list = append(list, r)
	}
	return list, nil
}

func (s *Store) GetSetting(key string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var val string
	err := s.db.QueryRow(`SELECT value FROM app_settings WHERE key = ?`, key).Scan(&val)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return val, err
}

func (s *Store) SetSetting(key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO app_settings (key, value, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at
	`, key, value, time.Now().Format(time.RFC3339Nano))
	return err
}

func (s *Store) DeleteSetting(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM app_settings WHERE key = ?`, key)
	return err
}
