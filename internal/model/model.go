package model

import "time"

type ProviderType string

const (
	ProviderLocalSim ProviderType = "local-sim"
	ProviderAliyun   ProviderType = "aliyun"
	ProviderTencent  ProviderType = "tencent"
	ProviderAWS      ProviderType = "aws"
)

type ProtocolType string

const (
	ProtocolSS2022    ProtocolType = "shadowsocks-2022"
	ProtocolVLESSTLS  ProtocolType = "vless-tls"
	ProtocolTrojanTLS ProtocolType = "trojan-tls"
	ProtocolHysteria2 ProtocolType = "hysteria2"
)

type NodeStatus string

const (
	StatusPending     NodeStatus = "pending"
	StatusCreating    NodeStatus = "creating"
	StatusBooting     NodeStatus = "booting"
	StatusChecking    NodeStatus = "checking"
	StatusActive      NodeStatus = "active"
	StatusDraining    NodeStatus = "draining"
	StatusTainted     NodeStatus = "tainted"
	StatusTerminating NodeStatus = "terminating"
	StatusDestroyed   NodeStatus = "destroyed"
	StatusFailed      NodeStatus = "failed"
)

type RoutingMode string

const (
	RouteRoundRobin    RoutingMode = "rr"
	RouteDstIPHash     RoutingMode = "dst-ip-hash"
	RouteSticky        RoutingMode = "sticky"
	RouteLowestLatency RoutingMode = "lowest-latency"
	RoutePriority      RoutingMode = "priority"
	RouteRegion        RoutingMode = "region"
)

type RotationMode string

const (
	RotationModeAuto       RotationMode = "auto"
	RotationModeSwapEIP    RotationMode = "swap-eip"
	RotationModeRecreateVM RotationMode = "recreate-vm"
)

type CloudAccount struct {
	ID                 string       `json:"id"`
	Name               string       `json:"name"`
	Provider           ProviderType `json:"provider"`
	AccessKeyID        string       `json:"access_key_id"`
	AccessKeySecret    string       `json:"access_key_secret,omitempty"` // Masked when returning to UI
	HasSecret          bool         `json:"has_secret"`
	Regions            []string     `json:"regions"`
	Enabled            bool         `json:"enabled"`
	Weight             int          `json:"weight"`
	MaxInstances       int          `json:"max_instances"`
	SpotEnabled        bool         `json:"spot_enabled"`
	BandwidthLimitMbps int          `json:"bandwidth_limit_mbps"`
	InstanceType       string       `json:"instance_type"`
	ImageID            string       `json:"image_id"`
	SecurityGroupID    string       `json:"security_group_id"`
	VSwitchID          string       `json:"vswitch_id"`
	HourlyCostCNY      float64      `json:"hourly_cost_cny"`
	CreatedAt          time.Time    `json:"created_at"`
	UpdatedAt          time.Time    `json:"updated_at"`
}

type PoolConfig struct {
	ID                   int          `json:"id"`
	PoolName             string       `json:"pool_name"`
	DesiredReplicas      int          `json:"desired_replicas"`
	Protocol             ProtocolType `json:"protocol"`
	MultiplexEnabled     bool         `json:"multiplex_enabled"`
	MultiplexMaxConns    int          `json:"multiplex_max_conns"`
	MultiplexMinStreams  int          `json:"multiplex_min_streams"`
	UoTEnabled           bool         `json:"uot_enabled"`
	DefaultTTLMinutes    int          `json:"default_ttl_minutes"`
	LeaseRenewMinutes    int          `json:"lease_renew_minutes"`
	MaxActiveConnPerNode int          `json:"max_active_conn_per_node"`
	MaxDialPerSecPerNode int          `json:"max_dial_per_sec_per_node"`
	MaxUDPPPSPerNode     int          `json:"max_udp_pps_per_node"`
	DefaultRoutingMode   RoutingMode  `json:"default_routing_mode"`
	GatewayListenAddr    string       `json:"gateway_listen_addr"`
	GatewayAuthEnabled   bool         `json:"gateway_auth_enabled"`
	GatewayToken         string       `json:"gateway_token"`
	AutoSyncPublicIP        bool         `json:"auto_sync_public_ip"`
	SyncIPv6Ingress         bool         `json:"sync_ipv6_ingress"`
	ExtraAllowedCIDRs       []string     `json:"extra_allowed_cidrs"`
	SwapEIPFirst            bool         `json:"swap_eip_first"`
	RotationEnabled         bool         `json:"rotation_enabled"`
	RotationMode            RotationMode `json:"rotation_mode"`
	RotationIntervalMinutes int          `json:"rotation_interval_minutes"`
	RotationDrainTimeoutSec int          `json:"rotation_drain_timeout_sec"`
	DialTimeoutSec          int          `json:"dial_timeout_sec"`
	UDPTimeoutSec           int          `json:"udp_timeout_sec"`
	SingBoxMirrorURL        string       `json:"singbox_mirror_url"`
	BudgetDailyCNY          float64      `json:"budget_daily_cny"`
	BudgetMonthlyCNY        float64      `json:"budget_monthly_cny"`
	BudgetGuardAction       string       `json:"budget_guard_action"` // warn, block-scale, auto-destroy
	TrafficPriceCNYPerGB    float64      `json:"traffic_price_cny_per_gb"`
	UpdatedAt               time.Time    `json:"updated_at"`
}

type Node struct {
	ID              string       `json:"id"`
	Name            string       `json:"name"`
	AccountID       string       `json:"account_id"`
	Provider        ProviderType `json:"provider"`
	Region          string       `json:"region"`
	InstanceID      string       `json:"instance_id"`
	EIPAllocationID string       `json:"eip_allocation_id"`
	PublicIP        string       `json:"public_ip"`
	DialHost        string       `json:"dial_host"` // Actual connect host (127.0.0.1 for local-sim, PublicIP for cloud)
	ListenPort      int          `json:"listen_port"`
	Protocol        ProtocolType `json:"protocol"`
	Credential      string       `json:"credential,omitempty"`
	Status          NodeStatus   `json:"status"`
	Priority        int          `json:"priority"`
	LatencyMs       int64        `json:"latency_ms"`
	ActiveConns     int64        `json:"active_conns"`
	TotalConns      int64        `json:"total_conns"`
	BytesTx         int64        `json:"bytes_tx"`
	BytesRx         int64        `json:"bytes_rx"`
	UDPPackets      int64        `json:"udp_packets"`
	ErrorsCount     int64        `json:"errors_count"`
	BanCount        int          `json:"ban_count"`
	IsSpot          bool         `json:"is_spot"`
	HourlyCostCNY   float64      `json:"hourly_cost_cny"`
	AutoReleaseAt   time.Time    `json:"auto_release_at"`
	NextRotateAt    *time.Time   `json:"next_rotate_at,omitempty"`
	CreatedAt       time.Time    `json:"created_at"`
	UpdatedAt       time.Time    `json:"updated_at"`
	LastHealthAt    time.Time    `json:"last_health_at"`
	LastError       string       `json:"last_error,omitempty"`
}

type AuditEvent struct {
	ID        int64     `json:"id"`
	Timestamp time.Time `json:"timestamp"`
	Level     string    `json:"level"`    // info, success, warn, error
	Category  string    `json:"category"` // reconciler, cloud, gateway, health, reaper, security
	NodeID    string    `json:"node_id,omitempty"`
	Message   string    `json:"message"`
}

type ConnectionRecord struct {
	ID           string    `json:"id"`
	Timestamp    time.Time `json:"timestamp"`
	Inbound      string    `json:"inbound"`       // http, https-connect, socks5-tcp, socks5-udp
	ProtocolHint string    `json:"protocol_hint"` // tls, http, ssh, dns, udp, tcp
	RouteMode    string    `json:"route_mode"`
	RouteUser    string    `json:"route_user,omitempty"`
	ClientAddr   string    `json:"client_addr"`
	TargetAddr   string    `json:"target_addr"`
	SNI          string    `json:"sni,omitempty"`
	HTTPMethod   string    `json:"http_method,omitempty"`
	HTTPURL      string    `json:"http_url,omitempty"`
	HTTPStatus   int       `json:"http_status,omitempty"`
	UserAgent    string    `json:"user_agent,omitempty"`
	NodeID       string    `json:"node_id"`
	NodeName     string    `json:"node_name"`
	ExitIP       string    `json:"exit_ip"`
	DurationMs   int64     `json:"duration_ms"`
	BytesTx      int64     `json:"bytes_tx"`
	BytesRx      int64     `json:"bytes_rx"`
	Status       string    `json:"status"` // active, ok, error, blocked
	Error        string    `json:"error,omitempty"`
}

type DashboardSnapshot struct {
	Timestamp             time.Time          `json:"timestamp"`
	PoolConfig            PoolConfig         `json:"pool_config"`
	Nodes                 []Node             `json:"nodes"`
	ActiveNodes           int                `json:"active_nodes"`
	DesiredNodes          int                `json:"desired_nodes"`
	TotalActiveConns      int64              `json:"total_active_conns"`
	TotalRequests         int64              `json:"total_requests"`
	TotalUDPSessions      int64              `json:"total_udp_sessions"`
	TotalBytesTx          int64              `json:"total_bytes_tx"`
	TotalBytesRx          int64              `json:"total_bytes_rx"`
	RequestsPerSec        float64            `json:"requests_per_sec"`
	LocalPublicIP         string             `json:"local_public_ip"`
	LocalOverseasIP       string             `json:"local_overseas_ip,omitempty"`
	LocalPublicIPv6       string             `json:"local_public_ipv6,omitempty"`
	AllowedIngressCIDRs   []string           `json:"allowed_ingress_cidrs,omitempty"`
	BudgetGuardTriggered  bool               `json:"budget_guard_triggered,omitempty"`
	GatewayListenAddr     string             `json:"gateway_listen_addr"`
	EstimatedHourlyCost   float64            `json:"estimated_hourly_cost_cny"`
	TodayCostCNY          float64            `json:"today_cost_cny"`
	TotalCostCNY          float64            `json:"total_cost_cny"`
	UptimeSec             int64              `json:"uptime_sec"`
	RecentConnections     []ConnectionRecord `json:"recent_connections"`
	RecentEvents          []AuditEvent       `json:"recent_events"`
}

type ProbeRequest struct {
	Mode      string `json:"mode"`       // tcp-scan, udp-probe, http-get
	Target    string `json:"target"`     // host or URL
	Ports     []int  `json:"ports"`      // for tcp-scan / udp-probe
	RouteUser string `json:"route_user"` // rr, hash, sticky-lab, priority, etc.
	TimeoutMs int    `json:"timeout_ms"`
}

type ProbeItem struct {
	Target    string `json:"target"`
	Port      int    `json:"port,omitempty"`
	Protocol  string `json:"protocol"`
	Open      bool   `json:"open"`
	LatencyMs int64  `json:"latency_ms"`
	ExitNode  string `json:"exit_node,omitempty"`
	ExitIP    string `json:"exit_ip,omitempty"`
	Detail    string `json:"detail,omitempty"`
}

type ProbeResponse struct {
	RouteUser  string      `json:"route_user"`
	TotalMs    int64       `json:"total_ms"`
	Items      []ProbeItem `json:"items"`
}

type TUNConfig struct {
	Enabled           bool        `json:"enabled"`
	GlobalMode        bool        `json:"global_mode"`         // false = precise target CIDR routing (Clash-safe!)
	Stack             string      `json:"stack"`               // system, mixed, gvisor
	MTU               uint32      `json:"mtu"`                 // default 9000 (macOS/Linux) or 1500
	Subnet            string      `json:"subnet"`              // default 172.31.250.1/30 (never collides with Clash)
	IncludeCIDRs      []string    `json:"include_cidrs"`       // target red-team scopes routed through TUN
	ExcludeCIDRs      []string    `json:"exclude_cidrs"`       // always excludes 127.0.0.0/8, 198.18.0.0/15 (Clash Fake-IP), active cloud nodes
	RouteMode         RoutingMode `json:"route_mode"`          // default dst-ip-hash for stateful scanning & UDP
	BindPhysicalIface bool        `json:"bind_physical_iface"` // bind sing-box outbounds to physical NIC to bypass Clash TUN
}

type TUNStatus struct {
	Config            TUNConfig `json:"config"`
	Running           bool      `json:"running"`
	InterfaceName     string    `json:"interface_name"`
	PhysicalInterface string    `json:"physical_interface"`
	HasPrivilege      bool      `json:"has_privilege"`
	NeedsElevation    bool      `json:"needs_elevation"`
	AutoExcludedNodes []string  `json:"auto_excluded_nodes"`
	TCPConns          int64     `json:"tcp_conns"`
	UDPSessions       int64     `json:"udp_sessions"`
	LastError         string    `json:"last_error,omitempty"`
}

type IPHistoryRecord struct {
	ID          int64        `json:"id"`
	IP          string       `json:"ip"`
	Provider    ProviderType `json:"provider"`
	Region      string       `json:"region"`
	AccountID   string       `json:"account_id"`
	NodeID      string       `json:"node_id"`
	NodeName    string       `json:"node_name"`
	InstanceID  string       `json:"instance_id"`
	Status      string       `json:"status"` // active, swapped, released, banned
	FirstSeenAt time.Time    `json:"first_seen_at"`
	LastUsedAt  time.Time    `json:"last_used_at"`
	ReleasedAt  *time.Time   `json:"released_at,omitempty"`
	TotalConns  int64        `json:"total_conns"`
	BytesTx     int64        `json:"bytes_tx"`
	BytesRx     int64        `json:"bytes_rx"`
	Note        string       `json:"note,omitempty"`
}

type BillingRecord struct {
	ID                   int64        `json:"id"`
	NodeID               string       `json:"node_id"`
	NodeName             string       `json:"node_name"`
	AccountID            string       `json:"account_id"`
	AccountName          string       `json:"account_name"`
	Provider             ProviderType `json:"provider"`
	Region               string       `json:"region"`
	InstanceID           string       `json:"instance_id"`
	PublicIP             string       `json:"public_ip"`
	IsSpot               bool         `json:"is_spot"`
	HourlyCostCNY        float64      `json:"hourly_cost_cny"`
	TrafficPriceCNYPerGB float64      `json:"traffic_price_cny_per_gb"`
	PriceSource          string       `json:"price_source,omitempty"` // e.g. aliyun-ecs-describe-price, tencent-cvm-inquiry-price, aws-ec2-spot-price, config-estimate
	StartedAt            time.Time    `json:"started_at"`
	EndedAt              *time.Time   `json:"ended_at,omitempty"`
	DurationSec          int64        `json:"duration_sec"`
	BytesTx              int64        `json:"bytes_tx"`
	BytesRx              int64        `json:"bytes_rx"`
	ComputeCostCNY       float64      `json:"compute_cost_cny"`
	TrafficCostCNY       float64      `json:"traffic_cost_cny"`
	TotalCostCNY         float64      `json:"total_cost_cny"`
	Status               string       `json:"status"` // running, finished, failed
	EndReason            string       `json:"end_reason,omitempty"`
}

type BillingProviderBreakdown struct {
	Provider       ProviderType `json:"provider"`
	NodeCount      int          `json:"node_count"`
	ActiveCount    int          `json:"active_count"`
	DurationSec    int64        `json:"duration_sec"`
	BytesTx        int64        `json:"bytes_tx"`
	BytesRx        int64        `json:"bytes_rx"`
	ComputeCostCNY float64      `json:"compute_cost_cny"`
	TrafficCostCNY float64      `json:"traffic_cost_cny"`
	TotalCostCNY   float64      `json:"total_cost_cny"`
}

type BillingDailyPoint struct {
	Date           string  `json:"date"` // YYYY-MM-DD
	ComputeCostCNY float64 `json:"compute_cost_cny"`
	TrafficCostCNY float64 `json:"traffic_cost_cny"`
	TotalCostCNY   float64 `json:"total_cost_cny"`
	NodeCount      int     `json:"node_count"`
	BytesTotal     int64   `json:"bytes_total"`
}

type BillingSummary struct {
	Currency             string                     `json:"currency"`
	CurrentHourlyRateCNY float64                    `json:"current_hourly_rate_cny"`
	ProjectedDailyCNY    float64                    `json:"projected_daily_cny"`
	ProjectedMonthlyCNY  float64                    `json:"projected_monthly_cny"`
	TodayCostCNY         float64                    `json:"today_cost_cny"`
	MonthCostCNY         float64                    `json:"month_cost_cny"`
	TotalCostCNY         float64                    `json:"total_cost_cny"`
	TotalComputeCostCNY  float64                    `json:"total_compute_cost_cny"`
	TotalTrafficCostCNY  float64                    `json:"total_traffic_cost_cny"`
	TotalBytesTx         int64                      `json:"total_bytes_tx"`
	TotalBytesRx         int64                      `json:"total_bytes_rx"`
	TotalDurationSec     int64                      `json:"total_duration_sec"`
	ActiveNodes          int                        `json:"active_nodes"`
	TotalRecords         int                        `json:"total_records"`
	BudgetDailyCNY       float64                    `json:"budget_daily_cny"`
	BudgetMonthlyCNY     float64                    `json:"budget_monthly_cny"`
	TrafficPriceCNYPerGB float64                    `json:"traffic_price_cny_per_gb"`
	DailyBudgetExceeded  bool                       `json:"daily_budget_exceeded"`
	MonthlyBudgetExceeded bool                      `json:"monthly_budget_exceeded"`
	ByProvider           []BillingProviderBreakdown `json:"by_provider"`
	DailySeries          []BillingDailyPoint        `json:"daily_series"`
	CloudBills           []CloudBillSnapshot        `json:"cloud_bills"`
	Records              []BillingRecord            `json:"records"`
}

type CloudBillSnapshot struct {
	AccountID            string       `json:"account_id"`
	AccountName          string       `json:"account_name"`
	Provider             ProviderType `json:"provider"`
	Currency             string       `json:"currency"`
	AvailableBalance     *float64     `json:"available_balance,omitempty"`
	CashBalance          *float64     `json:"cash_balance,omitempty"`
	FreezeAmount         *float64     `json:"freeze_amount,omitempty"`
	BillingCycle         string       `json:"billing_cycle"` // YYYY-MM
	MonthOfficialCost    float64      `json:"month_official_cost"`
	MonthOfficialCostCNY float64      `json:"month_official_cost_cny"`
	TodayOfficialCostCNY float64      `json:"today_official_cost_cny"`
	Source               string       `json:"source"`
	SyncedAt             time.Time    `json:"synced_at"`
	Error                string       `json:"error,omitempty"`
}
