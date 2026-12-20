<div align="center">

<img src="web/src/assets/logo.png" alt="PhantomRelay Logo" width="68" />

# PhantomRelay

**ローカル統合マルチクラウド弾性プロキシプール & 透過 TUN デスクトッププラットフォーム**

<p>
  <a href="https://go.dev/"><img src="https://img.shields.io/badge/Go-1.21+-00ADD8?style=flat&logo=go&logoColor=white" height="20" alt="Go" /></a>
  <a href="https://v2.tauri.app/"><img src="https://img.shields.io/badge/Tauri-v2-FFC131?style=flat&logo=tauri&logoColor=black" height="20" alt="Tauri v2" /></a>
  <a href="https://react.dev/"><img src="https://img.shields.io/badge/React-19-61DAFB?style=flat&logo=react&logoColor=black" height="20" alt="React 19" /></a>
  <a href="https://github.com/SagerNet/sing-box"><img src="https://img.shields.io/badge/Core-sing--box-111827?style=flat" height="20" alt="sing-box" /></a>
  <a href="#クロスプラットフォームビルド"><img src="https://img.shields.io/badge/Platform-macOS%20%7C%20Windows%20%7C%20Linux-6366F1?style=flat" height="20" alt="Platform" /></a>
  <a href="./LICENSE"><img src="https://img.shields.io/badge/License-MIT-10B981?style=flat" height="20" alt="MIT License" /></a>
</p>

[English](./README.md) | [简体中文](./README_zh.md) | [繁體中文](./README_zh-TW.md) | **日本語** | [한국어](./README_ko.md)

</div>

---

**PhantomRelay** は、認可されたレッドチーム演習、ペネトレーションテスト、分散ネットワーク研究向けに設計されたローカルファーストのクロスプラットフォーム・マルチクラウド弾性プロキシプールおよび単一バイナリエンジンです。**AWS EC2 / Tencent Cloud CVM / Alibaba Cloud ECS** にネイティブ対応し、インメモリ **`sing-box`** コアと Clash 共存型 **`sing-tun`** 透過プロキシを内蔵しています。

**SSH 不要の自動プロビジョニング**、**5 秒 EIP ホットスワップ**、**自端末 `/32` セキュリティグループ自動ロック**、**多層的な放置課金・孤立リソース回収ガード**を一貫して実現します。

---

## アーキテクチャ

```mermaid
flowchart LR
  Tools["CLI / ブラウザ / Burp / Nmap / Nuclei"] -->|"HTTP / HTTPS / SOCKS5 (TCP+UDP)<br/>または TUN 仮想 NIC"| GW["PhantomRelay ローカル混合ゲートウェイ<br/>(Host:Port ホットリバインド対応)"]
  GW --> Sched["動的スケジューラ<br/>(rr / hash / sticky / priority / latency / region)"]
  Sched --> Pool["インメモリ sing-box Outbound プール<br/>(SS-2022 / VLESS / Trojan / Hysteria2 + smux / UoT)"]
  Pool -->|"自端末 /32 SG ロック"| C1["AWS EC2"]
  Pool -->|"自端末 /32 SG ロック"| C2["Tencent Cloud CVM"]
  Pool -->|"自端末 /32 SG ロック"| C3["Alibaba Cloud ECS"]
  Rec["Reconciler + 自適応 Rotator + ヘルスチェック + Reaper"] -.->|"自動作成 / 先作成後破棄 / ドレイン+EIP 切替 / TTL 破棄"| C1 & C2 & C3
  SQLite[("ローカル SQLite<br/>AES-256-GCM 認証情報 + 出口 IP 履歴")] <--> Rec
```

### 自適応ハイブリッド定時ノードローテーション（ノード数維持・サービス無停止）

定時ローテーションを有効にすると、`DesiredReplicas` を維持したまま**時間分散・直列・通信継続**の自動ノード入れ替えを実行します：

```mermaid
flowchart TD
  Tick["ノードが NextRotateAt に到達"] --> Serial{"直列ロック (MaxConcurrent = 1)"}
  Serial -- 実行中 --> Defer["次回サイクルへ延期 (Interval / N で自動分散)"]
  Serial -- 空き --> Decide{"稼働ノード >= 2 かつ SwapEIP 許可?"}

  Decide -- "はい・低コスト高速経路 (N >= 2)" --> E1["1. Draining に移行し OutboundPool から切離"]
  E1 --> E2["2. 既存の TCP / UDP 接続を自然終了まで待機 (上限 DrainTimeout)"]
  E2 --> E3["3. クラウド SwapEIP (通常パブリック IP の EIP 変換にも対応) + 疎通確認"]
  E3 -- 成功 --> E4["4. OutboundPool に再接続し次回タイマーを設定"]
  E3 -- 失敗 / クォータ上限 --> F1

  Decide -- "いいえ・無停止フォールバック (N = 1 / recreate-vm)" --> F1["1. Surge+1 で代替 VM を先行作成 (旧ノードの Region & Priority を継承)"]
  F1 --> F2["2. 新 VM の sing-box 起動を確認しトラフィックを切替"]
  F2 -- 失敗 --> F3["失敗 VM を破棄し旧ノードを継続稼働 (安全ロールバック)"]
  F2 -- 成功 --> F4["3. 旧ノードを Draining 後に完全破棄"]
```

- **3 つのローテーションモード（サイドバー → **プロトコル設定** でホット切替可能）**：
  - `auto`（推奨・自適応ハイブリッド）：`稼働ノード ≥ 2` の場合は **ドレイン + EIP ホットスワップ**（二重 VM 課金なし・2〜5 秒で切替）、`稼働ノード = 1` または EIP 切替失敗時は自動的に **Make-Before-Break (`Surge+1`)** へ昇格し通信断をゼロにします。
  - `swap-eip`（EIP 優先）：最小コストの IP ローテーション。`稼働ノード = 1` または EIP 切替・疎通確認エラー時は自動的に Make-Before-Break へ昇格／フォールバックし、単一ノード時の通信断を防ぎます。
  - `recreate-vm`（常に VM 再作成）：毎回新しいインスタンスへ完全置換します。
- **通信継続ガード**：
  1. **TCP + UDP グレースフル・ドレイン & 単一ノード手動切替保護**：HTTP / HTTPS / SOCKS5 TCP、SOCKS5 UDP、TUN TCP/UDP をすべて `ActiveConns` で追跡し、`Draining` 中は新規受付を停止して既存フローの完了を待機します。手動の **IP 切替 / ブロック時ローテーション** も、単一ノード時は自動で `Surge+1` Make-Before-Break を採用し、複数ノード時はドレイン後に EIP 切替を行います。
  2. **疎通確認後のプール投入（Readiness Gate）**：新規 VM や EIP 切替後の新 IP は TCP ポート疎通確認に合格してから `OutboundPool` に公開されるため、未準備の `StatusChecking` ノードへトラフィックが流れることはありません。
  3. **TCP 遅延ハンドシェイク検証 & UDP フェイルオーバー**：`dialTCPWithFailover` は返却前に `sing-box`/`smux` の遅延ハンドシェイクを即時フラッシュして障害ノードを検知し別ノードへ自動リトライします。SOCKS5 UDP・TUN UDP もフェイルオーバー再試行と古いセッションの自動回収に対応します。
  4. **リージョン固定 & Priority 継承 + Reconciler / Reaper 保護**：ノード追加は **「ノード追加」** または `POST /api/v1/nodes` で対象リージョンとアカウントを明示指定でき、個別削除時は **「削除して縮小 (-1, `DELETE /api/v1/nodes/{id}?shrink=true`)」** と **「同一リージョンで再作成 (`?shrink=false`)」** を選択可能です。定時交代・障害自動復旧・手動置換の代替 VM は旧ノードの `Region` と `Priority` を厳密に継承し、`Reconciler` は `Surge` / `Swapping` 中のノードを認識して誤った増減を防止、`Reaper` は `Draining` ノードを誤破棄から保護します。

---

## 主な機能

### マルチクラウド自動オーケストレーション（Pure-Go OpenAPI・軽量設計）
- **対応クラウドプロバイダー**：
  - **AWS EC2**（SigV4、`STS GetCallerIdentity` 検証、Ubuntu 22.04 AMI 自動解決、Spot `DryRun` 事前検証・リアルタイム USD 価格、VPC EIP 5 秒ホットスワップ、`/32` セキュリティグループ自動生成）
  - **Tencent Cloud CVM**（TC3-HMAC-SHA256、リアルタイム残高確認、Zone / 最安モデル / Ubuntu イメージ / VPC / Subnet / SG 自動解決、Spot `DryRun` & クォータ確認、EIP ホットスワップ）
  - **Alibaba Cloud ECS**（RPC v1.0、残高確認、Spot 在庫 & ¥100 残高チェック、クラウド標準 `AutoReleaseTime`、EIP ホットスワップ）
- **リージョン自動取得 & Spot 資格の無料事前チェック**：
  - AK/SK で利用可能リージョンをワンクリック取得しタグ選択可能。
  - **Spot インスタンス優先**をオンにすると無料事前チェックを自動実行し、クォータ・残高・在庫を事前に検証します。
- **SSH 不要 `cloud-init` ブートストラップ**：カーネル調整（`sysctl`）、複数ミラー対応の `sing-box` 導入、一時認証情報・TLS 証明書発行、systemd サービスと TTL 自壊ウォッチドッグを自動設定します。

### 単一ポート混合プロキシ & 透過 TUN
- **単一ポート混合ゲートウェイ（TCP + UDP）**：1 ポートで `HTTP`、`HTTPS CONNECT`、`SOCKS5 TCP CONNECT`、`SOCKS5 UDP ASSOCIATE`（RFC 1928）を自動判別。`127.0.0.1` / `0.0.0.0` と任意ポートを**無停止ホットリバインド**できます。
- **プロキシユーザー名による接続単位ルーティング**：

| プロキシ URI 例 | ルーティングモード | 推奨用途 |
| --- | --- | --- |
| `http://rr:<token>@127.0.0.1:1080` | **ラウンドロビン** | リクエスト毎に出口 IP をローテーション（Nuclei、ffuf、クローラー） |
| `socks5://hash:<token>@127.0.0.1:1080` | **宛先 IP 一貫性ハッシュ** | 宛先 IP 毎に同一出口ノードを固定（Nmap、Naabu、UDP スキャン） |
| `http://sticky-burp:<token>@127.0.0.1:1080` | **スティッキーセッション（15 分）** | Cookie / 認証セッションの維持（Burp Suite、ブラウザ手動検証） |
| `socks5://priority:<token>@127.0.0.1:1080` | **ドラッグ優先順位** | UI の並び順で優先利用し上限 80% 到達で次ノードへ分散 |
| `socks5://latency:<token>@127.0.0.1:1080` | **最小遅延優先** | 低遅延が必要な対話操作 |
| `socks5://region-tokyo:<token>@127.0.0.1:1080` | **リージョン / プロバイダー指定** | 指定リージョンまたはクラウドのみ経由 |
| `socks5://node-<name>:<token>@127.0.0.1:1080` | **単一ノード固定** | 特定のクラウドインスタンスへ固定送信 |

- **インメモリ `sing-box` バックボーン**：**Shadowsocks-2022**、**VLESS + TLS**、**Trojan + TLS**、**Hysteria2** をサポートし、**`sing-mux` (`smux`)**・**UDP-over-TCP (UoT)**・**プロトコル対応ヘルスチェック**（Hysteria2 の QUIC トンネル疎通確認 + TCP 周期ディープチェック）・**スライディングウィンドウ自動切替**（60 秒エラー率急増で自動 EIP ホットスワップ）を内蔵。
- **Clash 共存透過 TUN**：`sing-tun` + gVisor ユーザースペース TCP/IP スタックにより指定 CIDR のみルーティングし、物理 NIC を自動検出して Clash TUN を回避。ワンクリック管理者昇格（macOS `osascript` / Linux `pkexec` / Windows UAC）に対応します。

### セキュリティ・監査・課金ガード
- **コンソール起動パスワード & 全エンドポイント認証**：CLI と Tauri デスクトップ共通の Go 認証コアを採用。既定では起動ごとに 16 桁のランダムパスワード（`XXXX-XXXX-XXXX-XXXX`）を `<dataDir>/ui_password.txt`（権限 `0600`、macOS トレイからワンクリックコピー可）へ出力し、画面から固定パスワード（ソルト付き `scrypt` 保存・平文自動削除）への切替、IP 別 5 回失敗ロック、API / WebSocket / CSV 全保護、および端末からの復旧コマンド（`--set-ui-password` / `--reset-ui-password` / `PHANTOMRELAY_UI_PASSWORD`）に対応します。
- **マルチ出口 & デュアルスタック宣言的 SG 同期**：`tcp4` / `tcp6` を厳密分離して直接 IPv4・海外出口 IPv4・ローカル IPv6 を個別検出し、Alibaba Cloud（自動 `phantomrelay-auto-sg` 対応）・Tencent Cloud・AWS の管理ルールを宣言的に同期・古いルールを自動削除（ユーザー既存ルールには非干渉）。任意の IPv6 `/64` 同期・追加 CIDR・ワンクリック即時同期に対応。
- **ローカル AES-256-GCM 暗号化保管**：すべての AK/SK はローカルマスターキーで暗号化し `~/.phantomrelay/phantomrelay.db` に保存します。
- **ライブ通信監査 & 出口 IP 履歴**：
  - **ライブ通信**：接続メタデータ、TLS SNI、HTTP リクエスト、遅延をディスクレスで可視化。
  - **出口 IP 履歴**：SQLite に全使用 IP を永続化し、キーワード・プロバイダー・リージョン・状態・期間（1h / 今日 / 24h / 7d）フィルタおよび重複排除一括コピーに対応します。
- **3 層の放置課金・孤立 EIP 回収ガード**：
  1. クラウド側 `expire-at` タグ（リース延長時に同期更新）/ `AutoReleaseTime` + VM 内**アクティビティ連動ウォッチドッグ** + 作成失敗時の即時ロールバック破棄；
  2. バックグラウンド **Reaper** が孤立・期限切れインスタンスと未使用タグ付き EIP を自動回収し、手動「インスタンス巡回」と「緊急破棄」は無効化済みアカウントの残留リソースも一括掃討；
  3. **予算超過ハードガード**（警告のみ / 自動スケール停止 / 全ノード自動破棄）+ **macOS 終了時の稼働 VM 確認ダイアログ** + 再起動自動復旧。
- **課金統計 & マルチクラウド公式請求同期（リアルタイム見積 + 公式照合）**：
  - **ノード作成時のリアルタイム単価自動取得**：Alibaba Cloud ECS `DescribePrice`、Tencent Cloud CVM `InquiryPriceRunInstances`（計算 + 従量通信単価）、AWS EC2 `DescribeSpotPriceHistory` を自動照会し `LIVE` バッジ付きで記録（取得不可時は設定値へ自動フォールバック）。
  - **クラウド公式請求 & 残高のオンデマンド同期**：**Alibaba Cloud BSS**（`QueryAccountBalance` / `QueryAccountBill`）、**Tencent Cloud Billing**（`DescribeAccountBalance` / `DescribeBillSummaryByProduct`）、**AWS Cost Explorer**（`GetCostAndUsage`・手動トリガーのみで不要な API 課金を防止）から残高と当月公式請求額を同期。
  - **予算アラート & CSV 出力**：リアルタイム時間単価、7/14/30 日推移グラフ、日次・月次予算アラート、プロバイダー別集計、CSV エクスポートに対応。
- **デスクトップ UX & 多言語対応**：Tauri v2 ネイティブアプリ、macOS 統合タイトルバー、**10 画面フラットサイドバー**、**トレイ常駐**、システム連動ダーク/ライトテーマ、**5 言語対応（English / 简体中文 / 繁體中文 / 日本語 / 한국어）**。

---

## クラウド IAM 権限推奨

最小権限のサブアカウント（IAM / CAM / RAM）を使用してください：

| クラウド | 推奨ポリシー / 権限 | 備考 |
| --- | --- | --- |
| **AWS EC2** | `AmazonEC2FullAccess`（公式請求同期には `ce:GetCostAndUsage` を追加） | `sts:GetCallerIdentity` は全 IAM ユーザーで標準利用可能。Ubuntu 22.04 AMI・VPC・SG を自動解決します。 |
| **Tencent Cloud** | `QcloudCVMFullAccess` + `QcloudVPCFullAccess` + `QcloudFinanceBillReadOnlyAccess`（従量作成・残高照会には `finance:trade`） | Zone・最安モデル・Ubuntu 22.04・Subnet・`phantomrelay-auto-sg` を自動解決。 |
| **Alibaba Cloud** | `AliyunECSFullAccess` + `AliyunVPCFullAccess` + `AliyunBSSReadOnlyAccess`（残高・請求照会用） | 従量 / Spot ECS 作成には残高 ≥ ¥100 CNY が必要です。 |

---

## クイックスタート

### 前提条件
- **Go** `1.21+`
- **Node.js** `20+` & `npm`
- **Rust**（`cargo` — Tauri デスクトップアプリのビルド時のみ必要）

### 方法 1：スタンドアロン単一バイナリ（Web UI 内蔵）

```bash
# フロントエンドと CGO ゼロの単一バイナリをビルド
make build

# 起動（Web UI: http://127.0.0.1:8080、混合プロキシ: 127.0.0.1:1080）
./bin/phantomrelay

# ポート・データディレクトリ指定またはヘッドレス起動
./bin/phantomrelay --ui 127.0.0.1:8080 --gateway 0.0.0.0:1080 --data ~/.phantomrelay --no-browser

# TUN 透過プロキシを有効化（root / 管理者権限が必要）
sudo ./bin/phantomrelay --tun
```

### 方法 2：macOS ネイティブデスクトップアプリ（`.app` / `.dmg`）

```bash
# React UI・Go コア Sidecar・Tauri v2 バイナリをビルドし署名済み dist/PhantomRelay.app を生成
make macos-app

# デスクトップアプリを起動
open dist/PhantomRelay.app
```

### クロスプラットフォームビルド

```bash
# macOS / Linux / Windows (amd64 & arm64) 向け Go コアを一括クロスコンパイル
make build-all
# 出力先: dist/binaries/phantomrelay-core-*
```

マルチプラットフォーム向けデスクトップインストーラー（`.dmg` / `.msi` / `.AppImage` / `.deb`）は [`.github/workflows/build-desktop.yml`](./.github/workflows/build-desktop.yml) で自動化されており、タグプッシュ（`git tag v0.1.0 && git push --tags`）または手動実行でビルドできます。

---

## 使用例

```bash
# 1. HTTP プロキシ：リクエスト毎に出口 IP をローテーション
curl -x http://rr:<GATEWAY_TOKEN>@127.0.0.1:1080 https://myip.ipip.net/s

# 2. SOCKS5 プロキシ：宛先 IP ハッシュ固定
curl --socks5-hostname hash:<GATEWAY_TOKEN>@127.0.0.1:1080 https://myip.ipip.net/s

# 3. Nuclei と連携したリクエスト単位 IP ローテーション
nuclei -l targets.txt -proxy http://rr:<GATEWAY_TOKEN>@127.0.0.1:1080

# 4. Docker / OrbStack コンテナからホストゲートウェイ経由で利用（先に 0.0.0.0:1080 へバインド）
docker run --rm -e HTTP_PROXY="http://host.docker.internal:1080" \
  -e HTTPS_PROXY="http://host.docker.internal:1080" \
  curlimages/curl -s https://myip.ipip.net/s

# 5. REST API による自動操作（リージョン指定追加・削除縮小・一覧・緊急破棄）
curl -X POST http://127.0.0.1:8080/api/v1/nodes -d '{"region":"ap-guangzhou","count":4}'
curl -X POST http://127.0.0.1:8080/api/v1/nodes -d '{"region":"ap-shanghai","count":1}'
curl http://127.0.0.1:8080/api/v1/nodes
curl -X DELETE "http://127.0.0.1:8080/api/v1/nodes/<NODE_ID>?shrink=true"
curl -X POST http://127.0.0.1:8080/api/v1/pool/emergency-destroy

# 6. ユニットテスト・結合テストを実行
make test
```

> **ゲートウェイ Token 認証**が無効（`127.0.0.1` の既定値）の場合は `<GATEWAY_TOKEN>` を省略できます。`0.0.0.0` で待ち受ける場合は **プロトコル設定** で Token 認証を有効化してください。

---

## 技術スタック

- **コアエンジン**：Go（`sing-box`、`sing-tun` + `gVisor`、`chi`、`gorilla/websocket`、`modernc.org/sqlite`）
- **デスクトップシェル**：Tauri v2（Rust）
- **フロントエンド**：React 19、TypeScript、Vite 6、Tailwind CSS v4、Radix UI、Framer Motion (`motion/react`)、Lucide Icons、`dnd-kit`、Zustand

---

## ライセンス

[MIT License](./LICENSE) のもとで公開されています。

## 免責事項

> **PhantomRelay は、明示的な書面による認可を受けたレッドチーム演習、ペネトレーションテスト、および正当なネットワーク研究のみを目的としています。**
> 利用者は適用法令、対象認可範囲、および各クラウドプロバイダーの利用規約を遵守する責任を負い、開発者は誤用や意図しないクラウド課金について一切の責任を負いません。
