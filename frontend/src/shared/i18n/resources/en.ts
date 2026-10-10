export const en = {
  language: {
    selector: 'Language',
    english: 'English',
    traditionalChinese: '繁體中文',
    simplifiedChinese: '简体中文',
  },
  navigation: {
    groups: { workbench: 'Workbench', dbaTools: 'DBA Tools', governance: 'Governance' },
    dashboard: 'Dashboard', tickets: 'Tickets', allTickets: 'All Tickets', newSingleTicket: 'New Single Ticket', allChangePlans: 'All Change Plans', newChangePlan: 'New Change Plan',
    sqlEditor: 'SQL Editor', scheduledReports: 'Scheduled Reports', binlogExport: 'Binlog Export', sessionManagement: 'Session Management', tableSchemas: 'Table Schemas',
    users: 'Users', authGroups: 'Auth Groups', resources: 'Resources', queryAccess: 'Query Access', dbConnections: 'DB Connections', dbMetadata: 'DB Metadata', inventory: 'Inventory', objects: 'Objects',
    maskingRules: 'Masking Rules', sqlReview: 'SQL Review', mysql: 'MySQL', postgresql: 'PostgreSQL', redis: 'Redis', auditLogs: 'Audit Logs', settings: 'Settings', workflow: 'Workflow', scans: 'Scans', queryExecution: 'Query & Execution', integrations: 'Integrations',
  },
  pageHelp: {
    show: 'Show {{title}}', summary: 'Quick notes for this workspace.',
    allTickets: { title: 'All Tickets Guide' }, newTicket: { title: 'New Single Ticket Guide' }, allChangePlans: { title: 'All Change Plans Guide' }, newChangePlan: { title: 'New Change Plan Guide' }, changePlanDetail: { title: 'Change Plan Detail Guide' }, ticketDetail: { title: 'Ticket Detail Guide' }, sqlEditor: { title: 'SQL Editor Guide' }, scheduledReports: { title: 'Scheduled SQL Reports Guide' }, binlogExport: { title: 'Binlog Export Guide' }, sessionManagement: { title: 'Session Management Guide' }, userManagement: { title: 'User Management Guide' }, dbConnections: { title: 'DB Connections Guide' }, inventory: { title: 'Inventory Guide' }, objects: { title: 'Objects Guide' }, maskDsl: { title: 'Mask DSL Guide' }, sqlReviewRules: { title: 'SQL Review Rules Guide' }, auditLogs: { title: 'Audit Logs Guide' }, platformSettings: { title: 'Platform Settings Guide' }, accountSessions: { title: 'Account Sessions Guide' }, accessScopes: { title: 'Access Scopes Guide' },
  },
  shell: {
    operationsControlPlane: 'Operations Control Plane', expandSidebar: 'Expand sidebar', collapseSidebar: 'Collapse sidebar', readOnlyMode: 'Read-only mode',
    signOut: 'Sign out', noGroup: 'No group', account: 'Account', signedInVia: 'Signed in via', authGroups: 'Auth Groups', accessScopes: 'Access Scopes', sessions: 'Sessions', backToRules: 'Back To Rules',
    notifications: 'Notifications', pendingActions: '{{count}} pending actions', markAllRead: 'Mark all read', pending: 'Pending', review: 'Review', execute: 'Execute', noNotifications: 'No notifications.', markReadFailed: 'Failed to mark notifications as read.',
    authMethod: { password: 'Password', unknown: 'Unknown' },
    notificationToast: { pendingReview: 'Ticket pending review: {{title}}', pendingExecution: 'Ticket pending execution: {{title}}' },
    notificationType: { submitted: 'Submitted', pendingReview: 'Pending review', autoApproved: 'Auto approved', pendingExecution: 'Pending execution', approved: 'Approved', rejected: 'Rejected', completed: 'Completed', executionFailed: 'Execution failed', needsAdminAttention: 'Needs admin attention', revoked: 'Revoked', withdrawn: 'Withdrawn', exportApproved: 'Export approved', exportRejected: 'Export rejected' },
    relativeTime: { justNow: 'Just now', minutesAgo: '{{count}}m ago', hoursAgo: '{{count}}h ago', yesterday: 'Yesterday', daysAgo: '{{count}}d ago' },
    theme: 'Theme', colorTheme: 'Color theme', light: 'Light', dark: 'Dark', system: 'System', default: 'Default', ocean: 'Ocean', forest: 'Forest', amber: 'Amber', amethyst: 'Amethyst',
  },
} as const
