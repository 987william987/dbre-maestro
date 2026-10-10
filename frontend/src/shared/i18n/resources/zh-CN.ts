export const zhCN = {
  language: {
    selector: '语言',
    english: 'English',
    traditionalChinese: '繁体中文',
    simplifiedChinese: '简体中文',
  },
  navigation: {
    groups: { workbench: '工作区', dbaTools: 'DBA 工具', governance: '治理管理' },
    dashboard: '仪表盘', tickets: '工单', allTickets: '所有工单', newSingleTicket: '新建单一工单', allChangePlans: '所有变更计划', newChangePlan: '新建变更计划',
    sqlEditor: 'SQL 编辑器', scheduledReports: '定时报表', binlogExport: 'Binlog 导出', sessionManagement: '会话管理', tableSchemas: '表结构',
    users: '用户', authGroups: '权限组', resources: '资源', queryAccess: '查询权限', dbConnections: '数据库连接', dbMetadata: '数据库元数据', inventory: '资源清单', objects: '数据库对象',
    maskingRules: '脱敏规则', sqlReview: 'SQL 审核', mysql: 'MySQL', postgresql: 'PostgreSQL', redis: 'Redis', auditLogs: '审计日志', settings: '设置', workflow: '工作流', scans: '扫描', queryExecution: '查询与执行', integrations: '集成',
  },
  pageHelp: {
    show: '显示{{title}}', summary: '此工作区的快速说明。',
    allTickets: { title: '所有工单说明' }, newTicket: { title: '新建单一工单说明' }, allChangePlans: { title: '所有变更计划说明' }, newChangePlan: { title: '新建变更计划说明' }, changePlanDetail: { title: '变更计划详情说明' }, ticketDetail: { title: '工单详情说明' }, sqlEditor: { title: 'SQL 编辑器说明' }, scheduledReports: { title: '定时 SQL 报表说明' }, binlogExport: { title: 'Binlog 导出说明' }, sessionManagement: { title: '会话管理说明' }, userManagement: { title: '用户管理说明' }, dbConnections: { title: '数据库连接说明' }, inventory: { title: '资源清单说明' }, objects: { title: '数据库对象说明' }, maskDsl: { title: '脱敏 DSL 说明' }, sqlReviewRules: { title: 'SQL 审核规则说明' }, auditLogs: { title: '审计日志说明' }, platformSettings: { title: '平台设置说明' }, accountSessions: { title: '账号登录会话说明' }, accessScopes: { title: '访问范围说明' },
  },
  shell: {
    operationsControlPlane: '数据库运维控制平台', expandSidebar: '展开侧边栏', collapseSidebar: '收起侧边栏', readOnlyMode: '只读模式',
    signOut: '退出登录', noGroup: '无权限组', account: '账号', signedInVia: '登录方式', authGroups: '权限组', accessScopes: '访问范围', sessions: '登录会话', backToRules: '返回规则',
    notifications: '通知', pendingActions: '{{count}} 个待处理项目', markAllRead: '全部标为已读', pending: '待处理', review: '审批', execute: '执行', noNotifications: '暂无通知。', markReadFailed: '无法将通知标为已读。',
    authMethod: { password: '密码', unknown: '未知' },
    notificationToast: { pendingReview: '工单等待审批：{{title}}', pendingExecution: '工单等待执行：{{title}}' },
    notificationType: { submitted: '已提交', pendingReview: '等待审批', autoApproved: '自动批准', pendingExecution: '等待执行', approved: '已批准', rejected: '已拒绝', completed: '已完成', executionFailed: '执行失败', needsAdminAttention: '需要管理员介入', revoked: '已撤销', withdrawn: '已撤回', exportApproved: '导出已批准', exportRejected: '导出已拒绝' },
    relativeTime: { justNow: '刚刚', minutesAgo: '{{count}} 分钟前', hoursAgo: '{{count}} 小时前', yesterday: '昨天', daysAgo: '{{count}} 天前' },
    theme: '显示模式', colorTheme: '颜色主题', light: '浅色', dark: '深色', system: '跟随系统', default: '默认', ocean: '海洋', forest: '森林', amber: '琥珀', amethyst: '紫晶',
  },
} as const
