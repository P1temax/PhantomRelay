<div align="center">

<img src="web/src/assets/logo.png" alt="PhantomRelay Logo" width="68" />

# PhantomRelay

**本机一体化多云弹性代理池 & 透明 TUN 桌面控制平台**

<p>
  <a href="https://go.dev/"><img src="https://img.shields.io/badge/Go-1.21+-00ADD8?style=flat&logo=go&logoColor=white" height="20" alt="Go" /></a>
  <a href="https://v2.tauri.app/"><img src="https://img.shields.io/badge/Tauri-v2-FFC131?style=flat&logo=tauri&logoColor=black" height="20" alt="Tauri v2" /></a>
  <a href="https://react.dev/"><img src="https://img.shields.io/badge/React-19-61DAFB?style=flat&logo=react&logoColor=black" height="20" alt="React 19" /></a>
  <a href="https://github.com/SagerNet/sing-box"><img src="https://img.shields.io/badge/Core-sing--box-111827?style=flat" height="20" alt="sing-box" /></a>
  <a href="#跨平台构建"><img src="https://img.shields.io/badge/Platform-macOS%20%7C%20Windows%20%7C%20Linux-6366F1?style=flat" height="20" alt="Platform" /></a>
  <a href="./LICENSE"><img src="https://img.shields.io/badge/License-MIT-10B981?style=flat" height="20" alt="MIT License" /></a>
</p>

[English](./README.md) | **简体中文** | [繁體中文](./README_zh-TW.md) | [日本語](./README_ja.md) | [한국어](./README_ko.md)

</div>

---

**PhantomRelay** 是一款面向授权红队演练、渗透测试与分布式网络研究的本机优先、跨平台多云弹性代理池桌面客户端与单文件核心引擎。原生支持 **AWS EC2、腾讯云 CVM、阿里云 ECS**，内置内存热插拔 **`sing-box`** 骨干引擎与兼容 Clash 的 **`sing-tun`** 透明代理。

全流程实现**免 SSH 零配置自动拉起**、**5 秒级 EIP 热替换换血**、**本机 `/32` 安全组自动锁定**以及**多层防僵尸机扣费兜底**。

---

## 系统架构

```mermaid
flowchart LR
  Tools["浏览器 / CLI / Burp / Nmap / Nuclei"] -->|"HTTP / HTTPS / SOCKS5 (TCP+UDP)<br/>或 TUN 虚拟网卡"| GW["PhantomRelay 本机混合网关<br/>(支持自定义 Host:Port 热重绑)"]
  GW --> Sched["动态路由调度器<br/>(rr / hash / sticky / priority / latency / region)"]
  Sched --> Pool["内存 sing-box 出站池<br/>(SS-2022 / VLESS / Trojan / Hysteria2 + smux / UoT)"]
  Pool -->|"安全组锁定本机 /32"| C1["AWS EC2"]
  Pool -->|"安全组锁定本机 /32"| C2["腾讯云 CVM"]
  Pool -->|"安全组锁定本机 /32"| C3["阿里云 ECS"]
  Rec["期望状态调谐 Reconciler + 自适应轮换器 Rotator + 探活 + Reaper"] -.->|"自动建机 / 先建后毁 / 排空换 EIP / TTL 销毁"| C1 & C2 & C3
  SQLite[("本机 SQLite<br/>AES-256-GCM 凭证库 + 历史出口 IP 记录")] <--> Rec
```

### 自适应双模定时节点轮换架构（维持节点数不变 · 服务 0 中断）

开启定时轮换后，引擎在不改变期望节点数 (`DesiredReplicas`) 的前提下，按周期对节点执行**错峰、串行、不断流**的自动换血：

```mermaid
flowchart TD
  Tick["节点到达计划轮换时间 (NextRotateAt)"] --> Serial{"串行并发锁 (MaxConcurrent = 1)"}
  Serial -- 已有节点在轮换 --> Defer["顺延至下一周期 (按 周期/N 自动错峰)"]
  Serial -- 空闲 --> Decide{"活跃节点数 >= 2 且策略允许 SwapEIP?"}

  Decide -- "是 · 低成本快路径 (N >= 2)" --> E1["1. 标记 Draining，立即从 OutboundPool 摘除"]
  E1 --> E2["2. 等待存量 TCP / UDP 活跃连接自然排空 (上限 DrainTimeout)"]
  E2 --> E3["3. 云端 SwapEIP 换绑新 IP (自动兼容普通公网 IP 转 EIP) + 探活"]
  E3 -- 成功 --> E4["4. 重新挂回 OutboundPool，重置下次轮换计时"]
  E3 -- 失败/触发配额上限 --> F1

  Decide -- "否 · 零空窗兜底路径 (N = 1 / recreate-vm)" --> F1["1. Surge+1 先建替代新机 (继承旧节点 Region & Priority 槽位)"]
  F1 --> F2["2. 等待新机 sing-box 探活就绪并接管路由"]
  F2 -- 失败 --> F3["清理失败新机，保留旧机继续服务 (安全回滚)"]
  F2 -- 成功 --> F4["3. 旧机进入 Draining，排空 TCP / UDP 连接后彻底销毁"]
```

- **三种轮换策略（左侧 **协议与风控** 页面可随时热切换）**：
  - `auto`（推荐，自适应双模）：当活跃节点数 `≥ 2` 时走 **排空 + EIP 热换**（无双倍机器重叠费、2~5 秒完成）；当活跃节点数 `= 1` 或 EIP 换绑失败时，自动升级为 **先建后毁（Make-Before-Break, Surge+1）**，彻底消除断网空窗。
  - `swap-eip`（仅换 EIP）：最低成本模式；当活跃节点数 `= 1` 或 EIP 换绑/探活失败时自动升级/回退至先建后毁，防止单节点断流。
  - `recreate-vm`（强制先建后毁）：每次均拉起全新云主机并销毁旧机，适用于需要彻底重置主机环境的场景。
- **连接不断保障机制**：
  1. **完整 TCP + UDP 优雅排空 & 单节点手动换 IP 防断流**：HTTP / HTTPS / SOCKS5 TCP、SOCKS5 UDP 与 TUN TCP/UDP 均计入节点 `ActiveConns`，节点进入 `Draining` 后不再接收新请求，等待存量短连接自然结束后再切换或销毁（超过 `RotationDrainTimeoutSec` 上限的超长连接才会强制断开并由客户端重连新节点）；**手动「换 IP / 封禁换血」**在仅剩 1 台活跃节点时同样自动走 `Surge+1` 先建后毁，多节点时先优雅排空再换 EIP。
  2. **先探活再入池（Readiness Gate）**：新建云主机与 EIP 热换后的新 IP 必须先通过 TCP 端口探活就绪后才会挂入 `OutboundPool` 参与调度，`StatusChecking` 阶段绝不承接线上流量。
  3. **TCP 懒握手校验 + UDP 故障转移与自愈**：`dialTCPWithFailover` 在向客户端返回前主动刷出 `sing-box`/`smux` 延迟握手以精准识别失效节点并自动切节点重试 1 次；SOCKS5 UDP 与 TUN UDP 同样支持建连 failover 重试及失效会话自动驱逐重建。
  4. **槽位地域与优先级双继承 & Reconciler / Reaper 防误操作**：节点池统一通过 **「新增节点」** 或 `POST /api/v1/nodes` 由用户显式指定目标地域与云账号；单节点删除可选 **「移除节点（规模 -1，`/api/v1/nodes/{id}?shrink=true`）」** 或 **「同地域销毁重建（`?shrink=false`）」**；先建后毁轮换、故障熔断补位及手动重建的新节点均严格继承旧节点的 `Region` 与 `Priority`（例如原有广州节点替换仍为广州，新增上海节点替换仍为上海）；`Reconciler` 同时识别临时 `Surge` 与原地 `Swapping` 节点避免误扩缩容，`Reaper` 保护正在 `Draining` 的节点不被提前回收。

---

## 核心特性

### 多云弹性编排（纯 Go 原生签名，零臃肿 SDK）
- **多云原生适配**：
  - **AWS EC2**：纯 Go AWS SigV4、`STS GetCallerIdentity` 凭证校验、Canonical 官方 Ubuntu 22.04 AMI 自动解析、Spot `DryRun` 零成本预检与实时美元报价、VPC EIP 5 秒热替换、自动创建 `/32` 安全组（自动兼容国内分流代理的直连+海外双出口 `/32`）。
  - **腾讯云 CVM**：TC3-HMAC-SHA256、实时余额与冻结查询、自动解析可用区/最低价可售机型/Ubuntu 镜像/默认子网/安全组、Spot `DryRun` 零成本预检与配额检查、EIP 热替换。
  - **阿里云 ECS**：RPC v1.0、余额查询、Spot 库存与 ¥100 门槛预检、云原生 `AutoReleaseTime` 定时释放、EIP 热替换。
- **AK/SK 自动拉取地域 & 抢占资格自动预检**：
  - 在账号弹窗中点击 **「拉取可用地域」** 即可通过 AK/SK 动态获取全部可用地域并点选标签（支持仅中国大陆 / 全选 / 清空）。
  - 打开 **「优先 Spot 抢占式实例」** 开关时**自动触发零成本预检**，即时反馈当前账号是否具备抢占配额与余额条件。
- **免 SSH `cloud-init` 自动部署**：开机自动注入高并发内核调优参数（`sysctl`）、多镜像回退拉取 `sing-box`、自动签发临时 TLS 证书并启动 systemd 守护 + 超时自毁看门狗。

### 混合代理网关 & 透明 TUN 代理
- **单端口混合协议（TCP + UDP）**：同一端口自动识别 `HTTP`、`HTTPS CONNECT`、`SOCKS5 TCP CONNECT` 与 `SOCKS5 UDP ASSOCIATE`（RFC 1928）。支持在设置中自定义监听地址（`127.0.0.1` 仅本机 / `0.0.0.0` 允许局域网共享）与任意端口，**保存立即热切换，无需重启**。
- **通过代理用户名按需切换路由策略**（同一时间不同工具可走不同策略）：

| 代理入口示例 | 调度模式 | 适用场景 |
| --- | --- | --- |
| `http://rr:<token>@127.0.0.1:1080` | **Round-Robin 轮询** | 每次新建连接轮换下一个出口 IP（Nuclei、爆破、爬虫） |
| `socks5://hash:<token>@127.0.0.1:1080` | **目标 IP 一致性哈希** | 同目标锁定同节点、不同目标自动分散（Nmap、Naabu、UDP 扫描） |
| `http://sticky-burp:<token>@127.0.0.1:1080` | **粘性会话（15 分钟）** | 保持登录态与 Cookie 连续性（Burp Suite、浏览器手工测试） |
| `socks5://priority:<token>@127.0.0.1:1080` | **拖拽优先级** | 按界面拖拽顺序优先使用，并发达 80% 上限自动溢出 |
| `socks5://latency:<token>@127.0.0.1:1080` | **最低延迟优先** | 交互式浏览与低延迟场景 |
| `socks5://region-sh:<token>@127.0.0.1:1080` | **地域/云厂商筛选** | 仅从指定地域或厂商的节点池中出网 |
| `socks5://node-<节点名>:<token>@127.0.0.1:1080` | **指定单节点** | 将流量固定打到某一台云主机 |

- **内存热插拔 `sing-box` 隧道**：支持 **Shadowsocks-2022**（`2022-blake3-aes-128-gcm`）、**VLESS + TLS**、**Trojan + TLS**、**Hysteria2**，内置 **`sing-mux` (`smux`)** 多路复用与 **UDP-over-TCP (UoT)** 封装、**协议感知探活**（Hysteria2 走 QUIC 隧道探活 + TCP 协议周期性深度隧道校验）与**滑窗被动自动风控换血**（单节点 60s 失败率飙升自动热换 EIP），扩缩容与换 IP 全程不断流。
- **Clash 兼容透明 TUN 模式**：基于 `sing-tun` + gVisor 用户态协议栈，仅向系统路由表注入指定目标网段，自动探测物理网卡绕过 Clash TUN，支持一键管理员弹窗提权（macOS `osascript` / Linux `pkexec` / Windows UAC）。

### 安全防护、审计与防扣费兜底
- **控制台启动密码与全入口鉴权**：CLI 与 Tauri 桌面端共用同一套 Go 鉴权核心——默认每次启动自动生成 16 位无歧义随机密码（`XXXX-XXXX-XXXX-XXXX`）写入数据目录 `<dataDir>/ui_password.txt`（权限 `0600`，macOS 托盘支持一键「复制启动密码」）；支持在控制台随时改为固定密码（仅存加盐 `scrypt` 哈希并自动清除明文文件）、按 IP 连续 5 次输错锁定防爆破、全量 API / WebSocket / CSV 鉴权，并保留后台命令行改密与重置入口（`--set-ui-password` / `--reset-ui-password` / `PHANTOMRELAY_UI_PASSWORD`）防忘记密码。
- **多出口双栈安全组声明式同步**：严格隔离 `tcp4` / `tcp6` 通道并发探测国内直连 IPv4、分流海外 IPv4 与本机 IPv6（杜绝双栈环境下 IPv6 优先干扰 IPv4 探测）；阿里云（补齐自动 `phantomrelay-auto-sg`）、腾讯云、AWS 三家统一声明式对齐并自动清理过期旧规则，绝不误动自有业务规则，支持可选 IPv6 `/64` 前缀同步、自定义额外白名单 CIDR 及一键立即同步。
- **本地 AES-256-GCM 凭证库**：所有云账号 AK/SK 均使用本机主密钥加密后存入 `~/.phantomrelay/phantomrelay.db`。
- **实时流量审计 & 历史出口 IP 管理**：
  - **实时流量**：零落盘捕获连接元数据、TLS SNI、HTTP 请求与延迟，支持 WebSocket 最新帧合并与后台静默节流（窗口切回前台不闪屏、不快进刷动）。
  - **历史出口 IP**：SQLite 持久化记录所有使用过的出口 IP、云厂商、地域、实例 ID、状态及流量，支持按**关键词 / 云厂商 / 地域 / 状态 / 时间范围（1h / 今天 / 24h / 7天）**多维筛选，支持**多选复选框 / 全选当前筛选**一键去重批量复制。
- **三道防僵尸机与闲置 EIP 扣费防线**：
  1. 下单写入云端 `expire-at` 标签（腾讯云/AWS 续期同步刷新）/ `AutoReleaseTime` 定时释放 + 机内**活跃感知看门狗**（有活跃连接自动顺延、空闲即停服）+ 建机等待公网 IP 失败自动事务回滚销毁；
  2. 后台 **Reaper** 定期巡检并回收孤儿/过期托管实例及未绑定打标 EIP（带 3 分钟新机保护期与 `Draining` 节点防误杀）；手动点击 **「实例巡检」** 与 **「紧急销毁」** 还会无盲区清扫已禁用账号名下的残留云资源；
  3. **预算超限硬熔断**（仅告警 / 阻止自动扩容 / 自动归零清场）+ **macOS 退出活跃云主机防忘关机确认弹窗** + 进程重启自动恢复与 6 分钟卡死看门狗。
- **计费统计与多云官方账单同步（实时询价 + 官方对账）**：
  - **建机自动拉取云端实时单价**：创建节点时自动调用各云厂商询价接口——阿里云 ECS `DescribePrice`、腾讯云 CVM `InquiryPriceRunInstances`（同步获取实时算力与按流量单价）、AWS EC2 `DescribeSpotPriceHistory`——账单记录自动标记「云端实价」（接口不可用时自动平滑回退账号配置估算）。
  - **按需同步云厂商官方账单与余额**：一键同步**阿里云 BSS**（`QueryAccountBalance` / `QueryAccountBill`）、**腾讯云 Billing**（`DescribeAccountBalance` / `DescribeBillSummaryByProduct`）与 **AWS Cost Explorer**（`GetCostAndUsage`，仅手动触发，不自动轮询避免按次扣费）的实时可用余额与本月官方出账金额。
  - **预算告警与 CSV 导出**：实时展示小时费率、7/14/30 天算力+流量成本趋势图、日/月预算进度与超限告警、按云厂商汇总及一键导出 CSV 明细账单。
- **原生桌面与后台常驻体验**：Tauri v2 原生桌面客户端，支持 macOS 一体化沉浸式标题栏、**10 页平铺直达左侧导航栏**（核心 / 流量与审计 / 配置与编排分组）、**点击关闭按钮隐藏后台常驻不退进程**、状态栏单色图标**左键直接唤回主窗口 / 右键弹出「显示主窗口」「退出」菜单**、点击 Dock 图标唤回、跟随系统深浅主题切换及**五国语言（简体中文 / 繁體中文 / English / 日本語 / 한국어）**。

---

## 各云厂商子账号权限建议

强烈建议使用最小权限子账号（IAM / CAM / RAM）生成 AK/SK：

| 云厂商 | 推荐授权策略 | 说明 |
| --- | --- | --- |
| **AWS EC2** | `AmazonEC2FullAccess`（同步官方月账单另需 `ce:GetCostAndUsage`） | `sts:GetCallerIdentity` 所有 IAM 用户默认自带；镜像、默认 VPC/子网、安全组均可留空自动托管。 |
| **腾讯云 CVM** | `QcloudCVMFullAccess` + `QcloudVPCFullAccess` + `QcloudFinanceBillReadOnlyAccess`（按量建机/查余额另需 `finance:trade`） | 自动匹配可用区、最低价可售机型、Ubuntu 22.04 镜像、默认子网与 `phantomrelay-auto-sg`。 |
| **阿里云 ECS** | `AliyunECSFullAccess` + `AliyunVPCFullAccess` + `AliyunBSSReadOnlyAccess`（查余额可选） | 阿里云开通按量/抢占式 ECS 通常需账户可用余额 ≥ ¥100。 |

---

## 快速开始

### 环境依赖
- **Go** `1.21+`
- **Node.js** `20+` 与 `npm`
- **Rust**（`cargo`，仅构建 Tauri 原生桌面端时需要）

### 方式一：单文件独立运行（内嵌完整 Web 控制台）

```bash
# 构建前端并编译零 CGO 独立二进制
make build

# 启动（默认 Web 控制台: http://127.0.0.1:8080，混合代理: 127.0.0.1:1080）
./bin/phantomrelay

# 自定义监听地址、数据目录或无头模式
./bin/phantomrelay --ui 127.0.0.1:8080 --gateway 0.0.0.0:1080 --data ~/.phantomrelay --no-browser

# 直接启用 TUN 透明代理（需管理员/root 权限）
sudo ./bin/phantomrelay --tun
```

### 方式二：构建 macOS 原生桌面端（`.app` / `.dmg`）

```bash
# 编译前端、Go 核心 Sidecar、Tauri v2 原生壳并签名生成 dist/PhantomRelay.app
make macos-app

# 启动桌面应用
open dist/PhantomRelay.app
```

### 跨平台构建

```bash
# 在任意平台一键交叉编译 macOS / Linux / Windows (amd64 & arm64) 单文件核心
make build-all
# 产物位于 dist/binaries/phantomrelay-core-*
```

全平台原生桌面安装包（`.dmg` / `.msi` / `.AppImage` / `.deb`）已集成 GitHub Actions 流水线 [`.github/workflows/build-desktop.yml`](./.github/workflows/build-desktop.yml)，推送版本标签（`git tag v0.1.0 && git push --tags`）或在 Actions 页面手动触发即可自动构建。

---

## 常用代理调用示例

```bash
# 1. HTTP 代理：每次请求轮换出口 IP
curl -x http://rr:<GATEWAY_TOKEN>@127.0.0.1:1080 https://myip.ipip.net/s

# 2. SOCKS5 代理：按目标 IP 哈希分配出口
curl --socks5-hostname hash:<GATEWAY_TOKEN>@127.0.0.1:1080 https://myip.ipip.net/s

# 3. 配合 Nuclei 按请求轮换 IP 扫描
nuclei -l targets.txt -proxy http://rr:<GATEWAY_TOKEN>@127.0.0.1:1080

# 4. Docker / OrbStack 容器访问宿主机代理（先在「协议与风控」将监听地址改为 0.0.0.0:1080）
docker run --rm -e HTTP_PROXY="http://host.docker.internal:1080" \
  -e HTTPS_PROXY="http://host.docker.internal:1080" \
  curlimages/curl -s https://myip.ipip.net/s

# 5. 无头 CLI / REST API 脚本控制（按地域新增节点、移除缩容、查看节点、一键销毁）
curl -X POST http://127.0.0.1:8080/api/v1/nodes -d '{"region":"ap-guangzhou","count":4}'
curl -X POST http://127.0.0.1:8080/api/v1/nodes -d '{"region":"ap-shanghai","count":1}'
curl http://127.0.0.1:8080/api/v1/nodes
curl -X DELETE "http://127.0.0.1:8080/api/v1/nodes/<NODE_ID>?shrink=true"
curl -X POST http://127.0.0.1:8080/api/v1/pool/emergency-destroy

# 6. 运行单元测试与端到端网关测试
make test
```

> 若未开启「网关 Token 强鉴权」（仅监听 `127.0.0.1` 时默认关闭），可直接省略 `<GATEWAY_TOKEN>`（如 `curl -x http://127.0.0.1:1080 ...`）。当监听地址设为 `0.0.0.0` 对局域网或 Docker 容器开放时，建议在 **协议与风控** 中开启 Token 强鉴权；若容器内工具使用 `go-mitmproxy` 等 HTTP 级联抓包代理，上游请优先填写 `http://host.docker.internal:1080`。

---

## 技术栈

- **核心引擎**：Go（`sing-box`、`sing-tun` + `gVisor`、`chi`、`gorilla/websocket`、`modernc.org/sqlite`）
- **桌面外壳**：Tauri v2（Rust）
- **前端界面**：React 19、TypeScript、Vite 6、Tailwind CSS v4、Radix UI、Motion (`motion/react`)、Lucide Icons、`dnd-kit`、Zustand

---

## 开源协议

本项目基于 [MIT License](./LICENSE) 开源。

## 免责声明

> **本项目仅限用于获得明确书面授权的红队演练、渗透测试与合法网络技术研究。**
> 使用者须自行遵守当地法律法规、授权测试范围及各云服务商服务条款；开发者不对任何滥用行为或云资源计费损失承担责任。
