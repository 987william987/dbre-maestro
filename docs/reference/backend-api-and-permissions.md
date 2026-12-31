# 後端 API 與權限對照

本文件整理目前主要導航頁、route guard 與後端 API permission gate 的對應關係。

## 導航頁與 route guard

| 頁面 | Route | 前端可見條件 |
|---|---|---|
| Tickets | `/tickets` | `tickets.read` |
| New Ticket | `/tickets/new` | `tickets.apply` |
| SQL Editor | `/sql-editor` | `sql_editor.read` |
| Scheduled Reports | `/scheduled-sql-reports` | `scheduled_sql_reports.read` 或 `scheduled_sql_reports.write` |
| MySQL Binlog Export | `/dba-tools/binlog-export` | `binlog_exports.read` |
| Table Schemas | `/dba-tools/table-schemas` | `table_schemas.read` |
| Account Sessions | `/account/sessions` | 已登入 |
| Users | `/users` | `users.read` 或 `users.write` |
| Auth Groups | `/users/groups` | `users.read` 或 `users.write` |
| Resources | `/users/resources` | `users.read` 或 `users.write` |
| DB Connections | `/db-connections` | `db_connections.read` 或 `db_connections.write` |
| DB Metadata | `/db-metadata/inventory`、`/db-metadata/objects` | `db_metadata.read` |
| Masking Rules | `/masking-rules`、`/masking-rules/dsl-guide` | `masking_rules.read` 或 `masking_rules.write` |
| SQL Review Rules | `/sql-review-rules/mysql`、`/sql-review-rules/postgresql`、`/sql-review-rules/redis` | `sql_review.read` 或 `sql_review.write` |
| Audit Logs | `/audit-logs` | `audit_logs.read` 或 `audit_logs.write` |
| Settings | `/settings` | `settings.read` 或 `settings.write` |

## 設計原則

- 導航頁大多遵循 `*.read` / `*.write`
- `SQL Editor` 與 `Tickets` 的頁面入口使用 `*.read`，工作流動作用動作型 permission
- 實際可作用資料源仍受 DB Scope 限制
- 前端 route guard 只做 UX gating，真正安全邊界在後端
- admin user 與 all-permissions auth group 必須透過統一 helper 永遠取得完整 permission、DB Scope 與 grant 類能力

## 核心 permission 清單

| Permission | 用途 |
|---|---|
| `users.read` / `users.write` | Users / Auth Groups / Resources |
| `db_connections.read` / `db_connections.write` | DB Connections |
| `db_metadata.read` | DB Metadata |
| `masking_rules.read` / `masking_rules.write` | Masking Rules + Whitelist |
| `sql_review.read` / `sql_review.write` | SQL Review Rules |
| `audit_logs.read` / `audit_logs.write` | Audit Logs |
| `settings.read` / `settings.write` | Settings |
| `tickets.read` | 進入 Tickets workspace，查看自己被允許看到的工單 |
| `tickets.apply` | 建立 DDL / DML / Redis / Query Access 工單 |
| `tickets.review` | 審核 DDL / DML / Redis / Query Access 工單 |
| `tickets.execute` | 執行 DDL / DML / Redis 工單 |
| `sql_editor.read` | 進入 SQL Editor workspace |
| `sql_editor.query` | 執行 SQL Editor 查詢、查詢歷史、收藏與 metadata API |
| `sql_editor.admin` | 啟用並使用獨立的管理員 console，以 readwrite credential 直接執行單一 statement |
| `sql_editor.export` | 從 SQL Editor 建立 export 工單 |
| `sql_editor.export_review` | 審核 export 工單 |
| `sql_editor.sensitive_apply` | 建立 sensitive access 工單 |
| `sql_editor.sensitive_review` | 審核 / 撤銷 sensitive access |
| `scheduled_sql_reports.read` | 進入 Scheduled SQL Reports，查看報表與 run history |
| `scheduled_sql_reports.write` | 建立、更新、啟用、停用、刪除 Scheduled SQL Reports |
| `global.sensitive` | 永久繞過 masking |
| `binlog_exports.read` | 查看 scoped MySQL connections、binlog inventory、export jobs 與 artifacts |
| `binlog_exports.execute` | 建立、取消與重試 scoped MySQL Binlog Export jobs |
| `db_sessions.read` | Session Management AWS live topology 與即時 session 查詢 |
| `db_sessions.kill` | Session Management 單次 cancel query、terminate session 或 disconnect Redis client |
| `db_sessions.loop_kill` | 建立與停止有期限、受 kill 數量限制的 Session Management loop-kill job |
| `table_schemas.read` | 進入 Table Schemas，並在後續階段預覽及下載 scoped MySQL table schema |
| `table_schemas.sync` | 在後續階段預覽、建立、取消與重試 scoped MySQL table schema sync job |
| `data_archive.read` | 查看資料歸檔 readiness；後續階段可查看 scoped 歸檔任務、run 與日誌 |
| `data_archive.execute` | 後續階段建立、修改、執行與停止 scoped pt-archiver 歸檔任務 |
| `slow_query.read` | 查看慢查詢治理（aurora_monitor 收集的 slow query pattern、趨勢與治理狀態） |
| `slow_query.write` | 修改慢查詢 pattern 的治理狀態、owner、工單連結、備註與靜音期限；也是 Lark 卡片慢查詢按鈕的必要權限 |

## Admin / All Permissions 工程規範

新增 API 或 workflow 時，必須遵守以下規則：

| 權限類型 | 必須使用的後端 helper | 原因 |
|---|---|---|
| 頁面 / API permission | `GetEffectivePermissionKeys()` | 內建 admin user / all-permissions auth group 展開 |
| DB connection scope | `GetEffectiveDBConnectionIDs()` | 內建 admin user / all-permissions auth group 可作用所有 connection |
| 額外授權表，例如 query access grant | `HasAllPermissions()` | grant 檢查前先放行平台全權限身分 |

不要在 handler 或 service 內自行判斷 `admin` 字串，也不要只查新功能自己的 grant table。只查 grant table 會導致 admin user / admin auth group 在新功能中被誤擋。

## API 入口

所有主要 API 都掛在 `/api` 下，路由集中定義於 `backend/cmd/server/main.go`。

### 錯誤回覆的狀態碼

`5xx` 只用在平台自己出問題，或平台解釋不了的失敗（例如中繼資料庫錯誤）。呼叫端可以自行處理的情況回 `4xx`，並在 `error` 說明原因與下一步：

- **目標資料庫說物件不存在或沒有權限**：SQL Editor Metadata（表清單、欄位、表定義）與遮罩白名單的 metadata 讀取，資料庫／schema／表不存在（MySQL 1049／1051／1146，PostgreSQL `3D000`／`3F000`／`42P01`）回 `404`；平台的唯讀帳號沒有權限（MySQL 1044／1142／1143，PostgreSQL `42501`）回 `403`；逾時或請求被取消回 `408`；Redis 連線查表定義回 `422`。
- **名稱重複**：建立或修改遮罩規則、遮罩白名單、Redis 敏感 key 前綴、DB 連線、權限群組，以及修改使用者的 username／email，與既有資料衝突時回 `409`。DB 連線的名稱只在未刪除的連線之間不可重複，已刪除的連線不佔用名稱。
- **匯出下載**：見 [tickets](tickets.md) 的 Export Download。
- **資料歸檔的表清單**：資料庫名稱不合法回 `400`。
- **平台用不了的連線**（SQL 編輯器查詢與管理員模式、資產樹與物件搜尋、送審的 SQL 審查、資料表結構、資料歸檔、Binlog 匯出、連線階段、DDL 統計預熱）一律分成兩種，回應帶 `code`，訊息寫出連線名稱與下一步，不帶撥接的位址（完整錯誤寫在 log）：
  - `424 target_unreachable`：連不上目標庫（連線被拒、沒有回應、主機名解析不到、連線中斷）。平台本身正常，所以不是 `5xx`；`502`／`503`／`504` 保留給 ingress 在平台本身無法服務時使用，前端看到這三個代碼會提示「服務暫時無法使用」。
  - `422 target_account_rejected`：目標庫拒絕平台的帳號或 TLS 設定（密碼錯、來源主機不被允許、帳號鎖定或密碼過期）。重試不會好，要 DBA 到資料庫連線頁修正。
  - SQL 審查與連線測試本來就是回報結果（`200`），原因寫在各自的結果裡；連線測試逐個帳號說明是連不上還是被拒。
  - 這些入口解釋不了的失敗回 `500` 並記錄原因，不再回 `502`。
- **DBA 工具對目標庫的操作**（資料表結構匯出與同步預覽、DDL 統計預熱、資料歸檔預覽、Binlog 匯出、連線階段的取消／終止）：目標庫回報資料庫或表不存在回 `404`、帳號沒有權限回 `403`，訊息帶出目標庫的原文；資料歸檔的 WHERE 在目標庫執行時被拒回 `422`（`statement_rejected`）；目標庫沒開 binlog 回 `422`；要終止的連線已經結束回 `409`。
- **PostgreSQL 的 Metadata 搜尋索引**：唯讀帳號連不進去的資料庫會被略過並列在 `skipped_databases`，其餘資料庫照常回傳；全部都讀不到時才回錯誤。
- **用戶端自行中斷的請求**：瀏覽器取消仍在進行的請求（例如自動重新整理的頁面取消上一次請求）時，handler 可能已經寫出 `5xx`；request log 把這種請求記為 `499`，不算伺服器錯誤。

### Auth

| API | Gate |
|---|---|
| `POST /api/auth/login` | 無 |
| `POST /api/auth/mfa/verify` | MFA challenge token |
| `POST /api/auth/refresh` | 無 |
| `GET /api/auth/me` | 已登入 + active |
| `POST /api/auth/logout` | 已登入 + active |
| `GET /api/auth/sessions` | 已登入 + active |
| `DELETE /api/auth/sessions/{id}` | 已登入 + active |
| `DELETE /api/auth/sessions` | 已登入 + active |

### Tickets

| API | Gate | 備註 |
|---|---|---|
| `GET /api/tickets` | `requireTicketsRead` | 實際結果仍受 ticket access 控制；篩選參數 `status`（可用逗號給多種狀態，例如 `failed,stopped,interrupted`，符合任一種即列出）、`type`、`ticket_no`、`title`、`submitter`、`db_connection`（連線名稱模糊比對）、`database`（資料庫名稱模糊比對）、`from`、`to` |
| `GET /api/tickets/workflow-dashboard-summary` | `requireTicketsRead` | 回傳目前使用者可見的 workflow dashboard 聚合資料 |
| `GET /api/tickets/{id}` | `requireTicketsRead` | 實際結果仍受 ticket access 控制；DDL detail 同時回傳 `online_ddl_runs`、不含 secret 的 mode enablement，以及 `online_ddl_eligible_execution_ids`（可用 gh-ost／pt-osc 的語句，僅單句 `ALTER TABLE`，與 dry run／執行共用 parser） |
| `GET /api/tickets/{id}/progress` | `tickets.read` + 與詳情相同的可見性檢查。只回傳執行期間會變動的部分：`status`、`updated_at`、`executions`（不含 `sql_stmt`）、`execution_rollbacks`（狀態、筆數、大小，不含回滾語句）。執行中的 DML 工單詳情頁以它更新畫面 |
| `GET /api/tickets/connections` | `requireTicketsApply` | DB 清單再受 DB Scope 過濾 |
| `GET /api/tickets/connections/{id}/databases` | `requireTicketsApply` | 目標 DB 或 Redis DB index 選單 |
| `POST /api/tickets/review` | `requireTicketsApply` | SQL / Redis review、parser、policy、validation。MySQL DDL 的影子表驗證結果會保留 5 分鐘（最多 200 筆，存在單一 app 行程的記憶體中）：審查後直接送單、或重複審查相同內容時重用，不再重建影子表（分區多的表建影子表需數秒）。只有連線、資料庫、語句、審查規則、metadata 快照中的表統計，以及目標資料庫各表的定義時間（`information_schema.TABLES.CREATE_TIME`）都相同時才重用；含錯誤的結果、跨資料庫的語句、讀不到目標庫時不重用。重用時 log `mysql ddl shadow validation reused` |
| `POST /api/tickets/retry-workflow-resolution-batch` | `requireSettingsWrite` | 批次重試需要管理員處理的 workflow resolution |
| `POST /api/tickets` | `requireTicketsApply` | 建立 DDL / DML / Redis / Query Access 工單；不接受 `sql_export` 與 `sensitive_query_access` |
| `POST /api/tickets/{id}/approve` | `requireTicketWorkflowReview` | 依 ticket type 二次檢查 reviewer 權限 |
| `POST /api/tickets/{id}/reject` | `requireTicketWorkflowReject` | reviewer 可拒絕；DDL / DML / Redis 的 DBA 也可於 `approved` / `pending_execution` 階段拒絕 |
| `POST /api/tickets/{id}/withdraw` | `requireTicketsApply` | 僅 submitter 可於 `pending_review` 收回 |
| `POST /api/tickets/{id}/execute` | `requireTicketsExecute` | 只適用 DDL / DML / Redis |
| `POST /api/tickets/{id}/stop` | `requireTicketsExecute` | 停止執行中 ticket |
| `POST /api/tickets/{id}/executions/{executionID}/execute` | `requireTicketsExecute` | 執行單一 statement；無 body 或 `mode=native` 走原生 DDL，`mode=gh-ost/pt-osc` 會驗證 typed parameters 並原子建立 queued run；handler 仍會檢查 executor eligibility |
| `POST /api/tickets/{id}/executions/{executionID}/stop` | `requireTicketsExecute` | 停止單一執行中的 statement；handler 仍會檢查 executor eligibility |
| `POST /api/tickets/{id}/ddl-precheck` | `requireTicketsExecute` | 原生 DDL 執行前檢查（advisory）：body `execution_id` 選填，未帶時檢查所有 pending statement；回傳目標表 MDL 持有者、長交易與無法檢查的原因；需 executor eligibility（或 lock wait 重試資格）；非 clear 結果寫入 `ticket_ddl_precheck_warning` audit。Lark 卡片的 MySQL DDL「Execute」在執行前於後端跑同一檢查（最多等 2 秒，超時視為無法檢查）：clear 直接執行，否則卡片顯示結果與「仍要執行」（`ticket_execute_confirmed`）/「取消」；「仍要執行」距檢查超過 10 分鐘時重新檢查；非 MySQL DDL 不檢查、直接執行 |
| `POST /api/tickets/{id}/ddl-stats-warmup` | `requireTicketsExecute` | ADD/DROP COLUMN 統計資訊預熱與擋表時間預估（advisory）：body `execution_id` 選填，未帶時涵蓋所有 pending statement；只對 ADD/DROP COLUMN 的目標表在同一連線（先設 `lock_wait_timeout`）重複 `ANALYZE TABLE`，最多 5 次、比上一次快不到 20% 即停、總時間 30 秒內不再開新一輪；回傳每表各輪耗時、`estimated_block_ms`（最後一輪）與 `stop_reason`；需 executor eligibility（或 lock wait 重試資格）；只支援 MySQL；寫入 `ticket_ddl_stats_warmup` 稽核。原生 DDL 實際執行 ADD/DROP COLUMN 前也會自動以相同規則預熱（失敗不阻擋執行），預熱耗時寫入 execution 的 `stats_warmup_ms`，不計入 `duration_ms`。原生 DDL 單句執行一律先顯示執行前檢查確認框，可在框內手動預熱。 |
| `POST /api/tickets/{id}/executions/{executionID}/retry-lock-wait` | `requireTicketsExecute` | 重試因 `lock_wait_timeout`（MySQL 1205）失敗的原生 DDL statement：只限非 Change Plan 的 DDL 工單、未達 `ddl_native_lock_wait_max_retries`，並套用 executor eligibility；成功時 failed 工單重新開啟為 `executing`（逐句執行模式），寫入 `ticket_statement_lock_wait_retry` audit 並同步 Lark 卡片 |
| `POST /api/tickets/{id}/online-ddl/dry-run` | `requireTicketsExecute` | body 以 `execution_id` 指定 approved DDL statement；使用 readwrite credential 執行 gh-ost noop 或 pt-osc `--dry-run`，回傳受限且遮罩後的工具輸出；結果不限制正式執行 |
| `GET /api/tickets/{id}/online-ddl/readiness` | `requireTicketsExecute` | 僅限可執行該 DDL 工單的使用者；以 readwrite credential 唯讀查詢目標叢集 `log_bin`、`binlog_format` 與 `binlog_row_image`，回傳 `checked` 與 `ghost_binlog_ready`（binlog 開啟、格式為 ROW 且 row image 為 FULL 才為 true），不寫 audit。前端在 gh-ost 已啟用且工單待執行時呼叫，`ghost_binlog_ready=false` 時禁用 gh-ost；讀不到（`checked=false`）時維持可選，由 gh-ost preflight 報錯 |
| `GET /api/tickets/{id}/execution-plan` | `requireTicketsRead` | 看得到該工單的使用者皆可查詢；回傳 `items`，每句 DDL 一筆：建議的執行方式（`native`／`gh-ost`／`pt-osc`，需人工時為空）、參數、類別、原因、狀態（`needs_manual`／`needs_confirm`／`confirming`／`confirmed`）。MySQL DDL 工單進入待執行時產生，待執行工單查詢時若尚未產生會補建；其他工單回空清單。工單詳情 `GET /api/tickets/{id}` 的回應也帶同一份清單（`execution_plan`），工單頁面由此顯示每句的建議方式與狀態。整單執行尚未依計畫。每個項目的 `reasons` 另含 `table`、`table_bytes`、`table_rows`：計畫產生時從目標庫 `information_schema.TABLES` 讀到的目標表名稱、資料加索引的大小與估計列數（讀不到時只有 `table`），Lark 卡片詳情據此顯示。計畫項目的初始狀態：平台建議原生或外部工具且不影響資料的語句為 `confirmed`（平台自行確認，`confirmed_by` 為空）；可能影響資料的語句為 `needs_confirm`（欄位縮小或可能改變資料的欄位變更、新增唯一鍵或主鍵，皆限小表並以原生執行）；平台無法決定方式的為 `needs_manual`（上述兩類的大表、未探測到結果、工具不可用等）。只改資料字典的 ALTER（`DROP`／`RENAME INDEX`、`RENAME COLUMN`、欄位預設值、表的 `COMMENT`／`AUTO_INCREMENT`／統計資訊選項等）在探測結果為不重建表時一律以原生自動確認；其他表選項（`ENGINE`、`ROW_FORMAT`、字元集等）仍依探測結果判斷。建議方式時會排除目標庫無法執行的工具：gh-ost 需 binlog 為 ROW 且 row image 為 FULL；pt-osc 需目標庫允許建立 trigger（pt-osc 的 Dry-run 不建 trigger、抓不到這個問題，曾在 Testnet 於正式執行數秒後失敗並留下 `_表名_new`）。`GET /api/tickets/{id}/online-ddl/readiness` 以 `ghost_binlog_ready`、`ptosc_trigger_ready` 回報，網頁據此把不可用的工具標示原因並停用 |
| `PUT /api/tickets/{id}/execution-plan/items/{executionID}` | `requireTicketsExecute` | 待執行時限可執行該工單的使用者；開始執行後另開放工單規則上的執行人與 DBA／admin 群組（與停止相同的權限），讓沒有執行人的自動執行工單也能接手；但提單人與審批人預設不行，除非列在工作流程安全例外。可改的語句：待執行時全部；逐句執行時尚未執行的語句與 Dry-run 失敗的語句；整單執行時只有 Dry-run 失敗、沒有送到資料庫的那一句，其餘回 409 `plan_locked` 並說明原因。body：`mode`（`native`／`gh-ost`／`pt-osc`）、`parameters`（外部工具的 typed 參數，省略時用標準預設）、`preset`、`version`。儲存即視為確認、`source=manual`，立即變成 `confirmed` 並記錄確認人；外部工具不在此時跑 Dry-run，而是輪到該句執行時才跑（見整單執行）。`version` 過期或該項正在 Dry-run 回 409；方式未啟用、語句不適用外部工具或參數不合法回 422。寫入 audit `ticket_execution_plan_update`（before／after）。選 `pt-osc` 時另檢查目標庫是否允許建立 trigger（binlog 開啟時需 `log_bin_trust_function_creators = ON` 或帳號有 SUPER），不允許回 422 `ptosc_triggers_not_allowed` 並說明改用 gh-ost／原生或請 DBA 開啟參數；目標庫讀不到時不擋 |
| `POST /api/tickets/{id}/execution-plan/confirm` | `requireTicketsExecute` | 權限同上。body 可帶 `execution_ids` 只確認部分項目，省略則確認全部可改的項目。`needs_confirm` 項目（Native 與外部工具皆同）立即 `confirmed` 並記錄確認人，不跑 Dry-run；尚未選方式的 `needs_manual` 項目略過並列在回應的 `skipped_execution_ids`。寫入 audit `ticket_execution_plan_confirm`（`confirmed`、`skipped_needs_manual`） |
| `POST /api/tickets/{id}/execute`（有執行計畫的 DDL 工單） | `requireTicketsExecute` | MySQL DDL 工單（Change Plan 子工單除外）有執行計畫時，整單執行依計畫逐句進行（run mode `plan_batch`）：Native 句原生執行，`gh-ost`／`pt-osc` 句在輪到它時先跑該工具的 Dry-run（此時前面的語句已執行，順序與審查在影子表上相同，所以依賴前一句的語句不會誤判），通過才交給工具，工具結束後自動接續下一句；任一句失敗即停。Dry-run 失敗時該句標為失敗（`interruption_reason=dry_run_failed`、`outcome_confidence=not_sent`），錯誤訊息附工具輸出與下一步，計畫項目變成 `needs_manual`，工單失敗；平台不會自行改用另一個工具。Dry-run 失敗後，該次 Dry-run 新建的工具暫存表（gh-ost 的 `_表名_gho`／`_表名_ghc`、pt-osc 的 `_表名_new`）會被刪除；Dry-run 前就存在的暫存表一律不動，並在訊息中列出交由 DBA 處理；正式執行留下的暫存表不清理。開始前檢查：有項目未確認回 422 `plan_not_confirmed`（列出語句與下一步）、Dry-run 進行中回 409 `dry_run_in_progress`、計畫與已審批 SQL 不符回 409 `plan_outdated`。帶 `scheduled_at` 時，計畫含外部工具回 422 `schedule_requires_native_plan`。外部工具的 Dry-run 通過後、交給工具之前會重讀工單狀態：Dry-run 期間被停止的工單不啟動工具，該句標為已停止、未送到資料庫，後面的語句也不執行。執行中停止整單時，若外部工具正在執行則改為取消該工具；取消後工具仍完成（`completed_after_cancel`）時工單為 `stopped`，剩餘語句不執行。等鎖逾時重試在 `plan_batch` 下保持 `plan_batch`，重試成功後自動接續。定時執行時間到時重新檢查：計畫未全部確認、含外部工具、或執行前檢查發現 MDL 持有者／長交易時不執行，取消定時並通知執行人原因（audit `ticket_schedule_skipped`）；執行前檢查無法進行時照常執行。原生執行 `ALTER TABLE` 時，該 session 一律加上 `STRICT_ALL_TABLES`。審批後自動執行見下一列 |
| 審批後自動執行（有執行計畫的 DDL 工單） | — | 工作流程規則為 `auto_after_approval` 時（production 部署一律不自動執行），核准後由平台在背景依計畫執行：平台自行確認計畫（`confirmed_by` 為空），外部工具的語句與整單執行相同，輪到該句時才跑 Dry-run，失敗就停在那一句、工單失敗，由人換方式後重試；執行前檢查發現 MDL 持有者或長交易時每分鐘重新檢查、最多 3 次，檢查無法進行時照常執行；原生語句等鎖逾時由平台每分鐘自動重試至上限。有語句仍需人工選擇方式、或表持續被鎖時，一句都不執行：規則有執行人則工單留在待執行並通知執行人（audit `workflow_auto_execute_skipped`）；規則沒有執行人則把原因寫在語句的錯誤訊息、工單標為失敗並通知提交者與管理員（audit `workflow_auto_execute_failed`）。自動執行的規則可選填執行人群組（原本不解析）；自動執行開始時不通知這些執行人「工單待執行」，他們只在自動執行無法開始或失敗時收到通知，提交者在完成時收到結果；自動執行沒有執行人：工單的 `executor_id` 與外部工具執行記錄（`ticket_online_ddl_runs.executor_id`，migration 111 起不再參照 users）皆為 0，稽核的操作者名稱為 `workflow automation` |
| `POST /api/tickets/{id}/executions/{executionID}/execute`（有執行計畫的語句） | `requireTicketsExecute` | 逐句執行同樣受計畫約束：該句的計畫項目必須已確認（平台自動確認或人工確認皆可），且執行方式須與計畫相同。`needs_confirm` 回 422 `plan_item_not_confirmed`、`needs_manual` 回 422 `plan_item_needs_decision`、Dry-run 進行中回 409 `dry_run_in_progress`、方式與計畫不同回 409 `plan_mode_mismatch`；訊息皆說明下一步。外部工具的語句接受後在背景先跑 Dry-run（期間計畫項目為 `confirming`），通過才交給工具；失敗的處理同整單執行。沒有計畫的語句（其他工單類型、Change Plan 子工單）不受影響 |
| `POST /api/tickets/{id}/executions/{executionID}/retry` | `requireTicketsExecute` | 重試 Dry-run 失敗的語句（`interruption_reason=dry_run_failed`，沒有送到資料庫）。權限同修改計畫：工單規則上的執行人與 DBA／admin 群組，並受工作流程分權規則限制：提單人與審批人預設不能重試或在開始後修改計畫（即使是 DBA／admin），除非列在工作流程安全例外（`self_execute`、`multi_step`）。保留目前的方式（或先用 `PUT .../execution-plan/items/...` 換方式），重新跑 Dry-run，通過後執行；整單執行（`plan_batch`）會接著跑剩下的語句，逐句執行只跑這一句。不是因 Dry-run 失敗而停下的語句回 409 `statement_not_retryable`（等鎖逾時用 `retry-lock-wait`）；該句正在 Dry-run 回 409 `dry_run_in_progress`；沒有方式回 422 `plan_item_needs_decision`。寫入 audit `ticket_statement_retry`。Lark 卡片的「重試 #N」（`ticket_stmt_retry`）走同一個 handler |
| 開始執行只接受登入的 session | — | `POST /api/tickets/{id}/execute`、`.../executions/{executionID}/execute`、`.../retry-lock-wait`、`.../retry`、`.../online-ddl/resume` 與 `PATCH .../online-ddl/runtime-parameters`（恢復暫停中的 gh-ost／pt-osc 會繼續複製並切換、調整參數會改變執行方式）另掛 `RequireInteractiveSession`：以身分提供者 token 呼叫（腳本、AI skill，沒有平台 session）回 403 `{"code": "interactive_session_required", "error": "..."}`，訊息說明改到工單頁面或 Lark 卡片執行（執行前檢查在那裡顯示）。提交、查詢、撤回與停止不受影響，外部工具的暫停與取消也不受影響；Lark 卡片的按鈕在平台內部呼叫，不受影響。這取代了原規格「把執行前檢查搬進 `Execute`」的做法 |
| Online DDL 控制權限與錯誤 | — | 暫停、恢復、取消與執行中調參都採「停止」權限：需 `tickets.execute`，且為發起執行的人、工單規則上的執行人，或 DBA／admin 群組；恢復與調參不再限定發起人。錯誤回 `{"code", "error"}`，`code` 為原有代碼（如 `stale_control_version`、`online_ddl_conflict`、`control_not_supported`），`error` 說明原因與下一步 |
| 執行計畫 API 的錯誤回應 | — | 上述執行計畫與重試 API 的錯誤一律回 `{"code": "...", "error": "..."}`：`code` 供前端翻譯與判斷（如 `stale_version`、`dry_run_in_progress`、`plan_locked`、`mode_disabled`、`invalid_mode`、`invalid_parameters`、`unsupported_statement`、`not_executor`、`plan_outdated`、`statement_not_retryable`），`error` 說明發生什麼事與下一步該怎麼做。Dry-run 的結果另在 `dry_run_result.message` 說明結果與下一步 |
| `GET /api/tickets/{id}/executions/{executionID}/online-ddl` | `requireTicketsRead` | 實際結果仍受 ticket view access 控制；不存在時回 `404` |
| `POST /api/tickets/{id}/executions/{executionID}/online-ddl/pause` | `requireTicketsExecute` | handler 仍會重驗 `can_stop` 與 DB Scope |
| `POST /api/tickets/{id}/executions/{executionID}/online-ddl/resume` | `requireTicketsExecute` | handler 重驗 `can_execute`、DB Scope與 execution owner |
| `POST /api/tickets/{id}/executions/{executionID}/online-ddl/cancel` | `requireTicketsExecute` | handler 仍會重驗 `can_stop` 與 DB Scope |
| `PATCH /api/tickets/{id}/executions/{executionID}/online-ddl/runtime-parameters` | `requireTicketsExecute` | handler 重驗 `can_execute`、DB Scope與 execution owner；只接受 typed patch + OCC version |
| `GET /api/tickets/{id}/rollbacks/preview` | `requireTicketsApply` | 列出已產生 MySQL DML rollback 的語句（狀態、語句數、大小、原始 SQL），**不含 rollback SQL 本文**；另回傳 `max_ticket_sql_bytes`（一張回滾工單可容納的上限） |
| `GET /api/tickets/{id}/rollbacks/{rollbackID}/sql` | `requireTicketsApply` | 單一語句的 rollback SQL：`rollback_sql`（最多約 256 KB，於換行處截斷）、`truncated`、`total_bytes` |
| `POST /api/tickets/{id}/rollbacks/create-ticket` | `requireTicketsApply` | 用選定 rollback SQL 建立新的 DML ticket |
| `POST /api/tickets/{id}/rollbacks/{rollbackID}/create-ticket` | `requireTicketsApply` | legacy 單筆 rollback ticket 建立 API |
| `POST /api/tickets/{id}/retry-workflow-resolution` | `requireSettingsWrite` | 重試單一需要管理員處理的 workflow resolution |
| `POST /api/tickets/{id}/revoke` | `requireSensitiveReview` | 只適用 sensitive access |

### Change Plans

| API | Gate | 備註 |
|---|---|---|
| `GET /api/change-plans` | `requireTicketsApply` | 一般使用者僅列出自己的 Plans；Admin、DBA 與 all-permissions 使用者沿用普通工單的完整佇列可見性。支援 plan number、title、submitter、status、建立時間與 server-side pagination |
| `POST /api/change-plans/preview` | `requireTicketsApply` | 接受有順序且各自綁定 connection/database 的 `sql_blocks`；只合併連續且 target/type 相同的 statements，產生唯讀 Stages。MySQL 逐 statement 執行 Hybrid Review：未受前序變更影響的 DML 復用真實 DB Review，受影響 DML 使用 prospective shadow 並回傳 `scan_rows: null`／`scan_rows_confidence: untrusted`；DROP／RENAME 後無效引用與 shadow failure 會阻擋並以 `block_position` 指回原始 SQL block；每個 block 只能操作自己的 database，DDL 的目標表、`LIKE` 來源、FK referenced table 或 DML 讀寫的 table 指定其他 database 時回 `422`，reason `cross_database_dependency_unsupported`。Preview hash 包含啟用中的 Review rule config。PostgreSQL 目前維持 `deferred`。rollout flag 關閉時仍可 Preview，供 Testnet shadow comparison |
| `POST /api/change-plans` | `requireTicketsApply` | 建立 DDL/DML draft；後端驗證 limits、position 與每個 connection 的 DB Scope。MySQL Review snapshots 由伺服器重算並保存，client 不可注入；帶 `source_change_plan_id` 時來源必須是自己的 failed Plan。platform setting `change_plan_creation_enabled=false` 時回傳 `503 / change_plan_creation_disabled` |
| `GET /api/change-plans/{id}` | `requireTicketsApply` | 一般使用者只能讀取自己的 Plan；完整佇列可見者可讀取任意 Plan。Detail item 包含 `review_snapshot_state` 與依 statement 排序的 `review_snapshots`，另含 connection name、child ticket number/status/執行錯誤，以及從根 Plan 展開的完整 continuation family；修改、提交、取消與續接仍限 owner |
| `GET /api/change-plans/{id}/continuation` | `requireTicketsApply` | 只允許自己的 failed Plan；排除所有 completed child items，回傳失敗與其後尚未完成項目的可編輯續接輸入，不修改、建立或提交 Plan |
| `PATCH /api/change-plans/{id}` | `requireTicketsApply` | 只能完整替換自己的 draft metadata、Stages 與 Items；rollout flag 關閉時拒絕 |
| `POST /api/change-plans/{id}/submit` | `requireTicketsApply` | 以 `preview_hash` conditional transition；相同 hash 重複 submit 冪等。單一 Meta DB transaction 會建立全部普通 DDL／DML child tickets、Review results、workflow snapshots 與 item links；audit、通知與 realtime publish 在 commit 後執行。rollout flag 關閉時拒絕 draft Submit，但已 active 且 hash 相同的冪等重送仍回傳現況 |
| `POST /api/change-plans/{id}/withdraw` | `requireTicketsApply` | owner 可撤回自己的 draft、active 或 needs-admin-attention Plan；原子收尾尚未執行的 child tickets，有 executing child 時回 409 |
| `POST /api/change-plans/{id}/retry` | `requireTicketsApply` + Admin／DBA | 只接受 needs-admin-attention Plan；重驗 submitter、`tickets.apply`、current Stage target scope 與 child workflow blocker後才恢復 active |
| `POST /api/change-plans/{id}/cancel` | `requireTicketsApply` | `/withdraw` 的相容 alias；新請求寫入 `withdrawn`，不再產生 legacy `cancelled` |

Create、PATCH 與 submit 都會重新計算或驗證 hash。新 Hybrid Plan 在 submit 時一次建立全部 child tickets；Coordinator 依目前 Stage 的 child ticket 終態推進 Plan。C1-C7 legacy deferred Plan 的舊 materialization 路徑暫時保留供遷移相容。

Change Plan API 的 `plan.status`／`stage.status` 表示編排生命週期；`item.child_ticket_status` 表示該 Stage 唯一 child ticket 的實際工單結果。Plan 失敗收尾時，尚未完成的 Stage 會跟隨 Plan 進入 `failed`，但 child ticket 仍依普通工單狀態機保存為 `withdrawn` 或 `rejected`。面向使用者呈現單一 Stage 結果時應優先使用 `child_ticket_status`；只有尚未建立 child ticket 時才回退至 `stage.status`。

Change Plan 來源的 DDL／DML child ticket 在所有 execution 入口共用 Stage dependency gate；只有 current active Stage 可執行。`execution_precheck_status=pending` 的 DML 會先以真實 schema 重跑 SQL Review，通過後保存 `passed`；失敗回傳 `execution_precheck_failed` 並將 Plan 收斂為 `failed`，SQL 不會送往目標 DB。Standalone tickets 不受此 gate 影響。

### SQL Editor / Query

Agent 帳號（`account_type = agent`）只能呼叫白名單內的 API（查詢、列出連線與資料表、申請敏感資料存取與匯出、提交／追蹤／撤回工單與變更計畫；工單、變更計畫、申請與匯出下載以提問者的身分處理），其餘一律回 `403 agent_not_allowed`；白名單在 `middleware.RequireActiveUser`，涵蓋所有需要登入的 API。查詢時以 `X-Maestro-Requester-*` 標頭指定的提問者的權限加上 agent 的公共範圍判斷。規則見 [agent-access](agent-access.md)。

| API | Gate | 備註 |
|---|---|---|
| `GET /api/query/connections` | `requireSQLEditorQuery` | 回傳使用者可用 DB connections |
| `GET /api/query/constraints` | `requireSQLEditorRead` | 回傳 limit / timeout 約束，供 SQL Editor 初始 UI 使用 |
| `POST /api/query` | `requireSQLEditorQuery` | 單 statement 唯讀查詢；受每人併發與每分鐘上限限制（Settings 可調，預設 2 / 10，各 replica in-memory 計數），超過回 `429` 並記錄 `query_blocked` audit（reason `query_concurrency_limit` / `query_rate_limit`） |
| `POST /api/query/cancel` | `requireSQLEditorQuery` | 取消目前使用者以 `query_execution_id` 識別的查詢 |
| `GET /api/query/agent/access` | `requireSQLEditorQuery`，限 agent 帳號 | 回傳 agent 替標頭指定的提問者可以查的範圍（每條連線的公共範圍與提問者的規則）；一般使用者回 `403 agent_only`。見 [agent-access](agent-access.md) |
| `POST /api/query/admin/activate` | `requireSQLEditorAdmin` | 啟用當次管理員 console session，檢查 DB Scope 並記錄 audit |
| `POST /api/query/admin/execute` | `requireSQLEditorAdmin` | 以 readwrite endpoint / credential 執行單一 SQL statement 或 Redis command。請求比語句先結束時（達到 `sql_editor_admin_app_timeout_seconds`，或請求被負載平衡器／proxy 的閒置逾時切斷、瀏覽器關閉），平台會終止資料庫端的語句（MySQL `KILL QUERY`、PostgreSQL cancel）；使用者按停止時由 `POST /api/query/cancel` 終止，不重複終止。逾時回 408 與 `{"code": "admin_statement_timeout", "error": "...", "timeout_seconds": N}`，網頁依 `code` 以使用者的語系顯示（`sqlEditorPage.admin.timedOut`）；訊息說明結果不確定：DDL 在最後階段無法中斷、仍可能完成，重跑前需先確認表結構。`sql_editor_admin_app_timeout_seconds` 應小於上游的閒置逾時（常見為 60 秒），否則使用者只會看到上游的錯誤、看不到這段說明 |
| `POST /api/query/sensitive-access` | `requireSQLEditorSensitiveApply` | 建立 sensitive query access 工單 |
| `GET /api/query/history` | `requireSQLEditorQuery` | 查詢歷史 |
| `GET /api/query/saved-queries` | `requireSQLEditorQuery` | 常用 SQL |
| `POST /api/query/saved-queries` | `requireSQLEditorQuery` | 新增常用 SQL |
| `DELETE /api/query/saved-queries/{id}` | `requireSQLEditorQuery` | 刪除常用 SQL |

### SQL Editor Metadata

| API | Gate |
|---|---|
| `GET /api/db-connections/{id}/metadata` | `requireSQLEditorQuery` |
| `GET /api/db-connections/{id}/metadata/search-index` | `requireSQLEditorQuery` |
| `GET /api/db-connections/{id}/metadata/{schema}/{table}/columns` | `requireSQLEditorQuery` |
| `GET /api/db-connections/{id}/metadata/{schema}/{table}/definition` | `requireSQLEditorQuery` |

### Exports

| API | Gate | 備註 |
|---|---|---|
| `POST /api/exports` | `sql_editor.export` | 從 SQL Editor 建立 export ticket，需填寫導出原因 |
| `GET /api/exports/{id}/download` | authenticated user | 24 小時內可重複下載；限 requester、approver 或 `sql_editor.export_review`；每個使用者對每個 export 每分鐘最多 5 次；每個 DB 連線同時最多 2 個匯出，超過回 `429` |
| `GET /api/exports/download/{token}` | authenticated user | legacy download route；不再由新 UI 產生 |

### MySQL Binlog Export

所有 routes 都需要登入、active user、對應 permission，並在 handler 內再次檢查 DB Scope。

| API | Gate | 備註 |
|---|---|---|
| `GET /api/binlog-exports` | `binlog_exports.read` | 只回傳使用者目前 DB Scope 內的 jobs |
| `GET /api/binlog-exports/connections` | `binlog_exports.read` | 只回傳 scoped active MySQL connections |
| `GET /api/binlog-exports/connections/{connectionID}/binlogs` | `binlog_exports.read` + DB Scope | 使用 rollback credential 執行 `SHOW BINARY LOGS` |
| `POST /api/binlog-exports/connections/{connectionID}/binlogs/timestamps` | `binlog_exports.read` + DB Scope | body 為 `{ "file": "..." }`；以 Go MySQL replication client 探測單檔第一個 event 時間 |
| `GET /api/binlog-exports/connections/{connectionID}/databases` | `binlog_exports.read` + DB Scope | 排除 MySQL system schemas |
| `GET /api/binlog-exports/connections/{connectionID}/tables?database=...` | `binlog_exports.read` + DB Scope | 只列 base tables |
| `POST /api/binlog-exports` | `binlog_exports.execute` + DB Scope | 建立 queued job；後端強制驗證 range、filters 與 acknowledgement |
| `GET /api/binlog-exports/{id}` | `binlog_exports.read` + DB Scope | job detail |
| `POST /api/binlog-exports/{id}/cancel` | `binlog_exports.execute` + DB Scope | 只允許 queued / running job |
| `POST /api/binlog-exports/{id}/retry` | `binlog_exports.execute` + DB Scope | 只允許 failed / cancelled / interrupted job |
| `GET /api/binlog-exports/{id}/artifacts/{kind}` | `binlog_exports.read` + DB Scope | `kind` 為 `forward_sql` 或 `rollback_sql`；過期 artifact 不可下載 |
| `GET /api/binlog-exports/{id}/artifacts/{kind}/preview` | `binlog_exports.read` + DB Scope | 最多預覽 64 KiB，並重新檢查 expiry、checksum 與 DB Scope |

Binlog Export 的 error response 固定包含 `code` 與 `error`。前端或 API consumer 應依 `code` 分支，不應解析英文訊息。

### Session Management

目前已提供 AWS topology discovery、唯讀 session list、單一 session 操作、一次性 prefix cancel、bounded loop-kill job，以及 auto refresh、filters 與分頁 UI。所有 routes 都要求登入、active user、對應 permission 與 DB Scope。AWS regions 取自 Settings 的 `db_metadata_inventory_regions`；頁面首次載入與手動 Refresh clusters 直接查詢 AWS API，後續操作使用 server snapshot，不讀取或回退 Metadata Inventory snapshot。

| API | Gate | 備註 |
|---|---|---|
| `GET /api/dba-tools/session-management/aws/clusters?connection_id={id}&refresh=true` | `db_sessions.read` + DB Scope | `refresh=true` 直接掃描 AWS 並替換 Session Management snapshot；只回傳 readonly/readwrite endpoint 能證明歸屬的 cluster |
| `GET /api/dba-tools/session-management/aws/topology?connection_id={id}&region={region}&cluster_id={id}` | `db_sessions.read` + DB Scope + cached ownership validation | 從最近一次 Session Management AWS snapshot 回傳 physical nodes |
| `GET /api/dba-tools/session-management/connections` | `db_sessions.read` + DB Scope | 回傳 MySQL／PostgreSQL／Redis connection 與 operations credential 配置狀態 |
| `POST /api/dba-tools/session-management/sessions` | `db_sessions.read` + DB Scope + target validation | 以 operations credential 讀取最多 1,000 筆 live sessions；AWS node 使用 Session Management snapshot，manual target 每次重驗 host policy |
| `POST /api/dba-tools/session-management/sessions/{id}/cancel` | `db_sessions.kill` + DB Scope + target/identity revalidation | MySQL／PostgreSQL cancel query；Redis 不支援。AWS target 使用 Session Management snapshot，manual target 重驗 host policy |
| `POST /api/dba-tools/session-management/sessions/{id}/terminate` | `db_sessions.kill` + DB Scope + target/identity revalidation | MySQL／PostgreSQL terminate session；Redis disconnect client。AWS target 使用 Session Management snapshot，manual target 重驗 host policy |
| `POST /api/dba-tools/session-management/prefix/preview` | `db_sessions.kill` + DB Scope + target validation | MySQL／PostgreSQL only；database 必填，prefix 至少 16 個非空白字元，只匹配 active/running、未 protected 且達 minimum age 的 session。回傳 60 秒一次性 token、去 literal shape/hash 與匹配 identity |
| `POST /api/dba-tools/session-management/prefix/cancel` | `db_sessions.kill` + DB Scope + live target/preview revalidation | token 綁定 actor、connection 與 target 且只能消耗一次；只 cancel preview 當時已存在且 identity、database、prefix、active state、minimum age 仍符合的 sessions |
| `GET /api/dba-tools/session-management/loop-jobs?limit={n}&offset={n}` | `db_sessions.read` + DB Scope | 回傳 scope 內 jobs；不回傳 encrypted prefix |
| `POST /api/dba-tools/session-management/loop-jobs` | `db_sessions.loop_kill` + DB Scope + live target/preview revalidation | 消耗 60 秒 preview token 建立 job；interval 預設 2 秒、範圍 1-30 秒，duration 預設 600 秒、上限 3,600 秒，max kills 預設 100、上限 1,000 |
| `POST /api/dba-tools/session-management/loop-jobs/{id}/stop` | `db_sessions.loop_kill` + DB Scope | 只允許停止 pending/running job；terminal job 回 409 |

自訂 CNAME 或非 AWS connection 不會被視為 AWS ownership。Manual target session request 必須每次經過 host 格式、port 與 `DB_CONNECTION_HOST_POLICY_*` 檢查。單一操作前，後端會重新讀取 session 並比對 user、database、client、query hash；PostgreSQL 另比對 `backend_start`，避免 PID 重用造成誤殺。tool/system protected session 一律拒絕。成功、失敗、stale skip 與拒絕結果會寫入 audit，僅保存 query hash 與 identity metadata，不保存原始 SQL。

Prefix preview token 僅保存在 application process memory；同 actor／connection／target 的新 preview 會取代舊 token，全域最多保存 1,000 筆，且不保留 raw SQL。Application restart 後所有尚未使用的 preview token 失效。

Loop job 原始 normalized prefix 以 `DBRE_ENCRYPTION_KEY` 加密，只在 pending/running 期間保存；進入 completed/stopped/expired/limit_reached/failed/interrupted 任一終態時會與 active target lock 一起清除。同 physical node 由 DB unique key 保證最多一個 active job。Worker 每輪重驗 operations credential、AWS ownership 或 manual host policy；連續三輪錯誤後標記 failed。Server 啟動時會把殘留 running job 標記 interrupted，不自動恢復。

真實 adapter fixture 可用 `make test-session-management-integration` 驗證。測試會啟動隔離的 MySQL 8、PostgreSQL 16 與 Redis 7 containers，只 signal 測試自行建立並預先記錄 ID 的 session，結束時刪除 containers 與 volumes。預設 host ports 為 `13316`、`15432`、`16379`，可用 `SESSION_IT_MYSQL_PORT`、`SESSION_IT_POSTGRES_PORT`、`SESSION_IT_REDIS_PORT` 覆寫。

### Table Schema Management

Table Schema Management 已啟用 readonly metadata、Schema Export、Sync Preview 與持久化 Sync Job。Sync preview 強制 Source readonly、Target readwrite、雙邊 DB Scope、fresh target table、external dependency 與 target capability preflight，成功時簽發 60 秒 bounded one-time token。Job 依 dependency order 執行，支援 scoped list/detail、cooperative cancel 與 ownership/hash revalidation retry。

| API | Gate |
|---|---|
| `GET /api/dba-tools/table-schemas/connections` | `table_schemas.read` + DB Scope；列出可存取的 MySQL connections |
| `GET /api/dba-tools/table-schemas/connections/{connectionID}/databases` | `table_schemas.read` + DB Scope；排除 MySQL system schemas |
| `GET /api/dba-tools/table-schemas/connections/{connectionID}/tables?database={database}` | `table_schemas.read` + DB Scope；回傳 base tables、source options 與 foreign key dependencies |
| `POST /api/dba-tools/table-schemas/export/preview` | `table_schemas.read` + DB Scope；回傳 ordered DDL、來源／輸出 options、dependency warnings |
| `POST /api/dba-tools/table-schemas/export` | `table_schemas.read` + DB Scope；直接下載 bounded `.sql`，不建立 job 或保存 artifact |
| `POST /api/dba-tools/table-schemas/sync/preview` | `table_schemas.sync` + Source/Target DB Scope；只讀 preflight 並簽發一次性 preview token |
| `POST /api/dba-tools/table-schemas/sync/jobs` | `table_schemas.sync` |
| `GET /api/dba-tools/table-schemas/sync/jobs` | `table_schemas.read` |
| `GET /api/dba-tools/table-schemas/sync/jobs/{id}` | `table_schemas.read` |
| `POST /api/dba-tools/table-schemas/sync/jobs/{id}/cancel` | `table_schemas.sync` |
| `POST /api/dba-tools/table-schemas/sync/jobs/{id}/retry` | `table_schemas.sync` |

### Data Archive

規格見 [Data Archive 規格](../specs/active/20261020-data-archive-spec.md)。目前完成 D1 foundation、D2 preview 與 D3 任務／run API；手動執行建立 queued run 後，由 runner 依同一台 MySQL（`@@server_uuid`）一個、全平台兩個的限制執行 pt-archiver。所有任務與 run 對 source／dest 雙邊套用 DB Scope，不在 scope 內一律回 404。

| API | Gate |
|---|---|
| `/api/dba-tools/partition-policies/*` | `partition_policies.read`（清單、執行紀錄）／`partition_policies.manage`（預覽、建立、修改、刪除、立刻檢查、確認刪除過期分區）+ 該連線的 DB Scope。平台以讀寫帳號直接執行 `ALTER TABLE`，不經過工單。見 [分區策略](partition-policies.md) |
| `GET /api/dba-tools/data-archive/readiness` | `data_archive.read`；回傳 `enabled`（`data_archive_enabled` 旗標）與 `tool`（pt-archiver 是否可用與版本）；不回傳 binary path 或 raw output；pt-archiver 版本同樣取自 image build 時寫入的 `PERCONA_TOOLKIT_VERSION`，不在請求中啟動工具 |
| `GET /api/dba-tools/data-archive/connections`、`/connections/{connectionID}/databases`、`/connections/{connectionID}/tables?database=`、`/connections/{connectionID}/indexes?database=&table=` | `data_archive.read` + DB Scope；任務表單用的 MySQL metadata（不需 Table Schema 權限）；indexes 回傳各 index 是否 unique 與欄位 |
| `POST /api/dba-tools/data-archive/preview` | `data_archive.execute` + source（跨實例時含 dest）DB Scope；功能旗標關閉或 pt-archiver 不可用回 409。以 readonly credential 檢查 MySQL 8.0、PK、WHERE 標準化與 dest 相容性，以 readwrite credential 執行 `pt-archiver --dry-run`，回傳標準化條件、dry-run 語句、第一批 SELECT 的 EXPLAIN、整體預估列數與 10 分鐘一次性 token；驗證失敗回 422 與 stable code。帶 `task_id` 時為修改既有任務：dest 未變更不要求為空；dest 已被其他任務佔用回 `dest_owned` |
| `GET /api/dba-tools/data-archive/tasks` | `data_archive.read`；只列 source 與 dest 都在 DB Scope 內的任務 |
| `POST /api/dba-tools/data-archive/tasks` | `data_archive.execute`；重跑 preview 檢查並消耗綁定同一定義的 preview token；排程錯誤（`invalid_schedule`）不消耗 token；dest 被佔用回 409 |
| `GET /api/dba-tools/data-archive/tasks/{id}` | `data_archive.read`；回傳任務與最近 20 筆 run |
| `PUT /api/dba-tools/data-archive/tasks/{id}` | `data_archive.execute`；需 `version`（OCC，衝突回 409 `version_conflict`）與以 `task_id` 取得的 preview token |
| `POST /api/dba-tools/data-archive/tasks/{id}/activate`、`/deactivate` | `data_archive.execute`；需 `version`；cron 任務啟用時計算下次執行時間，停用時清除 |
| `DELETE /api/dba-tools/data-archive/tasks/{id}?version=` | `data_archive.execute`；需 `version` query 參數；有 queued／running run 時回 409 `task_busy`；soft delete 並釋放 dest |
| `POST /api/dba-tools/data-archive/tasks/{id}/runs` | `data_archive.execute`；重驗功能旗標、工具、連線、MySQL 8.0 與表結構（hash 變動時重檢條件與 dest 相容性並更新 hash）後建立 queued run；同一張 source 已有非終態 run 回 409 `source_busy` |
| `GET /api/dba-tools/data-archive/runs/{id}`、`/runs/{id}/events` | `data_archive.read`；可見範圍跟隨所屬任務 |
| `POST /api/dba-tools/data-archive/runs/{id}/stop` | `data_archive.execute`；queued run 直接結束為 `stopped`，running run 改為 `stop_requested`；非 active 回 409 `run_not_active` |

### Slow Query Governance

規格見 [慢查詢治理規格](../specs/active/slow-query-governance.md)。資料來源是 aurora_monitor Lambda 寫入 prod `mainnet_dbms`、測試 `testnet_dbms` 的 `slow_queries` 明細；`slow_query_patterns`／`slow_query_hourly` 彙總由 maestro 排程（開啟 `rollup_enabled` 後）或搬遷期間的 Lambda 重算。maestro 以 `SLOW_QUERY_DSN` 另開的連線池存取，該帳號需要 `slow_queries` 的 SELECT 與兩張彙總表的 SELECT／INSERT／UPDATE。未設定 `SLOW_QUERY_DSN` 時 `/status` 回 `200 {"enabled":false}`，其他 API 回 `404 {"error":"slow query governance is not enabled"}`（不使用 5xx）。

共通查詢參數 `from`／`to`（RFC3339，預設最近 24 小時，上限 90 天，`from` 必須早於 `to`）；統計以 `bucket_hour >= from AND bucket_hour < to` 計算，時間一律以 UTC RFC3339 回傳。`{hash}` 必須是 32 碼小寫 hex，否則 400。

| API | Gate | 備註 |
|---|---|---|
| `GET /api/dba-tools/slow-queries/status` | `slow_query.read` | 一律 200，回傳 `{"enabled":true}` 或 `{"enabled":false}`；前端先呼叫它，未啟用時不呼叫其他 API |
| `GET /api/dba-tools/slow-queries/summary` | `slow_query.read` | 各 display_status 數量與範圍內 `total_cnt`／`total_sec`；`new`／`untriaged`／`mute_expired` 只算範圍內有出現的 pattern |
| `GET /api/dba-tools/slow-queries/trend?pattern=` | `slow_query.read` | 每小時次數與總耗時，依 display_status 分組；`pattern` 為 4~32 碼小寫 hex 前綴，格式不合回 400 |
| `GET /api/dba-tools/slow-queries/daily-new` | `slow_query.read` | 每天（UTC+8 日期）新出現的 pattern 數 |
| `GET /api/dba-tools/slow-queries/clusters` | `slow_query.read` | 範圍內有慢查詢的 cluster，回傳 `{"items":["..."]}` |
| `GET /api/dba-tools/slow-queries/patterns` | `slow_query.read` | 參數 `status`（逗號分隔 display_status）、`cluster`、`q`（4~32 碼小寫 hex 視為 hash 前綴，否則模糊搜尋 SQL）、`sort`（`total_sec`／`cnt`／`avg_sec`／`max_sec`／`last_seen`，皆遞減）、`limit`（預設 50，上限 200）、`offset`；未知 status／sort 回 400。optimizing／regressed 在範圍內沒出現也會列出（統計為 0），但帶 `cluster` 時只列該 cluster 範圍內有出現的 pattern |
| `GET /api/dba-tools/slow-queries/patterns/{hash}` | `slow_query.read` | 清單欄位加完整 `query_pattern`、`sample_query`、`status_updated_at`、`status_updated_by`；不存在回 404 |
| `GET /api/dba-tools/slow-queries/patterns/{hash}/trend` | `slow_query.read` | 單一 pattern 每小時次數、總耗時與最大耗時 |
| `PATCH /api/dba-tools/slow-queries/patterns/{hash}` | `slow_query.write` | `status` 必填且只接受 `new`／`optimizing`／`known`／`resolved`（`regressed` 只由排程的復發判定設定）；`known` 未帶 `mute_until` 時預設 30 天後，其他狀態清除 `mute_until`；`resolved` 設 `resolved_at`；`owner`／`ticket_url`／`note` 未帶則不變（長度上限 64／512／1024，`ticket_url` 須為空或 http(s) URL）；寫入 `status_updated_at`／`status_updated_by` 與 `slow_query_status_update` audit（含新舊 status），回傳更新後詳情 |
| `GET /api/dba-tools/slow-queries/jobs/runs?job=&limit=` | `slow_query.read` | 慢查詢治理排程的最近執行紀錄（`slow_query_job_runs`，新到舊，`limit` 預設 20、上限 100；`job` 可逗號分隔篩選 `rollup`／`daily_digest`／`weekly_digest`，未知名稱回 400；排程彙總的紀錄只保留 7 天）：`job`、`period_key`、`status`（`running`／`success`／`failed`）、`triggered_by`、起訖時間、`result`（彙總區間、影響列數、轉為復發的 pattern）、`error_message` |
| `POST /api/dba-tools/slow-queries/jobs/rollup` | `slow_query.write` | 手動重算彙總並做復發判定，回 `202 {"run_id":n}` 後在背景執行（逾時 30 分鐘），結果看 `/jobs/runs`。body 可省略（重算 DB 時鐘往回 3 個整點小時到目前小時）；帶 `from`／`to`（RFC3339，須同時提供，`from` 取整點，區間上限 30 天）則依天分段重算。轉為復發的 pattern 寫 `slow_query_status_update` audit（`source: rollup`） |
| `GET /api/dba-tools/slow-queries/jobs/digest/{daily\|weekly}/preview` | `slow_query.read` | 依目前彙總表產生每日（近 24 小時）／每週（近 7 天）摘要卡片，不發送、不重算：回 `card`（Lark card JSON 2.0）與 `result`（區間、總筆數、各區塊 pattern 數、目標 chat id）。卡片版面與 aurora_monitor Lambda v2.3 相同 |
| `POST /api/dba-tools/slow-queries/jobs/digest/{daily\|weekly}/send` | `slow_query.write` | 先重算最近 3 小時再發摘要到 Settings 設定的群，回 `202 {"run_id":n}` 後在背景執行，結果看 `/jobs/runs`。不帶 body 時算作本期（每日：台北日期；每週：ISO 週）摘要，本期已成功或正在發送回 409，本期失敗則重發；body `{"force":true}` 另記一筆 `manual:` 執行、不影響排程 |

Lark 卡片 overflow 選單（value `{"action":"slow_query_status","pattern_hash":"<32 碼>"}`，狀態取自 `action.option`）或舊版按鈕（value 另帶 `"status":"optimizing|known|resolved"`，優先於 option）與工單卡片共用 `POST /api/lark/cards/callback` 與長連線：以 operator 對應 maestro 使用者並要求 `slow_query.write`（全權限群組自動具備），規則同 PATCH，另外 `optimizing` 會把 `owner` 設為操作者（認領）、`known` 靜音 30 天；只回 toast，不更新卡片內容。

### Scheduled SQL Reports

| API | Gate | 備註 |
|---|---|---|
| `GET /api/scheduled-sql-reports` | `requireScheduledSQLReportsRead` | report 列表；read 或 write permission 均可使用 |
| `GET /api/scheduled-sql-reports/{id}` | `requireScheduledSQLReportsRead` | report 詳情與 run history；read 或 write permission 均可使用 |
| `GET /api/scheduled-sql-reports/connections` | `requireScheduledSQLReportsRead` | 可用 DB connections，仍受 DB Scope 過濾 |
| `GET /api/scheduled-sql-reports/recipients` | `requireScheduledSQLReportsRead` | 可選 Lark recipients |
| `POST /api/scheduled-sql-reports` | `requireScheduledSQLReportsWrite` | 建立 report，會檢查 query access 與敏感欄位 |
| `PATCH /api/scheduled-sql-reports/{id}` | `requireScheduledSQLReportsWrite` | 更新 report，會重新檢查 query access 與敏感欄位 |
| `DELETE /api/scheduled-sql-reports/{id}` | `requireScheduledSQLReportsWrite` | 刪除 report |

### DB Connections

| API | Gate |
|---|---|
| `GET /api/db-connections` | `requireDBConnectionsRead` |
| `GET /api/db-connections/bindings` | `requireDBConnectionsRead`；批次回傳所有 connection 的 direct users、effective users 與 auth groups，供 Users Resources 清單使用 |
| `GET /api/db-connections/{id}/bindings` | `requireDBConnectionsRead` |
| `GET /api/db-connections/{id}/overview` | `db_connections.overview` + DB Scope |
| `GET /api/db-connections/{id}/databases` | `db_connections.databases` + DB Scope |
| `GET /api/db-connections/{id}/accounts` | `db_connections.accounts` + DB Scope |
| `POST /api/db-connections` | `requireDBConnectionsWrite` |
| `POST /api/db-connections/credential-secrets/test` | `requireDBConnectionsWrite`；立即讀取 credential secret，只回傳 username |
| `PATCH /api/db-connections/{id}` | `requireDBConnectionsWrite` |
| `POST /api/db-connections/{id}/test` | `requireDBConnectionsWrite` |
| `POST /api/db-connections/{id}/test-rollback` | `requireDBConnectionsWrite` |
| `DELETE /api/db-connections/{id}` | `requireDBConnectionsWrite` |

**已刪除的連線**：刪除是軟刪除，工單、變更計畫、稽核紀錄等仍指向原本的連線。名稱可以被新的連線重用（migration `118`），所以回傳連線名稱的地方同時帶出刪除時間，前端顯示為「名稱（已刪除 日期）」：

- 工單列表與詳情、Dashboard 的工單清單：`db_connection_deleted_at`
- 查詢權限工單的項目、變更計畫的項目：`db_connection_deleted_at`
- Dashboard 的 `db_connections_by_tickets`／`failed_db_connections`：每筆的 `deleted_at`（同名的每一代各自一筆）
- 稽核紀錄列表：`connection_deleted_at`（依紀錄的 resource 或 details 裡的 connection id 查出）
- Lark 卡片與通知文字直接寫成「名稱（已刪除 YYYY-MM-DD）」（Asia/Taipei 日期）

### DB Metadata

| API | Gate |
|---|---|
| `GET /api/db-metadata/inventory` | `requireDBMetadataRead` |
| `GET /api/db-metadata/objects` | `requireDBMetadataRead` |
| `GET /api/db-metadata/partitions` | `requireDBMetadataRead` |

### Masking

| API | Gate |
|---|---|
| `GET /api/masking-rules/redis-prefixes` | `requireMaskingRulesRead` |
| `POST /api/masking-rules/redis-prefixes` | `requireMaskingRulesWrite` |
| `PATCH /api/masking-rules/redis-prefixes/{id}` | `requireMaskingRulesWrite` |
| `DELETE /api/masking-rules/redis-prefixes/{id}` | `requireMaskingRulesWrite` |
| `GET /api/masking-rules` | `requireMaskingRulesRead` |
| `POST /api/masking-rules` | `requireMaskingRulesWrite` |
| `PATCH /api/masking-rules/{id}` | `requireMaskingRulesWrite` |
| `DELETE /api/masking-rules/{id}` | `requireMaskingRulesWrite` |
| `GET /api/masking-whitelist` | `requireMaskingRulesRead` |
| `GET /api/masking-whitelist/connections` | `requireMaskingRulesRead` |
| `GET /api/masking-whitelist/connections/{id}/metadata` | `requireMaskingRulesRead` |
| `GET /api/masking-whitelist/connections/{id}/metadata/{schema}/{table}/columns` | `requireMaskingRulesRead` |
| `POST /api/masking-whitelist` | `requireMaskingRulesWrite` |
| `PATCH /api/masking-whitelist/{id}` | `requireMaskingRulesWrite` |
| `DELETE /api/masking-whitelist/{id}` | `requireMaskingRulesWrite` |

### SQL Review Rules

| API | Gate |
|---|---|
| `GET /api/sql-review-rules?engine=mysql\|postgresql` | `requireSQLReviewRead`；不帶 `engine` 時回傳所有資料庫的規則，每筆帶 `engine` |
| `PATCH /api/sql-review-rules/{name}?engine=mysql\|postgresql` | `requireSQLReviewWrite`；`engine` 預設 `mysql`，其他值回 422 `invalid_engine` |

### Users / Auth Groups

| API | Gate |
|---|---|
| `GET /api/users` | `requireUsersRead` |
| `GET /api/users/db-connections` | `requireUsersRead` |
| `GET /api/users/query-access-rules` | `requireUsersRead` |
| `POST /api/users/query-access-rules` | `requireUsersWrite` |
| `POST /api/users/query-access-rules/batch` | `requireUsersWrite`。一次替多個對象、多個範圍建立手動規則，見下方說明 |
| `PUT /api/users/query-access-rules/{id}` | `requireUsersWrite` |
| `POST /api/users/query-access-rules/{id}/revoke` | `requireUsersWrite` |
| `POST /api/users` | `requireUsersWrite` |
| `GET /api/users/{id}` | `requireUsersRead` |
| `PATCH /api/users/{id}` | `requireUsersWrite` |
| `DELETE /api/users/{id}` | `requireUsersWrite` |

`POST /api/users/query-access-rules/batch`：body 為 `subject_type`、`subject_ids`、`effect`、`duration_minutes`、`scopes`（每筆 `connection_id`、`database_pattern`、`table_patterns`；沒有列出資料表代表全部）。每個「對象 × 範圍 × 資料表」建立一條規則。

- 全部成功或全部不建立：任何一個對象不存在或沒有該連線的 DB Scope 時回 `422 invalid_rule`，訊息指出是哪個對象與連線。
- 一次最多 200 條，超過回 `422 too_many_rules`。
- 對象已經持有的規則（同連線、資料庫、資料表、效果，未撤銷且未過期）不重複建立，列在回應的 `skipped`；新建立的在 `created`。
- 每條建立的規則各寫一筆 `query_access_rule_create` 稽核紀錄。
| `POST /api/users/{id}/memberships` | `requireUsersWrite` |
| `DELETE /api/users/{id}/memberships/{group}` | `requireUsersWrite` |
| `POST /api/users/{id}/permissions` | `requireUsersWrite` |
| `DELETE /api/users/{id}/permissions/{permissionKey}` | `requireUsersWrite` |
| `POST /api/users/{id}/db-connections` | `requireUsersWrite` |
| `DELETE /api/users/{id}/db-connections/{connID}` | `requireUsersWrite` |
| `GET /api/users/{id}/sessions` | `requireUsersRead` |
| `DELETE /api/users/{id}/sessions/{sessionID}` | `requireUsersWrite` |
| `DELETE /api/users/{id}/sessions` | `requireUsersWrite` |
| `POST /api/users/{id}/mfa/reset` | `requireUsersWrite` |
| `GET /api/auth-groups` | `requireUsersRead`；每個群組回傳權限、DB Scope 與成員（`users`，格式與 `GET /api/auth-groups/{group}` 相同），Users 頁只用這一個請求，不再逐一請求群組 |
| `POST /api/auth-groups` | `requireUsersWrite`；回應與 `GET /api/auth-groups/{group}` 相同格式（`name` 為 group key） |
| `GET /api/auth-groups/{group}` | `requireUsersRead` |
| `PATCH /api/auth-groups/{group}` | `requireUsersWrite`；回應與 `GET /api/auth-groups/{group}` 相同格式（`name` 為 group key） |
| `DELETE /api/auth-groups/{group}` | `requireUsersWrite`；受保護群組（admin）回 409。DBA 群組（`dba`）因工單執行與工作流程規則依賴它，同樣回 409 並說明改為移除成員或權限；DBA 不是受保護群組，指派成員與修改權限的規則不變。網頁不顯示 DBA 群組的刪除按鈕 |
| `POST /api/auth-groups/{group}/permissions` | `requireUsersWrite` |
| `DELETE /api/auth-groups/{group}/permissions/{permissionKey}` | `requireUsersWrite` |
| `POST /api/auth-groups/{group}/db-connections` | `requireUsersWrite` |
| `DELETE /api/auth-groups/{group}/db-connections/{connID}` | `requireUsersWrite` |

### Audit Logs / Settings / Notifications / Realtime

| API | Gate |
|---|---|
| `GET /api/audit-logs` | `requireAuditLogsRead` |
| `GET /api/audit-logs/export` | `requireAuditLogsWrite` |
| `GET /api/settings` | `requireSettingsRead` | 回傳 Online DDL enablement，並以 `online_ddl_tools` 顯示 image 內 gh-ost／pt-osc readiness 與 canonical version；`data_archive_enabled` 與 `data_archive_tool` 顯示資料歸檔旗標與 pt-archiver readiness；工具版本取自 image build 時寫入的 `GH_OST_VERSION`／`PERCONA_TOOLKIT_VERSION`（build 會實際執行工具驗證），不在請求中啟動工具；image 之外執行時才偵測一次並沿用到行程結束；`change_plan_creation_enabled` 控制新 Change Plan 的建立／draft 修改／提交（未設定時為 false，儲存後立即生效）；不回傳 binary path 或 raw command output |
| `GET /api/settings/db-connections` | `requireSettingsRead` |
| `GET /api/settings/users` | `requireSettingsRead` |
| `GET /api/settings/approval-resolution` | `requireSettingsRead` |
| `GET /api/settings/workflow-rules` | `requireSettingsRead` |
| `PUT /api/settings/workflow-rules` | `requireSettingsWrite` |
| `GET /api/settings/slow-query` | `requireSettingsRead` | 慢查詢治理排程開關（`platform_settings`，獨立於 `GET /api/settings`）：`enabled`（是否設定 `SLOW_QUERY_DSN`）、`rollup_enabled`（每 10 分鐘彙總 + 復發判定）、`daily_digest_enabled`／`weekly_digest_enabled`（每天 10:00／週一 09:00 台北發摘要）、`daily_chat_id`／`weekly_chat_id`、`excluded_users`／`excluded_clusters`（不計入摘要）、`grafana_datasource_uid`（卡片 Grafana 連結），開關預設 false；見 [搬遷規格](../specs/active/20261126-slow-query-governance-migration-spec.md)。`excluded_users`、`excluded_clusters` 同時作用於每日／每週摘要與治理頁：`/api/dba-tools/slow-queries` 的 summary、trend、daily-new、clusters、patterns（列表、詳情、趨勢）都會略過這些帳號與 cluster 的慢查詢；`optimizing`／`regressed` 的 pattern 仍會列出但統計為 0。設定讀取失敗時治理頁不過濾（記 warn log），不回錯誤 |
| `PUT /api/settings/slow-query` | `requireSettingsWrite` | 整包更新上述設定（未帶的欄位會被清空），寫 `slow_query_job_settings_update` audit（新舊值）；下一次排程輪詢即生效 |
| `POST /api/settings/workflow-rules/preview` | `requireSettingsRead` |
| `POST /api/settings/workflow-rules/effective-preview` | `requireSettingsRead` |
| `POST /api/settings/workflow-rules/simulate` | `requireSettingsRead` |
| `PATCH /api/settings` | `requireSettingsWrite` |
| `GET /api/notifications` | 已登入 |
| `GET /api/notifications/summary` | 已登入 |
| `POST /api/notifications/read-all` | 已登入 |
| `POST /api/notifications/{id}/read` | 已登入 |
| `GET /api/events/stream` | 已登入 + active |

補充：

- `GET /api/events/stream` 是 SSE stream endpoint，不是一般短請求 API
- 它與一般 REST 共用同一台 server，但不套用一般 request timeout，且只在該 request 內清除 write deadline
- 這個設計是為了讓通知與工單狀態更新可穩定長連線，同時保留其他 API 的 timeout 保護
- 以下工作狀態事件只帶 ID，頁面收到後改用 REST 重新讀取（REST 會檢查 DB Scope 與擁有者），重連的 `ready` 事件也會觸發重新讀取：
  - `data_archive.run.updated`（`task_id`、`run_id`）：run 排入、跳過、開始、進度（每個 run 最多每秒一次）、停止與結束；送給目前連線且有 `data_archive.read` 的使用者
  - `binlog_export.job.updated`（`job_id`）：工作建立、取消、重試、開始、階段變化與結束；送給有 `binlog_exports.read` 的使用者
  - `table_schema.sync_job.updated`（`job_id`）：工作建立、取消、重試、開始、每張表開始與建立完成、結束；送給有 `table_schemas.read` 的使用者
  - `change_plan.updated`（`plan_id`）：子工單任何 `ticket.updated`、coordinator 建立子工單、完成階段、終止或轉為需管理員處理、撤回與重試；送給計畫提交者與目前連線的全佇列檢視者（全權限、admin、DBA）
- Online DDL 面板與連線階段管理的即時連線列表仍以輪詢更新：前者執行期間進度持續變化（後端最快每 2 秒寫入一次），後者資料直接來自目標資料庫 processlist，沒有伺服器端事件來源
- `GET /api/exports/{id}/download` 與 legacy `GET /api/exports/download/{token}` 也不套一般 request timeout，且會在該 request 內清除 write deadline；查詢熔斷由 SQL Export Timeout settings 控制

## Ticket 類型與 workflow 權限

| Ticket Type | Reviewer | Executor |
|---|---|---|
| `ddl` | `tickets.review` | `tickets.execute` |
| `dml` | `tickets.review` | `tickets.execute` |
| `redis_command` | `tickets.review` | `tickets.execute` |
| `query_access` | `tickets.review` | 無獨立 execute，approve 後 scope 生效 |
| `sql_export` | `sql_editor.export_review` | 無獨立 execute，approve 後可下載 |
| `sensitive_query_access` | `sql_editor.sensitive_review` | 無獨立 execute，approve 後 scope 生效 |

審批人還需要被 Workflow Rules 指定。Permission 只代表具備審批資格；Workflow Rules 決定該 workflow 會路由給哪些候選人。有效審批人會排除 inactive user，以及缺少該 workflow review permission 的候選人。

## Ticket 通知與角色對照

| 事件 | 提交人 | 審批人 | 執行人 |
|---|---|---|---|
| submit | 否 | 是 | 否 |
| withdraw | 否 | 是 | 否 |
| review reject | 是 | 否 | 否 |
| review approve: `ddl` / `dml` / `redis_command` | 否 | 否 | 是 |
| review approve: `sql_export` / `sensitive_query_access` | 是 | 否 | 否 |
| execution reject | 是 | 否 | 否 |
| execution success | 是 | 否 | 否 |
| execution failed | 是 | 否 | 是 |

補充：

- `submitter = executor` 時，仍需滿足上述規則
- 例如執行成功時，即使執行者本人同時也是提交人，也應收到成功通知

## 與兩條 RBAC 原則的對齊

| 類別 | 是否符合原則一 | 是否符合原則二 |
|---|---|---|
| CRUD 型導航頁 | 是 | 不適用 |
| SQL Editor | 是，使用 `sql_editor.read` 代表頁面入口 | 是，DB 作用範圍靠 DB Scope |
| Tickets | 是，使用 `tickets.read` 代表頁面入口 | 是，DB 作用範圍靠 DB Scope |
| Resources 子頁 | 是，隸屬 `users.read` / `users.write` workspace | 不適用 |

## 相關文件

- [權限模型](../explanation/permission-model.md)
- [Tickets](tickets.md)
- [SQL Editor](sql-editor.md)
- [Scheduled SQL Reports](scheduled-sql-reports.md)
- [Workflow Rules](workflow-rules.md)
- [登入安全與 Session](auth-and-sessions.md)
- [Users / RBAC](users-and-rbac.md)
