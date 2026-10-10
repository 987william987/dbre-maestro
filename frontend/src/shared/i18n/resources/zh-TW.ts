export const zhTW = {
  language: {
    selector: '語言',
    english: 'English',
    traditionalChinese: '繁體中文',
    simplifiedChinese: '簡體中文',
  },
  navigation: {
    groups: { workbench: '工作區', dbaTools: 'DBA 工具', governance: '治理管理' },
    dashboard: '儀表板', tickets: '工單', allTickets: '所有工單', newSingleTicket: '新增單一工單', allChangePlans: '所有變更計畫', newChangePlan: '新增變更計畫',
    sqlEditor: 'SQL 編輯器', scheduledReports: '排程報表', binlogExport: 'Binlog 匯出', sessionManagement: '連線階段管理', tableSchemas: '資料表結構',
    users: '使用者', authGroups: '權限群組', resources: '資源', queryAccess: '查詢權限', dbConnections: '資料庫連線', dbMetadata: '資料庫 Metadata', inventory: '資源清單', objects: '資料庫物件',
    maskingRules: '遮罩規則', sqlReview: 'SQL 審查', mysql: 'MySQL', postgresql: 'PostgreSQL', redis: 'Redis', auditLogs: '稽核日誌', settings: '設定', workflow: '工作流程', scans: '掃描', queryExecution: '查詢與執行', integrations: '整合',
  },
  pageHelp: {
    show: '顯示{{title}}', summary: '此工作區的快速說明。',
    allTickets: { title: '所有工單說明' }, newTicket: { title: '新增單一工單說明' }, allChangePlans: { title: '所有變更計畫說明' }, newChangePlan: { title: '新增變更計畫說明' }, changePlanDetail: { title: '變更計畫詳情說明' }, ticketDetail: { title: '工單詳情說明' }, sqlEditor: { title: 'SQL 編輯器說明' }, scheduledReports: { title: '排程 SQL 報表說明' }, binlogExport: { title: 'Binlog 匯出說明' }, sessionManagement: { title: '連線階段管理說明' }, userManagement: { title: '使用者管理說明' }, dbConnections: { title: '資料庫連線說明' }, inventory: { title: '資源清單說明' }, objects: { title: '資料庫物件說明' }, maskDsl: { title: '遮罩 DSL 說明' }, sqlReviewRules: { title: 'SQL 審查規則說明' }, auditLogs: { title: '稽核日誌說明' }, platformSettings: { title: '平台設定說明' }, accountSessions: { title: '帳號登入階段說明' }, accessScopes: { title: '存取範圍說明' },
  },
  shell: {
    operationsControlPlane: '資料庫維運控制平台', expandSidebar: '展開側邊欄', collapseSidebar: '收合側邊欄', readOnlyMode: '唯讀模式',
    signOut: '登出', noGroup: '無群組', account: '帳號', signedInVia: '登入方式', authGroups: '權限群組', accessScopes: '存取範圍', sessions: '登入階段', backToRules: '返回規則',
    notifications: '通知', pendingActions: '{{count}} 個待處理項目', markAllRead: '全部標示為已讀', pending: '待處理', review: '審批', execute: '執行', noNotifications: '目前沒有通知。', markReadFailed: '無法將通知標示為已讀。',
    authMethod: { password: '密碼', unknown: '未知' },
    notificationToast: { pendingReview: '工單等待審批：{{title}}', pendingExecution: '工單等待執行：{{title}}' },
    notificationType: { submitted: '已提交', pendingReview: '等待審批', autoApproved: '自動核准', pendingExecution: '等待執行', approved: '已核准', rejected: '已拒絕', completed: '已完成', executionFailed: '執行失敗', needsAdminAttention: '需要管理員介入', revoked: '已撤銷', withdrawn: '已撤回', exportApproved: '匯出已核准', exportRejected: '匯出已拒絕' },
    relativeTime: { justNow: '剛剛', minutesAgo: '{{count}} 分鐘前', hoursAgo: '{{count}} 小時前', yesterday: '昨天', daysAgo: '{{count}} 天前' },
    theme: '顯示模式', colorTheme: '色彩主題', light: '淺色', dark: '深色', system: '跟隨系統', default: '預設', ocean: '海洋', forest: '森林', amber: '琥珀', amethyst: '紫晶',
  },
} as const
