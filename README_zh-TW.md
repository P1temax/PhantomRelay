<div align="center">

<img src="web/src/assets/logo.png" alt="PhantomRelay Logo" width="68" />

# PhantomRelay

**本機一體化多雲彈性代理池 & 透明 TUN 桌面控制平台**

<p>
  <a href="https://go.dev/"><img src="https://img.shields.io/badge/Go-1.21+-00ADD8?style=flat&logo=go&logoColor=white" height="20" alt="Go" /></a>
  <a href="https://v2.tauri.app/"><img src="https://img.shields.io/badge/Tauri-v2-FFC131?style=flat&logo=tauri&logoColor=black" height="20" alt="Tauri v2" /></a>
  <a href="https://react.dev/"><img src="https://img.shields.io/badge/React-19-61DAFB?style=flat&logo=react&logoColor=black" height="20" alt="React 19" /></a>
  <a href="https://github.com/SagerNet/sing-box"><img src="https://img.shields.io/badge/Core-sing--box-111827?style=flat" height="20" alt="sing-box" /></a>
  <a href="#跨平台建置"><img src="https://img.shields.io/badge/Platform-macOS%20%7C%20Windows%20%7C%20Linux-6366F1?style=flat" height="20" alt="Platform" /></a>
  <a href="./LICENSE"><img src="https://img.shields.io/badge/License-MIT-10B981?style=flat" height="20" alt="MIT License" /></a>
</p>

[English](./README.md) | [简体中文](./README_zh.md) | **繁體中文** | [日本語](./README_ja.md) | [한국어](./README_ko.md)

</div>

---

**PhantomRelay** 是一款面向授權紅隊演練、滲透測試與分散式網路研究的本機優先、跨平台多雲彈性代理池桌面用戶端與單一執行檔核心引擎。原生支援 **AWS EC2、騰訊雲 CVM、阿里雲 ECS**，內建記憶體熱插拔 **`sing-box`** 骨幹引擎與相容 Clash 的 **`sing-tun`** 透明代理。

全流程實現**免 SSH 零設定自動拉起**、**5 秒級 EIP 熱替換換血**、**本機 `/32` 安全群組自動鎖定**以及**多層防殭屍機扣費兜底**。

---

## 系統架構

```mermaid
flowchart LR
  Tools["瀏覽器 / CLI / Burp / Nmap / Nuclei"] -->|"HTTP / HTTPS / SOCKS5 (TCP+UDP)<br/>或 TUN 虛擬網卡"| GW["PhantomRelay 本機混合閘道<br/>(支援自訂 Host:Port 熱重綁)"]
  GW --> Sched["動態路由排程器<br/>(rr / hash / sticky / priority / latency / region)"]
  Sched --> Pool["記憶體 sing-box 出站池<br/>(SS-2022 / VLESS / Trojan / Hysteria2 + smux / UoT)"]
  Pool -->|"安全群組鎖定本機 /32"| C1["AWS EC2"]
  Pool -->|"安全群組鎖定本機 /32"| C2["騰訊雲 CVM"]
  Pool -->|"安全群組鎖定本機 /32"| C3["阿里雲 ECS"]
  Rec["期望狀態調諧 Reconciler + 自適應輪換器 Rotator + 探活 + Reaper"] -.->|"自動建機 / 先建後毀 / 排空換 EIP / TTL 銷毀"| C1 & C2 & C3
  SQLite[("本機 SQLite<br/>AES-256-GCM 憑證庫 + 歷史出口 IP 記錄")] <--> Rec
```

### 自適應雙模定時節點輪換架構（維持節點數不變 · 服務 0 中斷）

開啟定時輪換後，引擎在不改變期望節點數 (`DesiredReplicas`) 的前提下，依週期對節點執行**錯峰、序列、不斷流**的自動換血：

```mermaid
flowchart TD
  Tick["節點到達計畫輪換時間 (NextRotateAt)"] --> Serial{"序列並行鎖 (MaxConcurrent = 1)"}
  Serial -- 已有節點在輪換 --> Defer["順延至下一週期 (依 週期/N 自動錯峰)"]
  Serial -- 空閒 --> Decide{"活躍節點數 >= 2 且策略允許 SwapEIP?"}

  Decide -- "是 · 低成本快路徑 (N >= 2)" --> E1["1. 標記 Draining，立即從 OutboundPool 摘除"]
  E1 --> E2["2. 等待存量 TCP / UDP 活躍連線自然排空 (上限 DrainTimeout)"]
  E2 --> E3["3. 雲端 SwapEIP 換綁新 IP (自動相容一般公網 IP 轉 EIP) + 探活"]
  E3 -- 成功 --> E4["4. 重新掛回 OutboundPool，重設下次輪換計時"]
  E3 -- 失敗/觸發配額上限 --> F1

  Decide -- "否 · 零空窗兜底路徑 (N = 1 / recreate-vm)" --> F1["1. Surge+1 先建替代新機 (繼承舊節點 Region & Priority 槽位)"]
  F1 --> F2["2. 等待新機 sing-box 探活就緒並接管路由"]
  F2 -- 失敗 --> F3["清理失敗新機，保留舊機繼續服務 (安全回滾)"]
  F2 -- 成功 --> F4["3. 舊機進入 Draining，排空 TCP / UDP 連線後徹底銷毀"]
```

- **三種輪換策略（左側 **協定與風控** 頁面可隨時熱切換）**：
  - `auto`（推薦，自適應雙模）：當活躍節點數 `≥ 2` 時走 **排空 + EIP 熱換**（無雙倍機器重疊費、2~5 秒完成）；當活躍節點數 `= 1` 或 EIP 換綁失敗時，自動升級為 **先建後毀（Make-Before-Break, Surge+1）**，徹底消除斷網空窗。
  - `swap-eip`（僅換 EIP）：最低成本模式；當活躍節點數 `= 1` 或 EIP 換綁/探活失敗時自動升級/回退至先建後毀，避免單節點斷流。
  - `recreate-vm`（強制先建後毀）：每次均拉起全新雲主機並銷毀舊機，適用於需要徹底重設主機環境的場景。
- **連線不斷保障機制**：
  1. **完整 TCP + UDP 優雅排空 & 單節點手動換 IP 防斷流**：HTTP / HTTPS / SOCKS5 TCP、SOCKS5 UDP 與 TUN TCP/UDP 均計入節點 `ActiveConns`，節點進入 `Draining` 後不再接收新請求，等待存量短連線自然結束後再切換或銷毀（超過 `RotationDrainTimeoutSec` 上限的超長連線才會強制斷開並由用戶端重連新節點）；**手動「換 IP / 封禁換血」**在僅剩 1 台活躍節點時同樣自動走 `Surge+1` 先建後毀，多節點時先優雅排空再換 EIP。
  2. **先探活再入池（Readiness Gate）**：新建雲主機與 EIP 熱換後的新 IP 必須先通過 TCP 連接埠探活就緒後才會掛入 `OutboundPool` 參與調度，`StatusChecking` 階段絕不承接線上流量。
  3. **TCP 延遲交握校驗 + UDP 故障轉移與自癒**：`dialTCPWithFailover` 在回傳給用戶端前主動刷出 `sing-box`/`smux` 延遲交握以精準辨識失效節點並自動切換重試 1 次；SOCKS5 UDP 與 TUN UDP 同樣支援建連 failover 重試及失效工作階段自動驅逐重建。
  4. **槽位地域與優先權雙繼承 & Reconciler / Reaper 防誤操作**：節點池統一透過 **「新增節點」** 或 `POST /api/v1/nodes` 由使用者明確指定目標地域與雲帳號；單節點刪除可選 **「移除節點（規模 -1，`/api/v1/nodes/{id}?shrink=true`）」** 或 **「同地域銷毀重建（`?shrink=false`）」**；先建後毀輪換、故障熔斷補位及手動重建的新節點均嚴格繼承舊節點的 `Region` 與 `Priority`；`Reconciler` 同時識別臨時 `Surge` 與原地 `Swapping` 節點防止誤擴縮容，`Reaper` 保護正在 `Draining` 的節點不被提前回收。

---

## 核心特性

### 多雲彈性編排（純 Go 原生簽章，零臃腫 SDK）
- **多雲原生適配**：
  - **AWS EC2**：純 Go AWS SigV4、`STS GetCallerIdentity` 憑證校驗、Canonical 官方 Ubuntu 22.04 AMI 自動解析、Spot `DryRun` 零成本預檢與即時美元報價、VPC EIP 5 秒熱替換、自動建立 `/32` 安全群組（自動相容分流代理的直連+海外雙出口 `/32`）。
  - **騰訊雲 CVM**：TC3-HMAC-SHA256、即時餘額與凍結查詢、自動解析可用區/最低價可售機型/Ubuntu 映像/預設子網路/安全群組、Spot `DryRun` 零成本預檢與配額檢查、EIP 熱替換。
  - **阿里雲 ECS**：RPC v1.0、餘額查詢、Spot 庫存與 ¥100 門檻預檢、雲原生 `AutoReleaseTime` 定時釋放、EIP 熱替換。
- **AK/SK 自動拉取地域 & 搶佔資格自動預檢**：
  - 在帳號彈窗中點擊 **「拉取可用地域」** 即可透過 AK/SK 動態取得全部可用地域並點選標籤（支援僅中國大陸 / 全選 / 清空）。
  - 開啟 **「優先 Spot 搶佔式執行個體」** 開關時**自動觸發零成本預檢**，即時回饋目前帳號是否具備搶佔配額與餘額條件。
- **免 SSH `cloud-init` 自動部署**：開機自動注入高並行核心調優參數（`sysctl`）、多映像回退拉取 `sing-box`、自動簽發臨時 TLS 憑證並啟動 systemd 守護 + 逾時自毀看門狗。

### 混合代理閘道 & 透明 TUN 代理
- **單連接埠混合協定（TCP + UDP）**：同一連接埠自動識別 `HTTP`、`HTTPS CONNECT`、`SOCKS5 TCP CONNECT` 與 `SOCKS5 UDP ASSOCIATE`（RFC 1928）。支援在設定中自訂監聽位址（`127.0.0.1` 僅本機 / `0.0.0.0` 允許區域網路共享）與任意連接埠，**儲存立即熱切換，無需重啟**。
- **透過代理使用者名稱依需求切換路由策略**（同一時間不同工具可走不同策略）：

| 代理入口範例 | 排程模式 | 適用場景 |
| --- | --- | --- |
| `http://rr:<token>@127.0.0.1:1080` | **Round-Robin 輪詢** | 每次新建連線輪換下一個出口 IP（Nuclei、爆破、爬蟲） |
| `socks5://hash:<token>@127.0.0.1:1080` | **目標 IP 一致性雜湊** | 同目標鎖定同節點、不同目標自動分散（Nmap、Naabu、UDP 掃描） |
| `http://sticky-burp:<token>@127.0.0.1:1080` | **黏性工作階段（15 分鐘）** | 保持登入態與 Cookie 連續性（Burp Suite、瀏覽器手動測試） |
| `socks5://priority:<token>@127.0.0.1:1080` | **拖曳優先權** | 依介面拖曳順序優先使用，並行達 80% 上限自動溢出 |
| `socks5://latency:<token>@127.0.0.1:1080` | **最低延遲優先** | 互動式瀏覽與低延遲場景 |
| `socks5://region-sh:<token>@127.0.0.1:1080` | **地域/雲廠商篩選** | 僅從指定地域或廠商的節點池中出網 |
| `socks5://node-<節點名>:<token>@127.0.0.1:1080` | **指定單節點** | 將流量固定導向某一台雲主機 |

- **記憶體熱插拔 `sing-box` 通道**：支援 **Shadowsocks-2022**（`2022-blake3-aes-128-gcm`）、**VLESS + TLS**、**Trojan + TLS**、**Hysteria2**，內建 **`sing-mux` (`smux`)** 多路複用與 **UDP-over-TCP (UoT)** 封裝、**協定感知探活**（Hysteria2 走 QUIC 通道探活 + TCP 協定週期性深度通道校驗）與**滑窗被動自動風控換血**（單節點 60s 失敗率飆升自動熱換 EIP），擴縮容與換 IP 全程不斷流。
- **Clash 相容透明 TUN 模式**：基於 `sing-tun` + gVisor 使用者態協定堆疊，僅向系統路由表注入指定目標網段，自動偵測實體網卡繞過 Clash TUN，支援一鍵系統管理員彈窗提權（macOS `osascript` / Linux `pkexec` / Windows UAC）。

### 安全防護、稽核與防扣費兜底
- **主控台啟動密碼與全入口驗證**：CLI 與 Tauri 桌面端共用同一套 Go 驗證核心——預設每次啟動自動產生 16 位無歧義隨機密碼（`XXXX-XXXX-XXXX-XXXX`）寫入資料目錄 `<dataDir>/ui_password.txt`（權限 `0600`，macOS 系統列支援一鍵「複製啟動密碼」）；支援於主控台隨時改為固定密碼（僅存加鹽 `scrypt` 雜湊並自動清理明文檔）、依 IP 連續 5 次輸錯鎖定防爆破、全量 API / WebSocket / CSV 驗證，並保留後台命令列改密與重設入口（`--set-ui-password` / `--reset-ui-password` / `PHANTOMRELAY_UI_PASSWORD`）防忘記密碼。
- **多出口雙棧安全群組聲明式同步**：嚴格隔離 `tcp4` / `tcp6` 通道並發偵測直連 IPv4、分流海外 IPv4 與本機 IPv6（杜絕雙棧環境下 IPv6 優先干擾 IPv4 偵測）；阿里雲（補齊自動 `phantomrelay-auto-sg`）、騰訊雲、AWS 三家統一聲明式對齊並自動清理過期舊規則，絕不誤動自有業務規則，支援選配 IPv6 `/64` 首碼同步、自訂額外白名單 CIDR 及一鍵立即同步。
- **本地 AES-256-GCM 憑證庫**：所有雲帳號 AK/SK 均使用本機主金鑰加密後存入 `~/.phantomrelay/phantomrelay.db`。
- **即時流量稽核 & 歷史出口 IP 管理**：
  - **即時流量**：零落盤擷取連線中繼資料、TLS SNI、HTTP 請求與延遲，支援 WebSocket 最新影格合併與背景靜默節流（視窗切回前景不閃屏、不快轉刷動）。
  - **歷史出口 IP**：SQLite 持久化記錄所有使用過的出口 IP、雲廠商、地域、執行個體 ID、狀態及流量，支援依**關鍵字 / 雲廠商 / 地域 / 狀態 / 時間範圍（1h / 今天 / 24h / 7天）**多維篩選，支援**多選核取方塊 / 全選目前篩選**一鍵去重批次複製。
- **三道防殭屍機與閒置 EIP 扣費防線**：
  1. 下單寫入雲端 `expire-at` 標籤（騰訊雲/AWS 續期同步重新整理）/ `AutoReleaseTime` 定時釋放 + 機內**活躍感知看門狗**（有活躍連線自動順延、空閒即停服）+ 建機等待公網 IP 失敗自動交易回滾銷毀；
  2. 背景 **Reaper** 定期巡檢並回收孤兒/過期託管執行個體及未綁定打標 EIP（帶 3 分鐘新機保護期與 `Draining` 節點防誤殺）；手動點擊 **「執行個體巡檢」** 與 **「緊急銷毀」** 還會無盲區清掃已停用帳號名下的殘留雲資源；
  3. **預算超限硬熔斷**（僅告警 / 阻止自動擴容 / 自動歸零清場）+ **macOS 退出活躍雲主機防忘關機確認彈窗** + 程序重啟自動恢復與 6 分鐘卡死看門狗。
- **計費統計與多雲官方帳單同步（即時詢價 + 官方對帳）**：
  - **建機自動拉取雲端即時單價**：建立節點時自動呼叫各雲廠商詢價介面——阿里雲 ECS `DescribePrice`、騰訊雲 CVM `InquiryPriceRunInstances`（同步取得即時算力與按流量單價）、AWS EC2 `DescribeSpotPriceHistory`——帳單記錄自動標記「雲端實價」（介面不可用時自動平滑回退帳號設定估算）。
  - **依需求同步雲廠商官方帳單與餘額**：一鍵同步**阿里雲 BSS**（`QueryAccountBalance` / `QueryAccountBill`）、**騰訊雲 Billing**（`DescribeAccountBalance` / `DescribeBillSummaryByProduct`）與 **AWS Cost Explorer**（`GetCostAndUsage`，僅手動觸發，不自動輪詢避免按次扣費）的即時可用餘額與本月官方出帳金額。
  - **預算告警與 CSV 匯出**：即時顯示小時費率、7/14/30 天算力+流量成本趨勢圖、日/月預算進度與超限告警、依雲廠商彙總及一鍵匯出 CSV 明細帳單。
- **原生桌面與背景常駐體驗**：Tauri v2 原生桌面用戶端，支援 macOS 一體化沉浸式標題列、**10 頁平鋪直達左側導覽列**（核心 / 流量與稽核 / 設定與編排分組）、**點擊關閉按鈕隱藏背景常駐不退程序**、狀態列單色圖示**左鍵直接喚回主視窗 / 右鍵彈出「顯示主視窗」「退出」選單**、點擊 Dock 圖示喚回、跟隨系統深淺主題切換及**五國語言（简体中文 / 繁體中文 / English / 日本語 / 한국어）**。

---

## 各雲廠商子帳號權限建議

強烈建議使用最小權限子帳號（IAM / CAM / RAM）產生 AK/SK：

| 雲廠商 | 推薦授權策略 | 說明 |
| --- | --- | --- |
| **AWS EC2** | `AmazonEC2FullAccess`（同步官方月帳單另需 `ce:GetCostAndUsage`） | `sts:GetCallerIdentity` 所有 IAM 使用者預設自帶；映像、預設 VPC/子網路、安全群組均可留空自動託管。 |
| **騰訊雲 CVM** | `QcloudCVMFullAccess` + `QcloudVPCFullAccess` + `QcloudFinanceBillReadOnlyAccess`（按量建機/查餘額另需 `finance:trade`） | 自動配對可用區、最低價可售機型、Ubuntu 22.04 映像、預設子網路與 `phantomrelay-auto-sg`。 |
| **阿里雲 ECS** | `AliyunECSFullAccess` + `AliyunVPCFullAccess` + `AliyunBSSReadOnlyAccess`（查餘額可選） | 阿里雲開通按量/搶佔式 ECS 通常需帳戶可用餘額 ≥ ¥100。 |

---

## 快速開始

### 環境依賴
- **Go** `1.21+`
- **Node.js** `20+` 與 `npm`
- **Rust**（`cargo`，僅建置 Tauri 原生桌面端時需要）

### 方式一：單一執行檔獨立執行（內嵌完整 Web 主控台）

```bash
# 建置前端並編譯零 CGO 獨立二進位檔
make build

# 啟動（預設 Web 主控台: http://127.0.0.1:8080，混合代理: 127.0.0.1:1080）
./bin/phantomrelay

# 自訂監聽位址、資料目錄或無頭模式
./bin/phantomrelay --ui 127.0.0.1:8080 --gateway 0.0.0.0:1080 --data ~/.phantomrelay --no-browser

# 直接啟用 TUN 透明代理（需系統管理員/root 權限）
sudo ./bin/phantomrelay --tun
```

### 方式二：建置 macOS 原生桌面端（`.app` / `.dmg`）

```bash
# 編譯前端、Go 核心 Sidecar、Tauri v2 原生外殼並簽章產生 dist/PhantomRelay.app
make macos-app

# 啟動桌面應用
open dist/PhantomRelay.app
```

### 跨平台建置

```bash
# 在任意平台一鍵交叉編譯 macOS / Linux / Windows (amd64 & arm64) 單一執行檔核心
make build-all
# 產物位於 dist/binaries/phantomrelay-core-*
```

全平台原生桌面安裝套件（`.dmg` / `.msi` / `.AppImage` / `.deb`）已整合 GitHub Actions 流水線 [`.github/workflows/build-desktop.yml`](./.github/workflows/build-desktop.yml)，推送版本標籤（`git tag v0.1.0 && git push --tags`）或在 Actions 頁面手動觸發即可自動建置。

---

## 常用代理呼叫範例

```bash
# 1. HTTP 代理：每次請求輪換出口 IP
curl -x http://rr:<GATEWAY_TOKEN>@127.0.0.1:1080 https://myip.ipip.net/s

# 2. SOCKS5 代理：依目標 IP 雜湊分配出口
curl --socks5-hostname hash:<GATEWAY_TOKEN>@127.0.0.1:1080 https://myip.ipip.net/s

# 3. 搭配 Nuclei 依請求輪換 IP 掃描
nuclei -l targets.txt -proxy http://rr:<GATEWAY_TOKEN>@127.0.0.1:1080

# 4. Docker / OrbStack 容器存取宿主機代理（先在「協定與風控」將監聽位址改為 0.0.0.0:1080）
docker run --rm -e HTTP_PROXY="http://host.docker.internal:1080" \
  -e HTTPS_PROXY="http://host.docker.internal:1080" \
  curlimages/curl -s https://myip.ipip.net/s

# 5. 無頭 CLI / REST API 腳本控制（依地域新增節點、移除縮容、查看節點、一鍵銷毀）
curl -X POST http://127.0.0.1:8080/api/v1/nodes -d '{"region":"ap-guangzhou","count":4}'
curl -X POST http://127.0.0.1:8080/api/v1/nodes -d '{"region":"ap-shanghai","count":1}'
curl http://127.0.0.1:8080/api/v1/nodes
curl -X DELETE "http://127.0.0.1:8080/api/v1/nodes/<NODE_ID>?shrink=true"
curl -X POST http://127.0.0.1:8080/api/v1/pool/emergency-destroy

# 6. 執行單元測試與端到端閘道測試
make test
```

> 若未開啟「閘道 Token 強驗證」（僅監聽 `127.0.0.1` 時預設關閉），可直接省略 `<GATEWAY_TOKEN>`（如 `curl -x http://127.0.0.1:1080 ...`）。當監聽位址設為 `0.0.0.0` 對區域網路或 Docker 容器開放時，建議在 **協定與風控** 中開啟 Token 強驗證；若容器內工具使用 `go-mitmproxy` 等 HTTP 級聯抓包代理，上游請優先填寫 `http://host.docker.internal:1080`。

---

## 技術堆疊

- **核心引擎**：Go（`sing-box`、`sing-tun` + `gVisor`、`chi`、`gorilla/websocket`、`modernc.org/sqlite`）
- **桌面外殼**：Tauri v2（Rust）
- **前端介面**：React 19、TypeScript、Vite 6、Tailwind CSS v4、Radix UI、Motion (`motion/react`)、Lucide Icons、`dnd-kit`、Zustand

---

## 開源授權

本專案基於 [MIT License](./LICENSE) 開源。

## 免責聲明

> **本專案僅限用於獲得明確書面授權的紅隊演練、滲透測試與合法網路技術研究。**
> 使用者須自行遵守當地法律法規、授權測試範圍及各雲端服務商服務條款；開發者不對任何濫用行為或雲端資源計費損失承擔責任。
