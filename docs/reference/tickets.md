# Tickets

Tickets 模組負責 DDL / DML / Redis 變更工單、Query Access 查詢授權工單，以及 SQL Export、Sensitive Query Access 兩類特殊工單的審批流轉。

## 功能範圍

| Ticket Type | 用途 |
|---|---|
| `ddl` | 結構變更 |
| `dml` | 資料變更 |
| `redis` | 受控 Redis 命令變更 |
| `query_access` | 申請 database / table 級查詢授權 |
| `sql_export` | 從 SQL Editor 導出資料 |
| `sensitive_query_access` | 申請敏感欄位臨時查詢權限 |

## 頁面入口

| 頁面 | Route |
|---|---|
| Ticket List | `/tickets` |
| New Ticket | `/tickets/new` |
| Ticket Detail | `/tickets/:ticket_no` |
| All Change Plans | `/tickets/change-plans` |
| New Change Plan | `/tickets/change-plans/new` |

## 權限模型

| 權限 | 意義 |
|---|---|
| `tickets.read` | 進入 Tickets workspace，查看自己被允許看到的工單 |
| `tickets.apply` | 建立 DDL / DML / Redis / Query Access 工單 |
| `tickets.review` | 審核 DDL / DML / Redis / Query Access 工單 |
| `tickets.execute` | 執行 DDL / DML / Redis 工單 |
| `sql_editor.export` | 從 SQL Editor 建立 `sql_export` 工單 |
| `sql_editor.export_review` | 審核 `sql_export` |
| `sql_editor.sensitive_apply` | 從 SQL Editor 建立 `sensitive_query_access` 工單 |
| `sql_editor.sensitive_review` | 審核 / 撤銷 `sensitive_query_access` |

實際上：

- Tickets workspace 的頁面入口是 `tickets.read`
- `tickets.apply` 只代表能建立一般工單，不代表能審批或執行
- 可建立的連線清單仍受 DB Scope 過濾
- 工單列表與詳情仍會依 ticket access 控制可見範圍

`query_access` 復用既有 Tickets workspace：

- 不新增獨立的 `query_access.apply`
- 不新增獨立的 `query_access.review`
- 建單沿用 `tickets.apply`
- 審批 / 提前回收沿用 `tickets.review`

## 入口模型

並非所有 ticket type 都有相同入口。入口是否存在，取決於該工單是否依賴當前查詢上下文。

### `Tickets > New Ticket`

以下工單可獨立建立：

- `ddl`
- `dml`
- `redis`
- `query_access`

### `SQL Editor`

以下工單依賴當前查詢上下文，因此入口位於 SQL Editor：

- `sql_export`
- `sensitive_query_access`

另外，`query_access` 也提供 SQL Editor 快捷入口，方便在查詢被拒絕時直接發起申請。

`POST /api/tickets` 只接受 `ddl`、`dml`、`redis`、`query_access`。`sql_export` 與 `sensitive_query_access` 必須走 SQL Editor 專用流程建立。

## 建單前檢測

DDL / DML / Redis 工單在提交前，應先經過 `POST /api/tickets/review`。

檢測內容包括：

- statement parser 拆分
- syntax / parser 檢查
- ticket type policy
- SQL review rule 檢測
- validation 檢測
- 每一句 statement 的 review result

前端應要求檢測通過後才能提交。

## Change Plan

Change Plan 是 DDL／DML child tickets 上層的 Stage 編排資源，不是新的 ticket type。提交前會依原始 SQL 順序執行 Hybrid Review：未受上游 Schema 變更影響的 DML 使用真實資料庫 Review；依賴新 Schema 的 DML 使用 prospective shadow 驗證並標記 `scan_rows untrusted`。

每個 SQL block 只處理自己的 database：未指定 database 的 table 屬於 block 的 database。DDL 的目標表、`LIKE` 來源表、FK referenced table，或 DML 讀寫的任何 table，只要指定其他 database，Preview 會以 `cross_database_dependency_unsupported` 阻擋；跨 database 的變更須拆成各自 database 的 block。

提交成功後，所有 child tickets 會在單一 Meta DB transaction 中建立，並各自沿用普通工單的 workflow、reviewer、executor、audit 與通知。前置 Stage 未完成時，後續 child ticket 可以審批但不能執行；需要 execution precheck 的 DML 會在 Stage 可執行時以真實 Schema 再 Review。precheck 失敗會 block Plan，且不建立 execution record。

Settings 的 `change_plan_creation_enabled=false`（預設）只禁止新 Plan 的建立、draft 修改與提交；Preview、既有 Plan 查詢／取消、Coordinator 收斂與 child ticket execution gate 繼續運作。Single Ticket、Redis、Query Access、SQL Export 與 Sensitive Query Access 流程不經過 Change Plan。

## New Ticket API / Interface

### `GET /api/tickets/connections`

回傳建單可用 DB connections，已受 DB Scope 過濾。

### `GET /api/tickets/connections/{id}/databases`

回傳目標實例可選資料庫清單。前端應顯示為下拉選單，而不是自由輸入。

- MySQL / PostgreSQL：目標 database 名稱
- Redis：目標 database index

### `POST /api/tickets/review`

請求欄位：

| 欄位 | 型別 |
|---|---|
| `sql_content` | `string` |
| `ticket_type` | `ddl`、`dml` 或 `redis` |
| `db_connection_id` | `number` |
| `database_name` | `string` |

回應欄位：

| 欄位 | 型別 | 說明 |
|---|---|---|
| `passed` | `boolean` | 是否通過整體檢測 |
| `results` | `TicketReviewResult[]` | 每一句 statement 的檢測結果 |

`results` 至少包含：

- `seq`
- `sql_stmt`
- `scan_rows`
- `status`
- `message`

### `POST /api/tickets`

請求欄位：

| 欄位 | 型別 | 必填 |
|---|---|---|
| `title` | `string` | 是 |
| `description` | `string \| null` | 否 |
| `sql_content` | `string` | 是 |
| `ticket_type` | `ddl \| dml \| redis \| query_access` | 是 |
| `db_connection_id` | `number \| null` | 是 |
| `database_name` | `string \| null` | 是 |

若 `ticket_type` 是 `sql_export` 或 `sensitive_query_access`，後端會拒絕請求；這兩種工單需要透過 SQL Editor 的 export 或 sensitive access API 建立。

## Workflow

### DDL / DML

```text
pending_review
  -> approved
  -> rejected
  -> withdrawn

approved
  -> pending_execution
  -> rejected

pending_execution
  -> rejected
  -> executing

executing
  -> interrupted
  -> failed
  -> completed
```

### Redis

Redis 工單沿用 DDL / DML 的 reviewer / executor workflow：

```text
pending_review
  -> approved
  -> rejected
  -> withdrawn

approved
  -> pending_execution
  -> rejected

pending_execution
  -> rejected
  -> executing

executing
  -> failed
  -> completed
```

建單前檢測只允許下列命令（白名單與參數個數檢查，定義於 `backend/internal/sqlreview/redis_check.go`），尚未檢查實際影響範圍：

- 字串／key：`SET`、`SETEX`、`SETNX`、`MSET`、`INCR`、`DECR`、`INCRBY`、`DECRBY`、`DEL`、`UNLINK`、`RENAME`
- 過期時間：`EXPIRE`、`PEXPIRE`、`EXPIREAT`、`PERSIST`
- Hash：`HSET`、`HSETNX`、`HDEL`、`HINCRBY`
- List：`LPUSH`、`RPUSH`、`LPOP`、`RPOP`、`LREM`、`LSET`、`LTRIM`
- Set：`SADD`、`SREM`
- Sorted Set：`ZADD`、`ZREM`、`ZINCRBY`、`ZREMRANGEBYSCORE`、`ZREMRANGEBYRANK`
- Stream：`XADD`、`XDEL`、`XTRIM`

### Query Access

`query_access` 採審批即生效，不進 execution：

```text
pending_review
  -> approved
  -> rejected
  -> withdrawn
  -> stopped
```

說明：

- `approved`：對應 Query Access rules 生效
- `stopped`：已生效 rules 被 reviewer / admin / dba 提前回收，或權限被手動停止

Query Access 使用 rule-based 授權：

| 欄位 | 語義 |
|---|---|
| `subject_type` | `user` 或 `auth_group` |
| `effect` | `allow` 或 `deny` |
| `connection_id` | 目標 DB connection |
| `database_pattern` | `*` 或指定 database |
| `table_pattern` | `*` 或指定 table |

查詢校驗時會彙總使用者 direct rules 與其有效 auth group rules。`deny` 永遠優先於 `allow`，因此可用 `allow a1.*.*` 搭配 `deny a1.secret_db.*` 表達測試環境的反向授權。

### SQL Export

SQL Export 有普通導出與敏感導出兩種語義，使用同一個 `sql_export` ticket type，並用 `contains_sensitive` 區分：

| 欄位 | 語義 |
|---|---|
| `contains_sensitive = false` 或 `null` | 普通數據導出 |
| `contains_sensitive = true` | 敏感數據導出 |

敏感導出永遠需要審批。普通導出是否需要審批，由 Settings 的 `require_non_sensitive_export_review` 控制；關閉時，普通導出會自動成為可下載狀態，但仍建立一張 export ticket 作為稽核紀錄。

```text
pending_review
  -> approved (export ready)
  -> rejected
  -> withdrawn
```

### Sensitive Query Access

```text
pending_review
  -> approved (scope 生效直到 approved_until)
  -> rejected
  -> withdrawn
  -> revoked
```

## MySQL Rollback

DML ticket execution 成功後，平台可依 Settings 嘗試產生 MySQL rollback SQL。

重點：

- 只支援 MySQL DML
- DDL、Redis、PostgreSQL 目前不產生 rollback SQL
- rollback generation 失敗不會阻塞原 ticket execution
- 沒有改到任何資料的語句（影響 0 列）不產生 rollback SQL，狀態為 `no_changes`（畫面顯示「沒有資料變動」），不是失敗
- Ticket Detail 與 `/progress` 只帶每句 rollback 的狀態、語句數與大小，不讀取 rollback SQL 本文（單句可達數 MB，整張工單可達數 GB）
- Ticket Detail 右上角 `Rollback` 列出已產生 rollback 的語句與大小；按「顯示回滾 SQL」才讀取那一句（`GET /tickets/{id}/rollbacks/{rollbackID}/sql`），超過 256 KB 只顯示開頭並標示完整大小
- 使用者可以選全部或部分語句建立新的 DML ticket；所選 rollback SQL 合計超過 15 MB（`tickets.sql_content` 為 MEDIUMTEXT）時回 `422 rollback_ticket_too_large`，需分成多張回滾工單。合計超過上限時畫面預設不勾選任何語句
- 新 rollback ticket 仍會重新走 Workflow Rules、通知與 audit log

Rollback records 會出現在 Ticket Detail 的 Statement Results。可見狀態包含 `Unavailable`、`Generating`、`Generated`、`Generation Failed`、`Ticket Created`。

## 通知規則

目前 Ticket 通知同時會走站內通知與 Lark；是否派送給自己，依事件策略決定。

SQL Export 通知會補充工單類型語義，讓收件人能分辨普通數據導出與敏感數據導出。

### 提交與收回

- 提交人送出工單後：
  - 不通知提交人自己
  - 通知對應審批人
- 提交人收回工單後：
  - 通知對應審批人

### 審批階段

- 審批人拒絕後：
  - 通知提交人
- 審批人同意後：
  - `ddl` / `dml` / `redis`：通知執行人
  - `sql_export` / `sensitive_query_access` / `query_access`：通知提交人

### 執行階段

- 執行人於 `approved` / `pending_execution` 階段拒絕後：
  - 通知提交人
- 執行成功後：
  - 通知提交人
- 執行失敗後：
  - 通知提交人
  - 額外通知執行人

### 邊界規則

- 若提交人與執行人是同一人：
  - 仍需符合上述通知規則
  - 例如執行成功時，提交人本人仍應收到成功通知

### Lark 互動卡片狀態同步

Lark app 成功送出互動卡片後，平台會保存該 message ID，並在工單狀態提交後非同步更新原卡片。卡片更新失敗不會回滾或改變審批、執行等業務交易。

- Review 卡只呈現審批階段：待審核、已審批、已拒絕或已收回。
- Execution 卡只呈現執行階段：待執行、執行中、執行成功、執行失敗、已停止或已拒絕。
- Reviewer 與 executor 的收件者解析規則不變。
- 同時具備 reviewer 與 executor 身分者仍會收到兩張卡，兩張卡依各自階段獨立更新。
- 一個階段有多位收件者時，該階段的所有既有卡片都會同步，不只更新實際點擊者的卡片。
- 只有此功能上線後成功投遞並取得 message ID 的卡片可主動同步；上線前的既有卡片不具備可回填的 message ID。

#### 有執行計畫的 DDL 工單

MySQL DDL 工單的 Execution 卡會隨執行計畫與執行進度更新，卡片上只提供按鈕型操作；選擇執行方式與調整參數仍在平台進行。

- **待執行**：摘要卡只用一句話說明計畫的狀態與下一步，不列出語句；計畫全部確認且全為原生時不加任何文字。「查看詳情」的卡片只顯示一份 SQL：原本的 SQL 區塊改為「SQL 與執行計畫」，逐句列出並標上該句的執行方式；尚未確認的語句以紅字標示第幾句、方式與狀態，並附原因，已確認的語句只顯示方式。每一句的標題列同時列出目標表在計畫產生時的大小與估計列數（例如「第 2 句｜gh-ost｜t_order：12.3 GB，約 17,793,146 列」），沒有記錄時不顯示。計畫全部確認才有 `Execute`；有語句等待確認時改為「確認計畫」（`ticket_plan_confirm`，只確認方式，外部工具在輪到該句執行時才跑 Dry-run）；有語句需要人工選擇方式時不提供執行，說明需到平台處理。
- **執行中／失敗**：卡片顯示「已完成 N／M 句」，只列出執行中、失敗或已停止的語句（最多 8 句）；外部工具執行中顯示進度、階段、預計剩餘時間與節流原因，並提供「暫停」「恢復」「取消」（`ticket_stmt_pause`／`_resume`／`_cancel`，取消會先跳出確認）與「重新整理」（`ticket_refresh`）。原生語句因等鎖逾時失敗且未達重試上限時提供「重試」（`ticket_stmt_retry_lock_wait`）；外部工具的語句因 Dry-run 失敗而停下時提供「重試 #N」（`ticket_stmt_retry`），以目前的方式重新跑 Dry-run，通過後執行並接續剩下的語句，要換方式仍需到平台；等鎖逾時的重試會先確認按的人有權重試（沒有權限的人不會觸發對目標庫的檢查），再做執行前檢查：只有確認沒有 MDL 持有者與長交易時才在卡片上重試；有鎖，或檢查沒有完成（逾時、連不上目標庫）時都不重試，並提示到平台處理（平台會顯示檢查結果，也可以選擇仍要重試）。PostgreSQL 沒有執行前檢查，直接重試。
- **查詢權限工單**：`query_access` 與 `sensitive_query_access` 的卡片（摘要卡與詳情卡，含之後的更新與重發）顯示申請說明，未填寫時標示「（未填寫）」，讓審批人在卡片上就能判斷；`sensitive_query_access` 另外列出查詢命中的敏感欄位（`資料庫.表.欄位`，只有名稱、不含資料）與申請的存取期限，最多 20 個，超過的以數量表示並導向平台。
- **卡片大小**：Lark 卡片內容上限約 30KB。詳情卡的 SQL 最多顯示 3,000 字、說明 1,000 字，有執行計畫時逐句顯示的 SQL 改以位元組計算（Lark 的上限是位元組，中文註解一個字佔 3 個位元組）：合計 12KB、單句最多 2,000 字，放不下的語句以數量表示並導向平台；執行中或失敗的語句最多列 8 句、每句 SQL 80 字。所以語句再多也不會超過上限。
- **更新時機**：計畫被確認或修改、執行時的 Dry-run 開始與結束、工單狀態改變時更新；外部工具執行期間每 30 秒檢查一次，只有狀態、階段、節流原因或進度跨過 5% 時才更新卡片。服務重啟後，執行中的工具不會再定時更新卡片，直到工單狀態改變或有人按「重新整理」。
- **按鈕的值只是引用**：卡片回傳的工單、語句與 run version 都會在伺服器端重新查詢與檢查權限；過期的 run version 會被拒絕並提示重新整理。
- **超過 14 天的卡片**：Lark 不允許更新 14 天前送出的訊息。卡片送出超過 13 天且工單仍待審批、待執行、執行中或失敗時，改為對該收件者重新發送一張顯示最新狀態的卡片，之後更新新卡片；工單已結束則不再重發。重發前先把舊卡片的紀錄標為已取代，新卡片送達後才寫回新的訊息；送出期間的同步（例如工具執行中每 30 秒的進度更新）與送出失敗（未綁 Lark、bot 被封）都不會再重發。

## Ticket Detail

Ticket Detail 頁會展示：

- 工單基本資訊與審批流程
- DB connection / database
- submitter / reviewer / executor
- SQL 或 Redis command 內容
- statement-level review results
- execution statement results
- activity timeline 與操作紀錄
- scope / export request / sensitive access details（依類型顯示）
- query access scope / duration / revoke 狀態（依類型顯示）

Review results 應以 statement 粒度呈現，而不是只顯示一個整體結論。

## Review Results

review result 是多 statement 工單的重要輸出。使用場景：

- 建單前檢測
- 工單詳情重看每一句的審核結果
- DBA / Reviewer 對照哪些語句被拒絕

重要欄位：

| 欄位 | 說明 |
|---|---|
| `seq` | 第幾句 statement |
| `sql_stmt` | 原始 statement |
| `scan_rows` | 掃描 / 影響行數 |
| `status` | 審核狀態 |
| `message` | 錯誤或說明 |

對 DDL 工單，validation 還可能包含 shadow validation 結果。

## MySQL DDL Shadow Validation

MySQL DDL review 目前會額外做 shadow validation，目的不是替代正式執行，而是盡量提前抓出：

- 目標 database / table 不存在
- 重複名稱
- statement 在複製出的結構環境中無法執行

目前範圍：

- 以 MySQL 為主
- 聚焦 database / table 等常見 DDL
- 不處理 stored procedure、trigger、event 等複雜物件

Database 的決定方式：

- SQL 未指定 database 的 table，屬於工單選擇的 database。
- SQL 指定 database 的 table（包含 `LIKE` 來源表與 FK referenced table），以 SQL 寫的 database 為準。一張工單可以在 SQL 中指定多個 database，每個來源 database 各自對應一個 shadow database，不同 database 的同名 table 不會互相衝突。
- 被引用的 table 只複製空結構，不複製資料。
- 若複製 shadow 結構失敗，同一次 review 最多重試到總共 2 次，之後的 statement 直接沿用該錯誤。

MySQL DML 工單不使用 shadow，而是以工單選擇的 database 為預設 database，在目標端執行 `EXPLAIN`；SQL 指定的 database 照常解析。

完整的情境、實際 SQL 與預期結果見 [SQL Review 資料庫解析測試矩陣](sql-review-database-resolution-test-matrix.md)。

若平台 validation database 權限未配置，review result 會回報 shadow validation unavailable，而不是直接把底層錯誤細節暴露到前端。

## PostgreSQL 工單支援的語句

PostgreSQL 的語句分類採明確清單（`sqlparse.classifyPostgresStatement`），清單以外一律拒絕；新增的語句類型要先加進清單才會被接受。PostgreSQL 工單沒有影子表驗證與 EXPLAIN 驗證，只做語法解析、工單類型檢查與靜態規則。

**DDL 工單接受：**

| 類別 | 語句 |
|---|---|
| 表 | `CREATE TABLE`（含 `PARTITION BY`、`PARTITION OF`、`UNLOGGED`）、`CREATE TABLE AS`、`ALTER TABLE`（加減欄位、改型別、預設值、約束含 `NOT VALID`／`VALIDATE`、`ATTACH`／`DETACH PARTITION`、RLS、`SET SCHEMA`、`OWNER TO`）、改名（表、欄位、約束）、`DROP TABLE`、`TRUNCATE` |
| 索引 | `CREATE [UNIQUE] INDEX [CONCURRENTLY]`（含 partial、expression、`USING gin` 等）、`ALTER INDEX`、`REINDEX [CONCURRENTLY]`、`DROP INDEX [CONCURRENTLY]` |
| 其他物件 | 序列、view、materialized view（含 `REFRESH ... [CONCURRENTLY]`）、type（enum、composite、range、domain，含 `ALTER TYPE ... ADD VALUE`）、function／procedure、trigger、policy、statistics、rule、extension、schema 的 `CREATE`／`ALTER`／`DROP` |
| 說明 | `COMMENT ON` |

**建庫與刪庫：** `CREATE DATABASE`、`DROP DATABASE` 與 MySQL 一樣可提 DDL 工單。工單執行時連著所選的資料庫，PostgreSQL 不能刪除目前連著的資料庫，所以刪除工單所選的資料庫在審查時就擋下（`pg_drop_database.connected_database`），請改選其他資料庫（例如 `postgres`）。其他連線連著目標庫時 `DROP DATABASE` 會失敗，未加 `WITH (FORCE)` 時審查提出 warning（`pg_drop_database.active_sessions`）；`WITH (FORCE)` 需 PostgreSQL 13 以上。工單帳號需為該資料庫的 owner 或超級使用者，否則執行時失敗。

**DML 工單接受：** `INSERT`（含 `ON CONFLICT`、`RETURNING`、`INSERT ... SELECT`）、`UPDATE`（含 `FROM`）、`DELETE`（含 `USING`）、`MERGE`，以及帶資料修改型 CTE 的語句（`WITH x AS (DELETE ... RETURNING *) SELECT ...` 依其中第一個修改型 CTE 歸類）。`dml_no_where` 也檢查 CTE（含巢狀）裡的 `UPDATE`／`DELETE`；`MERGE` 一定帶 `ON` 條件，不檢查。

**不接受，拒絕訊息會說明語句是什麼與下一步：**

| 語句 | 訊息的方向 |
|---|---|
| `GRANT`／`REVOKE`、`CREATE`／`ALTER`／`DROP ROLE`、預設權限 | 權限不由工單處理，請 DBA 執行 |
| 角色、資料庫、schema、tablespace、publication、subscription、foreign server 等的改名或改 owner | 由 DBA 在工單之外處理（改角色名稱會清掉它的 MD5 密碼）；表、欄位、索引、view、序列、type、function、trigger、policy 的改名與改 owner 照常接受 |
| 含 `GRANT` 元素的 `CREATE SCHEMA` | 會改權限；不帶 `GRANT` 建 schema，權限請 DBA 處理 |
| `VACUUM`、`ANALYZE`、`CLUSTER` | 維護指令，請 DBA 在 SQL Editor 管理模式執行；重建索引改用 `REINDEX` |
| `DO`、`CALL` | 程序化程式碼無法逐句審查，改寫成一般 SQL |
| `COPY` | 工單無法提供資料流，改用 `INSERT` 或請 DBA 匯入 |
| `SET`、`BEGIN`／`COMMIT`／`ROLLBACK`、`LOCK TABLE` | 由平台管理；DML 工單可選整單交易模式 |
| `ALTER DATABASE`（設定、改名、改 owner）、`ALTER SYSTEM`、tablespace | 由 DBA 在工單之外處理 |
| DML 工單裡的 `SELECT`（例如 `SELECT setval(...)`） | 改用 DDL 工單的 `ALTER SEQUENCE ... RESTART WITH n` |
| DDL 寫在 DML 工單、DML 寫在 DDL 工單 | 改提對應類型的工單 |

**審查結果的表欄位：** 只在語句的對象是表時顯示表名與其列數、大小（建表、`ALTER TABLE`、表或欄位改名、`DROP TABLE`、`TRUNCATE`、`CREATE INDEX ... ON`、`REINDEX TABLE`、建 trigger／policy、DML）。對索引操作的語句（`REINDEX INDEX`、`DROP INDEX`、`ALTER INDEX`）SQL 裡沒有表名，審查會以 readonly 帳號到目標庫的 `pg_index` 查出所屬的表（最多等 3 秒，同名索引存在於多個 schema 而無法判斷、或索引尚不存在時不顯示）。view、序列、materialized view、function 與 `COMMENT ON` 不顯示表。

**執行：** DDL 工單逐句執行、不包交易，所以 `CONCURRENTLY` 系列（建索引、刪索引、`REINDEX`、`REFRESH MATERIALIZED VIEW`、`DETACH PARTITION`）可以執行，同一張工單也可以有多句。`CREATE INDEX CONCURRENTLY` 失敗會留下 `INVALID` 的索引，需以 `DROP INDEX` 或 `REINDEX CONCURRENTLY` 處理。

**等鎖上限：** 執行 DDL 前在該連線設定 `lock_timeout`，秒數沿用 Settings 的「DDL 原生等鎖秒數」。拿不到鎖時語句在上限後放棄（SQLSTATE `55P03`），標為 `lock_wait_timeout`；PostgreSQL 的 DDL 有交易保護，逾時代表沒有任何改動，可用既有的「重試（n/3）」重跑，審批後自動執行也會自動重試。帶 `CONCURRENTLY` 的語句（建索引、刪索引、`REINDEX`、`REFRESH MATERIALIZED VIEW`、`DETACH PARTITION`）不設上限：它們不擋別人、需要等其他交易結束，套用上限會在有長交易時逾時並留下 `INVALID` 的索引。

**INVALID 索引提示：** `CREATE INDEX CONCURRENTLY` 失敗後，平台查詢該表上 `indisvalid = false` 的索引，在語句的錯誤訊息後附上索引名稱與處理方式（提 DDL 工單 `DROP INDEX CONCURRENTLY` 後重建，或 `REINDEX INDEX CONCURRENTLY`）。

**審查提醒（規則 `pg_blocking_ddl`，預設 warning）：** 對既有的表會整段擋住讀寫的寫法給出替代做法：`CREATE INDEX` 未加 `CONCURRENTLY`、`REINDEX`／`REFRESH MATERIALIZED VIEW` 未加 `CONCURRENTLY`、`ALTER COLUMN TYPE`、`SET NOT NULL`、新增外鍵或 CHECK 約束未加 `NOT VALID`。同一張工單前面新建的表不提醒。

**已知限制：** PostgreSQL 沒有影子表驗證，語句引用不存在的表或欄位要到執行時才會失敗；DML 沒有 EXPLAIN 掃描列數的檢查，也沒有回滾語句。

測試：`sqlparse`、`sqlpolicy`、`sqlreview` 的單元測試鎖住分類清單、拒絕訊息與審查提醒；真實提交測試的 P 組（`make test-sql-review-e2e`）對 PostgreSQL 16 實際建單、執行並核對資料庫，並以真實的鎖驗證等鎖上限、`CONCURRENTLY` 不受上限影響與 INVALID 索引提示。

## Ticket Number

Ticket number 不使用單純 auto increment 流水號，而改成較不易碰撞、也較不易被猜測的格式。

目前策略是：

- 時間戳
- 加上隨機 6 位尾碼

## Export Download

匯出下載目前是透過 `GET /api/exports/{id}/download` 完成，並帶有：

- authenticated access，限 requester、approver 或 `sql_editor.export_review`
- 過期時間
- 每個使用者每分鐘最多 5 次下載限制
- 每個 DB 連線同時最多 2 個匯出在執行（每個平台實例各自計算）；超過時回 `429` 並說明稍後再下載，不排隊。匯出與 SQL Editor 共用查詢連線池，這個上限把連線留給互動查詢
- 結果邊讀邊寫入回應，不整份放進記憶體，沒有筆數上限；時間上限仍是平台設定的 SQL 匯出逾時（平台端、MySQL 端、PostgreSQL 端三個值，從開始到最後一列）
- 查詢在送出任何內容前失敗時：資料庫拒絕這句 SQL（核准後表或欄位被刪、權限被收回）回 `422` 並帶出資料庫的錯誤訊息；超過匯出逾時回 `408`；匯出的 DB 連線已被刪除回 `404`；其餘回 `500`。已經開始送出後才失敗（逾時、資料庫連線中斷）時直接切斷連線，瀏覽器會得到下載失敗而不是一個不完整的檔案，activity 記錄 `interrupted` 與已送出的列數
- 每次下載成功與失敗原因都會寫入 ticket activity；`downloaded_at` 在整份送完後才寫入

## 範例

### Review SQL

```json
{
  "sql_content": "ALTER TABLE orders ADD COLUMN archived_at DATETIME NULL;",
  "ticket_type": "ddl",
  "db_connection_id": 3,
  "database_name": "order_db"
}
```

### Create Ticket

```json
{
  "title": "Add archived_at to orders",
  "description": "Needed by retention workflow",
  "sql_content": "ALTER TABLE orders ADD COLUMN archived_at DATETIME NULL;",
  "ticket_type": "ddl",
  "db_connection_id": 3,
  "database_name": "order_db"
}
```

## 相關文件

- [How to 建立與執行 Tickets](../how-to/create-and-execute-tickets.md)
- [MySQL Rollback](mysql-rollback.md)
- [How to 設定與使用 MySQL Rollback](../how-to/configure-and-use-mysql-rollback.md)
- [Workflow Rules](workflow-rules.md)
- [How to 設定 Workflow Rules](../how-to/configure-workflow-rules.md)
- [後端 API 與權限對照](backend-api-and-permissions.md)
- [SQL Editor](sql-editor.md)
- [DB Connections](db-connections.md)
