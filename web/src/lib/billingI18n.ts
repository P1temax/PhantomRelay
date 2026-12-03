import type { ResolvedLanguage } from './i18n'

export interface BillingMessages {
  title: string
  subtitle: string
  syncTooltip: string
  syncing: string
  syncBtn: string
  refresh: string
  clearHistory: string
  budgetAlert: (today: string, dailyCap: string, month: string, monthlyCap: string) => string
  burnRate: string
  running: string
  estDay: string
  todaySpend: string
  dailyLimit: string
  noDailyCap: string
  monthSpend: string
  monthlyLimit: string
  estMonth: string
  allTimeTotal: string
  compute: string
  traffic: string
  trendTitle: (days: number) => string
  trendSubtitle: string
  byProvider: string
  noRecords: string
  nodes: string
  active: string
  officialTitle: string
  officialSubtitle: string
  officialHint: string
  officialEmpty: string
  balance: string
  officialMtd: string
  dailyBudgetLabel: string
  monthlyBudgetLabel: string
  trafficRateLabel: string
  saveBudget: string
  ledgerTitle: string
  filterAll: string
  filterRunning: string
  filterFinished: string
  colNodeIp: string
  colProviderRegion: string
  colStatus: string
  colStarted: string
  colDuration: string
  colTraffic: string
  colCompute: string
  colTrafficCost: string
  colTotal: string
  emptyLedger: string
  liveBadge: string
  statusRunning: string
  statusFinished: string
  toastBudgetUpdated: string
  toastHistoryCleared: string
  toastCloudSynced: string
}

const billingDict: Record<ResolvedLanguage, BillingMessages> = {
  zh: {
    title: '计费统计与成本账单',
    subtitle: '实时汇总多云实例算力费用与代理流量费用（CNY），支持预算告警与 CSV 导出',
    syncTooltip: '拉取阿里云 BSS、腾讯云 Billing 与 AWS Cost Explorer 官方账单及余额（按需触发，不自动轮询）',
    syncing: '同步中...',
    syncBtn: '同步云端账单',
    refresh: '刷新',
    clearHistory: '清理历史',
    budgetAlert: (t, d, m, ml) => `费用已超出预算阈值！今日已消费 ${t}（日预算 ${d}），本月已消费 ${m}（月预算 ${ml}）。`,
    burnRate: '当前实时费率',
    running: '运行中节点',
    estDay: '预计日耗',
    todaySpend: '今日累计消费',
    dailyLimit: '日预算',
    noDailyCap: '未设置日预算上限',
    monthSpend: '本月累计消费',
    monthlyLimit: '月预算',
    estMonth: '预计月耗',
    allTimeTotal: '历史总计（算力 + 流量）',
    compute: '算力',
    traffic: '流量',
    trendTitle: (days) => `近 ${days} 天消费趋势`,
    trendSubtitle: '按日分摊计算算力与代理转发流量成本',
    byProvider: '按云厂商汇总',
    noRecords: '暂无计费记录',
    nodes: '实例',
    active: '运行中',
    officialTitle: '云厂商官方账单与账户余额',
    officialSubtitle: '对接阿里云 BSS / 腾讯云 Billing / AWS Cost Explorer；节点创建时已自动拉取云端实时单价',
    officialHint: '点击右上角「同步云端账单」按需刷新',
    officialEmpty: '尚未同步云厂商官方账单。配置并启用阿里云 / 腾讯云 / AWS 账号后，点击「同步云端账单」即可拉取实时余额与本月官方出账。',
    balance: '可用余额',
    officialMtd: '本月官方账单',
    dailyBudgetLabel: '日预算告警阈值 (CNY, 0=不限)',
    monthlyBudgetLabel: '月预算告警阈值 (CNY, 0=不限)',
    trafficRateLabel: '云流量单价 (CNY/GB)',
    saveBudget: '保存计费配置',
    ledgerTitle: '节点计费明细账单',
    filterAll: '全部',
    filterRunning: '计费中',
    filterFinished: '已结算',
    colNodeIp: '节点 / 出口 IP',
    colProviderRegion: '云厂商 / 地域',
    colStatus: '状态',
    colStarted: '开始时间',
    colDuration: '运行时长',
    colTraffic: '流量 (Tx/Rx)',
    colCompute: '算力费',
    colTrafficCost: '流量费',
    colTotal: '总计 (CNY)',
    emptyLedger: '暂无匹配的计费账单记录',
    liveBadge: '云端实价',
    statusRunning: '计费中',
    statusFinished: '已结算',
    toastBudgetUpdated: '计费预算与单价已更新',
    toastHistoryCleared: '已清空历史计费账单',
    toastCloudSynced: '已同步云厂商官方账单与账户余额',
  },
  'zh-TW': {
    title: '計費統計與成本帳單',
    subtitle: '即時彙總多雲執行個體算力費用與代理流量費用（CNY），支援預算告警與 CSV 匯出',
    syncTooltip: '拉取阿里雲 BSS、騰訊雲 Billing 與 AWS Cost Explorer 官方帳單及餘額（依需求觸發，不自動輪詢）',
    syncing: '同步中...',
    syncBtn: '同步雲端帳單',
    refresh: '重新整理',
    clearHistory: '清理歷史',
    budgetAlert: (t, d, m, ml) => `費用已超出預算門檻！今日已消費 ${t}（日預算 ${d}），本月已消費 ${m}（月預算 ${ml}）。`,
    burnRate: '目前即時費率',
    running: '執行中節點',
    estDay: '預計日耗',
    todaySpend: '今日累計消費',
    dailyLimit: '日預算',
    noDailyCap: '未設定日預算上限',
    monthSpend: '本月累計消費',
    monthlyLimit: '月預算',
    estMonth: '預計月耗',
    allTimeTotal: '歷史總計（算力 + 流量）',
    compute: '算力',
    traffic: '流量',
    trendTitle: (days) => `近 ${days} 天消費趨勢`,
    trendSubtitle: '依日分攤計算算力與代理轉發流量成本',
    byProvider: '依雲廠商彙總',
    noRecords: '暫無計費記錄',
    nodes: '執行個體',
    active: '執行中',
    officialTitle: '雲廠商官方帳單與帳戶餘額',
    officialSubtitle: '對接阿里雲 BSS / 騰訊雲 Billing / AWS Cost Explorer；節點建立時已自動拉取雲端即時單價',
    officialHint: '點擊右上角「同步雲端帳單」依需求重新整理',
    officialEmpty: '尚未同步雲廠商官方帳單。設定並啟用阿里雲 / 騰訊雲 / AWS 帳號後，點擊「同步雲端帳單」即可拉取即時餘額與本月官方出帳。',
    balance: '可用餘額',
    officialMtd: '本月官方帳單',
    dailyBudgetLabel: '日預算告警門檻 (CNY, 0=不限)',
    monthlyBudgetLabel: '月預算告警門檻 (CNY, 0=不限)',
    trafficRateLabel: '雲流量單價 (CNY/GB)',
    saveBudget: '儲存計費設定',
    ledgerTitle: '節點計費明細帳單',
    filterAll: '全部',
    filterRunning: '計費中',
    filterFinished: '已結算',
    colNodeIp: '節點 / 出口 IP',
    colProviderRegion: '雲廠商 / 地域',
    colStatus: '狀態',
    colStarted: '開始時間',
    colDuration: '執行時長',
    colTraffic: '流量 (Tx/Rx)',
    colCompute: '算力費',
    colTrafficCost: '流量費',
    colTotal: '總計 (CNY)',
    emptyLedger: '暫無符合的計費帳單記錄',
    liveBadge: '雲端實價',
    statusRunning: '計費中',
    statusFinished: '已結算',
    toastBudgetUpdated: '計費預算與單價已更新',
    toastHistoryCleared: '已清空歷史計費帳單',
    toastCloudSynced: '已同步雲廠商官方帳單與帳戶餘額',
  },
  en: {
    title: 'Billing & Cost Ledger',
    subtitle: 'Real-time multi-cloud compute & proxy egress cost tracking (CNY) with budgets & CSV export',
    syncTooltip: 'Fetch official bills & balances from Aliyun BSS, Tencent Billing, and AWS Cost Explorer (on-demand)',
    syncing: 'Syncing...',
    syncBtn: 'Sync Cloud Bills',
    refresh: 'Refresh',
    clearHistory: 'Clear History',
    budgetAlert: (t, d, m, ml) => `Budget threshold exceeded! Today: ${t} (limit ${d}), Month: ${m} (limit ${ml}).`,
    burnRate: 'Current Burn Rate',
    running: 'Running',
    estDay: 'Est/day',
    todaySpend: "Today's Spend",
    dailyLimit: 'Daily Limit',
    noDailyCap: 'No daily budget cap',
    monthSpend: 'Month-to-Date',
    monthlyLimit: 'Monthly Limit',
    estMonth: 'Est/mo',
    allTimeTotal: 'All-Time Total',
    compute: 'Compute',
    traffic: 'Traffic',
    trendTitle: (days) => `Last ${days} Days Cost Trend`,
    trendSubtitle: 'Daily compute & traffic cost attribution',
    byProvider: 'By Cloud Provider',
    noRecords: 'No billing records yet',
    nodes: 'Nodes',
    active: 'active',
    officialTitle: 'Cloud Official Bills & Account Balances',
    officialSubtitle: 'Synced from Aliyun BSS / Tencent Billing / AWS Cost Explorer; live instance prices auto-quoted on creation',
    officialHint: 'Click "Sync Cloud Bills" to refresh on demand',
    officialEmpty: 'No cloud official bills synced yet. Configure an Aliyun / Tencent / AWS account and click "Sync Cloud Bills".',
    balance: 'Balance',
    officialMtd: 'Official MTD Bill',
    dailyBudgetLabel: 'Daily Budget Cap (CNY, 0=none)',
    monthlyBudgetLabel: 'Monthly Budget Cap (CNY, 0=none)',
    trafficRateLabel: 'Cloud Traffic Rate (CNY/GB)',
    saveBudget: 'Save Budget',
    ledgerTitle: 'Node Billing Ledger',
    filterAll: 'All',
    filterRunning: 'Running',
    filterFinished: 'Finished',
    colNodeIp: 'Node / IP',
    colProviderRegion: 'Provider / Region',
    colStatus: 'Status',
    colStarted: 'Started',
    colDuration: 'Duration',
    colTraffic: 'Traffic',
    colCompute: 'Compute',
    colTrafficCost: 'Traffic',
    colTotal: 'Total',
    emptyLedger: 'No matching billing records',
    liveBadge: 'LIVE',
    statusRunning: 'Running',
    statusFinished: 'Finished',
    toastBudgetUpdated: 'Billing budget updated',
    toastHistoryCleared: 'Historical billing records cleared',
    toastCloudSynced: 'Cloud official bills & balances synced',
  },
  ja: {
    title: '課金統計・コスト台帳',
    subtitle: 'マルチクラウドの計算費・通信費（CNY）をリアルタイム集計。予算アラートと CSV 出力対応',
    syncTooltip: 'Alibaba Cloud BSS / Tencent Billing / AWS Cost Explorer から公式請求と残高をオンデマンド同期',
    syncing: '同期中...',
    syncBtn: 'クラウド請求同期',
    refresh: '更新',
    clearHistory: '履歴削除',
    budgetAlert: (t, d, m, ml) => `予算上限を超過しました！本日: ${t}（日次上限 ${d}）、今月: ${m}（月次上限 ${ml}）。`,
    burnRate: '現在の時間単価',
    running: '稼働ノード',
    estDay: '日次予測',
    todaySpend: '本日の消費額',
    dailyLimit: '日次予算',
    noDailyCap: '日次上限未設定',
    monthSpend: '今月の累計',
    monthlyLimit: '月次予算',
    estMonth: '月次予測',
    allTimeTotal: '累計合計（計算 + 通信）',
    compute: '計算費',
    traffic: '通信費',
    trendTitle: (days) => `直近 ${days} 日間のコスト推移`,
    trendSubtitle: '日別の計算費とプロキシ通信費の按分集計',
    byProvider: 'クラウド別集計',
    noRecords: '課金記録はまだありません',
    nodes: 'ノード',
    active: '稼働中',
    officialTitle: 'クラウド公式請求と口座残高',
    officialSubtitle: 'Alibaba Cloud BSS / Tencent Billing / AWS Cost Explorer 連携。作成時に実時間単価を自動取得',
    officialHint: '右上の「クラウド請求同期」で手動更新',
    officialEmpty: '公式請求はまだ同期されていません。クラウド口座を有効化し「クラウド請求同期」をクリックしてください。',
    balance: '利用可能残高',
    officialMtd: '当月公式請求',
    dailyBudgetLabel: '日次予算アラート (CNY, 0=無制限)',
    monthlyBudgetLabel: '月次予算アラート (CNY, 0=無制限)',
    trafficRateLabel: 'クラウド通信単価 (CNY/GB)',
    saveBudget: '予算設定を保存',
    ledgerTitle: 'ノード課金明細',
    filterAll: 'すべて',
    filterRunning: '課金中',
    filterFinished: '確定済',
    colNodeIp: 'ノード / 出口 IP',
    colProviderRegion: 'クラウド / リージョン',
    colStatus: '状態',
    colStarted: '開始時刻',
    colDuration: '稼働時間',
    colTraffic: '通信量 (Tx/Rx)',
    colCompute: '計算費',
    colTrafficCost: '通信費',
    colTotal: '合計 (CNY)',
    emptyLedger: '一致する課金明細がありません',
    liveBadge: '実時間単価',
    statusRunning: '課金中',
    statusFinished: '確定済',
    toastBudgetUpdated: '課金予算と単価を更新しました',
    toastHistoryCleared: '過去の課金履歴をクリアしました',
    toastCloudSynced: 'クラウド公式請求と残高を同期しました',
  },
  ko: {
    title: '과금 통계 및 비용 원장',
    subtitle: '멀티클라우드 컴퓨팅 및 프록시 트래픽 비용(CNY) 실시간 집계 · 예산 알림 및 CSV 내보내기',
    syncTooltip: 'Alibaba Cloud BSS / Tencent Billing / AWS Cost Explorer에서 공식 청구서 및 잔액 온디맨드 동기화',
    syncing: '동기화 중...',
    syncBtn: '클라우드 청구 동기화',
    refresh: '새로고침',
    clearHistory: '기록 정리',
    budgetAlert: (t, d, m, ml) => `예산 한도를 초과했습니다! 오늘: ${t} (일 한도 ${d}), 이번 달: ${m} (월 한도 ${ml}).`,
    burnRate: '현재 시간당 비용',
    running: '실행 중 노드',
    estDay: '일 예상',
    todaySpend: '오늘 누적 비용',
    dailyLimit: '일 예산',
    noDailyCap: '일 예산 미설정',
    monthSpend: '이번 달 누적',
    monthlyLimit: '월 예산',
    estMonth: '월 예상',
    allTimeTotal: '전체 누적 (컴퓨팅 + 트래픽)',
    compute: '컴퓨팅',
    traffic: '트래픽',
    trendTitle: (days) => `최근 ${days}일 비용 추이`,
    trendSubtitle: '일별 컴퓨팅 및 프록시 트래픽 비용 분배',
    byProvider: '클라우드별 집계',
    noRecords: '과금 기록이 없습니다',
    nodes: '노드',
    active: '실행 중',
    officialTitle: '클라우드 공식 청구서 및 계정 잔액',
    officialSubtitle: 'Alibaba Cloud BSS / Tencent Billing / AWS Cost Explorer 연동 · 생성 시 실시간 단가 자동 반영',
    officialHint: '우측 상단 "클라우드 청구 동기화"로 수동 갱신',
    officialEmpty: '동기화된 공식 청구서가 없습니다. 클라우드 계정을 활성화한 뒤 "클라우드 청구 동기화"를 클릭하세요.',
    balance: '가용 잔액',
    officialMtd: '당월 공식 청구',
    dailyBudgetLabel: '일 예산 경고 한도 (CNY, 0=무제한)',
    monthlyBudgetLabel: '월 예산 경고 한도 (CNY, 0=무제한)',
    trafficRateLabel: '클라우드 트래픽 단가 (CNY/GB)',
    saveBudget: '예산 설정 저장',
    ledgerTitle: '노드 과금 상세 원장',
    filterAll: '전체',
    filterRunning: '과금 중',
    filterFinished: '정산 완료',
    colNodeIp: '노드 / 출구 IP',
    colProviderRegion: '클라우드 / 리전',
    colStatus: '상태',
    colStarted: '시작 시각',
    colDuration: '가동 시간',
    colTraffic: '트래픽 (Tx/Rx)',
    colCompute: '컴퓨팅',
    colTrafficCost: '트래픽',
    colTotal: '합계 (CNY)',
    emptyLedger: '일치하는 과금 기록이 없습니다',
    liveBadge: '실시간 단가',
    statusRunning: '과금 중',
    statusFinished: '정산 완료',
    toastBudgetUpdated: '과금 예산 및 단가가 업데이트되었습니다',
    toastHistoryCleared: '과거 과금 기록이 삭제되었습니다',
    toastCloudSynced: '클라우드 공식 청구서와 잔액을 동기화했습니다',
  },
}

export function getBillingMessages(lang: ResolvedLanguage): BillingMessages {
  return billingDict[lang] || billingDict.en
}
