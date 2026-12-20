export type ProviderType = 'local-sim' | 'aliyun' | 'tencent' | 'aws'
export type ProtocolType = 'shadowsocks-2022' | 'vless-tls' | 'trojan-tls' | 'hysteria2'
export type NodeStatus =
  | 'pending'
  | 'creating'
  | 'booting'
  | 'checking'
  | 'active'
  | 'draining'
  | 'tainted'
  | 'terminating'
  | 'destroyed'
  | 'failed'

export type RoutingMode = 'rr' | 'dst-ip-hash' | 'sticky' | 'lowest-latency' | 'priority' | 'region'
export type RotationMode = 'auto' | 'swap-eip' | 'recreate-vm'
export type BudgetGuardAction = 'warn' | 'block-scale' | 'auto-destroy'

export interface CloudAccount {
  id: string
  name: string
  provider: ProviderType
  access_key_id: string
  access_key_secret?: string
  has_secret: boolean
  regions: string[]
  enabled: boolean
  weight: number
  max_instances: number
  spot_enabled: boolean
  bandwidth_limit_mbps: number
  instance_type: string
  image_id: string
  security_group_id: string
  vswitch_id: string
  hourly_cost_cny: number
  created_at?: string
  updated_at?: string
}

export interface SpotCheckResult {
  supported: boolean
  region: string
  instance_type?: string
  spot_price?: number
  currency?: string
  total_quota?: number
  used_quota?: number
  remaining_quota?: number
  message: string
  reason?: string
}

export interface AccountCheckResult {
  ok: boolean
  provider: string
  message: string
  currency?: string
  available_amount?: number
  cash_amount?: number
  freeze_amount?: number
  regions_count?: number
  balance_warning?: string
  spot_check?: SpotCheckResult
}

export interface RegionInfo {
  id: string
  name: string
  mainland_cn: boolean
}

export interface PoolConfig {
  id: number
  pool_name: string
  desired_replicas: number
  protocol: ProtocolType
  multiplex_enabled: boolean
  multiplex_max_conns: number
  multiplex_min_streams: number
  uot_enabled: boolean
  default_ttl_minutes: number
  lease_renew_minutes: number
  max_active_conn_per_node: number
  max_dial_per_sec_per_node: number
  max_udp_pps_per_node: number
  default_routing_mode: RoutingMode
  gateway_listen_addr: string
  gateway_auth_enabled: boolean
  gateway_token: string
  auto_sync_public_ip: boolean
  sync_ipv6_ingress?: boolean
  extra_allowed_cidrs?: string[]
  swap_eip_first: boolean
  rotation_enabled: boolean
  rotation_mode: RotationMode
  rotation_interval_minutes: number
  rotation_drain_timeout_sec: number
  dial_timeout_sec: number
  udp_timeout_sec: number
  singbox_mirror_url: string
  budget_daily_cny?: number
  budget_monthly_cny?: number
  budget_guard_action?: BudgetGuardAction
  traffic_price_cny_per_gb?: number
  updated_at?: string
}

export interface ProxyNode {
  id: string
  name: string
  account_id: string
  provider: ProviderType
  region: string
  instance_id: string
  eip_allocation_id: string
  public_ip: string
  dial_host: string
  listen_port: number
  protocol: ProtocolType
  status: NodeStatus
  priority: number
  latency_ms: number
  active_conns: number
  total_conns: number
  bytes_tx: number
  bytes_rx: number
  udp_packets: number
  errors_count: number
  ban_count: number
  is_spot: boolean
  hourly_cost_cny: number
  auto_release_at: string
  next_rotate_at?: string
  created_at: string
  updated_at: string
  last_health_at: string
  last_error?: string
}

export interface AuditEvent {
  id: number
  timestamp: string
  level: 'info' | 'success' | 'warn' | 'error'
  category: string
  node_id?: string
  message: string
}

export interface ConnectionRecord {
  id: string
  timestamp: string
  inbound: string
  protocol_hint?: string
  route_mode: string
  route_user?: string
  client_addr: string
  target_addr: string
  sni?: string
  http_method?: string
  http_url?: string
  http_status?: number
  user_agent?: string
  node_id: string
  node_name: string
  exit_ip: string
  duration_ms: number
  bytes_tx: number
  bytes_rx: number
  status: string
  error?: string
}

export interface DashboardSnapshot {
  timestamp: string
  pool_config: PoolConfig
  nodes: ProxyNode[]
  active_nodes: number
  desired_nodes: number
  total_active_conns: number
  total_requests: number
  total_udp_sessions: number
  total_bytes_tx: number
  total_bytes_rx: number
  requests_per_sec: number
  local_public_ip: string
  local_overseas_ip?: string
  local_public_ipv6?: string
  allowed_ingress_cidrs?: string[]
  budget_guard_triggered?: boolean
  gateway_listen_addr: string
  estimated_hourly_cost_cny: number
  today_cost_cny?: number
  total_cost_cny?: number
  uptime_sec: number
  recent_connections: ConnectionRecord[]
  recent_events: AuditEvent[]
}

export interface ProbeRequest {
  mode: 'tcp-scan' | 'udp-probe' | 'http-get'
  target: string
  ports?: number[]
  route_user: string
  timeout_ms: number
}

export interface ProbeItem {
  target: string
  port?: number
  protocol: string
  open: boolean
  latency_ms: number
  exit_node?: string
  exit_ip?: string
  detail?: string
}

export interface ProbeResponse {
  route_user: string
  total_ms: number
  items: ProbeItem[]
}

export interface ProvisionPreview {
  protocol: ProtocolType
  singbox_config: string
  cloud_init: string
}

export interface TUNConfig {
  enabled: boolean
  global_mode: boolean
  stack: 'system' | 'mixed' | 'gvisor'
  mtu: number
  subnet: string
  include_cidrs: string[]
  exclude_cidrs: string[]
  route_mode: RoutingMode
  bind_physical_iface: boolean
}

export interface TUNStatus {
  config: TUNConfig
  running: boolean
  interface_name: string
  physical_interface: string
  has_privilege: boolean
  needs_elevation: boolean
  auto_excluded_nodes: string[]
  tcp_conns: number
  udp_sessions: number
  last_error?: string
}

export interface IPHistoryRecord {
  id: number
  ip: string
  provider: ProviderType
  region: string
  account_id: string
  node_id: string
  node_name: string
  instance_id: string
  status: 'active' | 'swapped' | 'released' | 'banned' | string
  first_seen_at: string
  last_used_at: string
  released_at?: string
  total_conns: number
  bytes_tx: number
  bytes_rx: number
  note?: string
}

export interface BillingRecord {
  id: number
  node_id: string
  node_name: string
  account_id: string
  account_name: string
  provider: ProviderType
  region: string
  instance_id: string
  public_ip: string
  is_spot: boolean
  hourly_cost_cny: number
  traffic_price_cny_per_gb: number
  price_source?: string
  started_at: string
  ended_at?: string
  duration_sec: number
  bytes_tx: number
  bytes_rx: number
  compute_cost_cny: number
  traffic_cost_cny: number
  total_cost_cny: number
  status: 'running' | 'finished' | 'failed' | string
  end_reason?: string
}

export interface BillingProviderBreakdown {
  provider: ProviderType
  node_count: number
  active_count: number
  duration_sec: number
  bytes_tx: number
  bytes_rx: number
  compute_cost_cny: number
  traffic_cost_cny: number
  total_cost_cny: number
}

export interface BillingDailyPoint {
  date: string
  compute_cost_cny: number
  traffic_cost_cny: number
  total_cost_cny: number
  node_count: number
  bytes_total: number
}

export interface BillingSummary {
  currency: string
  current_hourly_rate_cny: number
  projected_daily_cny: number
  projected_monthly_cny: number
  today_cost_cny: number
  month_cost_cny: number
  total_cost_cny: number
  total_compute_cost_cny: number
  total_traffic_cost_cny: number
  total_bytes_tx: number
  total_bytes_rx: number
  total_duration_sec: number
  active_nodes: number
  total_records: number
  budget_daily_cny: number
  budget_monthly_cny: number
  traffic_price_cny_per_gb: number
  daily_budget_exceeded: boolean
  monthly_budget_exceeded: boolean
  by_provider: BillingProviderBreakdown[]
  daily_series: BillingDailyPoint[]
  cloud_bills?: CloudBillSnapshot[]
  records: BillingRecord[]
}

export interface CloudBillSnapshot {
  account_id: string
  account_name: string
  provider: ProviderType
  currency: string
  available_balance?: number
  cash_balance?: number
  freeze_amount?: number
  billing_cycle: string
  month_official_cost: number
  month_official_cost_cny: number
  today_official_cost_cny: number
  source: string
  synced_at: string
  error?: string
}

export interface SecurityGroupSyncReport {
  egress: {
    direct_ipv4: string
    overseas_ipv4?: string
    direct_ipv6?: string
    updated_at?: string
  }
  allowed_cidrs: string[]
  synced_targets: number
  failed_targets: number
  errors?: string[]
}

export interface AuthStatus {
  enabled: boolean
  authenticated: boolean
  mode: 'ephemeral' | 'fixed' | 'override' | 'disabled' | string
  password_file_hint?: string
  can_change: boolean
}
