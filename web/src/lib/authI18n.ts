import type { ResolvedLanguage } from './i18n'

export interface AuthMessages {
  title: string
  subtitle: string
  passwordLabel: string
  passwordPlaceholder: string
  unlockBtn: string
  unlockingBtn: string
  lockConsoleTitle: string
  lockedToast: string
  modeEphemeral: string
  modeFixed: string
  modeOverride: string
  fileHintTitle: string
  trayHint: string
  fixedRecoveryHint: string
  overrideHint: string
  settingsTitle: string
  settingsDesc: string
  currentPasswordLabel: string
  newPasswordLabel: string
  confirmPasswordLabel: string
  generateBtn: string
  saveFixedBtn: string
  switchRandomBtn: string
  savingBtn: string
  mismatchErr: string
  tooShortErr: string
  emptyCurrentErr: string
  fixedSavedToast: string
  switchedRandomToast: string
  newRandomBanner: string
  copyPasswordBtn: string
  passwordCopiedToast: string
  recoveryTitle: string
  recoveryDesc: string
  overrideLockedNote: string
}

const zh: AuthMessages = {
  title: '控制台已锁定',
  subtitle: '请输入 PhantomRelay 启动密码或固定访问密码以继续操作',
  passwordLabel: '控制台密码',
  passwordPlaceholder: '输入启动密码 (如 XXXX-XXXX-XXXX-XXXX) 或固定密码',
  unlockBtn: '解锁控制台',
  unlockingBtn: '验证中...',
  lockConsoleTitle: '锁定控制台',
  lockedToast: '控制台已锁定',
  modeEphemeral: '每次启动随机密码',
  modeFixed: '固定访问密码',
  modeOverride: '启动参数/环境变量锁定',
  fileHintTitle: '本次启动密码已写入数据目录',
  trayHint: 'macOS 桌面端也可右键点击顶部状态栏图标 →「复制启动密码」',
  fixedRecoveryHint: '忘记密码？可在终端执行：phantomrelay --set-ui-password <新密码> 或 --reset-ui-password',
  overrideHint: '当前由 --ui-password 或 PHANTOMRELAY_UI_PASSWORD 环境变量指定密码',
  settingsTitle: '控制台访问密码（防未授权访问）',
  settingsDesc: '默认每次启动自动生成 16 位随机密码写入数据目录 ui_password.txt；也可改为固定密码（仅存加盐 scrypt 哈希）',
  currentPasswordLabel: '当前密码',
  newPasswordLabel: '新固定密码（至少 6 位）',
  confirmPasswordLabel: '确认新密码',
  generateBtn: '随机生成',
  saveFixedBtn: '设为固定密码',
  switchRandomBtn: '切回每次启动随机密码',
  savingBtn: '保存中...',
  mismatchErr: '两次输入的新密码不一致',
  tooShortErr: '新密码长度至少需要 6 位',
  emptyCurrentErr: '请先输入当前密码进行验证',
  fixedSavedToast: '已更新为固定访问密码，明文启动密码文件已自动清理',
  switchedRandomToast: '已切回每次启动随机密码，并生成了新的启动密码',
  newRandomBanner: '本次新生成的启动密码（已写入数据目录 ui_password.txt）：',
  copyPasswordBtn: '复制密码',
  passwordCopiedToast: '密码已复制到剪贴板',
  recoveryTitle: '后台重置与找回入口（防忘记密码）',
  recoveryDesc: '忘记固定密码时，机主可在终端执行以下命令修改或重置（需重启生效）：',
  overrideLockedNote: '当前控制台密码由命令行 --ui-password 或环境变量 PHANTOMRELAY_UI_PASSWORD 接管，无法在界面修改。',
}

const zhTW: AuthMessages = {
  title: '主控台已鎖定',
  subtitle: '請輸入 PhantomRelay 啟動密碼或固定存取密碼以繼續操作',
  passwordLabel: '主控台密碼',
  passwordPlaceholder: '輸入啟動密碼 (如 XXXX-XXXX-XXXX-XXXX) 或固定密碼',
  unlockBtn: '解鎖主控台',
  unlockingBtn: '驗證中...',
  lockConsoleTitle: '鎖定主控台',
  lockedToast: '主控台已鎖定',
  modeEphemeral: '每次啟動隨機密碼',
  modeFixed: '固定存取密碼',
  modeOverride: '啟動參數/環境變數鎖定',
  fileHintTitle: '本次啟動密碼已寫入資料目錄',
  trayHint: 'macOS 桌面端也可右鍵點擊頂部狀態列圖示 →「複製啟動密碼」',
  fixedRecoveryHint: '忘記密碼？可在終端執行：phantomrelay --set-ui-password <新密碼> 或 --reset-ui-password',
  overrideHint: '目前由 --ui-password 或 PHANTOMRELAY_UI_PASSWORD 環境變數指定密碼',
  settingsTitle: '主控台存取密碼（防未授權存取）',
  settingsDesc: '預設每次啟動自動產生 16 位隨機密碼寫入資料目錄 ui_password.txt；也可改為固定密碼（僅存加鹽 scrypt 雜湊）',
  currentPasswordLabel: '目前密碼',
  newPasswordLabel: '新固定密碼（至少 6 位）',
  confirmPasswordLabel: '確認新密碼',
  generateBtn: '隨機產生',
  saveFixedBtn: '設為固定密碼',
  switchRandomBtn: '切回每次啟動隨機密碼',
  savingBtn: '儲存中...',
  mismatchErr: '兩次輸入的新密碼不一致',
  tooShortErr: '新密碼長度至少需要 6 位',
  emptyCurrentErr: '請先輸入目前密碼進行驗證',
  fixedSavedToast: '已更新為固定存取密碼，明文啟動密碼檔案已自動清理',
  switchedRandomToast: '已切回每次啟動隨機密碼，並產生了新的啟動密碼',
  newRandomBanner: '本次新產生的啟動密碼（已寫入資料目錄 ui_password.txt）：',
  copyPasswordBtn: '複製密碼',
  passwordCopiedToast: '密碼已複製到剪貼簿',
  recoveryTitle: '後台重設與找回入口（防忘記密碼）',
  recoveryDesc: '忘記固定密碼時，機主可在終端執行以下命令修改或重設（需重啟生效）：',
  overrideLockedNote: '目前主控台密碼由命令列 --ui-password 或環境變數 PHANTOMRELAY_UI_PASSWORD 接管，無法於介面修改。',
}

const en: AuthMessages = {
  title: 'Console Locked',
  subtitle: 'Enter the PhantomRelay startup password or your fixed console password to unlock',
  passwordLabel: 'Console Password',
  passwordPlaceholder: 'Startup password (XXXX-XXXX-XXXX-XXXX) or fixed password',
  unlockBtn: 'Unlock Console',
  unlockingBtn: 'Verifying...',
  lockConsoleTitle: 'Lock Console',
  lockedToast: 'Console locked',
  modeEphemeral: 'Random per Startup',
  modeFixed: 'Fixed Password',
  modeOverride: 'CLI / ENV Override',
  fileHintTitle: 'Startup password written to data directory',
  trayHint: 'On macOS desktop, right-click the menu bar icon → "Copy Startup Password"',
  fixedRecoveryHint: 'Forgot password? Run in terminal: phantomrelay --set-ui-password <new> or --reset-ui-password',
  overrideHint: 'Password is controlled by --ui-password flag or PHANTOMRELAY_UI_PASSWORD env var',
  settingsTitle: 'Console Access Password',
  settingsDesc: 'Generates a 16-char startup password in <dataDir>/ui_password.txt on each launch by default, or switch to a persistent fixed password (salted scrypt hash)',
  currentPasswordLabel: 'Current Password',
  newPasswordLabel: 'New Fixed Password (min 6 chars)',
  confirmPasswordLabel: 'Confirm New Password',
  generateBtn: 'Generate',
  saveFixedBtn: 'Set Fixed Password',
  switchRandomBtn: 'Switch Back to Startup Random',
  savingBtn: 'Saving...',
  mismatchErr: 'New passwords do not match',
  tooShortErr: 'Password must be at least 6 characters',
  emptyCurrentErr: 'Please enter the current password first',
  fixedSavedToast: 'Fixed password saved; plaintext startup password file removed',
  switchedRandomToast: 'Switched back to random startup password mode',
  newRandomBanner: 'Newly generated startup password (saved to ui_password.txt):',
  copyPasswordBtn: 'Copy',
  passwordCopiedToast: 'Password copied to clipboard',
  recoveryTitle: 'CLI Recovery Commands (Anti-Lockout)',
  recoveryDesc: 'If you ever forget the fixed password, run locally in terminal (restart required):',
  overrideLockedNote: 'Password is locked via --ui-password or PHANTOMRELAY_UI_PASSWORD and cannot be modified in the UI.',
}

const ja: AuthMessages = {
  title: 'コンソールはロック中',
  subtitle: 'PhantomRelay の起動パスワードまたは固定パスワードを入力してロック解除してください',
  passwordLabel: 'コンソールパスワード',
  passwordPlaceholder: '起動パスワード (XXXX-XXXX-XXXX-XXXX) または固定パスワード',
  unlockBtn: 'ロック解除',
  unlockingBtn: '確認中...',
  lockConsoleTitle: 'コンソールをロック',
  lockedToast: 'コンソールをロックしました',
  modeEphemeral: '起動毎ランダム',
  modeFixed: '固定パスワード',
  modeOverride: 'CLI / 環境変数で固定',
  fileHintTitle: '今回の起動パスワードはデータディレクトリへ出力済み',
  trayHint: 'macOS デスクトップ版はメニューバーアイコン右クリック →「起動パスワードをコピー」も利用できます',
  fixedRecoveryHint: '忘れた場合は端末で実行: phantomrelay --set-ui-password <新PW> または --reset-ui-password',
  overrideHint: '--ui-password または環境変数 PHANTOMRELAY_UI_PASSWORD で指定されています',
  settingsTitle: 'コンソール起動・アクセスパスワード',
  settingsDesc: '既定では起動ごとに 16 桁のランダムパスワードをデータディレクトリの ui_password.txt へ生成。固定パスワード（ソルト付き scrypt ハッシュ保存）へ切替可能です',
  currentPasswordLabel: '現在のパスワード',
  newPasswordLabel: '新しい固定パスワード（6 文字以上）',
  confirmPasswordLabel: '新しいパスワード（確認）',
  generateBtn: 'ランダム生成',
  saveFixedBtn: '固定パスワードを設定',
  switchRandomBtn: '起動毎ランダムへ戻す',
  savingBtn: '保存中...',
  mismatchErr: '新しいパスワードが一致しません',
  tooShortErr: 'パスワードは 6 文字以上にしてください',
  emptyCurrentErr: '先に現在のパスワードを入力してください',
  fixedSavedToast: '固定パスワードを保存しました（平文ファイルは自動削除済み）',
  switchedRandomToast: '起動毎ランダムモードへ戻し、新しいパスワードを生成しました',
  newRandomBanner: '新しく生成された起動パスワード（ui_password.txt へ保存済み）:',
  copyPasswordBtn: 'コピー',
  passwordCopiedToast: 'パスワードをクリップボードにコピーしました',
  recoveryTitle: 'パスワード復旧用 CLI コマンド',
  recoveryDesc: '固定パスワードを忘れた場合、ローカル端末から以下を実行して変更・初期化できます（再起動後に反映）:',
  overrideLockedNote: '現在 --ui-password または PHANTOMRELAY_UI_PASSWORD で管理されているため画面からは変更できません。',
}

const ko: AuthMessages = {
  title: '콘솔이 잠겨 있습니다',
  subtitle: '계속하려면 PhantomRelay 시작 비밀번호 또는 고정 액세스 비밀번호를 입력하세요',
  passwordLabel: '콘솔 비밀번호',
  passwordPlaceholder: '시작 비밀번호 (XXXX-XXXX-XXXX-XXXX) 또는 고정 비밀번호',
  unlockBtn: '콘솔 잠금 해제',
  unlockingBtn: '확인 중...',
  lockConsoleTitle: '콘솔 잠금',
  lockedToast: '콘솔이 잠겼습니다',
  modeEphemeral: '시작 시 랜덤 생성',
  modeFixed: '고정 비밀번호',
  modeOverride: 'CLI / 환경 변수 잠금',
  fileHintTitle: '이번 시작 비밀번호가 데이터 디렉터리에 저장됨',
  trayHint: 'macOS 데스크톱에서는 상단 트레이 아이콘 우클릭 → 「시작 비밀번호 복사」도 가능합니다',
  fixedRecoveryHint: '비밀번호를 잊으셨나요? 터미널에서 실행: phantomrelay --set-ui-password <새비밀번호> 또는 --reset-ui-password',
  overrideHint: '--ui-password 또는 PHANTOMRELAY_UI_PASSWORD 환경 변수로 비밀번호가 지정되어 있습니다',
  settingsTitle: '콘솔 액세스 비밀번호',
  settingsDesc: '기본값으로 시작 시마다 16자리 랜덤 비밀번호를 데이터 디렉터리 ui_password.txt에 생성하며, 고정 비밀번호(솔트 scrypt 해시 저장)로 전환할 수 있습니다',
  currentPasswordLabel: '현재 비밀번호',
  newPasswordLabel: '새 고정 비밀번호 (최소 6자)',
  confirmPasswordLabel: '새 비밀번호 확인',
  generateBtn: '랜덤 생성',
  saveFixedBtn: '고정 비밀번호 설정',
  switchRandomBtn: '시작 시 랜덤으로 되돌리기',
  savingBtn: '저장 중...',
  mismatchErr: '새 비밀번호가 일치하지 않습니다',
  tooShortErr: '비밀번호는 최소 6자 이상이어야 합니다',
  emptyCurrentErr: '먼저 현재 비밀번호를 입력하세요',
  fixedSavedToast: '고정 비밀번호가 저장되었습니다 (평문 시작 비밀번호 파일 삭제됨)',
  switchedRandomToast: '시작 시 랜덤 모드로 전환되었고 새 비밀번호가 생성되었습니다',
  newRandomBanner: '새로 생성된 시작 비밀번호 (ui_password.txt에 저장됨):',
  copyPasswordBtn: '복사',
  passwordCopiedToast: '비밀번호가 클립보드에 복사되었습니다',
  recoveryTitle: '비밀번호 복구용 백엔드 CLI 명령',
  recoveryDesc: '고정 비밀번호를 잊어버린 경우 로컬 터미널에서 아래 명령으로 재설정할 수 있습니다 (재시작 후 적용):',
  overrideLockedNote: '현재 --ui-password 또는 PHANTOMRELAY_UI_PASSWORD 환경 변수로 고정되어 UI에서 변경할 수 없습니다.',
}

export function getAuthMessages(lang: ResolvedLanguage): AuthMessages {
  switch (lang) {
    case 'zh':
      return zh
    case 'zh-TW':
      return zhTW
    case 'ja':
      return ja
    case 'ko':
      return ko
    default:
      return en
  }
}
