# 前端多語系規格

> 狀態：Active
> 目標語言：English（`en`）、繁體中文（`zh-TW`）、簡體中文（`zh-CN`）

## 1. 目標與邊界

DBRE Maestro 的所有前端展示介面必須能切換三種語言，且不得改變既有路由、權限、API payload、表單狀態或業務流程。第一版只處理前端 UI，不翻譯或改寫使用者、資料庫、後端與外部工具產生的內容。

### 需要翻譯

- 導航、頁面標題、欄位名稱、按鈕、placeholder、tooltip 與說明文字
- Confirm dialog、Toast、Loading、空狀態及前端驗證訊息
- UI 定義的狀態、類型與操作名稱
- `aria-label` 等無障礙文字
- 由前端控制的日期與數字顯示格式

### 維持原始文字

- 工單號、工單 title／description、SQL、Redis command
- username、connection、database、schema、table、column 與其他識別字
- Audit payload、後端原始錯誤、執行結果及 gh-ost／pt-osc／my2sql 等工具輸出
- URL path、permission key、API enum 與 request／response contract

UI 可以翻譯原始結果外層的固定 label，例如 `Execution failed`，但內部 message 必須原樣呈現。

## 2. 語言入口與持久化

- AppShell 右上角使用 `Globe2` 圖示，互動方式與 Theme 選單一致。
- 選單顯示 `English`、`繁體中文`、`简体中文`，目前語言顯示 check。
- 選單必須支援 Escape、點擊外部關閉、行動版及與其他 header popover 互斥。
- 第一版偏好保存於 `localStorage`；不新增後端欄位或 user profile API。
- 沒有合法偏好時預設 `en`，避免既有使用者介面在發佈後無預警改變。
- 切換時同步更新 `<html lang>`，不 reload、不改變 route 或未提交表單。
- 未來若要跨裝置同步，可新增 user profile preference；本規格不預作該資料模型。

## 3. 技術設計

- 使用 `i18next` 與 `react-i18next`，不自建 translation engine。
- `en` 是 fallback language，也是測試預設語言。
- 使用語意穩定的 key，例如 `tickets.actions.submit`，不以完整英文句子作為 key。
- 依領域拆 namespace／resource，避免單一巨型檔案：`common`、`navigation`、`auth`、`tickets`、`sqlEditor`、`dbaTools`、`settings` 等。
- 繁體與簡體是獨立、可人工校訂的 resource，不在 runtime 自動繁簡轉換。
- interpolation、plural 與日期／數字格式交由 i18next／`Intl` 處理；動態識別字只作參數插入，不作翻譯。
- raw backend message 不作 key lookup，避免誤把業務資料當成翻譯字串。

## 4. 相容性與安全邊界

- 語言切換只影響 presentation，不可參與 permission、routing、status transition 或 API branching。
- 程式判斷持續使用既有 enum／stable code，不得以翻譯後 label 比較狀態。
- SQL、identifier、log、audit 與下載 artifact 不得經過翻譯或 locale transform。
- 日期輸入與 API 時間格式維持既有 contract；locale 只影響畫面顯示。
- translation missing 時顯示英文 fallback，不顯示空白，也不阻斷使用者操作。
- locale resource 不允許插入未受控 HTML；React interpolation 維持 escaping。

## 5. 實作階段與 Gate

### I1：i18n 基礎層（已完成）

- 安裝並初始化 i18next／react-i18next。
- 建立三種 locale、英文 fallback、合法值正規化、本機保存與 `<html lang>` 同步。
- 接入 application provider，但不批量搬移頁面文字。
- 加入 provider、切換、非法值 fallback、key parity 測試。

Gate：既有 UI 預設仍為英文；完整 lint、test、build 通過。2026-10-10 已完成，語言選單與頁面文字搬移從 I2 開始。

### I2：AppShell 與語言選單（已完成）

#### I2-A：Shell 導航與語言入口（已完成）

- 新增右上角語言切換器。
- 搬移導航、breadcrumb、sidebar、通知 header、使用者選單、Theme 與 Color Theme 選單的固定文字。
- 導航仍以 stable key、route 與 permission 判斷，不以翻譯文字參與程式邏輯。
- 驗證 header popover 互斥，以及語言切換不清除 Outlet 狀態、不重讀通知 API、不重建 SSE。

#### I2-B：Shell 說明與通知動態文案（已完成）

- I2-B1（已完成）：搬移通知類型、相對時間、通知 Toast 與登入方式 label。
- I2-B2a（已完成）：搬移全部 Page Help title、摘要與相關 aria-label；route matching 只保存 stable translation key。
- I2-B2b（已完成）：21 個 Page Help route 的全部 items 已搬入三語 resource；route config 只保留 stable `titleKey`／`itemsKey`，過渡讀取分支已移除。
- notification subscription 不依賴翻譯函式，避免語言切換造成 SSE 重連或 API 重讀。

Gate：三種語言可即時切換且不 reload；導航與 route 行為不變。

### I3：共用 UI 與格式化（已完成）

- I3-A（已完成）：搬移 Pagination、ConfirmDialog 與 DropdownSelect 的內建 fallback 文案；caller 明確傳入的業務文案維持原值，留待對應頁面階段搬移。測試以隔離的繁中 instance 驗證翻譯，並在每個既有測試前恢復英文預設；41 files／380 tests、lint 與 build 已通過。
- I3-B（已完成）：共用 Ticket `StatusBadge` 依 stable `TicketStatus` enum 取得三語 label，狀態判斷、色彩與動畫仍只使用 enum；legacy `interrupted` 維持對外顯示為 Failed／失敗。Change Plan 與各 job 的獨立狀態集合留待對應領域階段處理。41 files／381 tests、lint 與 build 已通過。
- I3-C（已完成）：共用日期、數字與 UTC 日期顯示 formatter 依目前 application locale 輸出；Dashboard、SQL Review rows／size、Metadata rows／size、Online DDL copied rows／heartbeat 與 Audit timestamp 已接入。API ISO value、日期輸入與 Binlog 時區換算維持 deterministic contract，後者的固定 `en-CA` `formatToParts` 刻意保留。42 files／383 tests、lint 與 build 已通過。
- I3-D（已完成）：`LoadingBlock` 與 `SearchInput` 提供三語 fallback，caller 明確傳入的 message、placeholder 與 aria-label 維持原值。現行 EmptyState 與 validation 都由各領域頁面定義，沒有共用 contract；其文案隨 I4／I5 對應頁面搬移，不建立無 consumer 的共用抽象。42 files／384 tests、lint 與 build 已通過。

Gate：共用元件三語測試通過；raw value 與 API 格式不變。

### I4：核心工作流程

- I4-A（已完成）：Login 的帳密表單、密碼可見性、MFA、Setup guard、SSO／Lark 登入與 callback fallback 文案已三語化；AuthContext／backend 回傳的原始錯誤維持原文。繁中測試驗證語言切換不改變帳密 payload 與登入導頁。
- I4-B1（已完成）：Dashboard 個人工作台、工單表格與 Query Access 表格固定文案已三語化；connection／ticket 等 API 原始內容維持原值。繁中切換測試確認不會重新讀取 Dashboard API。高權限平台營運 metrics 與趨勢圖留待 I4-B2。
- I4-B2（已完成）：Dashboard 高權限平台營運 metrics、empty states、metadata job status 與 Operations Trend 的 mode／legend／tooltip 已三語化；timezone、DB error、connection name 與 backend aggregation key 保持原值。繁中測試確認 mode 切換仍使用相同 series。
- I4-C（已完成）：All Tickets 的搜尋、enum filters、欄位選擇、表頭、日期選擇器與 empty states 已三語化；filter query value、ticket／Change Plan identifier 與其他 API 動態內容保持原值。繁中案例驗證 `pending_review` payload 不變。All Change Plans 專屬清單文案留待 Change Plan 階段。
- I4-D1-A（已完成）：New Single Ticket 的基本欄位、target 選擇、Query Access controls、SQL／Redis editor label、主要操作與提交狀態已三語化；ticket type、connection／database／table identifier、SQL 原文與 Query Access rule value 保持原值。繁中案例驗證 SQL Review 與 create payload 不變。Review summary／parser／validation tables 與 fallback errors 留待 I4-D1-B，Ticket Detail 審批／執行流程留待 I4-D2。
- I4-D1-B（已完成）：New Single Ticket 的 Review summary、parser／validation tables、展開控制、review status 顯示與頁面 fallback errors 已三語化；review enum 仍控制判斷與色彩，API／DB／formatter 原始錯誤保持原文。runtime 語言切換不會重新載入 connection API。Ticket Detail 審批／執行流程留待 I4-D2。
- I4-D2-A（已完成）：Ticket Detail 的 Approval Flow、Overview、Query Access details、SQL／statement result headers、Review status 顯示、Scopes、runtime／activity table headers 與 debug trace 固定文案已三語化；ticket title／description、SQL、connection／database、review message 與 trace payload 保持原值。Mutation controls、rollback／Online DDL dialogs、activity detail 與 execution outcome 文案留待 I4-D2-B。
- I4-D2-B（已完成）：Ticket Detail 的審批、拒絕、撤回、執行、停止、撤銷、匯出下載與重新提交入口，以及確認視窗、rollback、activity detail、execution outcome 與 fallback errors 已三語化；API payload、capability、confirm 流程及 SQL／DB／tool／backend 原始錯誤維持不變。Online DDL panel 本體留待 I5。
- I4-D3-A（已完成）：New Change Plan 的 SQL Input、Review Results、Stage Preview、continuation、validation 與 fallback errors 已三語化；SQL、target identifiers、backend review message、preview hash 與 create／submit payload 維持原值。繁中案例驗證 SQL Review payload 不會被翻譯或改寫。
- I4-D3-B（已完成）：All Change Plans 的搜尋、狀態篩選、表格、展開子工單，以及 Change Plan Detail 的概覽、失敗階段、關聯計畫、Stage、操作與確認視窗已三語化。Plan／Stage／Item／child ticket 狀態皆以 stable code 查詢完整狀態翻譯；polling、terminal 判斷、權限與 mutation payload 維持使用原始 code。Plan／ticket 編號、title、description、SQL、connection／database、backend error 與 API payload 保持原值；繁中案例驗證 `failed` filter 與 Withdraw payload 不變。
- I4-E（已完成）：SQL Editor 的 workspace、資產瀏覽、執行控制、結果／History／Saved／Object Meta、匯出、Query Access、Sensitive Access dialogs，以及固定深色的 Admin Console 已三語化。SQL／Redis command、connection／database／schema／table／column、query result、backend error 與 ticket number 保持原值；query execution ID、context token、權限、取消、匯出與工單 payload 均未修改。預設 `Query N` 僅在顯示層翻譯，workspace snapshot 與分頁編號仍保存原始 stable value；繁中案例驗證一般查詢 payload 不變。
- I4 已完成；後續管理頁面與 DBA Tools 由 I5 處理。
- 每個 routed page 同步更新既有測試，並增加至少一個非英文關鍵流程案例。

Gate：提單、Review、審批、執行、查詢、export 與 sensitive access 行為不變。

### I5：管理頁面與 DBA Tools

- 處理 DB Connections、Users、Settings、Audit、Metadata、Masking、Scheduled Reports。
- 處理 Binlog Export、Session Management、Table Schema Management 與 Online DDL panel。
- I5-A1a（已完成）：DB Connection Detail 的 tabs、overview、database/account snapshot 欄位、empty state 與前端 fallback errors 已三語化；connection／endpoint／database／account／grant、API error 與原始狀態值保持原文。繁中案例驗證 connection、database 與 collation 原始值不變；42 files／396 tests、lint 與 build 已通過。
- I5-A1b（已完成）：DB Connections 清單、搜尋、建立／編輯 drawer、connection／rollback 測試、刪除確認與 frontend fallback 已三語化；篩選、排序、權限、API payload 與 connection／endpoint／credential role／DB error 原始值維持不變。mount/load fallback 使用非 reactive i18n instance，切換語言不會重新讀取 connection API；繁中編輯案例驗證 payload 原值不變。42 files／397 tests、lint 與 build 已通過。
- I5-A2a（已完成）：Users 頁籤、使用者清單、狀態、基本 User Profile，以及建立／更新／刪除使用者的確認與 frontend feedback 已三語化；username、email、Lark identifier、auth group label、permission code、DB scope 與 mutation payload 維持原值。workspace mount fallback 使用非 reactive i18n instance，切換語言不會重新載入 RBAC API；繁中建立案例驗證 payload 原值不變。42 files／398 tests、lint 與 build 已通過。
- I5-A2b（已完成）：Auth Groups、permission catalog、direct permissions／DB Scope、Resources 與 effective access 的介面、確認摘要與 mutation feedback 已三語化。Permission catalog 以既有英文 metadata 與 stable key 作搜尋基線，顯示時才翻譯 module／action／description，並可同時用 key、英文或當前語系搜尋；permission key、group key、user／connection identifier 與 API payload 維持原值。繁中建立 Auth Group 案例驗證中文顯示與 user IDs、permission key、DB scope IDs 不受語系影響。42 files／398 tests、lint 與 build 已通過。
- I5-A2c（已完成）：Query Access 規則、Sessions，以及 MFA／帳號控制的固定文案與 mutation feedback 已三語化；subject type、effect、status、session ID、scope pattern、duration value、permission key 與 API payload 均維持 stable 原值，backend `ApiError.message` 亦保持原文。繁中 Query Access 建立失敗案例確認表單保留且 `subject_type`、`effect`、scope 與 duration payload 未被翻譯或改寫。42 files／398 tests、lint 與 build 已通過。
- I5-A2 已完成；Users 管理頁的使用者、Auth Groups、Resources、Query Access、Sessions 與帳號控制均已納入三語介面。
- I5-A3 拆分為 A3a Workflow 與共用頁框、A3b Scans、A3c Query & Execution、A3d Integrations，避免四類高風險設定在同一批修改。
- I5-A3a（已完成）：Settings 共用 route tabs、載入／儲存 feedback、Workflow Safety Exceptions、Workflow Rules、validation 與 effective preview 固定文案已三語化；rule name、ticket type、execution mode、permission key、auth group key、connection ID 與 `patchSettings` payload 維持原值。載入 fallback 使用非 reactive i18n instance，切換語言不會重新呼叫 Settings APIs；繁中儲存案例確認 workflow rules 與 Online DDL flags 未被翻譯或改寫。42 files／398 tests、lint 與 build 已通過。
- I5-A3b（已完成）：Settings 的 Database Account、AWS Inventory 與 Object Metadata scan 區塊已三語化，包含說明、enablement、cron 欄位、connection scope、選取數量、empty state 與 aria-label；connection name／ID、DB type、region、engine、cron、timezone 與 API payload 保持原值。繁中 Scans 儲存案例確認三類 enablement、connection IDs、schedule 與 inventory values 未被翻譯或改寫。42 files／399 tests、lint 與 build 已通過。
- I5-A3c（已完成）：Settings Query & Execution 的 SQL Editor／Admin Console／Export timeout、Online DDL tool readiness 與 MySQL rollback 固定文案已三語化；timeout 數值、tool mode/version/readiness、rollback engine code/path/limits 與 API payload 保持原值。繁中 mutation 案例確認 gh-ost enablement、pt-osc flag、七項 timeout 及 rollback 設定未被翻譯或改型。42 files／399 tests、lint 與 build 已通過。
- I5-A3d（已完成）：Settings Integrations 的 Lark 通知、互動式工單卡片、callback mode、Lark OAuth 與 OIDC SSO 固定文案已三語化；`http`／`long_connection`、`lark`／`feishu`、App／Client ID、URL、scope、secret 空值與 configured flags，以及完整 `patchSettings` payload 保持原值。繁中 mutation 案例確認既有 secret 留空保留契約與 enum／URL／scope payload 未被翻譯或改寫。42 files／400 tests、lint 與 build 已通過。
- I5-A3 已完成；Settings 的 Workflow、Scans、Query & Execution 與 Integrations 均已納入三語介面。
- I5-A4（已完成）：Audit Logs 的篩選器、日期選擇器、表格、分頁、詳情、action／resource 顯示與匯出 feedback 已三語化；action/resource stable code、actor／resource keyword、日期 ISO、原始 audit details、backend error 與 list/export payload 保持原值。繁中案例確認 `db_connection` resource filter、actor keyword 與 export payload 未被翻譯或改寫；語言切換不會重新載入 Audit API。42 files／401 tests、lint 與 build 已通過。
- I5-A5（已完成）：DB Metadata 的 Inventory／Objects tabs、搜尋、filter、可見欄位、table、sorting、empty state 與 fallback error 已三語化；engine／role／mapping stable code、AWS identifiers、connection／database／schema／table、tags、endpoint、數值、時間與 client-side filter／sort key 保持原值。繁中案例分別確認 Inventory 與 Objects 的 snapshot 原始值及單次 API 載入契約。42 files／403 tests、lint 與 build 已通過。
- I5-A6 拆分為 A6a Masking Rules 管理頁與 A6b Mask DSL Guide，避免 CRUD／toggle 行為與大量技術說明在同一輪搬移。
- I5-A6a（已完成）：Global Masking Rules、Unmask Whitelist 與 Redis Sensitive Key Prefixes 的清單、drawer、metadata selection、狀態、確認視窗、mutation feedback 與 frontend fallback 已三語化；`exact`／`regex`、mask mode code、`mask_config` JSON、connection／database／schema／table／column、Redis DB index、key prefix、reason 與 API payload 保持原值。繁中建立規則案例確認 stable mutation contract 未被翻譯或改寫。Mask DSL Guide 留待 I5-A6b；42 files／404 tests、lint 與 build 已通過。
- I5-A6b（已完成）：Mask DSL Guide 的基本結構、mode 說明、常用範例、Whitelist 配合方式與建議流程已三語化；JSON payload、regex、mode／config key、DB identifier 與其他 DSL 技術範例保持原值。繁中案例確認原始 regex 與 payload 仍完整顯示；42 files／405 tests、lint 與 build 已通過。
- I5-A6 已完成；Masking Rules 管理與 DSL Guide 均已納入三語介面。
- I5-A7（已完成）：Scheduled SQL Reports 的建立／編輯／唯讀表單、connection／database／schema 選擇、收件人、報表清單、執行紀錄、empty state 與 mutation feedback 已三語化；SQL、cron、timezone、connection／database／schema、recipient identity、run status code、backend error 與 API payload 保持原值。繁中建立案例確認完整排程、查詢與 recipient IDs payload 未被翻譯或改寫；42 files／406 tests、lint 與 build 已通過。
- I5-B1（已完成）：MySQL Binlog Export 的 Time／Position 範圍、timezone、DB／table／DML filters、unfiltered acknowledgment、binlog inventory／timestamp probe、job list／pagination、status／phase、cancel／retry、artifact preview／download 與 validation 已三語化；binlog filename／position／timestamp／timezone、DB／table、SQL、DML code、job status code、backend error 與 API payload 保持原值。繁中 Position mode 案例確認完整範圍與 filter payload 未被翻譯或改寫；42 files／407 tests、lint 與 build 已通過。
- I5-B2a（已完成）：Session Management 的 connection／target 選擇、AWS topology、手動節點、session 讀取／篩選／分頁、單筆 Cancel Query／Terminate／Redis Disconnect 與確認回饋已三語化；connection、cluster、endpoint、host、session ID、SQL、client、engine、identity snapshot 與 API payload 保持原值。
- I5-B2b（已完成）：SQL prefix preview／一次性取消、loop-kill 建立／列表／停止、限制欄位、loading／empty／errors 已三語化；database、SQL prefix／shape、preview token、job status code、數值限制與 mutation payload 保持原值。繁中單筆 Cancel Query 案例確認 target 與 session identity payload 未被翻譯或改寫；42 files／408 tests、lint 與 build 已通過。
- I5-B3（已完成）：Table Schema Management 的 Export／Sync、source／target metadata、transformation、preview／download、同步確認與 job lifecycle 已三語化；DDL、connection／database／table identifiers、engine／charset／collation／row format、preview token、job status／error code 與 API payload 保持原值。繁中 Sync 案例確認完整 preview-to-job payload 未被翻譯或改寫；42 files／409 tests、lint 與 build 已通過。
- I5-B4（已完成）：Ticket Detail 的 Online DDL execution panel 已將 execution mode、gh-ost／pt-osc 設定、dry-run、執行控制、progress metrics 與 runtime tuning 固定文案三語化；SQL、tool output、mode／status／phase／error code、artifact JSON、parameter key/value、OCC version 與 API payload 保持原值。Polling fallback 使用非 reactive i18n instance，切換語言不會重建 polling；繁中 gh-ost 案例確認 dry-run 與 execute parameters 未被翻譯或改寫；42 files／410 tests、lint 與 build 已通過。

Gate：所有 routed page 靜態文字完成三語覆蓋，DB／tool 原始內容保持不變。

### I6：完整性與收尾

- 加入 locale key parity gate 與 missing-key 測試。
- 搜尋殘留 UI literal，逐項分類為應翻譯或刻意保留。
- 更新 UI、前端維護與 routed-page 測試文件。
- 執行完整 `npm run lint`、`npm test`、`npm run build`，並做桌面／行動版手動 QA。
- I6-A（已完成）：沿用 I2 已建立的遞迴 locale key parity／missing-key gate，完成 routed UI 殘留 literal 複掃，並補齊 Access Scopes、Account Sessions、SQL Review Rules、Setup Wizard 與 App Error Boundary 三語介面。Rule／scope／session stable code、帳號建立與規則更新 payload、backend error、原始 runtime error／stack 與 reload telemetry 保持原值；Global Error Boundary 位於 LanguageProvider 外層，因此直接使用已初始化 i18n instance，確保 provider 建立失敗時仍能顯示正確語系。刻意保留項目為品牌名、ID／SQL／IP／SSL、DB／tool／parameter identifiers 與技術 placeholder；無 caller 的 `FeaturePlaceholder` 不建立無 consumer 翻譯。繁中案例覆蓋 Setup payload、SQL Review mutation 與原始 runtime error；42 files／413 tests、lint 與 build 已通過。
- I6-B（已完成）：canonical 文件已同步現行三語架構與維護契約。[前端維護參考](../../reference/frontend-maintenance.md) 定義 resource、provider、翻譯邊界與新增頁面流程；[UI 設計規範](../../explanation/ui-design-guidelines.md) 定義語言入口、長文字響應式與三語視覺驗收；[前端 Routed Page 測試覆蓋](../../reference/frontend-routed-page-test-coverage.md) 定義 locale isolation、key parity、非英文 mutation payload 與語言切換不觸發副作用的測試要求。桌面／行動版三語手動 QA 與最終收尾已由 I6-C 完成。
- I6-C（已完成）：在本機登入環境以 `en`／`zh-TW`／`zh-CN` 驗證 1280×720 桌面版與 375×812 行動版。桌面版巡覽 Dashboard、Tickets／Change Plans 建立與清單、SQL Editor、Settings Query & Execution、Users、Binlog Export、Session Management、Table Schema Management、Access Scopes、Account Sessions 與 MySQL SQL Review Rules；行動版重點檢查 Dashboard、New Change Plan、SQL Editor、Session Management、Table Schema Management 與 SQL Review Rules。實際語言切換不改 route、保留 New Single Ticket 未提交 title，且 network buffer 只出現首次中文字型請求，沒有重新讀取應用 API；各頁無新 console error。QA 發現 SQL Review Rules 六欄表格缺少最小寬度，窄螢幕會壓縮並裁切控制項；現已使用 920px table minimum width 讓既有 scroll wrapper 可完整存取所有欄位，並加入回歸測試。最終 `npm run lint`、42 files／414 tests、`npm run build` 與 `git diff --check` 均通過；I1-I6 完成。

Gate：三份 locale key 一致、無已知 missing key、所有前端 gate 通過。

## 6. 測試策略

- 測試環境固定預設 `en`，既有英文 assertion 可逐頁平滑遷移。
- 基礎層測試 locale normalization、storage failure、非法值 fallback、`html lang` 與 runtime switch。
- resource 測試遞迴比較三種 locale 的完整 key set。
- routed-page 測試確保切換語言不清除表單、不改 route、不改 dynamic content。
- 針對中英文長度差異檢查 header、button、table、dialog 與 dropdown，不允許文字重疊或不可讀截斷。

## 7. 已知取捨

- 第一版 localStorage 無法跨瀏覽器或裝置同步，但不需要擴充帳號 API，影響面最小。
- 分階段遷移期間會暫時存在部分頁面英文、部分共用介面可切換的狀態；每階段必須在文件標明實際覆蓋範圍。
- 不採 runtime 繁簡轉換，翻譯維護量較高，但能保留兩地術語與文案差異。
- 不將 locale 放入 URL；本系統不是公開 SEO 網站，穩定既有 route 與書籤優先。
