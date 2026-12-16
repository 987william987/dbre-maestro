# 工程待辦

編號是固定的識別碼，其他文件會引用（例如「第 12 項」）；完成的項目直接刪除，所以編號不連續。

## 1. 拆分 `ticket.go` 檔案

**What：** 把 `backend/internal/handler/ticket.go`（2026-12 已超過 5,100 行）依職責拆成多個檔案（例如 execution/stop/registry、review、CRUD 各自獨立）。

**Why：** 檔案過大會降低可維護性，新功能持續堆加在同一個檔案上會讓它更難改。

**Pros：** 職責邊界清楚、日後改動時 diff 更小更好審查、降低合併衝突機率。

**Cons：** 純重構工作，短期沒有功能價值；拆分過程中容易誤動到不相關的邏輯，需要仔細切割。

**Context：** 2026-08 的工單執行容錯強化（`TicketExecutionRegistry` + `TerminateExecution`）review 時發現這個檔案已經過大，決定這次先把新程式碼放進 `ticket.go`（避免跟事故修復的改動混在一起難以審查），檔案拆分留到後續獨立處理。

**Depends on / blocked by：** 無強制依賴，但建議在工單執行容錯強化上線穩定後再進行，避免同時間有兩組大改動。

---

## 2. 補齊多副本部署 readiness

**What：** 平台目前以單副本部署，多個 runtime 元件仍依賴單一 process。擴成多副本前，需要逐項處理：

- `TicketExecutionRegistry`：改用集中式狀態或保證 stop request 路由到執行工單的 pod。
- SQL Editor active query registry：確保 cancel request 能找到原查詢所在 pod 與 DB backend identifier。
- SSE event broker：加入跨 pod event distribution，避免不同 pod 的 client 收不到事件。
- Ticket scheduler、Scheduled SQL Report、DB Metadata inventory/object jobs：確認具備 leader election、distributed lock 或可重入設計，避免同一輪工作重複執行。
- Data Archive scheduler 與 runner：`ClaimDue` 排程觸發與 instance／全平台並行鎖（in-process 判斷）都假設單一 process；多副本前需改為 Meta DB lease 或 distributed lock，避免重複觸發或同一台 MySQL 同時跑兩個歸檔。
- Migration：改由獨立 Job 執行，application containers 設定 `RUN_MIGRATIONS_ON_STARTUP=false`。

**Why：** 單副本下 process-local 狀態與 background jobs 都在同一個 server 內，行為可預期。直接增加 replica 會讓 stop/cancel 找不到狀態、SSE 遺失事件、排程重複執行，並可能讓多個 pod 同時搶 migration。

**Pros：** 提前記錄下來，避免未來擴容時被遺忘，直到某次事故才發現這個限制。

**Cons：** 目前規模下沒有急迫性，過早設計容易變成過度工程。

**Context：** `TicketExecutionRegistry`、active query registry 與 SSE broker 明確是 process-local；background jobs 也由每個 app process 啟動。在完成上述改造前，單副本是必要部署前提，不應只調高 `replicaCount`。

**Depends on / blocked by：** 需要先有實際擴容到多副本的計畫才需要動工，目前無明確時程。

---

## 4. 將 Change Plan Coordinator 改為事件喚醒加低頻補償掃描

**What：** Change Plan child ticket 在 transaction commit 後，若具有 `source_change_plan_item_id`，以內部 wakeup 通知 Coordinator 立即 reconcile 對應 Plan。保留低頻 DB recovery sweep，處理服務重啟、漏事件與背景工作狀態變更；sweep 改用 keyset pagination 或有時間預算的批次掃描，不再固定只處理最早 20 筆 active Plan。

**Why：** 現行 Coordinator 每 2 秒查詢依提交時間排序的前 20 筆 active Plan。這會重複掃描長時間等待審批或執行的 Plan，並可能讓第 21 筆以後的 Plan 長期無法推進。普通工單 SSE 是後端對瀏覽器的 best-effort UI 通知，沒有持久化或重播能力，不能作為後端工作流的可靠事件來源。

**方案邊界：**

- DB 仍是 Plan、Stage 與 child ticket 狀態的唯一事實來源。
- 內部 wakeup 只負責降低狀態推進延遲；事件遺失時必須由 recovery sweep 最終補回。
- 不直接復用 user-scoped SSE broker 作為 Coordinator queue；ticket commit 可分別觸發 SSE 與內部 wakeup。
- 同一 Plan 的短時間重複 wakeup 應合併，並維持既有 conditional update／idempotency 邊界。
- 單副本第一階段可使用 bounded process-local queue；多副本前必須改用跨 pod event distribution、DB claim/lease 或其他具等價語意的機制。

**驗收：** child ticket 狀態改變後可立即推進對應 Plan；遺失 wakeup 或重啟後 recovery sweep 仍會收斂；超過 20 筆長時間 active Plan 時，新 Plan 不會 starvation；事件重複、亂序或 queue 滿載不會重複建立 ticket 或跳過 Stage gate。

**Depends on / blocked by：** 單副本可獨立實作；多副本版本依賴「補齊多副本部署 readiness」中的跨 pod event distribution 與 background worker ownership 決策。

---

## 5. 強化 my2sql rollback 的同表交易歸屬判定

**What：** 在既有 database + AST target table filter 之外，強化 my2sql rollback 對原工單交易的歸屬驗證。第一階段評估對可精準對應的單表 DML 將 generated statement count 與原執行 `rows affected` 不一致改為 generation failed；第二階段評估 GTID、transaction metadata 或其他可由執行連線取得的識別資訊，避免納入相同 table 的並行寫入。

**Why：** 目前已避免同一 database 的其他 table 混入，但 binlog 起訖點仍是 server-wide position。其他連線若在該時間窗修改相同 table，table filter 無法區分交易；現行筆數不一致只維持 `medium` confidence，仍允許建立 rollback ticket。

**方案邊界：**

- 不把 table filter 誤稱為 transaction-level isolation。
- row-count fail-closed 只能先套用語意可精準對應的 SQL；`INSERT IGNORE`、`ON DUPLICATE KEY UPDATE`、multi-table DML 與 trigger side effects 必須分別定義計數語意。
- 不因 rollback generation 驗證失敗回滾或改變已成功的原工單；只將 rollback record 標為 failed。
- `UPDATE`／`DELETE` 仍優先使用 `prior_backup`；my2sql 保留給 `INSERT` 與受控 fallback。

**驗收：** 同 database 不同 table 不會出現在輸出；可精準對應的筆數不一致時不可建立 rollback ticket；相同 table 並行寫入 fixture 能證明不會被錯誤歸屬，或在無法證明時明確 fail closed；既有原工單執行結果不受 rollback generation 成敗影響。

**Depends on / blocked by：** transaction-level 方案需先確認 Aurora/MySQL binlog、GTID 設定及 my2sql 可提供的 metadata；在此之前維持 beta 與 DBA 人工核對要求。

---

## 6. 補上 Redis 工單的影響範圍審查

**What：** Redis 工單建單前檢測目前只做命令白名單與參數個數檢查（`backend/internal/sqlreview/redis_check.go` 的 `CheckRedisTicketCommand`），不看實際資料。需要為大範圍命令補上類似 DDL 審查「資料表列數／大小」的影響範圍資訊：

- `ZREMRANGEBYSCORE`／`ZREMRANGEBYRANK`：顯示 `ZCARD` 與預估刪除數（`ZCOUNT`／rank 區間）。
- `LTRIM`：顯示 `LLEN` 與預估移除數。
- `XTRIM`：顯示 `XLEN` 與預估移除數。
- `DEL`／`UNLINK`：顯示 key 型別、元素數與 `MEMORY USAGE`，提示大 key。
- `RENAME`：檢查目標 key 是否已存在，避免無聲覆蓋。

**Why：** 2026-10 白名單擴充到 P0／P1／P2 命令後，單一命令就可能刪除大量元素或覆蓋既有 key，審批者目前只看得到命令文字。

**Pros：** 審批者能判斷實際影響；高風險命令可設定門檻後轉為 warning 或 error。

**Cons：** 審查時要用 readonly credential 連線 Redis，增加建單延遲；大 key 的 `MEMORY USAGE` 本身也有成本，需要設定 `SAMPLES`。

**Context：** 本次先只擴充白名單、不加審查，屬刻意延後。

**Depends on / blocked by：** 無。

---

## 7. 多分頁共用 SSE 連線

**What：** 每個平台分頁都會在 `frontend/src/app/layout/AppShell.tsx` 開一條 `/api/events/stream` SSE 長連線。改為同一瀏覽器的多個分頁只保留一條 SSE，例如用 `BroadcastChannel` 或 Web Locks 選出 leader 分頁負責連線，再把事件轉發給其他分頁。

**Why：** HTTP/1.1 下 Chrome 對同一個 `host:port` 最多只開 6 條連線。開到 6 個以上分頁後，連線全被 SSE 佔住，新頁面的 document 請求會一直卡在 `(pending)`，看起來像整個平台掛掉。2026-10 本地 Vite dev server（HTTP/1.1）已實際發生。

**Pros：** 不受分頁數影響；server 端的 SSE 連線數也跟著減少。

**Cons：** 需要處理 leader 分頁關閉後的交接與重連，增加前端 realtime 層的複雜度。

**Context：** 正式環境如果經 HTTP/2 入口，就不會受 6 條上限影響，所以這個問題主要出現在本地開發與 HTTP/1.1 部署。另一個較輕的替代方案是讓開發環境的 proxy 支援 HTTP/2。

**Depends on / blocked by：** 無。

---

## 8. DBA tool 全域通知渠道

**What：** 為 Data Archive、Binlog Export、Table Schema Sync 等 DBA 背景任務提供全域的 Lark 通知渠道設定，任務失敗、被跳過或強制終止時發送通知。

**Why：** Data Archive 支援排程，半夜失敗或因重驗被跳過時沒有人會知道；目前所有 DBA 背景 worker 都不發通知。

**Pros：** 一次補齊所有 DBA 背景任務的失敗可見性，不必各功能各自實作。

**Cons：** 需要設計收件人（個人／群組）、通知條件與防洗版（例如同一任務連續失敗只通知一次）。

**Context：** 2026-10-20 Data Archive 規格審查時決定第一版不發通知，之後另做全域設定。可沿用 `backend/internal/handler/notification_routing.go` 的 `NotificationRouter` 與 `backend/internal/notification/dispatcher.go` 的 Lark dispatcher。

**Depends on / blocked by：** Data Archive D5（排程）完成後最有價值。

---

## 9. 重新評估「歸檔到檔案／S3」

**What：** 若之後需要把歸檔資料保存到 S3，重新選擇做法，不要直接沿用 pt-archiver `--file`。

**Why：** 2026-10-20 Data Archive 規格審查時，因以下問題從範圍移除 `export_s3`：

- pt-archiver 3.7.1 開啟 `--file` 後一律 `binmode $archive_fh, ":utf8"`（原始碼約第 6987 行），BLOB／VARBINARY 等二進位欄位會被重新編碼而損壞。
- `--file` 在開始時決定檔名並以 append 開檔，無法依時間或大小切檔。
- 串流到 S3 需要自行處理 pipe 關閉順序、上傳失敗時的 EPIPE 與 process 清理，否則容易卡死。
- 匯出不是增量的，排程重跑會重複匯出整張表。

**Pros：** 保留這次的調查結論，之後重新討論時不必重踩。

**Cons：** 無。

**Context：** 可評估 Aurora MySQL 原生的 `SELECT ... INTO OUTFILE S3`（資料不經過平台、需設定 IAM role 與 `aws_default_s3_role`），搭配凍結的 PK 上界做增量匯出；或先用 Data Archive 的 move 模式搬到 archive table，再另外匯出。規格見 `docs/specs/active/20261020-data-archive-spec.md`。

**Depends on / blocked by：** Data Archive 搬移模式完成後再評估。

---

## 10. DDL 審查無法發現既有資料違反新約束

**What：** shadow 表是空表，審查時無法發現「既有資料違反新約束」，例如 `MODIFY ... NOT NULL` 但已有 NULL、新增唯一索引但已有重複值；這類 DDL 會在執行時才失敗（如 `Error 1138: Invalid use of NULL value`）。可考慮以唯讀連線在真實表上做低成本檢查（例如 `SELECT 1 FROM t WHERE col IS NULL LIMIT 1`）。

**Why：** 執行才失敗會讓 Change Plan 整個標記失敗、後續 Stage 撤回。

**Pros：** 提早在審查階段擋下。

**Cons：** 需對真實表查詢，大表的重複值檢查成本高，需設計抽樣或逾時。

**Context：** 2026-11-07 端到端測試中，Change Plan 的 `MODIFY name ... NOT NULL` 於執行時因既有 NULL 失敗。

**Depends on / blocked by：** 無。

---

## 11. 分區自動擴建與刪除

**What：** 在 maestro 新增分區維護功能：依保留政策自動預建未來分區（`REORGANIZE PARTITION pmax`）、刪除超過保留期的分區，執行結果寫紀錄並在失敗時通知。

**Why：** 目前所有分區表都只有檢查、沒有自動維護：物件掃描的 Partitions 分頁會在分區即將用完時排在最前並提供修復 SQL，但擴建與刪除都要 DBA 手動執行。2026-11-27 慢查詢治理搬遷時，aurora_monitor Lambda 原本每天維護 `slow_queries`、`slow_query_hourly`、`long_transaction_events` 分區的 `partition_maintenance` 也一併移除，這三張表同樣改為手動。

**Pros：** 不必記得定期補分區；分區用完時資料會全部寫進 `pmax`，之後要拆會變成大表重組。

**Cons：** 會對線上表執行 DDL（短暫 metadata lock），需要 dry-run、執行時段、權限（ALTER、DROP）與失敗通知；業務表要不要納入需逐表決定。

**Context：**
- 現況：`slow_queries` 已手動預建到 2027-01-31（`p20270131`）、每週手動刪除 30 天前的分區；`slow_query_hourly`、`long_transaction_events` 月分區到 2027-02（`p202702`）。保留政策在各環境 `<env>_dbms.data_retention_policies`。
- 可沿用的邏輯：dba_scripts_tool 已刪除的 `lambdas/aurora_monitor/partition_maintenance.py`（commit 1d46ab1 之前），命名 `p<YYYYMMDD>`／`p<YYYYMM>`、`VALUES LESS THAN ('<下一期>')`。
- 物件掃描已收集分區資訊（`db_partition_snapshots`），可共用判斷「即將不足」的邏輯。

**Depends on / blocked by：** **2027-01 月底前**要上線，或在那之前再手動補一次 `slow_queries` 分區。

---

## 12. DDL 執行計畫的 Testnet 驗收與後續

**What：** 在 Testnet 驗收 2026-12-07 完成的 DDL 執行計畫，並處理驗收前刻意延後的項目。

**Why：** 本機無法驗證 gh-ost（e2e 目標庫經 Docker 連接埠對應，gh-ost 會拒絕）與 Lark 卡片的實際操作；部分文案與規則依工具行為推論，需要實測確認。

**已在 Testnet 驗收（2026-12-07～14）：** migration `110`、`111` 套用；人工流程的計畫產生、確認計畫、gh-ost 實際執行（含分區表）、工具跑完自動接續下一句；Lark Execution 卡的計畫區塊、「確認計畫」、從卡片執行、狀態自動更新、新版面與目標表大小；Dry-run 改在輪到該句時才跑（先加欄位、再改該欄位的工單可以跑完）；Dry-run 期間停止時不啟動工具、後面的語句不執行，Dry-run 的暫存表有清掉；API token 不能開始執行或重試；提單人在工作流程安全例外清空時不能改計畫，也沒有重試可用（重試本身沒有實際送出）；pt-osc 在開啟 `log_bin_trust_function_creators` 後可正式執行。

**驗收清單（尚未驗）：**
- Dry-run 失敗後在網頁換方式與重試、卡片「重試 #N」（2026-12-08 的調整，目前只在本機 e2e 驗過）。
- 審批後自動執行由 gh-ost 完成一句；Dry-run 失敗時停在該句並通知。
- Lark Execution 卡在工具執行中的進度更新，以及暫停、恢復、取消（確認框）、等鎖逾時的重試、重新整理。需要一張資料量夠大的表，讓工具跑數分鐘。
- 審批後自動執行：目標表被鎖時每分鐘重新檢查、原生語句等鎖逾時自動重試。
- Dry-run **失敗**後的暫存表清理（成功的 Dry-run 已確認不留暫存表）：平台只刪該次新建的 `_gho`／`_ghc`／`_new`；本機 gh-ost 在連接埠檢查就失敗、不會建表，所以只有單元測試。
- 欄位縮小時 gh-ost／pt-osc 的實際行為（是否靜默截斷或轉換），據此修正風險提示的文案（`executionPlan.risk.narrowing`）。
- 卡片超過 13 天改發新卡片，以及重發前先標為已取代（2026-12-14 修正重複發送，只有單元測試）。
- 卡片的等鎖逾時「重試」：先檢查權限、只有確認沒有鎖才重試（2026-12-14，只有單元測試）。
- API token 不能恢復暫停中的工具或調整參數（2026-12-14，只有路由檢查測試）。

**延後的項目：**
- 執行前檢查（MDL 持有者、長交易）維持由網頁與 Lark 卡片在呼叫執行前進行，不搬進 `Execute`（2026-12-08 William 決定）：改為拒絕 API token 呼叫開始執行的 API（`interactive_session_required`），所以不經畫面就執行的途徑已不存在。若日後要讓腳本或 AI skill 執行工單，需先把檢查搬進 `Execute`。
- 執行時才跑 Dry-run：Dry-run 進行中服務重啟時，計畫項目會在下次讀取時回到 `confirmed`，但語句仍是待執行、工單仍在執行中，需要有人按執行或重試才會繼續。
- 外部工具執行期間的卡片定時更新在服務重啟後不會接續；可改為啟動時為執行中的 run 重新掛上，或由 runner 的進度更新觸發。
- Change Plan 子工單要納入執行計畫（2026-12-08 William 決定：子工單的行為應與一般工單相同），目前仍不產生計畫、維持原生執行。需先設計：子工單改用外部工具後一句可能執行數小時，Stage 要正確等待；子工單 Dry-run 失敗或取消時 Change Plan 如何顯示與重試；Change Plan 頁面是否顯示各子工單的計畫。
- 目標表的大小與估計列數已在計畫產生時記錄並顯示於 Lark 卡片詳情；網頁的語句列尚未顯示。可用磁碟空間與目標庫的全域 `sql_mode` 不做（2026-12-08 William 決定）。「保守」「激進」參數預設也不做。
- 外部工具的可用性只看 Settings 的啟用開關；image 內缺少執行檔要到 Dry-run 才會失敗。
- 網頁對非 MySQL 的 DDL 工單仍會呼叫執行前檢查；Lark 卡片回調（HTTP 與長連線兩條路徑）缺少端到端的行為測試，卡片 JSON 沒有快照與大小（30KB）測試。卡片動作對非執行人的拒絕已由 `TestLarkCardActionPermissionsIntegration` 覆蓋（`make test-change-plan-integration`）。
- 工單卡在執行中而無法在平台收尾時（例如某句已由其他途徑完成），網頁沒有「標記為已完成」或「停止工單」可用；2026-12-08 曾因此直接修改平台資料庫。需要填原因並留稽核紀錄。
- SQL 審查規則頁在 1440px 寬、中文介面下，「已啟用」與「儲存」會折成兩行（2026-12-16 William 決定先不處理）。
- DBA 成員目前不能把其他人加入 DBA 群組（DBA 群組沒有 `users.write`）；是否開放只管理 DBA 成員的窄權限待決定。
- SQL Editor 管理模式的逾時（`sql_editor_admin_app_timeout_seconds`）若不小於上游的閒置逾時，使用者看不到平台的逾時說明；可在儲存設定時提示，或由部署文件規定。
- `onlineddl.SuggestPlan` 保留了 `CREATE INDEX`／`DROP INDEX` 的分類分支，但工單審查不接受這兩種語句（提交時提示改寫成 `ALTER TABLE`），目前走不到；若日後審查開放，需同時讓 `ParseApprovedAlter` 把它們轉成 ALTER 子句才能交給外部工具。

**Depends on / blocked by：** 部署到 Testnet。

---

## 13. 連線名稱不可與已刪除的連線重複

**What：** 建立 DB Connection 時，名稱與已刪除（soft delete）的連線相同會失敗，API 只回 `create failed`（500）。

**Why：** 使用者刪除連線後無法用同名重建，且錯誤沒有說明原因與下一步。2026-12-07 e2e 的測試連線被刪除後重跑測試時發現。

**Context：** `db_connections` 的唯一索引 `uq_conn_name` 涵蓋已刪除的資料列。可行做法：刪除時改寫名稱、唯一索引納入刪除狀態，或至少回 409 並說明名稱被已刪除的連線佔用。e2e 目前以 `E2E_CONNECTION_NAME` 指定其他名稱繞過。

**Depends on / blocked by：** 無。

---

## 14. PostgreSQL 工單與 MySQL 的差距

**What：** PostgreSQL 工單已支援常用的 DDL／DML（含建庫、刪庫），並有等鎖上限、INVALID 索引提示、擋讀寫寫法的審查提醒與獨立的審查規則分頁（2026-12-09～14）。以下仍不如 MySQL。

**待辦：**
- 沒有影子表驗證：語句引用不存在的表或欄位要到執行時才會失敗（2026-12-09 William 決定不處理）。
- DML 沒有 EXPLAIN 掃描列數的檢查，也沒有回滾語句。
- 審查提醒只看語句寫法，不看表的大小；小表上的 `CREATE INDEX` 也會提醒。
- MySQL 專用的靜態規則（命名、欄位型別、必備欄位等）沒有 PostgreSQL 版本。
- 網頁在重試等鎖逾時的語句前會呼叫 MySQL 的執行前檢查；對 PostgreSQL 沒有對應的檢查內容。

---

## 16. MySQL 碎片率只是下限

**What：** DB Metadata 的 MySQL 碎片率取自 `information_schema.TABLES.DATA_FREE`，只算表空間裡整塊空出來的區段。零散刪除留下的半空頁面不計入：實測刪除分散的 60% 列後 `DATA_FREE` 不變（5.6%），範圍刪除才會反映（59%）。

**Why：** 長期零散 UPDATE／DELETE 的表正是最需要 `OPTIMIZE TABLE` 的對象，目前的數字看不出來；顯示低不代表沒有碎片。

**Context：** MySQL 沒有便宜的方式量頁面填充率。可評估對大表抽樣估算平均列長，再與 `DATA_LENGTH` 比較；但 InnoDB 的 `TABLE_ROWS` 本身誤差可達數成，需要先確認準確度。PostgreSQL 以統計資訊估算，已由 `make test-db-metadata-bloat-integration` 驗證。行為見 [DB Metadata](reference/db-metadata.md#碎片率可回收空間)。

**Depends on / blocked by：** 無。

---

## 17. 測試與格式的小問題

- `internal/my2sql` 與 `internal/handler` 各有一個 5 秒逾時的測試（`TestRunProvidesPasswordOnStdinAndCleansOutputDir`、`TestRunMy2SQLRollbackMapsRunnerResult`），`go test ./...` 全速平行時偶爾失敗，`-p 2` 或單獨執行皆通過。
- `gofmt -l` 會列出 `internal/masking/rules.go`、`internal/model/export.go`、`internal/repository/table_schema_sync_test.go`，是既有狀況。
- 前端 `ChangePlan` 頁面有一個測試偶爾逾時（2026-12-09 觀察到一次，重跑通過）。
