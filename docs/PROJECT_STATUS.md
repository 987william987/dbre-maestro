# 專案目前狀態

> 最後更新：2026-12-14
> 本文件提供新 session 的快速上下文，不取代程式碼、reference 文件或 Git history。

## 專案目的

DBRE Maestro 是資料庫治理平台，集中管理 SQL 查詢、DDL／DML／Redis 工單、權限與審批、敏感資料遮罩、資料庫連線、Metadata、通知與稽核。前端是 React + Vite + TypeScript，後端是 Go；正式交付由根目錄 `Dockerfile` 產生單一 application image。

## 目前基線

- 前端 ESLint 已導入 type-aware 設定，涵蓋 `tsconfig.app.json` 與 `tsconfig.node.json`。
- `npm run lint`：0 errors、0 warnings。
- `npm test`：49 test files、508 tests 全部通過（2026-12-07 DDL 執行計畫完成後）。
- `npm run build`：通過；Vite 仍有既有的單一 chunk 超過 500 kB warning。
- 所有 30 個 render routes 已達到目前功能階段對應的 routed page 最低整合測試標準。
- `/`、`/settings`、`/sql-review-rules` 與 catch-all redirect 已有 route coverage。
- `AppErrorBoundary` 測試會刻意將 `NotFoundError` stack trace 寫到 stderr；suite 通過時不是測試失敗。

上述數字是 2026-10-11 在前端多語系 I6-C 本機 gate 完成時驗證的基線。新增或刪除測試後必須更新，不應永久假設數字不變。

## 最近完成

- 2026-12-14 DB 連線憑證可改由 AWS Secrets Manager 提供（見 [DB Connections](reference/db-connections.md#憑證來源手動或-aws-secrets-manager)）：每個 credential role 各自選擇「手動」或「AWS SM」，AWS SM 只存 secret 名稱或 ARN（migration `114_db_connection_credential_secret_ref`），所有取得帳密的路徑都經過 `ResolveCredential`，讀到的帳密快取 1 分鐘；儲存前實際讀取 secret，表單提供「讀取測試」（只回 username）。全域 SQL pool 改為 DSN 變更時重建，避免密碼輪替後持續用舊密碼重連。已知限制：認證失敗時不會主動重讀 secret。
- 2026-12-07 DDL 執行計畫（MySQL DDL 工單自動選擇執行方式）：工單進入待執行時，平台依 SQL 審查的探測結果為每句建議 Native／gh-ost／pt-osc（`onlineddl.SuggestPlan`，migration `110_ticket_execution_plans`），並標出需要人確認或需要人選擇方式的語句。整單執行（run mode `plan_batch`）、逐句執行、定時執行與審批後自動執行都受同一份計畫約束：需要人決定的語句未處理前不能執行；外部工具一律先通過 Dry-run（gh-ost 失敗改試 pt-osc）；原生 `ALTER TABLE` 的 session 加上 `STRICT_ALL_TABLES`。審批後自動執行由平台自行確認並依計畫執行，不能自動執行時一句都不執行（規則有執行人則通知，沒有則工單失敗並寫明原因）；自動執行沒有執行人，外部工具執行記錄的 `executor_id` 為 0（migration `111_online_ddl_platform_executor`）。工單詳情頁的語句列預設帶入建議方式，選擇並儲存即為確認，大表加唯一鍵／欄位縮小會先顯示三種方式的風險；Lark Execution 卡顯示計畫與執行進度，可確認計畫、暫停、恢復、取消、重試。SQL 審查另附註欄位變更是否可能改變資料（`ddl_column_change.safe`／`unsafe`）；gh-ost readiness 另檢查 `binlog_row_image`。API 的拒絕一律回 `code` 與說明原因、下一步的訊息。行為見 [Backend API 與權限](reference/backend-api-and-permissions.md)、[工單](reference/tickets.md#有執行計畫的-ddl-工單)、[SQL 審查規則](reference/sql-review-rules.md)。本機 gate：`go vet`、後端測試、前端 lint／test／build、`make test-sql-review-e2e` 52/52（含依計畫整單執行、審批後自動執行、gh-ost 失敗改用 pt-osc、嚴格模式）。
- 2026-11-09 工單列表與詳情查詢效能：生產環境非管理員（看不到全部工單）打開工單列表約 20 秒（log `ticket_visibility_scan_ms` 約 19,600），原因是逐張檢查候選工單時，每張都重查同一位使用者的權限群組、全部權限、自我審批／執行例外設定與工作流程快照；平台設定也是逐個 key 讀取（一次約 70 條查詢）。改為設定一條查詢讀完，並以只屬於單一請求的暫存（`access_cache.go`，僅列表與詳情啟用）共用權限資料；列表另外每批候選工單（100 張）用一條查詢預先讀回工作流程快照。本機以非管理員 fly（240 張候選）實測：列表查詢數 2,973 → 26、耗時 402ms → 7ms，可見工單（189 張）修改前後逐筆一致；工單詳情查詢數 197 → 35。
- 2026-11-09 SQL 語法錯誤訊息與工單詳情排版：一般工單與 Change Plan 解析失敗時，顯示編輯器裡的行號、欄位（以字元計算，中文不偏移）、出錯位置附近的文字與正確的語句序號；內建函式名稱與括號之間多了空格（如 `NOW ()`，MySQL 會當成呼叫自訂函式）時附上修正提示。原本 Change Plan 只回「SQL contains an invalid or unknown statement」，一般工單的語句序號是數整段 SQL 的分號而非數到出錯位置。工單詳情的 SQL 排版改用連線對應方言（原本通用方言把 `NOW()` 排成 `NOW ()`、拆開 `ON DUPLICATE KEY UPDATE`，複製後無法執行），並在排版改變內容或函式呼叫時改顯示原文；ticket detail 回應新增 `db_connection_type`。真實提交測試新增 B8、C9（36 個案例）。
- 2026-11-07 SQL 審查訊息多語系（見 [SQL 審查規則](reference/sql-review-rules.md#審查訊息與多語系)）：審查結果新增結構化 `issues`（規則代碼與參數，migration `106_review_result_issues`），前端依介面語系（en／zh-TW／zh-CN）組成訊息，系統與 MySQL 錯誤照原文；`message` 文字不變，舊紀錄照舊顯示；審查訊息的展開／收合按鈕改為多語系；真實提交測試新增 E1 檢查代碼與翻譯（34 個案例）。
- 2026-11-07 Change Plan 與一般工單共用 SQL 審查規則（見 [SQL 審查架構](explanation/sql-review-architecture.md)）：Change Plan 的 DDL 改走一般工單的 shadow 執行與規則評估（演算法判斷、索引規則）；預覽保留 DML 審查的 warning；執行前 gate 以真實表重審的結果（含 warning）寫入子工單；新增 ticket／Change Plan 規則一致性整合測試。端到端提交測試另修正既有 bug：Change Plan 預覽、審查快照、子工單審查結果原本各用一套狀態（passed／warn、passed／warning、pass／warn），快照驗證不接受 `warn`，導致含任何 warning 的 Change Plan 一律建立失敗（500）；現已統一為一般工單的 pass／warn／error，migration 105 轉換既有快照與早期子工單的 `passed`，並移除前後端的轉換程式（整張計畫的 `full_review_status` 屬不同概念，維持 passed／deferred／failed）；`full_table_scan` 改為 EXPLAIN `type` 為 `ALL` 或 `index` 都判定為全表掃描（原本漏抓 MySQL 8 沿主鍵掃全表的 UPDATE／DELETE，一般 DML 工單行為隨之改變）；新增可重跑的真實提交測試 `make test-sql-review-e2e`（31 個案例）。DDL 無法發現既有資料違反新約束已列入 [TODOS](TODOS.md)。
- 2026-11-06 SQL 審查依《數據庫開發規範》新增 21 條 MySQL 規則（migration `104_mysql_standard_review_rules`，見 [SQL 審查規則](reference/sql-review-rules.md)）：靜態規則涵蓋必要欄位、主鍵型別、欄位 COMMENT／NOT NULL、禁用型別、utf8mb3、collation、欄位層級字元集、命名、禁止自帶 ALGORITHM/LOCK；shadow 規則以實際執行判斷 MySQL 會選的演算法（COPY 或大表 INPLACE 重建提示改用 gh-ost／pt-osc），並檢查索引數量、複合欄位數、冗餘索引與 TEXT 前綴長度（門檻可設定）。上線前平台資料庫帳號需加 `PROCESS` 權限。
- 2026-11-04 Metadata 巡檢新增分區表與 INSTANT 版本：object scan 同一次執行內額外收集 InnoDB `TOTAL_ROW_VERSIONS`（Objects 頁新增 Instant 版本欄，≥52 黃、≥58 紅，上限 64）與 MySQL 分區表（新 Partitions 分頁）；RANGE 分區依時間型／自增主鍵／MAXVALUE 資料判斷即將不足並排在最前，詳情提供修復 SQL。告警天數與建議分區數可設定（預設 30 天、3 個）。新增 migration `103_db_metadata_partition_and_instant`。
- 2026-10-30 原生 DDL 等鎖保護（對應 2026-10-28 History DB INSTANT DDL MDL 排隊事故）：原生 MySQL/MariaDB DDL 執行前設定 session `lock_wait_timeout`（Settings › Query Execution，預設 1 秒），取不到 MDL 就以 1205 快速失敗，不再無上限排隊、堵住熱表；失敗語句標記 `lock_wait_timeout`，執行者可在工單詳情頁手動重試（每句上限預設 3、最多 10，failed 工單會重新開啟為逐句執行）。gh-ost／pt-osc、DML、PostgreSQL 與 Change Plan 子工單不套用。新增 migration `102_ticket_execution_lock_wait_retry`。另新增執行前檢查：送出原生 DDL 前在 writer 查目標表 MDL 持有者與超過門檻（`ddl_native_precheck_long_trx_seconds`，預設 3 秒）的長交易，有發現或無法檢查時提示執行者確認後仍可執行；不檢查 Aurora reader。
- 2026-10-29 工單與設定調整：Change Plan 建立開關由 `CHANGE_PLAN_CREATION_ENABLED` 環境變數改為 Settings › Query Execution 的 `change_plan_creation_enabled`（未設定時為關閉，儲存後立即生效、不需重啟）；工單列表新增 DB Connection／Database 搜尋並依表格欄位順序排列篩選框，篩選列固定單行、放不下的收進「更多篩選」；DDL Online 執行方式等下拉改用平台 `DropdownSelect`（新增 opt-in `menuPortal` 與 option `disabled`）；工單審批流程的審批／執行節點會顯示該階段的 comment（審批通過／審批駁回／執行備註／執行駁回），可點擊展開；並修正 Change Plan 自動駁回的子工單在審批流程被誤標為審批失敗；審批流程只標記流程停止的節點，之後的節點維持灰色（撤回不標紅、撤回原因掛在 Submitted 節點；有執行節點時 Complete 只代表正常完成），流程已結束的節點不再列出候選審批／執行者。Online DDL 只有單句 `ALTER TABLE` 可選 gh-ost／pt-osc，目標叢集未開 ROW binlog 時禁用 gh-ost（`GET /api/tickets/{id}/online-ddl/readiness`）；審查訊息改為固定寬度，只在內容被隱藏時提供展開。
- 頁面效能優化第 1-5 階段已完成：Dashboard／Tickets／Users 加入分段 timing；Tickets list 與 Users relations/bindings 移除 N+1；Dashboard 合併聚合查詢、採最多 4 個工作有限並行並補必要索引；所有 routed page API request 現可記錄安全的 page route/view attribution，並以離線 CLI 建立 latency p50/p95、request count 與 payload size 基線。第一份 Production 數值基線需待部署後累積足夠樣本，普通工單與既有 API 行為維持不變。
- 移除未掛 route 的舊 Export approve／reject handlers，縮小誤用面。
- 同步 backend API 與 permission reference，使其符合實際 routes。
- 導入前端 ESLint，修正 conditional hooks、floating promises 與 exhaustive dependencies。
- 修正 SQL Editor 離開頁面時的 render loop，以及 Filter Columns 無反應問題。
- 補齊 routed page 的 success、error、mutation、redirect 與已知回歸 coverage。
- 清查舊前端測試；沒有刪除仍具獨立意圖的案例，只合併重複的 AppShell route fixtures。
- 2026-10-15 MySQL SQL Review shadow validation 加速與修正：101 條跨 database `RENAME` 由逾時（45s，502／500）降至約 12.6 秒。複製 table 結構改為單一連線連續處理並與讀取來源重疊、跳過已確認不存在的 table、背景刪除 shadow、table metadata 批次查詢；普通工單每個來源 database 各用一個 shadow，`LIKE`／FK 引用一併改寫；複製失敗最多重試 2 次；shadow 連線不再跨操作持有，連線池上限 1 下多 block 與多人同時 review 不會卡死；連線池拆為 `DB_POOL_SHADOW_META_*`（平台 Meta DB，預設 4、上限 16）與 `DB_POOL_SHADOW_TARGET_*`（目標端，預設 1、上限 8；舊名 `DB_POOL_SHADOW_VALIDATION_*` 仍相容）。行為變更：Change Plan block 內的 DDL 指定其他 database 時與 DML 一樣以 `cross_database_dependency_unsupported` 阻擋。完整矩陣見 [SQL Review 資料庫解析測試矩陣](reference/sql-review-database-resolution-test-matrix.md)；孤兒 shadow 的人工清理見 [排查文件](how-to/troubleshoot-operations.md) 第 10 節。
- MySQL DDL shadow validation 已具備 credential-aware readonly connection pool；功能旗標 `DB_SHADOW_READONLY_POOL_ENABLED` 預設關閉，需先在 Testnet 啟用並觀察 timing 後再推至 Production。
- 前端已支援 Light／Dark／System，並以 semantic tokens 統一路由頁面、共用 UI、圖表與一般 CodeMirror editor；Admin Query Console 刻意維持固定 one-dark。
- 色彩主題已支援 Default／Ocean／Forest／Amber／Amethyst，與 Light／Dark／System 獨立保存並可任意組合。
- 已修正 theme migration 期間的 light sidebar 樣式回歸，以及 Dashboard 行動版 KPI 卡片被內容最小寬度裁切的問題。
- MySQL Binlog Export 已完成 T1-T7：共用 `my2sql` adapter、job/artifact schema、range snapshot、受控 worker、scoped API、含 preview／expiry／timestamp probe 的前端頁面，以及 runner、worker、repository、handler security 與 routed-page 自動測試。真實 MySQL integration fixture 屬 T8 驗收資產，目前已提前完成 Position／Time snapshot 驗證。
- Binlog timestamp probe 已改為前端逐檔串行、後端以 Go MySQL replication client 只讀取第一個 event 時間；不依賴 `mysqlbinlog` 或 MariaDB runtime。實測 Aurora 單檔約 0.84–1.01 秒，單檔 timeout 不會因 inventory 檔案數增加而擴大。
- Session Management S1 foundation 已完成：目標 route 為 `/dba-tools/sessions-management`；已加入獨立 operations credential、DB Connection UI/API 支援，以及 `read`／`kill`／`loop_kill` 三級權限。
- Session Management S2 已完成：後端會依 DB Connection engine 與 Settings 內的 AWS regions 即時呼叫 RDS／ElastiCache API；cluster 與 topology 回應必須由 connection 的 readonly/readwrite endpoint 證明 ownership。自訂 CNAME 或非 AWS target 不回退 inventory snapshot，後續 session 操作必須走每次套用 host/CIDR policy 的 manual target validation。
- Session Management S3 已完成：MySQL processlist、PostgreSQL `pg_stat_activity` 與 Redis `CLIENT LIST` 皆透過獨立 operations credential 讀取；AWS physical node 由 Session Management topology snapshot 解析，manual target 每次重驗 host policy。`/dba-tools/sessions-management` 已提供 target selection、手動 refresh、filter、truncation 與 protected session 顯示。
- Session Management S4 已完成：MySQL／PostgreSQL 支援單筆 Cancel Query 與 Terminate Session，Redis 支援 Disconnect Client。Destructive action 使用 AWS topology snapshot 或重新套用 manual host policy，再讀取 session 比對 identity；PostgreSQL 額外比對 `backend_start`。protected session 一律拒絕，結果寫入不含原始 SQL 的 audit。
- Session Management S5 已完成：MySQL／PostgreSQL 支援 database、SQL prefix 與 minimum age 限定的 preview／一次性批次 Cancel Query。60 秒 token 綁定 actor、connection、target 與 preview identity snapshot；執行時從 topology snapshot 解析 target 並重新驗證每筆 session，preview 後新出現或 identity 改變的 session 不會被取消。Token store 有數量上限且不保留 raw SQL。
- Session Management S6 已完成：loop-kill job 持久化於 Meta DB，以 `db_sessions.loop_kill` 控制建立／停止；具 interval、duration、max kills、同 physical node 單一 active job 與連續三次錯誤停止限制。Worker 每輪重驗 connection、operations credential，並從 topology snapshot 解析 target；原始 prefix 僅加密保留到終態，server restart 會把 running job 標記 interrupted 而不恢復。
- Session Management S7 已完成：頁面提供手動／2／5／10／30 秒刷新、hidden tab／離頁／target 切換時的 timer 與 request cleanup、session filters 與 client-side pagination、prefix preview／一次性 cancel、loop job 建立／列表／停止，以及 Redis／read-only／protected／truncated／empty／error states。
- Session Management S8 已完成：新增隔離 MySQL 8／PostgreSQL 16／Redis 7 integration fixtures，實際驗證 session list 與 cancel／terminate／disconnect，且只 signal 測試自行記錄 ID 的 session；安全 unit tests、Go／前端完整 gate 與 canonical 文件均已同步。
- Session Management 只在頁面首次載入或使用者手動 Refresh clusters 時掃描 AWS inventory；選 cluster、讀取 sessions 與 destructive action 共用該 snapshot。MySQL／PostgreSQL 的 session identity revalidation 與 signal 共用受控 operations credential pool，並輸出 target、session、signal、audit 與總耗時的 structured log；signal 前的 session identity 防誤殺檢查維持不變。
- Lark 工單互動卡片會保存成功投遞的 message ID，並依 review／execution stage 非同步同步原卡片狀態；原有 reviewer／executor recipient resolution 與重疊角色收到兩張卡的邏輯不變，卡片更新失敗不影響工單交易。
- Table Schema Management S1 foundation 已完成：新增 `table_schemas.read`／`table_schemas.sync` 權限、`internal/tableschema` limits/types/stable errors、受權限保護的 API skeleton，以及 `/dba-tools/table-schemas` route、導航與靜態頁面測試。
- Table Schema Management S2 已完成：以 readonly credential 與 metadata pool 取得 deterministic `SHOW CREATE TABLE` snapshot；SQL-aware lexer/scanner 只改寫 table identifier 與 AUTO_INCREMENT／engine／charset／collation／row format；capability discovery 由 MySQL server 實際回報。MySQL 5.7／8.0、generated expression、quoted content、partition executable comment 與 fuzz coverage 已加入。
- Table Schema Management S3 已完成：啟用 scoped MySQL connection、database 與 base-table metadata APIs，回傳來源 table options 與 foreign key dependencies；dependency analyzer 支援 deterministic DAG order、external dependency、跨 schema reference 與精準 cycle detection。
- Table Schema Management S4 已完成：Export preview 與直接 `.sql` download 共用 scoped readonly pipeline，依 dependency order 產生 deterministic DDL，支援整批 transformation 與 external dependency warning；request、timeout、單表／整批輸出大小、下載檔名與 audit redaction 均有界。Sync routes 在 S4 尚未啟用，現已由 S5-S6 接通；真實 MySQL 5.7／8.0 建表驗收已於 S8 完成。
- Table Schema Management S5 已完成：Sync preview 強制 Source readonly、Target readwrite 與雙邊 DB Scope，執行 target capability、fresh-table conflict 與 external dependency preflight；60 秒 bounded token 綁定 actor、完整 request、source DDL、dependency 與 target snapshot，僅能消耗一次。S6 建立 job 前必須透過 `RevalidateSyncPreview` 重跑完整 preflight，target conflict、missing dependency、source/capability drift 與 target scope/readwrite boundary 均有專項測試。
- Table Schema Management S6 已完成：新增 `090_table_schema_sync_jobs` migration、job/item model 與 repository 狀態機，具同 Target Connection/Database active unique lock、原子 job/items 建立、conditional claim、queued/running cancel、fail-fast item transitions、terminal lock release 與 restart interrupt。bounded worker 依 dependency order 執行、重驗 source DDL、CREATE 後回讀 target hash，並提供 cooperative cancel、持久化終態 structured timing 與 best-effort terminal audit；create/list/detail/cancel lifecycle API 具雙邊 scope 與 ID disclosure 防護。獨立 MySQL 8 fixture 已驗證 dependency order、partial success、preview 後 target race、cancel during blocked DDL 與 parent timeout；fixture 曾抓出 `CREATE` 失敗但因既有 table 可回讀而誤標 created 的 ownership bug，現已限制只有成功執行或 context 結果不確定時才採用回讀判定。
- Table Schema Management S7 已完成：retry API 只接受 failed／cancelled／interrupted job，並重新驗證 source DDL、dependency、external dependency、target capability、transformation 與 prior-created table ownership/hash；安全時只建立剩餘 items 的 linked job。Job list 具雙邊 connection scope、server-side count/pagination；UI 已完成 Export/Sync、searchable selection、transformation、preview/download、sync confirmation、job history/detail/cancel/retry、active polling 與 stale request cleanup。整合測試涵蓋 success、permission、empty、partial failure、cancel、retry drift、stale response、target conflict 與 dependency cycle。
- Table Schema Management S8 已完成本機驗收與文件同步：隔離 MySQL 5.7／8.0 fixture 驗證 mixed options、generated columns、indexes、foreign keys、partition，以及同 instance／跨 instance sync preflight；Aurora Testnet 尚未在本機驗證，操作 checklist 已列入使用手冊。
- DDL Online Execution O1 foundation 已完成：新增預設關閉的 `ddl_ghost_enabled`／`ddl_ptosc_enabled` Settings、run/event migrations、`internal/onlineddl` 狀態機與 stable errors、空 adapter interface，以及具 OCC、同 connection active lock、restart interruption、bounded event retention 的 repository；尚未註冊 tool execution API，也未改變 Native DDL 路徑。
- DDL Online Execution O2 已完成：TiDB AST 只接受單筆 MySQL `ALTER TABLE`，從 approved SQL 抽取 table identity/alter clause 並綁定原文 SHA-256；`v1` typed parameters 固定 defaults/ranges/互斥規則。原 metadata inspector 與 preflight token 已移除，compatibility 改由工具原生 dry-run／正式執行判定。
- DDL Online Execution O3 已完成：正式與本機 backend image 以 checksum 固定 gh-ost `1.1.6` 與 Percona Toolkit `3.7.1`；secret-safe adapters 使用 typed argv、0600 暫存 client config、過濾 environment、bounded/redacted output、version detection 與 process-group timeout cleanup。兩個 image 均通過真實 binary/runtime smoke；尚未註冊 API、persistent runner 或改變 Native DDL 路徑。
- DDL Online Execution O4 已完成：新增全域 concurrency 2、同 connection 串行的 persistent lifecycle runner，以及 conditional claim、heartbeat、phase/terminal persistence、startup recovery、shutdown interruption、panic/heartbeat/error handling 與 best-effort terminal audit。所有 lifecycle 由 fake executor 驗證；runner 尚未在 server 啟動，也未呼叫真實工具或資料庫 mutation。
- DDL Online Execution O5 已完成：managed executor 已串接受控 process、gh-ost socket pause/resume、pt-osc pause file、graceful/forced cancel、真實格式 progress parser與 2 秒 latest／10 秒 history persistence；所有 process exit 都必須經 read-only DDL/artifact verifier，七種 canonical 終態會原子保存 confidence 與 artifact summary。Restart discovery 保持 `interrupted` 並只回寫查核結果，不自動 resume 或 DROP。O5 階段尚未 production wiring、註冊 API 或提供 runtime tuning。
- DDL Online Execution O6 已完成：gh-ost 支援六項單欄位 typed runtime tuning，具 range/cross-field validation、per-process control serialization、OCC effective config、原子 before/after event 與持久化失敗反向補償；補償失敗回報 `outcome_unknown`。pt-osc 與 startup-only 參數明確不支援 runtime tuning；尚未 production wiring 或註冊 API。
- DDL Online Execution O7-A 已完成 handler contract：dry-run、read、pause、resume、cancel、runtime tuning routes 會重驗 ticket/execution 綁定、workflow eligibility、DB Scope、execution owner 與 OCC body，並使用 stable error mapping。
- DDL Online Execution O7-B 已完成 production coordinator 與 queue wiring：dry-run 直接執行工具原生 noop／`--dry-run`；manual statement Execute 直接攜帶 mode 與 typed parameters，external run 建立與 statement claim 同交易。Native、batch、scheduled 與 `auto_after_approval` 維持既有 Native 行為。
- DDL Online Execution O7-C 已完成 managed runner production wiring：resolver 綁定 approved SQL、readwrite credential、typed parameters與持久化 tool version；正常 exit 0 與 Native 一樣信任成功結果，cancel／失敗則以忽略 AUTO_INCREMENT counter 的執行前 DDL baseline 加 artifact inventory 分類。Terminal 會更新 execution 並依序接續 mixed batch；graceful shutdown 保存 interrupted/artifact evidence，restart 不 resume。Settings 關閉只阻止新 plan/queue，不中斷已 queued run。
- DDL Online Execution O7-D 已完成 Ticket Detail 與 Settings UI：每筆 manual DDL statement 可選 Native／gh-ost／pt-osc，external mode 具 typed parameters 與獨立 Dry run，點 Execute 時才送出 mode/parameters；active run 具 2 秒 polling、進度/outcome/artifacts、Pause／Resume／Cancel 及 gh-ost runtime tuning。Settings 顯示 pinned binary readiness/version。
- DDL Online Execution O8 本機 gate 已完成：隔離 MySQL 8 source/replica fixture 真實驗證 gh-ost／pt-osc 的 cut-over、小表／65,536-row copy、concurrent DML、Pause／Resume、Cancel/artifacts、credential/network failure 與 charset safety。pt-osc 固定 `--charset utf8mb4`、`--force` 與 `--recursion-method=none`；ASCII identifiers、中文／英文 metadata、utf8mb4 中文／emoji row data 及 latin1 table 保真均已通過。非 ASCII identifiers 與 metadata emoji 尚未保證支援；Aurora Testnet checklist 尚未執行，功能仍不得標為完整 Implemented。
- Online DDL process isolation 已補強：gh-ost throttle/socket/panic 與 pt-osc pause/config 使用每個 process 的獨立 work directory；現行單 replica application 以正規化 readwrite endpoint/port 串行同一 MySQL server 的 Dry run 與正式 run，避免多工單、重複 connection 或多 statement 的 tool files、replication client 與 database artifacts 互相干擾。多 application replica 前必須改為 Meta DB lease。
- DDL Online Execution 第一版不在 Lark 卡片顯示 mode、progress 或 tool status；既有收件、stage 與簡單工單狀態維持不變，後續需求已移至工程待辦。
- Data Archive（pt-archiver 資料歸檔）D1 foundation 已完成：外部工具安全執行 helper 抽成共用 `internal/toolexec`（onlineddl 行為不變）；runtime image 安裝 pt-archiver 3.7.1；migration 101 建立 task／run／event table 並授予 dba `data_archive.read`／`data_archive.execute`；Settings 新增預設關閉的 `data_archive_enabled` 與 pt-archiver readiness，`GET /api/dba-tools/data-archive/readiness` 已註冊。實測 `--bulk-insert` 會改壞二進位欄位，搬移模式將拒絕含二進位欄位的 table。D2 已完成 `POST /api/dba-tools/data-archive/preview`：WHERE 以 TiDB AST 檢查並標準化、source／dest 相容性檢查、真實 `pt-archiver --dry-run` 與第一批 SELECT 的 EXPLAIN、10 分鐘一次性 token；實測發現 purge 的 `--primary-key-only` 會忽略指定 index，待 D4 驗證改用 `--columns`。D3 已完成 task／run／event repository（dest 獨佔與 source 單一 active run 由 unique key 保證、OCC、startup interrupt、progress event 上限）、任務 CRUD 與 run 建立／查詢／停止 API，並以真實 MySQL integration 測試驗證；D4 已完成 runner：以 `@@server_uuid` 限制同一台 MySQL 一個、全平台兩個 run，progress 以 `--no-buffer-stdout` 即時寫入 events，Stop 走 sentinel、120 秒後終止 process group，終態依 `--why-quit` 對照（無法辨識一律 failed）。實測 purge 的 `--primary-key-only` 會忽略指定 index，改用 `--columns`；bulk delete 以 index 範圍刪除，搬移模式因此只允許 unique index。`make test-data-archive-integration` 以真實 pt-archiver 與兩台 MySQL 8 驗證 purge、Stop 後接續、同實例搬移與跨實例強制中斷後重跑。D5 已完成排程：每分鐘 claim 到期 cron 任務（錯過的到期時間只補跑一次），以任務 `updated_by` 重驗帳號、權限、雙邊 DB Scope 與任務本身，失敗記為帶原因的 skipped run。D6 已完成 `/dba-tools/data-archive` 頁面（任務列表、建立／編輯、preview 與 10 分鐘 token 倒數、輸入表名確認、run 詳情 2 秒 polling 與 Stop）與三語 i18n，並補上 `data_archive.read` 控管的連線／資料庫／資料表／index metadata API。瀏覽器三語 QA 與 nonprod 百萬列驗收（D9）尚未執行，見 [Data Archive 規格](specs/active/20261020-data-archive-spec.md)。
- 慢查詢治理後端（2026-11-17）：migration 107 授予 dba `slow_query.read`／`slow_query.write`；`/api/dba-tools/slow-queries` 以 `SLOW_QUERY_DSN`（Secrets Manager 或環境變數）另開連線池讀取 aurora_monitor 的慢查詢表（未設定時 `/status` 回 `enabled=false`，其他 API 回 404），PATCH 與 Lark 卡片 `slow_query_status` 按鈕可改治理狀態並寫 audit。尚需 DBA 手動授權 app user（見 [慢查詢治理規格](specs/active/slow-query-governance.md)），前端頁面另行實作。
- 慢查詢治理排程（2026-11-26，搬遷 M1）：migration 109 `slow_query_job_runs`；maestro 每分鐘檢查、每小時 :10 重算最近 3 小時的 `slow_query_hourly`／`slow_query_patterns` 並把已修復又出現的 pattern 轉為 regressed（取代 Lambda 的彙總與 `mark_notified` 復發判定）；Settings 新增「慢查詢治理」分頁（`/settings/slow-query`）管理開關、看執行紀錄與手動重算。開關預設關閉；prod／nonprod 需先補 `SLOW_QUERY_DSN` 帳號對 `slow_queries` 的 SELECT 與兩張彙總表的 INSERT 權限。每日／每週摘要為 M2（見 [搬遷規格](specs/active/20261126-slow-query-governance-migration-spec.md)）。
- 慢查詢摘要（2026-11-26，搬遷 M2）：maestro 每天 10:00、每週一 09:00（台北）先重算彙總再發每日／每週摘要卡片到 Settings 設定的群（`notification.Message.RawCard` 送原始 card JSON 2.0），卡片由 `slow_query_digest.go` 移植 Lambda v2.3，以 Lambda 產生的 golden JSON 測試逐字一致；排定後 6 小時內補發、失敗每 15 分鐘重試，同期不重發。Settings 頁新增摘要開關、群 chat id、排除帳號／cluster、Grafana datasource、預覽與立即發送。2026-11-27 起彙總改為每 10 分鐘（`period_key` 如 `2026-11-27T09:10`），彙總執行紀錄保留 7 天，Settings 頁摘要／彙總紀錄分開列。開關預設關閉。
- 慢查詢治理搬遷完成（2026-11-27，M3～M5）：nonprod、prod 同日切換，彙總、復發判定、每日／每週摘要只由 maestro 執行；10:00 每日摘要與 Lambda 比對一致後停用並刪除 Lambda `dba-slowquery-report-*` 與排程，`aurora_monitor` 只負責收集（dba_scripts_tool !36）。Lambda 原本的分區維護一併移除：**目前所有分區表（含 `slow_queries`、`slow_query_hourly`、`long_transaction_events`）只由 maestro 物件掃描檢查、由 DBA 手動擴建與刪除**；`slow_queries` 已手動預建到 2027-01-31、月分區表到 2027-02，自動擴建／刪除列為待辦（[TODOS](TODOS.md)）。

## 已知限制與尚未接入項目

- 根目錄 `make lint` 目前只執行 Go lint，尚未納入前端 ESLint。
- application image build 目前只執行前端 build，尚未把 ESLint 作為 image build gate。
- 尚未導入瀏覽器 E2E 與視覺回歸測試；目前決定延後，不是遺漏。
- 平台目前以單副本部署為前提；多副本限制見 [工程待辦](TODOS.md)。
- DDL 執行計畫在 Testnet 的驗收未完成：人工流程（網頁與 Lark 卡片的確認計畫、gh-ost 執行、從卡片執行）已於 2026-12-07 驗過；2026-12-08 的調整（Dry-run 改在輪到該句時才跑、Dry-run 失敗後重試、卡片新版面與「重試」、暫存表清理）只在本機驗證、尚未部署；卡片在工具執行中的暫停／恢復／取消、審批後自動執行的「目標表被鎖時重新檢查」「等鎖逾時自動重試」仍未驗。本機 e2e 的 gh-ost 因 Docker 連接埠對應一律失敗，gh-ost 相關行為只能在 Testnet 驗。待辦見 [工程待辦](TODOS.md) 第 12 項。
- Change Plan 的子工單不產生執行計畫，仍全部以 Native 執行。
- 外部工具執行期間的 Lark 卡片定時更新由行程內的計時器負責，服務重啟後不會接續，直到工單狀態改變或有人在卡片按「重新整理」。

## 下一步

MySQL Binlog Export、Session Management S1-S8 與 Table Schema Management S1-S8 均已完成；Table Schema Management 尚待 Aurora Testnet smoke checklist 的環境驗收，現行基線見 [active spec](specs/active/20261002-table-schema-management-spec.md)。

Change Plan 第一代 C1-C7 已完成既有行為保護、DDL／DML Application Service、Plan Foundation、Preview／Stage 編排、Deferred Review／冪等 Materialization、兩步驟 UI，以及隔離 MySQL 8 Meta DB fixture。該相容路徑仍保留給 legacy Plan；舊方案 C8 已停止，最終收尾併入 Hybrid H8。

Change Plan 清單已對齊普通工單的完整佇列可見性：一般使用者只看自己，Admin／DBA／all-permissions 可看全部；清單支援多欄搜尋、描述與提交者欄位，並可按需展開 Stage 與 child ticket。普通工單清單會標示並連回來源 Change Plan。

2026-10-08 Change Plan 簡化 Hybrid Review 已完成 H1-H8 本機實作與自動 gate：包含分類、prospective workspace、提交前 Preview、immutable Review snapshot、submit-time 原子建立全部 child tickets、persisted Stage execution gate、建立／詳情 UI、雙 MySQL integration fixture 與 rollout flag。`untrusted` DML 在 eligible 時重跑真實 schema Review，失敗以 `execution_precheck_failed` 將 Plan 收斂為 `failed` 且不建立 execution；Review snapshot 會保存原始 block／statement／line locator，prospective 與 execution precheck 錯誤可指回原始 SQL 且不顯示 `shadow_*` temporary schema。UI 會區分 approval、waiting upstream、precheck、executable、running 與 terminal，並持續標示 Beta。PostgreSQL 仍維持 deferred，Single Ticket SQL Review 未改變。Aurora Testnet 驗收尚未執行，Production rollout 尚未完成；決策理由與方案比較見 [Change Plan 規格](specs/active/20261006-change-plan-spec.md#2026-10-08-提交前-hybrid-review-修訂h1-h8-已完成)。

Change Plan Lifecycle L1-L7 已完成本機實作與 gate：repository 具備原子 Plan terminalization、child ownership 防護、child ticket 狀態收尾與 system audit。Coordinator 與 execution precheck 依 stable error code 將不可恢復錯誤收斂為 `failed`，將可恢復／未知錯誤收斂為 `needs_admin_attention`；commit 後才 best-effort 同步受影響 child ticket 的 Lark 卡片與 SSE。API 已提供 owner Withdraw、Admin／DBA Retry 與 failed-only Continuation，舊 `/cancel` 保留為 Withdraw alias。migration 099 已在確認無 legacy rows 後移除 `blocked/cancelled` constraint 值；真實 MySQL fixture 已覆蓋 failure 收斂、剩餘 child 收尾、Retry、executing conflict、continuation 與 concurrent coordinator。普通工單 production state machine、API 與 UI 未修改；Testnet rollout 尚未執行。

Tickets 導航已拆為 `All Tickets`、`New Single Ticket`、`All Change Plans`、`New Change Plan` 四個獨立入口；清單與建立頁不再使用頁內模式切換。舊 `/tickets?view=change-plans` 會相容導向 `/tickets/change-plans`。

前端多語系 I1-I2 已完成：導入 `i18next`／`react-i18next`，建立 `en`／`zh-TW`／`zh-CN` bundled resources、英文 fallback、localStorage preference、`html lang` 同步與 locale key parity 測試；AppShell 語言選單、導航、breadcrumb、sidebar、通知 header／類型／相對時間／Toast、登入方式、Theme／Color Theme、user menu，以及 21 個 Page Help route 的標題／摘要／aria-label／items 均已三語化。切換語言不會清除 Outlet 狀態、重讀通知 API或重建 SSE，通知 resource/title 等原始內容不翻譯；後續從 I3 共用 UI 與格式化開始，詳見 [前端多語系規格](specs/active/20261010-frontend-internationalization-spec.md)。

前端多語系 I3-A 共用控制項已完成：Pagination 範圍與上下頁、ConfirmDialog 預設確認／取消／處理中，以及 DropdownSelect 預設選擇、搜尋、選項 aria 與空結果已三語化。caller 明確傳入的 title、message、label 與 option 不會被共用元件改寫；測試環境會在每個案例前恢復英文預設，避免跨測試 locale 污染。`npm test` 41 files／380 tests、lint 與 build 均已通過。

前端多語系 I3-B 已完成：共用 Ticket `StatusBadge` 的 11 種 enum 狀態已三語化，狀態判斷、色彩、動畫及 legacy `interrupted` 對外顯示為 Failed／失敗的語意均未改變。Change Plan 與各 job 的獨立狀態集合不共用這份 mapping，留待對應領域階段處理；`npm test` 41 files／381 tests、lint 與 build 均已通過。

前端多語系 I3-C 已完成：日期、數字與 Dashboard UTC chart 日期顯示會跟隨 application locale，並已套用於共用 formatter、Dashboard、SQL Review 數值、Metadata 數值、Online DDL metrics 與 Audit timestamp。API ISO value、日期輸入與 Binlog 時區換算未改變；`npm test` 42 files／383 tests、lint 與 build 均已通過。

前端多語系 I3 已完成：I3-D 為 `LoadingBlock` 與 `SearchInput` 加入三語 fallback，同時保留 caller 明確傳入的業務文案。現行 EmptyState 與 validation 都是頁面領域內容，會在 I4／I5 隨頁面搬移，不新增無 consumer 的共用 abstraction；`npm test` 42 files／384 tests、lint 與 build 均已通過。

前端多語系 I4-A 已完成：Login 的帳密、MFA、Setup guard、SSO／Lark 固定介面文案已三語化，並以繁中登入案例確認 payload 與導頁行為不變；AuthContext／backend 回傳的原始錯誤不翻譯。Dashboard、Tickets、Change Plan 與 SQL Editor 仍待後續 I4 階段處理。

前端多語系 I4-B1 已完成：Dashboard 個人工作台、工單與 Query Access 表格固定文案已三語化；語言切換不會重新載入 Dashboard API，connection／ticket 等動態內容保持原值。高權限平台營運區塊與趨勢圖將於 I4-B2 處理。

前端多語系 I4-B2 已完成：Dashboard 高權限平台營運 metrics、empty states、metadata job status 與 Operations Trend 固定文案已三語化；timezone、資料庫錯誤、連線名稱與 backend aggregation key 維持原值。繁中 mode 測試確認圖表仍使用相同 series。

前端多語系 I4-C 已完成：All Tickets 的搜尋、狀態／類型 filters、欄位選擇、表頭、日期選擇器與 empty states 已三語化；API filter enum、工單內容與 Change Plan identifier 均保持原值。繁中測試確認 `pending_review` payload 不變；All Change Plans 專屬文案留待後續 Change Plan 階段。

前端多語系 I4-D1-A 已完成：New Single Ticket 的基本欄位、target 選擇、Query Access controls、SQL／Redis editor label、主要操作與提交狀態已三語化；ticket type、target identifiers、SQL 原文與 Query Access rule value 均保持原值。繁中案例確認 SQL Review 與 create payload 不變；Review 結果與 fallback errors 留待 I4-D1-B，Ticket Detail 留待 I4-D2。`npm test` 42 files／389 tests、lint 與 build 均已通過。

前端多語系 I4-D1-B 已完成：New Single Ticket 的 Review summary、parser／validation tables、展開控制、review status 顯示與 fallback errors 已三語化；review enum、SQL、API／DB／formatter 原始錯誤維持原值。測試確認 runtime 語言切換不會重新載入 connection API；Ticket Detail 留待 I4-D2。`npm test` 42 files／390 tests、lint 與 build 均已通過。

前端多語系 I4-D2-A 已完成：Ticket Detail 的 Approval Flow、Overview、Query Access details、SQL／statement results、Scopes、runtime／activity headers 與 debug trace 固定文案已三語化；ticket title／description、SQL、connection／database、review message 與 trace payload 保持原值。Mutation controls、rollback／Online DDL dialogs、activity detail 與 execution outcome 文案留待 I4-D2-B。`npm test` 42 files／391 tests、lint 與 build 均已通過。

前端多語系 I4-D2-B 已完成：Ticket Detail 的 mutation controls、確認視窗、rollback、activity detail、execution outcome 與 fallback errors 已三語化；API payload、capability、confirm 流程及 SQL／DB／tool／backend 原始錯誤維持不變。繁中撤回案例確認 reason payload 未被翻譯或改寫；Online DDL panel 本體留待 I5。`npm test` 42 files／391 tests、lint 與 build 均已通過。

前端多語系 I4-D3-A 已完成：New Change Plan 的 SQL Input、Review Results、Stage Preview、continuation、validation 與 fallback errors 已三語化；SQL、target identifiers、backend review message、preview hash 與 create／submit payload 維持原值。繁中 SQL Review 案例確認 payload 不會被翻譯或改寫；Change Plan 清單／詳情與 SQL Editor 仍待後續 I4 階段處理。`npm test` 42 files／392 tests、lint 與 build 均已通過。

前端多語系 I4-D3-B 已完成：All Change Plans 清單與 Change Plan Detail 固定文案及完整 Plan／Stage／Item／child ticket 狀態集合已三語化；狀態判斷、polling、權限與 mutation 仍只使用 stable code。Plan／ticket 編號、title、description、SQL、connection／database、backend error 與 API payload 保持原值；繁中案例確認 `failed` filter 與 Withdraw payload 不變。SQL Editor 留待下一個 I4 階段處理；`npm test` 42 files／394 tests、lint 與 build 均已通過。

前端多語系 I4 已完成：最後的 I4-E 已將 SQL Editor 一般 workspace 與 Admin Console 固定文案三語化，涵蓋資產瀏覽、查詢／停止、結果、History、Saved、Object Meta、匯出、Query Access 與 Sensitive Access。SQL／Redis command、所有 DB 識別值、query result、backend error、ticket number 與 API payload 保持原值；預設 `Query N` 只翻譯顯示值，workspace snapshot 不變。繁中案例確認 query payload 與 target ID 不變；`npm test` 42 files／395 tests、lint 與 build 均已通過。後續從 I5 管理頁面與 DBA Tools 開始。

前端多語系 I5-A1 已完成：DB Connections 清單、搜尋、建立／編輯 drawer、測試／刪除操作，以及 Detail 的 overview、database/account snapshot 固定文案已三語化；connection、endpoint、database、account、grant、credential role、API／DB error 與 mutation payload 保持原值。語言切換不會重新讀取 connection API；`npm test` 42 files／397 tests、lint 與 build 均已通過。

前端多語系 I5-A2a 已完成：Users 頁籤、使用者清單與狀態、基本 User Profile，以及建立／更新／刪除使用者的確認與 feedback 已三語化；username、email、Lark identifier、auth group label、permission code、DB scope 與 mutation payload 保持原值。當時拆出的 Auth Groups／Resources／effective access 已由 I5-A2b 完成，Query Access／Sessions／帳號控制已由 I5-A2c 完成；`npm test` 42 files／398 tests、lint 與 build 均已通過。

前端多語系 I5-A2b 已完成：Auth Groups、permission catalog、direct permissions／DB Scope、Resources 與 effective access 的固定文案、確認摘要與 mutation feedback 已三語化。Permission catalog 保留 stable key 與英文 metadata 作搜尋契約，顯示時翻譯 module／action／description，並支援 key、英文及當前語系搜尋；group key、user／connection identifier 與 API payload 保持原值。繁中建立 Auth Group 測試確認中文顯示與 user IDs、permission key、DB scope IDs 未被翻譯或改寫；當時尚未涵蓋的 Query Access／Sessions／帳號控制已由 I5-A2c 完成。`npm test` 42 files／398 tests、lint 與 build 均已通過。

前端多語系 I5-A2c 已完成：Query Access 規則、Sessions，以及 MFA／帳號控制的固定文案與 mutation feedback 已三語化；subject type、effect、status、session ID、scope pattern、duration value、permission key、API payload 與 backend `ApiError.message` 均維持原值。繁中 Query Access 建立失敗案例確認表單保留且 mutation payload 未被翻譯或改寫；I5-A2 Users 管理頁範圍至此完成。`npm test` 42 files／398 tests、lint 與 build 均已通過。

前端多語系 I5-A3a 已完成：Settings 共用 tabs、載入／儲存 feedback，以及 Workflow Safety Exceptions／Rules／validation／effective preview 已三語化；rule、enum、permission、auth group、connection identifiers 與完整設定 payload 保持原值，語言切換不會重新載入 Settings APIs。當時拆出的 Scans 已由 I5-A3b 完成，Query & Execution 已由 I5-A3c 完成；`npm test` 42 files／398 tests、lint 與 build 均已通過。

前端多語系 I5-A3b 已完成：Settings 的 Database Account、AWS Inventory 與 Object Metadata scan 介面已三語化；connection／DB type、region、engine、cron、timezone 與設定 payload 保持原值。繁中儲存案例覆蓋三類 scan enablement、connection IDs 與 schedule；當時尚未涵蓋的 Query & Execution 已由 I5-A3c 完成。`npm test` 42 files／399 tests、lint 與 build 均已通過。

前端多語系 I5-A3c 已完成：Settings Query & Execution 的 SQL Editor／Admin Console／Export timeout、Online DDL readiness 與 MySQL rollback 介面已三語化；數值、tool mode/version、rollback engine/path/limits 與設定 payload 保持原值。繁中 mutation 案例覆蓋 gh-ost／pt-osc、timeout 與 rollback contract；當時尚未涵蓋的 Integrations 已由 I5-A3d 完成。`npm test` 42 files／399 tests、lint 與 build 均已通過。

前端多語系 I5-A3d 已完成：Settings Integrations 的 Lark 通知、互動式工單卡片、callback mode、Lark OAuth 與 OIDC SSO 介面已三語化；callback／site enum、App／Client ID、URL、scope、secret 空值與 configured flags，以及完整設定 payload 保持原值。繁中 mutation 案例覆蓋既有 secret 留空保留契約；I5-A3 Settings 四個 route 至此全部完成。`npm test` 42 files／400 tests、lint 與 build 均已通過。

前端多語系 I5-A4 已完成：Audit Logs 的篩選、日期、表格、分頁、詳情、action／resource 顯示與匯出 feedback 已三語化；stable code、actor／resource、ISO 日期、原始 audit details、backend error 與 API payload 保持原值。繁中案例確認 list/export filter contract 不受翻譯影響，語言切換不會重新讀取 Audit API；`npm test` 42 files／401 tests、lint 與 build 均已通過。

前端多語系 I5-A5 已完成：DB Metadata Inventory／Objects 的 tabs、搜尋、filter、可見欄位、table、sorting、empty state 與 fallback error 已三語化；engine／role／mapping code、AWS identifiers、connection／database／schema／table、endpoint、tags、數值、時間與 filter／sort key 保持原值。繁中案例覆蓋兩頁原始 snapshot 顯示及單次 API 載入契約；`npm test` 42 files／403 tests、lint 與 build 均已通過。

前端多語系 I5-A6 已完成：Masking Rules 管理頁的 Global Rules、Unmask Whitelist、Redis Sensitive Prefix 清單與三套 CRUD／toggle 介面，以及 Mask DSL Guide 的結構、mode、範例、Whitelist 配合方式與建議流程均已三語化。masking stable code、JSON／regex／mode 技術範例、DB identifiers、Redis prefix／reason 與 mutation payload 保持原值；繁中案例覆蓋建立規則 payload 與 DSL 原始內容。`npm test` 42 files／405 tests、lint 與 build 均已通過。

前端多語系 I5-A7 已完成：Scheduled SQL Reports 的表單、target metadata、收件人、報表清單、run history、empty state 與操作回饋已三語化；SQL、cron、timezone、DB identifiers、recipient identity、run status、backend error 與 mutation payload 保持原值。繁中案例確認完整建立 payload 不受語系影響；`npm test` 42 files／406 tests、lint 與 build 均已通過。

前端多語系 I5-B1 已完成：MySQL Binlog Export 的範圍與 filters、inventory／timestamp probe、job lifecycle、status／phase、artifact preview／download 與 validation 已三語化；binlog filename／position／timestamp／timezone、DB／table、SQL、DML／job stable code、backend error 與 API payload 保持原值。繁中 Position mode 案例確認完整建立 payload 不受語系影響；`npm test` 42 files／407 tests、lint 與 build 均已通過。

前端多語系 I5-B2 已完成：Session Management 的 target／topology、session read／filter、單筆 destructive action、SQL prefix preview／batch cancel 與 loop-kill lifecycle 固定文案已三語化；connection／cluster／host、session identity、SQL／prefix、engine／job status code、preview token、backend error 與 API payload 保持原值。繁中 Cancel Query 案例確認完整 target 與 identity payload 不受語系影響；`npm test` 42 files／408 tests、lint 與 build 均已通過。

前端多語系 I5-B3 已完成：Table Schema Management 的 Export／Sync、metadata 選擇、transformation、preview／download、同步確認與 job lifecycle 固定文案已三語化；DDL、DB identifiers、capability values、preview token、job status／error code、backend error 與 API payload 保持原值。繁中 Sync 案例確認 preview-to-job payload 不受語系影響；`npm test` 42 files／409 tests、lint 與 build 均已通過。

前端多語系 I5-B4 已完成：Ticket Detail 的 Online DDL execution panel 已將 execution mode、gh-ost／pt-osc 設定、dry-run、執行控制、progress metrics 與 runtime tuning 固定文案三語化；SQL、tool output、mode／status／phase／error code、artifact JSON、parameter key/value、OCC version 與 API payload 保持原值。語言切換不會重建 polling；繁中 gh-ost 案例確認 dry-run 與 execute parameters 不受翻譯影響。`npm test` 42 files／410 tests、lint 與 build 均已通過。

前端多語系 I6-A 已完成：沿用既有 locale key parity／missing-key gate，完成 routed UI 殘留文案盤點，並補齊 Access Scopes、Account Sessions、SQL Review Rules、Setup Wizard 與 App Error Boundary 三語介面。Rule／scope／session code、setup／rule mutation payload、backend error、runtime error／stack 與 reload telemetry 均保持原值；品牌名、ID／SQL／IP／SSL、DB／tool／parameter identifiers 與技術 placeholder 刻意不翻譯。繁中案例覆蓋 Setup payload、SQL Review mutation 與 Error Boundary 原始錯誤；`npm test` 42 files／413 tests、lint 與 build 均已通過。I6-B 將同步 UI／維護／routed-page reference 文件，I6-C 再做桌面與行動版三語 QA。

前端多語系 I6-B 已完成：前端維護參考已加入 locale resource、provider、資料／錯誤／stable code 翻譯邊界與新增頁面檢查；UI 設計規範已加入語言入口、長文案響應式與三語視覺要求；routed-page 測試文件已加入 locale isolation、key parity、非英文 mutation payload 與切換語言不得產生副作用的契約。桌面／行動版三語手動 QA 與最終 gate 已由 I6-C 完成。

前端多語系 I6-C 已完成：以 English／繁體中文／簡體中文在 1280×720 與 375×812 實際驗證登入、Dashboard、Tickets／Change Plans、SQL Editor、Settings、Users、三個 DBA Tools、Account 與 SQL Review Rules 等高風險 routes；語言切換保持 route 與未提交表單值，且未重新請求應用 API。行動版 QA 發現 SQL Review Rules 六欄表格被壓縮後裁切控制項，已改為受控水平捲動並補回歸測試。`npm run lint`、42 files／414 tests、`npm run build` 均通過；I1-I6 至此完成。

1. 依 [Change Plan Hybrid Review 驗收手冊](how-to/verify-change-plan-hybrid-review.md) 執行 Testnet shadow comparison 與 rollout 驗收。
2. 依 [Online DDL 驗收手冊](how-to/verify-online-ddl-execution.md) 執行 Aurora Testnet 分階段驗收並保存可追溯結果。
3. 在 Aurora Testnet 執行 Table Schema Management smoke checklist 並保存驗收結果。
4. 評估將前端 lint gate 接入 Makefile 與 application image build。
5. 需要更高 UI 信心時，再分階段導入 Playwright E2E 與視覺回歸。
6. 長期技術債與部署準備事項見 [工程待辦](TODOS.md)。

## Canonical 文件

- 模組位置與修改入口：[專案導覽](explanation/project-map.md)
- 系統邊界與資料流：[架構總覽](explanation/architecture-overview.md)
- UI 目標態：[UI 設計規範](explanation/ui-design-guidelines.md)
- 現行 API 與權限：[後端 API 與權限對照](reference/backend-api-and-permissions.md)
- 前端測試標準：[前端 Routed Page 測試覆蓋](reference/frontend-routed-page-test-coverage.md)
- 文件分類與完整索引：[文件總覽](README.md)
- 尚未排程的工程工作：[工程待辦](TODOS.md)

## Session 交接

- 已提交的事實以 Git history 與 canonical 文件為準。
- 尚未完成的短期工作可在 session 結束時使用 `context-save` 保存，新 session 使用 `context-restore` 恢復。
- checkpoint 是本機交接資料，不可取代 repository 內的狀態與 reference 文件。
