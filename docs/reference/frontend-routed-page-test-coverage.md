# 前端 Routed Page 測試覆蓋

本文件是 `frontend/src/App.tsx` 與頁面整合測試的對照表。新增、移除或改變 route 時，必須同步更新本表與對應測試。

## 最低測試標準

頁面整合測試必須 render 真實 page component，並 mock API 或外部邊界。只在 `AppShell` route 中放 placeholder element，不算頁面覆蓋。

| 等級 | 適用頁面 | 最低要求 |
|---|---|---|
| S：靜態 | 不載入 API 的說明頁 | 可 render、關鍵內容、主要導覽或互動 |
| R：唯讀非同步 | 列表、dashboard、詳情頁 | loading 完成後的成功或 empty 狀態、API 失敗狀態、至少一個核心篩選／分頁／導覽互動 |
| W：可寫入 | 表單、管理頁 | R 全部要求、主要 mutation 成功、mutation 失敗、read-only 或 permission 行為 |
| X：狀態密集 | SQL Editor、工單流程等 | W 全部要求，加上跨 tab／route／非同步競態、取消或重試，以及已發生過的回歸案例 |

測試應驗證使用者可觀察的結果與送出的 API payload，不依賴 CSS class、內部 state 或 implementation-only function。每個已修復的頁面回歸都必須留下可在回歸時失敗的測試。

## 多語系測試契約

- 測試環境每個案例預設恢復 `en`，避免 locale 在測試間污染。
- Locale resource 測試必須遞迴比較 `en`、`zh-TW`、`zh-CN` 的完整 key set，任何缺 key 都應使 gate 失敗。
- 新增或大幅修改 routed page 時，至少有一個非英文關鍵流程案例；可寫入頁面必須驗證翻譯後的 UI 仍送出原始 stable code 與 mutation payload。
- 語言切換測試應依頁面風險確認 route、表單內容、dynamic data、polling／SSE 與 API 載入次數不變。
- Backend／DB／tool error、SQL、identifier、status code 等原始資料的 assertion 不應改成翻譯文字。
- 文字長度與重疊屬瀏覽器視覺驗收，不由 jsdom 單元測試取代；在 I6-C 或重大 UI 變更時執行桌面與行動版三語 QA。

## Route 覆蓋盤點

狀態說明：`達標` 表示現有測試已涵蓋該等級的核心風險；`補強` 表示已有頁面測試但仍缺最低案例；`缺少` 表示沒有真實 page component 整合測試。

| Route | Page component | 等級 | 現有測試 | 狀態／缺口 |
|---|---|---:|---|---|
| `/login` | `LoginPage` | W | `LoginPage.test.tsx` | 達標 |
| `/setup` | `SetupWizard` | W | `SetupWizard.test.tsx` | 達標 |
| `/dashboard` | `DashboardPage` | R | `DashboardPage.test.tsx` | 達標 |
| `/account/access-scopes` | `AccessScopesPage` | R | `AccessScopesPage.test.tsx` | 達標 |
| `/account/sessions` | `SessionsPage` | W | `SessionsPage.test.tsx` | 達標 |
| `/tickets` | `TicketsPage` | R | `TicketsPage.test.tsx` | 達標；只呈現單一工單，並涵蓋來源 Change Plan 標記 |
| `/tickets/:id` | `TicketDetailPage` | X | `TicketDetailPage.test.tsx` | 達標 |
| `/tickets/new` | `NewTicketPage` | X | `NewTicketPage.test.tsx` | 達標 |
| `/tickets/change-plans` | `ChangePlansPage` | R | `TicketsPage.test.tsx` | 達標；涵蓋 Beta 標記、多欄搜尋、新 lifecycle status filter、lazy child ticket 展開與舊 query-string 入口導向 |
| `/tickets/change-plans/new` | `ChangePlanCreatePage` | X | `ChangePlanCreatePage.test.tsx` | 達標；涵蓋 Beta 警示、多 target SQL blocks、trusted/untrusted Hybrid Review、唯讀 Stage Preview、錯誤定位與 stale request cleanup |
| `/tickets/change-plans/:id` | `ChangePlanDetailPage` | R | `ChangePlanDetailPage.test.tsx` | 達標；涵蓋 Beta、全部 child tickets、Stage waiting、approval/precheck/executable/running/terminal、precheck failure、owner Withdraw、Admin／DBA Retry、409 refresh、Continuation 與 poll cleanup |
| `/users` | `UsersPage` | W | `UsersPage.test.tsx` | 達標 |
| `/users/groups` | `UsersPage` | W | `UsersPage.test.tsx` | 達標 |
| `/users/resources` | `UsersPage` | R | `UsersPage.test.tsx` | 達標 |
| `/users/query-access` | `UsersPage` | W | `UsersPage.test.tsx`、`QueryAccessPanel.test.tsx` | 達標；涵蓋以面板新增（多個對象 × 多筆範圍 × 多張表一次建立、已存在的規則回報）、具名資料表未選不可儲存、超過 200 條的提示、編輯單一規則、建立失敗保留面板內容、Redis DB 選項 |
| `/sql-editor` | `SQLEditorPage` | X | `SQLEditorPage.test.tsx` | 達標；涵蓋 AppShell route 切換、navigation render-loop 與 Filter Columns 回歸 |
| `/scheduled-sql-reports` | `ScheduledSQLReportsPage` | W | `ScheduledSQLReportsPage.test.tsx` | 達標 |
| `/dba-tools/binlog-export` | `BinlogExportPage` | X | `BinlogExportPage.test.tsx` | 達標；涵蓋 time／position payload、未篩選確認、read-only、timestamp probe、取消／重試、preview／download／expired、錯誤狀態與 terminal polling |
| `/dba-tools/sessions-management` | `SessionManagementPage` | X | `SessionManagementPage.test.tsx` | 達標；涵蓋 AWS/manual target、request abort、auto-refresh cleanup、filters、protected/read-only、identity payload、prefix preview/cancel、loop create/stop、Redis 邊界與 mutation failure |
| `/dba-tools/table-schemas` | `TableSchemasPage` | X | `TableSchemasPage.test.tsx` | 達標；涵蓋 Export/Sync、permission、empty、partial failure、cancel、retry drift、stale response、target conflict 與 dependency cycle |
| `/dba-tools/data-archive` | `DataArchivePage` | X | `DataArchivePage.test.tsx` | 達標；涵蓋列表／empty／停用與工具缺失警示、list 失敗、zh-TW 建立流程 payload、輸入表名確認、儲存失敗保留表單、定義變更與晚到 preview 回應作廢、token 過期、搬移只列 unique index、read-only、立即執行／刪除／排程開關、source_busy 拒絕、run polling 與 stop 後停止 polling |
| `/dba-tools/partition-policies` | `PartitionPoliciesPage` | X | `PartitionPoliciesPage.test.tsx` | 達標；涵蓋列表的規則文字與上次結果、狀態篩選、建立前的即時預覽與送出的 payload、無法維護的表不能儲存、立刻檢查需確認、修改提前量、執行紀錄與 SQL、過期分區清單與確認刪除送出的名稱、未儲存時不能刪除、自動刪除開關的 payload、換出時每個分區對應的歸檔資料表與歸檔資料庫的 payload、read-only |
| `/dba-tools/slow-queries` | `SlowQueriesPage` | W | `SlowQueriesPage.test.tsx` | 達標；涵蓋 summary／清單、24h／7d 時間窗、狀態卡片篩選（`status=`）、搜尋 `q`、`?pattern=` 深連結開啟詳情與 URL 同步、zh-TW 治理表單 PATCH payload（known 預設靜音 +30 天）、儲存失敗保留表單、無 `slow_query.write` 唯讀、`/status` 未啟用時只顯示中性提示且不呼叫其他 API，以及其他 API 錯誤 |
| `/db-connections` | `DBConnectionsPage` | W | `DBConnectionsPage.test.tsx` | 達標 |
| `/db-connections/:id/overview` | `DBConnectionDetailPage` | R | `DBConnectionDetailPage.test.tsx` | 達標 |
| `/db-connections/:id/databases` | `DBConnectionDetailPage` | R | `DBConnectionDetailPage.test.tsx` | 達標 |
| `/db-connections/:id/accounts` | `DBConnectionDetailPage` | R | `DBConnectionDetailPage.test.tsx` | 達標 |
| `/db-metadata/inventory` | `DBMetadataInventoryPage` | R | `DBMetadataPages.test.tsx` | 達標 |
| `/db-metadata/objects` | `DBMetadataObjectsPage` | R | `DBMetadataPages.test.tsx` | 達標 |
| `/masking-rules` | `MaskingRulesPage` | W | `MaskingRulesPage.test.tsx` | 達標 |
| `/masking-rules/dsl-guide` | `MaskingDSLGuidePage` | S | `MaskingDSLGuidePage.test.tsx` | 達標 |
| `/sql-review-rules/:engine` | `SQLReviewRulesPage` | W | `SQLReviewRulesPage.test.tsx` | 達標 |
| `/audit-logs` | `AuditLogsPage` | R | `AuditLogsPage.test.tsx` | 達標 |
| `/settings/workflow` | `SettingsPage` | W | `SettingsPage.test.tsx` | 達標 |
| `/settings/scans` | `SettingsPage` | W | `SettingsPage.test.tsx` | 達標 |
| `/settings/query-execution` | `SettingsPage` | W | `SettingsPage.test.tsx` | 達標 |
| `/settings/integrations` | `SettingsPage` | W | `SettingsPage.test.tsx` | 達標 |
| `/settings/slow-query` | `SlowQuerySettingsPage` | W | `SlowQuerySettingsPage.test.tsx` | 達標 |

## Redirect 與 Guard 覆蓋

`/`、`/sql-review-rules`、`/settings` 與 catch-all route 是導向行為，不套用 page component 標準；其目的路徑由 `AppRedirects.test.tsx` 覆蓋。`app/router/guards.test.tsx` 覆蓋登入與權限 guard。`AppShell.test.tsx` 驗證導覽呈現與 route 切換，不取代上表的頁面測試。

## 維護規則

1. 新增 route 時，先在本表指定等級，再新增對應整合測試。
2. 修正頁面回歸時，先建立可重現失敗的測試，再修正實作。
3. 測試只有在意圖重複、被較高層測試完整取代或對應功能已刪除時才能移除。
4. 不以測試檔案年齡作為刪除理由；舊測試仍能保護有效行為時必須保留。
5. 清理後必須執行 `npm run lint`、`npm test` 與 `npm run build`。
6. 新增固定文案時必須同步三份 locale resource；新增 mutation 流程時，非英文案例需確認 payload 不被翻譯或改寫。
