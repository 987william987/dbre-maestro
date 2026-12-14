# SQL 審查規則（MySQL）

一般工單與 Change Plan 共用同一套規則，架構見 [SQL 審查架構](../explanation/sql-review-architecture.md)。

規則在「SQL 審查規則」頁（`/sql-review-rules/mysql`）調整。每條規則屬於一種資料庫（migration `113` 的 `engine` 欄位）：MySQL 與 PostgreSQL 各有自己的分頁和設定，PostgreSQL 工單只讀 PostgreSQL 的規則，關掉一邊的規則不影響另一邊。PostgreSQL 目前有 `dml_no_where`（含 CTE 裡的 `UPDATE`／`DELETE`）與 `pg_blocking_ddl` 兩條；`ddl_no_comment`、`require_utf8mb4` 在 PostgreSQL 沒有對應的檢查，只屬於 MySQL。可調整的項目：開關、嚴重程度（error 會擋住送審；warning 只提示、仍可送審）與門檻。規則內容對應 Lark《數據庫開發規範》：規範中的「禁止」均指「原則禁止」，因此新規則多數預設 warning，例外可說明理由後送審。

SELECT 寫法（`SELECT *`、深分頁、JOIN 張數等）屬應用程式碼審查，不在平台規則範圍。

## 靜態規則（只看語法）

| 規則 | 預設 | 範圍 | 說明 |
|---|---|---|---|
| `dml_no_where` | error | UPDATE / DELETE | 必須帶 WHERE |
| `ddl_no_comment` | warning | CREATE TABLE | 表必須有 COMMENT |
| `require_utf8mb4` | warning | CREATE TABLE | 表字元集為 utf8mb4 |
| `require_innodb` | warning | CREATE TABLE | ENGINE=InnoDB |
| `require_primary_key` | error | CREATE TABLE | 必須有主鍵 |
| `prohibit_foreign_key` / `prohibit_trigger` / `prohibit_stored_function` / `prohibit_stored_procedure` / `prohibit_event` / `prohibit_view` | warning | — | 原則禁用的物件 |
| `prohibit_reserved_column_name` | warning（預設關閉） | CREATE TABLE | 欄位名不得為保留字 |
| `prohibit_ddl_algorithm_lock` | error | ALTER TABLE | 不得指定 `ALGORITHM` / `LOCK`；執行方式由 DBA 依平台判斷選擇 |
| `alter_add_not_null_without_default` | warning | ALTER ADD COLUMN | NOT NULL 卻無 DEFAULT：既有資料被填入隱含預設值（0／空字串），舊版程式未帶該欄位的 INSERT 會 ERROR 1364；日期型別 ALTER 直接失敗 |
| `require_standard_columns` | warning | CREATE TABLE | 必須有 `id`、`db_created_at`、`db_updated_at`、`is_deleted`（`CREATE TABLE ... LIKE` 除外） |
| `require_bigint_unsigned_primary_key` | warning | CREATE TABLE | 主鍵（複合主鍵看第一欄）須為 BIGINT UNSIGNED AUTO_INCREMENT；業務自行產生的遞增 ID（如 Snowflake）說明後送審 |
| `require_column_comment` | warning | CREATE / ALTER 欄位 | 每個欄位都要有 COMMENT |
| `require_column_not_null` | warning | CREATE / ALTER 欄位 | 欄位應 NOT NULL（主鍵與 generated column 除外） |
| `prohibit_blob_type` / `prohibit_float_double_type` / `prohibit_enum_type` / `prohibit_timestamp_type` | warning | CREATE / ALTER 欄位 | 禁用型別；TEXT 不受 BLOB 規則影響 |
| `prohibit_utf8mb3` | error | 表、欄位、資料庫 | 禁用 utf8（utf8mb3），含 `CONVERT TO CHARACTER SET utf8` |
| `require_table_collation` | warning | CREATE TABLE | 表層級宣告 `COLLATE utf8mb4_0900_ai_ci` |
| `prohibit_column_charset` | warning | CREATE / ALTER 欄位 | 欄位原則上不另外指定 charset / collate（特殊需求如 `utf8mb4_bin` 說明理由送審） |
| `naming_lowercase_snake_case` | warning | 表名、欄位名 | 全小寫加底線 |
| `naming_index_prefix` | warning | 新增索引 | 一般索引 `idx_`、唯一索引 `uk_`；未命名索引也提示 |
| `prohibit_reserved_table_name` | warning | CREATE / RENAME TABLE | 表名不得為保留字 |

## EXPLAIN 規則（DML 工單，於目標庫唯讀連線 EXPLAIN）

| 規則 | 預設 | 說明 |
|---|---|---|
| `full_table_scan` | error | EXPLAIN `type` 為 `ALL` 或 `index`（規範 3.2）。MySQL 8 對沒有可用索引、或範圍條件選擇性太低而被 optimizer 放棄索引的 UPDATE／DELETE，會顯示 `type=index, key=PRIMARY`（沿主鍵掃全表），同樣視為全表掃描 |
| `high_row_count` | warning（門檻 10000） | EXPLAIN 預估掃描列數超過門檻 |

Change Plan 中依賴本計畫 DDL 的 DML，預覽時無法以真實表 EXPLAIN，這兩條規則延到執行前 gate 以真實表重審，見 [SQL 審查架構](../explanation/sql-review-architecture.md)。

## Shadow 規則（DDL 工單，於 shadow 表執行時判斷）

| 規則 | 預設 | 門檻 | 說明 |
|---|---|---|---|
| `ddl_table_rebuild` | warning | 5,000,000 列 | 判斷 MySQL 實際會用的演算法：INSTANT 只附註；INPLACE 與 COPY 一律提示（含是否重建表；列數顯示在審查結果的「資料表列數」欄，訊息不再重複）；COPY（擋寫入）一律建議、INPLACE 於表列數超過門檻（或無法取得列數）時建議改用 gh-ost / pt-osc。列數優先用 metadata 快照；沒有快照時以唯讀連線讀 `information_schema.TABLES` 的估計值（`TABLE_ROWS`、`DATA_LENGTH + INDEX_LENGTH`），同時填入工單與 Change Plan 預覽的「資料表列數／大小」欄 |
| `pg_blocking_ddl` | warning | — | 只適用 PostgreSQL（migration `112`；`113` 起只出現在 PostgreSQL 分頁）。對既有的表會整段擋住讀寫的 DDL 寫法提出替代做法：`CREATE INDEX` 未加 `CONCURRENTLY`（`.create_index`）、`REINDEX` 未加 `CONCURRENTLY`（`.reindex`）、`REFRESH MATERIALIZED VIEW` 未加 `CONCURRENTLY`（`.refresh_matview`）、`ALTER COLUMN TYPE`（`.alter_column_type`）、`SET NOT NULL`（`.set_not_null`）、新增外鍵或 CHECK 約束未加 `NOT VALID`（`.add_constraint`）。只看語句寫法、不看表的大小；同一張工單前面新建的表不提醒；不帶 `USING INDEX` 的 `ADD PRIMARY KEY`／`ADD UNIQUE`（`.add_unique_index`，建議先 `CREATE UNIQUE INDEX CONCURRENTLY` 再 `USING INDEX` 掛上）。`CREATE TABLE IF NOT EXISTS` 不算本單新建的表（表可能已存在）。 |
| `max_index_count` | warning | 6 | 執行後次要索引數超過門檻 |
| `max_composite_index_columns` | warning | 5 | 新增的複合索引欄位數超過門檻 |
| `prohibit_redundant_index` | warning | — | 新增索引與既有索引重複，或一方是另一方的最左前綴 |
| `max_text_index_prefix_length` | warning | 20 | 新增索引對 TEXT/BLOB 欄位的前綴長度超過門檻 |

索引規則比對 DDL 執行前後的 shadow 表索引，只檢查本次新增的索引，既有問題不重複報。

### 演算法判斷方式

在 shadow 空表上依序以 `ALGORITHM=INSTANT` → `INPLACE, LOCK=NONE` → `INPLACE, LOCK=SHARED` → `COPY` 執行（忽略使用者自帶的 ALGORITHM/LOCK）。MySQL 對不支援的演算法立即以 1845/1846 拒絕，第一個成功的即為未指定演算法時 MySQL 會選的方式。是否重建表以 InnoDB `TABLE_ID` 是否改變判斷，**平台資料庫帳號需 `PROCESS` 權限**；缺權限時只標示「無法判斷是否重建表」（訊息不提示權限，由 DBA 確認平台帳號已授權），COPY 判斷不受影響。

- 表列數取自 metadata 物件快照，無快照時讀目標的 `information_schema.TABLES`。
- shadow 空表的 INSTANT 次數為 0；若物件快照顯示目標表 `instant_row_versions` 已達 64，ADD/DROP COLUMN 視為重建。
- 演算法以平台 MySQL 版本判斷；與目標版本不同時，審查訊息會附註。
- 工單不接受 `CREATE INDEX`／`DROP INDEX` 語句；提交時會被拒絕，訊息提示改寫成 `ALTER TABLE <表> ADD INDEX ...`／`DROP INDEX ...`，這樣才能探測執行方式並在需要時交給 gh-ost／pt-osc。
- `ddl_table_rebuild` 規則關閉時不做探測：DDL 工單的每一句 ALTER 都需要人工選擇執行方式，執行計畫的原因會標示規則已關閉；SQL 審查規則頁在關閉這條規則時會提示此影響。
- ALTER 含 `MODIFY`／`CHANGE COLUMN` 或表層級字元集／排序規則變更（含 `CONVERT TO CHARACTER SET`）時，另比對 shadow 表變更前後的欄位定義，可能遺失或改變資料時在審查訊息附註「欄位變更可能遺失或改變現有資料：欄位名」（`ddl_column_change.unsafe`）；屬於安全放寬時不顯示訊息，只在該句探測結果的參數記下 `column_change: safe`，供執行計畫分辨「已檢查且安全」與「未檢查」。安全放寬只有：VARCHAR／VARBINARY 加長、整數同號放大、DECIMAL 整數位與小數位都不減少、NOT NULL 改 NULL、TEXT／BLOB 族群放大、只改預設值／註解／欄位名稱；其餘（NULL 改 NOT NULL、縮短、有號無號互換、ENUM／SET 變更、時間精度變更、換字元集或排序規則、跨型別）一律視為可能改變資料。這是附註，不影響審查狀態；執行計畫的建議方式會讀取它（可能改變資料的變更不交給 gh-ost／pt-osc）。
- 判斷結果寫在 shadow 執行階段的審查訊息（如「執行方式：INSTANT」），DBA 執行時可依提示選擇 gh-ost / pt-osc。
- Change Plan 的 DDL 在 prospective workspace 套用同一套 shadow 規則（演算法判斷與索引規則），結果帶入子工單審查結果。

## 審查訊息與多語系

每條審查結果除了訊息文字（`message`），還有結構化的 `issues`（`level`、`code`、`params`、`text`），存在 `ticket_review_results.issues`（migration 106）。前端依 `code` 與 `params` 用目前介面語系組成訊息（`frontend/src/shared/review/reviewIssues.ts`，翻譯在 `frontend/src/shared/i18n/resources/*.ts` 的 `reviewIssues`）；`text` 是後端的繁中原文，給 API 錯誤訊息、通知與沒有翻譯時使用。

- 規則結果一律帶 `code`；系統與 MySQL 錯誤沒有 `code`，照原文顯示
- 新增或修改規則訊息時，同步更新三個語系的 `reviewIssues` 翻譯（zh-TW 與後端原文一致）；`make test-sql-review-e2e` 的 E1 會檢查出現過的代碼在 en、zh-TW、zh-CN 是否都有翻譯
- migration 106 之前建立的審查結果沒有 `issues`，照舊顯示 `message`
