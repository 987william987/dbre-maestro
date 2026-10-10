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
  shell: {
    operationsControlPlane: '数据库运维控制平台', expandSidebar: '展开侧边栏', collapseSidebar: '收起侧边栏', readOnlyMode: '只读模式',
    signOut: '退出登录', noGroup: '无权限组', account: '账号', signedInVia: '登录方式', authGroups: '权限组', accessScopes: '访问范围', sessions: '登录会话', backToRules: '返回规则',
    notifications: '通知', pendingActions: '{{count}} 个待处理项目', markAllRead: '全部标为已读', pending: '待处理', review: '审批', execute: '执行', noNotifications: '暂无通知。', markReadFailed: '无法将通知标为已读。',
    theme: '显示模式', colorTheme: '颜色主题', light: '浅色', dark: '深色', system: '跟随系统', default: '默认', ocean: '海洋', forest: '森林', amber: '琥珀', amethyst: '紫晶',
  },
} as const
