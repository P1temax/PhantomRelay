<div align="center">

<img src="web/src/assets/logo.png" alt="PhantomRelay Logo" width="68" />

# PhantomRelay

**로컬 우선 멀티클라우드 탄력 프록시 풀 & 투명 TUN 데스크톱 플랫폼**

<p>
  <a href="https://go.dev/"><img src="https://img.shields.io/badge/Go-1.21+-00ADD8?style=flat&logo=go&logoColor=white" height="20" alt="Go" /></a>
  <a href="https://v2.tauri.app/"><img src="https://img.shields.io/badge/Tauri-v2-FFC131?style=flat&logo=tauri&logoColor=black" height="20" alt="Tauri v2" /></a>
  <a href="https://react.dev/"><img src="https://img.shields.io/badge/React-19-61DAFB?style=flat&logo=react&logoColor=black" height="20" alt="React 19" /></a>
  <a href="https://github.com/SagerNet/sing-box"><img src="https://img.shields.io/badge/Core-sing--box-111827?style=flat" height="20" alt="sing-box" /></a>
  <a href="#크로스-플랫폼-빌드"><img src="https://img.shields.io/badge/Platform-macOS%20%7C%20Windows%20%7C%20Linux-6366F1?style=flat" height="20" alt="Platform" /></a>
  <a href="./LICENSE"><img src="https://img.shields.io/badge/License-MIT-10B981?style=flat" height="20" alt="MIT License" /></a>
</p>

[English](./README.md) | [简体中文](./README_zh.md) | [繁體中文](./README_zh-TW.md) | [日本語](./README_ja.md) | **한국어**

</div>

---

**PhantomRelay**는 사전 인가된 레드팀 훈련, 모의 침투 테스트 및 분산 네트워크 연구를 위해 설계된 로컬 우선 크로스 플랫폼 멀티클라우드 탄력 프록시 풀 데스크톱 앱 및 단일 바이너리 엔진입니다. **AWS EC2, Tencent Cloud CVM, Alibaba Cloud ECS**를 네이티브로 지원하며 인메모리 **`sing-box`** 코어와 Clash 호환 **`sing-tun`** 투명 프록시를 내장하고 있습니다.

**SSH 없는 자동 프로비저닝**, **5초 EIP 핫스왑**, **로컬 `/32` 보안 그룹 자동 잠금**, **다중 고아 인스턴스 및 과금 방지 가드**를 제공합니다.

---

## 아키텍처

```mermaid
flowchart LR
  Tools["CLI / 브라우저 / Burp / Nmap / Nuclei"] -->|"HTTP / HTTPS / SOCKS5 (TCP+UDP)<br/>또는 TUN 가상 NIC"| GW["PhantomRelay 로컬 혼합 게이트웨이<br/>(Host:Port 무중단 핫 리바인드)"]
  GW --> Sched["동적 라우팅 스케줄러<br/>(rr / hash / sticky / priority / latency / region)"]
  Sched --> Pool["인메모리 sing-box Outbound 풀<br/>(SS-2022 / VLESS / Trojan / Hysteria2 + smux / UoT)"]
  Pool -->|"로컬 /32 SG 잠금"| C1["AWS EC2"]
  Pool -->|"로컬 /32 SG 잠금"| C2["Tencent Cloud CVM"]
  Pool -->|"로컬 /32 SG 잠금"| C3["Alibaba Cloud ECS"]
  Rec["Reconciler + 적응형 Rotator + 헬스 체크 + Reaper"] -.->|"자동 생성 / 선생성 후삭제 / 드레인+EIP 교체 / TTL 종료"| C1 & C2 & C3
  SQLite[("로컬 SQLite<br/>AES-256-GCM 자격 증명 + 출구 IP 이력")] <--> Rec
```

### 적응형 하이브리드 예약 노드 로테이션 (풀 크기 유지 · 서비스 무중단)

예약 로테이션을 활성화하면 `DesiredReplicas`를 일정하게 유지하면서 **시간 분산 · 직렬 · 연결 인식** 방식으로 노드를 자동 교체합니다:

```mermaid
flowchart TD
  Tick["노드가 NextRotateAt 도달"] --> Serial{"직렬 락 (MaxConcurrent = 1)"}
  Serial -- 사용 중 --> Defer["다음 주기로 연기 (Interval / N 자동 분산)"]
  Serial -- 유휴 --> Decide{"활성 노드 >= 2 및 SwapEIP 허용?"}

  Decide -- "예 · 저비용 고속 경로 (N >= 2)" --> E1["1. Draining 표시 및 OutboundPool에서 분리"]
  E1 --> E2["2. 기존 TCP / UDP 연결 자연 종료 대기 (최대 DrainTimeout)"]
  E2 --> E3["3. 클라우드 SwapEIP (일반 공인 IP의 EIP 변환 지원) + 상태 확인"]
  E3 -- 성공 --> E4["4. OutboundPool 재연결 및 다음 로테이션 예약"]
  E3 -- 실패 / 할당량 초과 --> F1

  Decide -- "아니오 · 무중단 폴백 경로 (N = 1 / recreate-vm)" --> F1["1. Surge+1 대체 VM 선생성 (기존 노드 Region & Priority 상속)"]
  F1 --> F2["2. 신규 VM sing-box 준비 확인 후 OutboundPool 연결"]
  F2 -- 실패 --> F3["실패 VM 정리 및 기존 노드 유지 (안전 롤백)"]
  F2 -- 성공 --> F4["3. 기존 노드 TCP / UDP 드레인 후 완전 삭제"]
```

- **3가지 핫스왑 로테이션 모드 (사이드바 → **프로토콜 정책**에서 실시간 전환)**:
  - `auto` (**적응형 하이브리드, 권장**): `활성 노드 ≥ 2`일 때 **드레인 + EIP 핫스왑**(이중 VM 비용 없음, 2~5초 전환)을 사용하며, `활성 노드 = 1`이거나 EIP 교체 실패 시 자동으로 **Make-Before-Break (`Surge+1`)**로 승격하여 무중단을 보장합니다.
  - `swap-eip` (**EIP 교체 우선**): 최저 비용 IP 로테이션 모드이며, `활성 노드 = 1`이거나 EIP 교체·준비 확인 오류 시 자동으로 Make-Before-Break로 승격/폴백하여 단일 노드 중단을 방지합니다.
  - `recreate-vm` (**항상 VM 재생성**): 매 주기마다 새 호스트를 생성하고 기존 호스트를 삭제합니다.
- **연결 연속성 보호 장치**:
  1. **완전한 TCP + UDP 그레이스풀 드레인 & 단일 노드 수동 교체 보호**: HTTP / HTTPS / SOCKS5 TCP, SOCKS5 UDP, TUN TCP/UDP 세션을 모두 `ActiveConns`로 추적하여 드레인 중 기존 단기 연결이 자연 종료될 때까지 대기합니다. 수동 **IP 교체 / 차단 로테이션**도 활성 노드가 1대뿐일 때는 자동으로 `Surge+1` Make-Before-Break를 사용하며, 다중 노드에서는 드레인 후 EIP를 교체합니다.
  2. **준비 확인 후 라우팅 편입(Readiness Gate)**: 신규 VM과 EIP 교체 후 새 IP는 TCP 포트 준비 확인을 통과한 뒤에만 `OutboundPool`에 노출되므로 미준비 `StatusChecking` 노드로 트래픽이 유입되지 않습니다.
  3. **TCP 지연 핸드셰이크 검증 및 UDP 페일오버**: `dialTCPWithFailover`가 반환 전에 `sing-box`/`smux` 지연 핸드셰이크를 즉시 플러시해 장애 노드를 정확히 감지하고 다른 노드로 자동 재시도하며, SOCKS5 UDP와 TUN UDP 역시 페일오버 재시도 및 만료 세션 자동 정리를 지원합니다.
  4. **리전 고정 및 Priority 슬롯 상속 + Reconciler / Reaper 보호**: 노드는 **「노드 추가」** 또는 `POST /api/v1/nodes`에서 대상 리전과 클라우드 계정을 직접 지정하여 추가하며, 개별 삭제 시 **「제거 및 축소 (-1, `DELETE /api/v1/nodes/{id}?shrink=true`)」** 또는 **「동일 리전 재구축 (`?shrink=false`)」**을 선택할 수 있습니다. 예약 로테이션·장애 자동 복구·수동 교체 시 대체 VM이 기존 노드의 `Region`과 `Priority`를 그대로 상속하며, `Reconciler`는 임시 `Surge` 및 `Swapping` 노드를 인식해 오스케일링을 방지하고 `Reaper`는 `Draining` 노드를 오삭제로부터 보호합니다.

---

## 주요 기능

### 멀티클라우드 오케스트레이션 (Pure-Go OpenAPI, 무거운 SDK 없음)
- **지원 클라우드 프로바이더**:
  - **AWS EC2** (SigV4, `STS GetCallerIdentity` 검증, Ubuntu 22.04 AMI 자동 해석, Spot `DryRun` 사전 검사 + 실시간 USD 단가, VPC EIP 핫스왑, 자동 `/32` 보안 그룹)
  - **Tencent Cloud CVM** (TC3-HMAC-SHA256, 실시간 잔액 조회, Zone / 최저가 인스턴스 / Ubuntu 이미지 / VPC / Subnet / SG 자동 해석, Spot `DryRun` 및 할당량 점검, EIP 핫스왑)
  - **Alibaba Cloud ECS** (RPC v1.0, 잔액 조회, Spot 재고 및 ¥100 기준 사전 검사, 클라우드 네이티브 `AutoReleaseTime`, EIP 핫스왑)
- **리전 자동 조회 및 무료 Spot 사전 검사**:
  - AK/SK로 사용 가능한 리전을 원클릭 조회하고 태그로 선택할 수 있습니다.
  - **Spot 인스턴스 우선**을 켜면 무료 사전 검사가 자동 실행되어 실제 할당량, 잔액, 재고를 미리 확인합니다.
- **SSH 없는 `cloud-init` 부트스트랩**: 커널 튜닝(`sysctl`), 멀티 미러 폴백 `sing-box` 설치, 임시 자격 증명/TLS 인증서 구성, systemd 서비스 및 TTL 자동 삭제 워치독을 자동 배포합니다.

### 혼합 프록시 게이트웨이 & 투명 TUN
- **단일 포트 혼합 게이트웨이 (TCP + UDP)**: 하나의 사용자 지정 `Host:Port`(`127.0.0.1` 또는 `0.0.0.0`)에서 `HTTP`, `HTTPS CONNECT`, `SOCKS5 TCP CONNECT`, `SOCKS5 UDP ASSOCIATE`(RFC 1928)를 자동 감지하며 **무중단 핫 리바인드**를 지원합니다.
- **프록시 사용자 이름 기반 연결별 라우팅 지시어**:

| 프록시 URI 예시 | 라우팅 모드 | 권장 용도 |
| --- | --- | --- |
| `http://rr:<token>@127.0.0.1:1080` | **라운드 로빈** | 새 연결마다 출구 IP 순환 (Nuclei, ffuf, 크롤러) |
| `socks5://hash:<token>@127.0.0.1:1080` | **대상 IP 일관성 해시** | 대상 IP별 단일 출구 노드 고정 (Nmap, Naabu, UDP 스캔) |
| `http://sticky-burp:<token>@127.0.0.1:1080` | **스티키 세션 (15분)** | 쿠키 및 인증 세션 유지 (Burp Suite, 브라우저 수동 테스트) |
| `socks5://priority:<token>@127.0.0.1:1080` | **드래그 우선순위** | 최상위 노드를 80% 한도까지 우선 사용 후 다음 노드로 분산 |
| `socks5://latency:<token>@127.0.0.1:1080` | **최저 지연 시간** | 지연에 민감한 대화형 작업 |
| `socks5://region-tokyo:<token>@127.0.0.1:1080` | **리전 / 프로바이더 필터** | 지정한 리전 또는 클라우드 노드로만 트래픽 라우팅 |
| `socks5://node-<name>:<token>@127.0.0.1:1080` | **단일 노드 고정** | 특정 클라우드 인스턴스로 트래픽 고정 |

- **인메모리 `sing-box` 백본**: **Shadowsocks-2022**, **VLESS + TLS**, **Trojan + TLS**, **Hysteria2** 지원 및 **`sing-mux` (`smux`)** · **UDP-over-TCP (UoT)** · **프로토콜 인식 헬스 프로브**(Hysteria2 QUIC 터널 프로브 + TCP 주기적 딥 터널 검증) · **슬라이딩 윈도우 자동 차단 감지 교체**(60초 오류율 급증 시 자동 EIP 핫스왑) 내장.
- **Clash 호환 투명 TUN**: `sing-tun` + gVisor 유저스페이스 TCP/IP 스택으로 지정 CIDR만 라우팅하고 물리 NIC를 자동 감지해 Clash TUN을 우회하며 원클릭 관리자 권한 상승(macOS `osascript` / Linux `pkexec` / Windows UAC)을 지원합니다.

### 보안, 감사 및 과금 보호
- **콘솔 시작 비밀번호 및 전체 엔드포인트 인증**: CLI와 Tauri 데스크톱이 동일한 Go 인증 코어를 공유합니다. 기본값으로 실행 시마다 16자리 랜덤 비밀번호(`XXXX-XXXX-XXXX-XXXX`)를 `<dataDir>/ui_password.txt`(권한 `0600`, macOS 트레이 원클릭 복사 지원)에 생성하며, 콘솔에서 고정 비밀번호 전환(솔트 `scrypt` 해시 저장 및 평문 파일 자동 삭제), IP별 5회 실패 잠금, API / WebSocket / CSV 전체 인증 및 백엔드 CLI 복구(`--set-ui-password` / `--reset-ui-password` / `PHANTOMRELAY_UI_PASSWORD`)를 지원합니다.
- **멀티 출구 듀얼스택 선언적 SG 동기화**: `tcp4` / `tcp6`를 엄격히 분리해 국내 직결 IPv4, 해외 프록시 IPv4, 로컬 IPv6를 독립 감지하며, Alibaba Cloud(자동 `phantomrelay-auto-sg` 지원)·Tencent Cloud·AWS 보안 그룹의 관리 규칙을 선언적으로 정렬 및 만료 규칙 자동 정리(사용자 기존 규칙 미침범). 선택적 IPv6 `/64` 동기화, 추가 CIDR 및 원클릭 즉시 동기화를 제공합니다.
- **로컬 AES-256-GCM 금고**: 모든 클라우드 AK/SK는 로컬 마스터 키로 암호화되어 `~/.phantomrelay/phantomrelay.db`에 저장됩니다.
- **실시간 트래픽 감사 & 출구 IP 이력**:
  - **실시간 트래픽**: 연결 메타데이터, TLS SNI, HTTP 요청, 지연 시간을 디스크 저장 없이 실시간 캡처합니다.
  - **출구 IP 이력**: SQLite에 사용된 모든 출구 IP를 기록하며 키워드/프로바이더/리전/상태/기간(1h, 오늘, 24h, 7d) 필터 및 중복 제거 일괄 복사를 지원합니다.
- **3중 고아 인스턴스 및 유휴 EIP 과금 방지**:
  1. 클라우드 `expire-at` 태그(리스 연장 시 동기 갱신) / `AutoReleaseTime` + VM 내부 **활성 연결 감지 워치독** + 생성 실패 시 즉시 트랜잭션 롤백 파기;
  2. 백그라운드 **Reaper**가 고아/만료 인스턴스 및 미연결 태그 EIP를 자동 정리하며, 수동 **인스턴스 점검** / **긴급 삭제** 시 비활성 계정의 잔류 리소스까지 빈틈없이 청소;
  3. **예산 초과 하드 가드**(경고만 / 자동 확장 차단 / 전체 자동 파기) + **macOS 종료 시 실행 중 클라우드 VM 확인 다이얼로그** + 재시작 자동 복구.
- **과금 통계 및 멀티클라우드 공식 청구 동기화 (실시간 단가 + 공식 대조)**:
  - **노드 생성 시 클라우드 실시간 단가 자동 반영**: Alibaba Cloud ECS `DescribePrice`, Tencent Cloud CVM `InquiryPriceRunInstances`(컴퓨팅 + GB당 트래픽 단가), AWS EC2 `DescribeSpotPriceHistory`를 자동 조회하여 `LIVE` 배지로 기록(조회 실패 시 계정 설정 추정치로 자동 폴백).
  - **클라우드 공식 청구서 및 잔액 온디맨드 동기화**: **Alibaba Cloud BSS**(`QueryAccountBalance` / `QueryAccountBill`), **Tencent Cloud Billing**(`DescribeAccountBalance` / `DescribeBillSummaryByProduct`), **AWS Cost Explorer**(`GetCostAndUsage`, 수동 트리거 전용으로 불필요한 API 과금 방지)에서 실시간 잔액과 당월 공식 청구액을 동기화합니다.
  - **예산 알림 & CSV 내보내기**: 실시간 시간당 소진율, 7/14/30일 컴퓨팅+트래픽 추이 차트, 일/월 예산 초과 경고, 프로바이더별 집계, CSV 원장 내보내기를 제공합니다.
- **데스크톱 UX 및 다국어 지원**: Tauri v2 네이티브 앱, macOS 통합 타이틀바, **10페이지 플랫 사이드바**, **트레이 백그라운드 상주**, 시스템 연동 다크/라이트 테마, **5개 언어(`English` / `简体中文` / `繁體中文` / `日本語` / `한국어`)** 지원.

---

## 클라우드 IAM 권한 권장 사항

최소 권한 서브 계정(IAM / CAM / RAM) 사용을 권장합니다:

| 클라우드 | 권장 정책 / 권한 | 비고 |
| --- | --- | --- |
| **AWS EC2** | `AmazonEC2FullAccess` (공식 청구 동기화 시 `ce:GetCostAndUsage` 추가) | `sts:GetCallerIdentity`는 모든 IAM 사용자에게 기본 허용됩니다. Ubuntu 22.04 AMI, 기본 VPC/Subnet, `phantomrelay-auto-sg`를 자동 해석합니다. |
| **Tencent Cloud** | `QcloudCVMFullAccess` + `QcloudVPCFullAccess` + `QcloudFinanceBillReadOnlyAccess` (종량제 생성/잔액 조회 시 `finance:trade`) | Zone, 최저가 모델, Ubuntu 22.04 이미지, Subnet, `phantomrelay-auto-sg`를 자동 해석합니다. |
| **Alibaba Cloud** | `AliyunECSFullAccess` + `AliyunVPCFullAccess` + `AliyunBSSReadOnlyAccess` (잔액/청구 조회용) | 종량제/Spot ECS 생성에는 일반적으로 잔액 ≥ ¥100 CNY가 필요합니다. |

---

## 빠른 시작

### 사전 요구 사항
- **Go** `1.21+`
- **Node.js** `20+` 및 `npm`
- **Rust** (`cargo` — Tauri 데스크톱 앱 빌드 시에만 필요)

### 방법 1: 단일 바이너리 실행 (Web UI 내장)

```bash
# 프론트엔드 + CGO 없는 단일 바이너리 빌드
make build

# 실행 (Web UI: http://127.0.0.1:8080, 혼합 프록시: 127.0.0.1:1080)
./bin/phantomrelay

# 포트, 데이터 디렉터리 지정 또는 헤드리스 모드 실행
./bin/phantomrelay --ui 127.0.0.1:8080 --gateway 0.0.0.0:1080 --data ~/.phantomrelay --no-browser

# TUN 투명 프록시 활성화 (root / 관리자 권한 필요)
sudo ./bin/phantomrelay --tun
```

### 방법 2: macOS 네이티브 데스크톱 앱 (`.app` / `.dmg`)

```bash
# React UI, Go 코어 Sidecar, Tauri v2 바이너리 빌드 및 서명된 dist/PhantomRelay.app 생성
make macos-app

# 데스크톱 앱 실행
open dist/PhantomRelay.app
```

### 크로스 플랫폼 빌드

```bash
# macOS / Linux / Windows (amd64 & arm64)용 Go 코어 일괄 크로스 컴파일
make build-all
# 출력 경로: dist/binaries/phantomrelay-core-*
```

멀티 플랫폼 데스크톱 설치 파일(`.dmg`, `.msi`, `.AppImage`, `.deb`)은 [`.github/workflows/build-desktop.yml`](./.github/workflows/build-desktop.yml)에서 자동화되어 있으며 태그 푸시(`git tag v0.1.0 && git push --tags`) 또는 수동 실행으로 빌드할 수 있습니다.

---

## 사용 예시

```bash
# 1. HTTP 프록시: 요청마다 출구 IP 로테이션
curl -x http://rr:<GATEWAY_TOKEN>@127.0.0.1:1080 https://myip.ipip.net/s

# 2. SOCKS5 프록시: 대상 IP 일관성 해시
curl --socks5-hostname hash:<GATEWAY_TOKEN>@127.0.0.1:1080 https://myip.ipip.net/s

# 3. Nuclei 요청별 IP 로테이션 스캔
nuclei -l targets.txt -proxy http://rr:<GATEWAY_TOKEN>@127.0.0.1:1080

# 4. Docker / OrbStack 컨테이너에서 호스트 게이트웨이 사용 (먼저 0.0.0.0:1080 바인딩)
docker run --rm -e HTTP_PROXY="http://host.docker.internal:1080" \
  -e HTTPS_PROXY="http://host.docker.internal:1080" \
  curlimages/curl -s https://myip.ipip.net/s

# 5. 헤드리스 CLI / REST API 자동화 (리전 지정 추가, 제거 및 축소, 목록 조회, 긴급 삭제)
curl -X POST http://127.0.0.1:8080/api/v1/nodes -d '{"region":"ap-guangzhou","count":4}'
curl -X POST http://127.0.0.1:8080/api/v1/nodes -d '{"region":"ap-shanghai","count":1}'
curl http://127.0.0.1:8080/api/v1/nodes
curl -X DELETE "http://127.0.0.1:8080/api/v1/nodes/<NODE_ID>?shrink=true"
curl -X POST http://127.0.0.1:8080/api/v1/pool/emergency-destroy

# 6. 유닛 및 통합 테스트 실행
make test
```

> **게이트웨이 토큰 인증**이 꺼져 있는 경우(`127.0.0.1` 기본값) `<GATEWAY_TOKEN>`을 생략할 수 있습니다. `0.0.0.0`에 바인딩할 때는 반드시 **프로토콜 정책**에서 토큰 인증을 활성화하세요.

---

## 기술 스택

- **코어 엔진**: Go (`sing-box`, `sing-tun` + `gVisor`, `chi`, `gorilla/websocket`, `modernc.org/sqlite`)
- **데스크톱 셸**: Tauri v2 (Rust)
- **프론트엔드**: React 19, TypeScript, Vite 6, Tailwind CSS v4, Radix UI, Framer Motion (`motion/react`), Lucide Icons, `dnd-kit`, Zustand

---

## 라이선스

[MIT License](./LICENSE)로 배포됩니다.

## 면책 조항

> **PhantomRelay는 명시적인 서면 허가를 받은 레드팀 훈련, 모의 침투 테스트 및 합법적 네트워크 연구 목적으로만 사용해야 합니다.**
> 사용자는 관련 법령, 인가된 테스트 범위 및 각 클라우드 제공업체의 이용약관을 준수할 전적인 책임이 있으며, 개발자는 오용이나 의도치 않은 클라우드 과금에 대해 어떠한 책임도 지지 않습니다.
