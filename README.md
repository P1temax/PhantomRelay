<div align="center">

<img src="web/src/assets/logo.png" alt="PhantomRelay Logo" width="68" />

# PhantomRelay

**Local-First Multi-Cloud Elastic Proxy Pool & Transparent TUN Desktop Platform**

<p>
  <a href="https://go.dev/"><img src="https://img.shields.io/badge/Go-1.21+-00ADD8?style=flat&logo=go&logoColor=white" height="20" alt="Go" /></a>
  <a href="https://v2.tauri.app/"><img src="https://img.shields.io/badge/Tauri-v2-FFC131?style=flat&logo=tauri&logoColor=black" height="20" alt="Tauri v2" /></a>
  <a href="https://react.dev/"><img src="https://img.shields.io/badge/React-19-61DAFB?style=flat&logo=react&logoColor=black" height="20" alt="React 19" /></a>
  <a href="https://github.com/SagerNet/sing-box"><img src="https://img.shields.io/badge/Core-sing--box-111827?style=flat" height="20" alt="sing-box" /></a>
  <a href="#cross-platform-builds"><img src="https://img.shields.io/badge/Platform-macOS%20%7C%20Windows%20%7C%20Linux-6366F1?style=flat" height="20" alt="Platform" /></a>
  <a href="./LICENSE"><img src="https://img.shields.io/badge/License-MIT-10B981?style=flat" height="20" alt="MIT License" /></a>
</p>

**English** | [简体中文](./README_zh.md) | [繁體中文](./README_zh-TW.md) | [日本語](./README_ja.md) | [한국어](./README_ko.md)

</div>

---

**PhantomRelay** is a local-first, cross-platform desktop application and standalone single-binary engine for orchestrating **ephemeral multi-cloud proxy pools** (`AWS EC2`, `Tencent Cloud CVM`, `Alibaba Cloud ECS`) powered by an in-memory **`sing-box`** core and **Clash-safe `sing-tun`** transparent proxy.

Built for authorized red-team engagements, penetration testing, high-concurrency scanning, and distributed network research — with **zero SSH bootstrapping**, **5-second Elastic IP hot-swapping**, **automatic `/32` Security Group locking**, and **multi-layer anti-runaway billing safeguards**.

---

## Architecture

```mermaid
flowchart LR
  Tools["CLI / Browser / Burp / Nmap / Nuclei"] -->|"HTTP / HTTPS / SOCKS5 (TCP+UDP)<br/>or TUN Virtual NIC"| GW["PhantomRelay Local Gateway<br/>(Custom Host:Port, Hot-Rebind)"]
  GW --> Sched["Dynamic Scheduler<br/>(rr / hash / sticky / priority / latency / region)"]
  Sched --> Pool["In-Memory sing-box Outbound Pool<br/>(SS-2022 / VLESS / Trojan / Hysteria2 + smux / UoT)"]
  Pool -->|"Locked to Local /32 SG"| C1["AWS EC2"]
  Pool -->|"Locked to Local /32 SG"| C2["Tencent Cloud CVM"]
  Pool -->|"Locked to Local /32 SG"| C3["Alibaba Cloud ECS"]
  Rec["Reconciler + Adaptive Rotator + Health Probe + Reaper"] -.->|"Auto-Provision / Make-Before-Break / Drain+EIP Swap / TTL Teardown"| C1 & C2 & C3
  SQLite[("Local SQLite<br/>AES-256-GCM Credentials + Used Exit IP History")] <--> Rec
```

### Adaptive Hybrid Scheduled Node Rotation (Constant Pool Size · Zero Service Downtime)

When scheduled rotation is enabled, PhantomRelay periodically refreshes nodes while keeping `DesiredReplicas` constant using **staggered, serial, connection-aware** rotation:

```mermaid
flowchart TD
  Tick["Node Reaches NextRotateAt"] --> Serial{"Serial Lock (MaxConcurrent = 1)"}
  Serial -- Busy --> Defer["Defer to Next Tick (Staggered by Interval / N)"]
  Serial -- Free --> Decide{"Active Nodes >= 2 & Policy Allows SwapEIP?"}

  Decide -- "Yes · Low-Cost Fast Path (N >= 2)" --> E1["1. Mark Draining & Detach from OutboundPool"]
  E1 --> E2["2. Drain In-Flight TCP / UDP Flows (up to DrainTimeout)"]
  E2 --> E3["3. Cloud SwapEIP (auto-converts standard Public IP to EIP) + Probe"]
  E3 -- Success --> E4["4. Re-Attach to OutboundPool & Schedule Next Rotation"]
  E3 -- Failed / Quota Hit --> F1

  Decide -- "No · Zero-Gap Path (N = 1 / recreate-vm)" --> F1["1. Surge+1 Provision Replacement VM (Inherits Old Region & Priority Slot)"]
  F1 --> F2["2. Probe sing-box Readiness & Attach to OutboundPool"]
  F2 -- Failed --> F3["Clean Up Failed VM & Keep Old Node Serving (Safe Rollback)"]
  F2 -- Success --> F4["3. Drain Old Node TCP / UDP Flows & Terminate"]
```

- **Three Hot-Swappable Rotation Modes (Sidebar → **Protocol & Policy**)**:
  - `auto` (**Adaptive Hybrid, Recommended**): Uses **Drain + EIP Swap** when `active nodes ≥ 2` (zero double-VM overlap cost, 2–5s switch); automatically upgrades to **Make-Before-Break (`Surge+1`)** when `active nodes = 1` or when EIP swap fails/hits quota, guaranteeing zero outage windows.
  - `swap-eip` (**Swap EIP First**): Lowest-cost IP rotation; automatically upgrades/falls back to Make-Before-Break when `active nodes = 1` or on EIP swap/readiness errors to prevent single-node outages.
  - `recreate-vm` (**Always Recreate VM**): Full Make-Before-Break host replacement on every cycle for complete host-level ephemerality.
- **Connection Continuity Safeguards**:
  1. **Full TCP + UDP Graceful Draining & Single-Node Manual Swap Protection**: HTTP/HTTPS/SOCKS5 TCP, SOCKS5 UDP, and TUN TCP/UDP sessions are all tracked in per-node `ActiveConns`. Draining nodes stop accepting new flows and wait for active short-lived connections to finish naturally (only long-lived flows exceeding `RotationDrainTimeoutSec` are closed for client reconnect). Manual **Swap IP / Ban-Rotate** also enforces `Surge+1` Make-Before-Break when only 1 active node exists, and drains cleanly before EIP swap when `N ≥ 2`.
  2. **Readiness-Gated Routing**: Newly provisioned VMs and freshly swapped EIPs must pass TCP port readiness probing **before** entering `OutboundPool`, ensuring unready `StatusChecking` nodes never receive live traffic.
  3. **TCP Lazy-Handshake & UDP Failover**: `dialTCPWithFailover` eagerly flushes `sing-box`/`smux` lazy handshakes before returning so dead or rotating nodes reliably trigger a 1-shot failover retry; SOCKS5 UDP and TUN UDP also perform failover retry and automatic eviction of stale rotated sessions.
  4. **Region-Pinned & Priority Slot Inheritance + Reconciler / Reaper Safety**: Nodes are explicitly added via **Add Node** or `POST /api/v1/nodes` with a user-selected target region and cloud account; deleting a node lets you choose **Remove & Shrink (-1, `DELETE /api/v1/nodes/{id}?shrink=true`)** or **Rebuild in Same Region (`?shrink=false`)**; replacement VMs across scheduled rotations, fault auto-healing, and manual swaps strictly inherit both the retiring node's `Region` and `Priority`; `Reconciler` tracks both temporary `Surge` and in-place `Swapping` nodes to avoid premature scaling, and `Reaper` skips `Draining` nodes.

---

## Key Features

### Multi-Cloud Orchestration (Pure-Go OpenAPI, Zero Heavy SDKs)
- **Supported Cloud Providers**:
  - **AWS EC2** (SigV4, `STS GetCallerIdentity` check, canonical Ubuntu 22.04 AMI auto-resolution, Spot `DryRun` preflight + live USD price, VPC EIP hot-swap, auto `/32` Security Group)
  - **Tencent Cloud CVM** (TC3-HMAC-SHA256, real-time balance check, auto Zone/InstanceType/Ubuntu image/VPC/Subnet/SG resolution, Spot `DryRun` preflight + quota inspection, EIP hot-swap)
  - **Alibaba Cloud ECS** (RPC v1.0, balance check, Spot stock & balance preflight, native `AutoReleaseTime`, EIP hot-swap)
- **Zero-Config Region & Spot Discovery**:
  - One-click **Fetch Available Regions** using AK/SK with interactive region tag selection.
  - **Automatic Zero-Cost Spot Eligibility Preflight** triggered whenever you enable **Prefer Spot Instances** — verifies real quota, balance thresholds, and stock before spending a cent.
- **Zero-SSH Cloud-Init Bootstrapping**: Automatically injects kernel tuning (`sysctl`), installs `sing-box` with multi-mirror fallback, configures ephemeral credentials/TLS certs, and starts a systemd service + dead-man TTL watchdog.

### Mixed Proxy Gateway & Transparent TUN
- **Single-Port Mixed Gateway (TCP + UDP)**: Automatically detects `HTTP`, `HTTPS CONNECT`, `SOCKS5 TCP CONNECT`, and `SOCKS5 UDP ASSOCIATE` (RFC 1928) on one customizable `Host:Port` (`127.0.0.1` local-only or `0.0.0.0` LAN-shared) with **zero-downtime hot-rebind**.
- **Per-Connection Routing Directives via Proxy Username**: Override scheduling mode per tool without touching global settings:

| Proxy URI Example | Routing Mode | Best For |
| --- | --- | --- |
| `http://rr:<token>@127.0.0.1:1080` | **Round-Robin** | Rotate exit IP on every new connection (Nuclei, ffuf, crawlers) |
| `socks5://hash:<token>@127.0.0.1:1080` | **Dst-IP Consistent Hash** | Pin each target IP to one exit node (Nmap, Naabu, UDP scans) |
| `http://sticky-burp:<token>@127.0.0.1:1080` | **Sticky Session (15m)** | Keep consistent IP for cookies/auth sessions (Burp Suite, browser) |
| `socks5://priority:<token>@127.0.0.1:1080` | **Drag-and-Drop Priority** | Fill top-priority node up to 80% cap, then overflow |
| `socks5://latency:<token>@127.0.0.1:1080` | **Lowest RTT** | Interactive browsing and latency-sensitive operations |
| `socks5://region-tokyo:<token>@127.0.0.1:1080` | **Region / Provider Filter** | Route traffic only through matching regions or providers |
| `socks5://node-<name>:<token>@127.0.0.1:1080` | **Direct Node Pin** | Pin traffic to a specific cloud instance |

- **In-Memory `sing-box` Backbone**: Supports **Shadowsocks-2022** (`2022-blake3-aes-128-gcm`), **VLESS + TLS**, **Trojan + TLS**, and **Hysteria2**, with **`sing-mux` (`smux`)** multiplexing, **UDP-over-TCP (UoT)** encapsulation, **protocol-aware health probing** (QUIC tunnel probes for Hysteria2 + periodic deep tunnel checks for TCP protocols), and **passive sliding-window auto-ban rotation** (automatically triggers EIP hot-swap when a single node's 60s failure rate spikes).
- **Clash-Safe Transparent TUN**: Built-in `sing-tun` + gVisor userspace TCP/IP stack that injects narrow target-CIDR routes (`Auto-Detect Physical NIC` to bypass Clash/VPN TUN) with one-click native privilege elevation (`osascript` on macOS, `pkexec` on Linux, UAC on Windows).

### Security, Audit & Cost Safeguards
- **Web Console Startup Password & Brute-Force Protection**: Both CLI and Tauri desktop share the same Go auth core — generating a 16-char unambiguous startup password (`XXXX-XXXX-XXXX-XXXX`) written to `<dataDir>/ui_password.txt` (mode `0600`, also one-click copyable from the macOS tray menu) on every launch by default. Supports switching to a persistent fixed password in the console (salted `scrypt` hash in SQLite; plaintext file auto-deleted), per-IP 5-attempt lockout, full API + WebSocket + CSV Bearer-token auth, and offline CLI recovery (`--set-ui-password` / `--reset-ui-password` / `PHANTOMRELAY_UI_PASSWORD`).
- **Dual-Stack Multi-Egress Security Group Sync**: Strict `tcp4` / `tcp6` isolated egress probing detects domestic IPv4, split-tunnel overseas IPv4, and local IPv6 independently (never masked by IPv6 preference); declaratively reconciles PhantomRelay-managed rules across Aliyun (with auto `phantomrelay-auto-sg`), Tencent Cloud, and AWS — automatically pruning stale managed rules without touching user-owned rules, with optional IPv6 `/64` prefix sync, custom extra CIDRs, and one-click manual sync.
- **Local AES-256-GCM Vault**: All cloud AK/SK credentials are encrypted at rest in `~/.phantomrelay/phantomrelay.db` using a local master key.
- **Live Traffic Audit & Exit IP History**:
  - **Live Traffic**: Zero-disk live capture of connection metadata, TLS SNI, HTTP requests, and latency, with WebSocket latest-frame coalescing and background-visibility throttling (eliminates fast-forward list bursts when waking from tray).
  - **Exit IP History**: Persists every assigned exit IP in SQLite with provider, region, instance ID, status, and traffic counters — featuring multi-dimensional filtering (**keyword / provider / region / status / time range: 1h, today, 24h, 7d**) and **checkbox multi-select / select-all** deduplicated bulk copy.
- **Three-Layer Anti-Runaway Billing & Zero-Leak EIP Protection**:
  1. Cloud-native TTL tags (`expire-at`, synced on Tencent/AWS lease renewal) / `AutoReleaseTime` + in-VM **activity-aware dead-man watchdog** (extends while sockets are active, stops cleanly when idle) + transactional instance rollback if public IP allocation fails.
  2. Background **Reaper** sweeps orphaned or expired tagged instances (`managed-by=phantomrelay`) and idle tagged EIPs with a 3-minute new-instance grace period and `Draining` protection; manual **Audit Instances** and **Emergency Destroy** also sweep disabled accounts with credentials so no forgotten cloud resources leak.
  3. **Budget Hard-Guard** (`Warn Only` / `Block Auto Scale-Out` / `Auto-Destroy All`) + **macOS active-VM quit confirmation dialog** (prompts to destroy running cloud hosts before quitting) + restart recovery with a 6-minute stuck-node watchdog.
- **Billing & Multi-Cloud Cost Ledger (Live Cloud Pricing + Official Bill Sync)**:
  - **Auto-Quoted Live Instance Pricing**: Automatically queries cloud pricing APIs when provisioning nodes — Aliyun ECS `DescribePrice`, Tencent Cloud CVM `InquiryPriceRunInstances` (compute + per-GB traffic), and AWS EC2 `DescribeSpotPriceHistory` — tagging records as `LIVE` (with automatic fallback to account config estimates).
  - **On-Demand Official Cloud Bills & Balances**: Manually sync real-time account balances and month-to-date official bills from **Aliyun BSS** (`QueryAccountBalance` / `QueryAccountBill`), **Tencent Cloud Billing** (`DescribeAccountBalance` / `DescribeBillSummaryByProduct`), and **AWS Cost Explorer** (`GetCostAndUsage`, on-demand only to avoid per-request API fees).
  - **Budget Caps & CSV Export**: Track real-time hourly burn rate, 7/14/30-day compute + traffic trends, daily/monthly budget alerts, provider breakdowns, and one-click CSV ledger export.
- **Polished Cross-Platform Desktop & Background UX**: Native Tauri v2 desktop app with macOS unified Overlay titlebar, **10-page flat grouped sidebar navigation** (Core / Traffic & Audit / Config & Provision), **close-to-background tray persistence** (closing the window hides it without stopping the proxy core), monochrome menu bar icon (**left-click to show main window / right-click for "Show Main Window" & "Quit"**), Dock reopen support, system-following Dark/Light theme, and **5-language i18n (`English` / `简体中文` / `繁體中文` / `日本語` / `한국어`)**.

---

## Cloud IAM Permissions

Use least-privilege sub-accounts (IAM / CAM / RAM) when adding cloud credentials:

| Cloud Provider | Recommended Policy / Permissions | Notes |
| --- | --- | --- |
| **AWS EC2** | `AmazonEC2FullAccess` (+ `ce:GetCostAndUsage` optional for official bill sync) | `sts:GetCallerIdentity` is enabled by default for all IAM users. Auto-resolves Ubuntu 22.04 AMI, default VPC/Subnet, and `phantomrelay-auto-sg`. |
| **Tencent Cloud** | `QcloudCVMFullAccess` + `QcloudVPCFullAccess` + `QcloudFinanceBillReadOnlyAccess` (+ `finance:trade` for postpaid/balance) | Auto-resolves Zone, cheapest sellable InstanceType, Ubuntu 22.04 image, Subnet, and `phantomrelay-auto-sg`. Spot requires non-zero Spot quota. |
| **Alibaba Cloud** | `AliyunECSFullAccess` + `AliyunVPCFullAccess` + `AliyunBSSReadOnlyAccess` (optional, for balance) | Requires ≥ ¥100 CNY balance for PostPaid/Spot ECS creation. |

---

## Quick Start

### Prerequisites
- **Go** `1.21+`
- **Node.js** `20+` & `npm`
- **Rust** (`cargo`) — only required for building the Tauri desktop app

### Option 1: Standalone Single Binary (Embedded Web UI)

```bash
# Build frontend + zero-CGO standalone binary
make build

# Run (Web UI: http://127.0.0.1:8080, Mixed Proxy: 127.0.0.1:1080)
./bin/phantomrelay

# Custom ports, data directory, or headless mode
./bin/phantomrelay --ui 127.0.0.1:8080 --gateway 0.0.0.0:1080 --data ~/.phantomrelay --no-browser

# Enable TUN transparent proxy (requires root/Administrator)
sudo ./bin/phantomrelay --tun
```

### Option 2: Native macOS Desktop App (`.app` / `.dmg`)

```bash
# Build React UI, Go core sidecar, Rust Tauri v2 binary, and codesigned dist/PhantomRelay.app
make macos-app

# Launch the desktop app
open dist/PhantomRelay.app
```

### Cross-Platform Builds

```bash
# Cross-compile standalone Go core binaries for macOS / Linux / Windows (amd64 & arm64)
make build-all
# Output: dist/binaries/phantomrelay-core-*
```

Multi-platform native desktop installers (`.dmg`, `.msi`, `.AppImage`, `.deb`) are automated via GitHub Actions in [`.github/workflows/build-desktop.yml`](./.github/workflows/build-desktop.yml). Trigger by pushing a tag (`git tag v0.1.0 && git push --tags`) or running the workflow manually.

---

## Usage Examples

```bash
# 1. Rotate exit IP per request (HTTP Proxy)
curl -x http://rr:<GATEWAY_TOKEN>@127.0.0.1:1080 https://myip.ipip.net/s

# 2. Target-IP consistent hashing (SOCKS5 Proxy)
curl --socks5-hostname hash:<GATEWAY_TOKEN>@127.0.0.1:1080 https://myip.ipip.net/s

# 3. Nuclei with per-request IP rotation
nuclei -l targets.txt -proxy http://rr:<GATEWAY_TOKEN>@127.0.0.1:1080

# 4. Docker / OrbStack containers via host gateway (bind gateway to 0.0.0.0:1080 in Protocol & Policy first)
docker run --rm -e HTTP_PROXY="http://host.docker.internal:1080" \
  -e HTTPS_PROXY="http://host.docker.internal:1080" \
  curlimages/curl -s https://myip.ipip.net/s

# 5. Headless CLI / REST API automation (add region-pinned nodes, remove & shrink, list, emergency destroy)
curl -X POST http://127.0.0.1:8080/api/v1/nodes -d '{"region":"ap-guangzhou","count":4}'
curl -X POST http://127.0.0.1:8080/api/v1/nodes -d '{"region":"ap-shanghai","count":1}'
curl http://127.0.0.1:8080/api/v1/nodes
curl -X DELETE "http://127.0.0.1:8080/api/v1/nodes/<NODE_ID>?shrink=true"
curl -X POST http://127.0.0.1:8080/api/v1/pool/emergency-destroy

# 6. Run unit & integration tests
make test
```

> If **Gateway Token Auth** is disabled (default for `127.0.0.1`), you can omit `<GATEWAY_TOKEN>` (e.g., `curl -x http://127.0.0.1:1080 ...`). Enable Token Auth in **Protocol & Policy** whenever binding to `0.0.0.0`. For chained HTTP capture proxies such as `go-mitmproxy` inside containers, prefer `http://host.docker.internal:1080` as the upstream URL.

---

## Tech Stack

- **Core Engine**: Go (`sing-box`, `sing-tun` + `gVisor`, `chi`, `gorilla/websocket`, `modernc.org/sqlite`)
- **Desktop Shell**: Tauri v2 (Rust)
- **Frontend**: React 19, TypeScript, Vite 6, Tailwind CSS v4, Radix UI, Framer Motion (`motion/react`), Lucide Icons, `dnd-kit`, Zustand

---

## License

Released under the [MIT License](./LICENSE).

## Legal Disclaimer

> **PhantomRelay is strictly intended for authorized red-team exercises, penetration testing with explicit written consent, and legitimate network research.**
> Users are solely responsible for complying with applicable laws, target authorization scopes, and cloud provider Terms of Service. The authors assume no liability for misuse or unintended cloud billing.
