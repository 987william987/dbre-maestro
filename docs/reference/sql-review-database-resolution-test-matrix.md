# SQL Review 資料庫解析測試矩陣

本文件記錄 MySQL SQL Review 如何決定每張 table 屬於哪個 database，以及驗證這些規則的完整測試矩陣：實際測試的 SQL、檢測流程與預期結果。修改 shadow validation、DDL／DML 改寫或 Change Plan 分析時，必須同步更新本表與對應測試。

## 規則

| 路徑 | 未指定 database 的 table | 指定其他 database 的 table |
|---|---|---|
| 普通工單 DDL | 屬於工單選擇的 database | 允許。以 SQL 寫的 database 為準，每個來源 database 各自對應一個 shadow database |
| 普通工單 DML | 屬於工單選擇的 database | 允許。直接在目標端 `EXPLAIN`，MySQL 依 SQL 寫的 database 解析 |
| Change Plan（每個 SQL block） | 屬於 block 的 database | 阻擋，reason `cross_database_dependency_unsupported`。跨 database 的變更須拆成各自 database 的 block |

「指定其他 database」包含：DDL 的目標 table、`CREATE TABLE ... LIKE` 的來源 table、FK referenced table，以及 DML 讀寫的任何 table。被引用的 table 會在 shadow 中複製空結構（不含資料），且引用會改寫成指向該 table 所屬 database 的 shadow。

## 檢測流程

### 普通工單 DDL（shadow validation）

正式入口為 `runMySQLDDLShadowValidation`（`backend/internal/handler/ticket_review.go`）：

1. `mysqlDDLShadowCloneTablesForValidStatements`：對目標端執行一次批次 `information_schema` 查詢，檢查每條 statement 要求「必須存在／必須不存在」的 table，並算出需要複製的 table 清單（已確認不存在的選擇性 table 不複製）。
2. `prepareMySQLShadowValidation`：第一條 table DDL 時呼叫 `cloneMySQLDatabaseTablesToShadow`（`separateDatabases=true`）。
   - 為工單選擇的 database 建立 shadow database。
   - 由單一 goroutine 依序在目標端 `SHOW CREATE TABLE`。
   - 每張 table 依其來源 database 切到對應的 shadow database（第一次遇到時才建立），再 `CREATE TABLE`。
   - 複製期間連續使用同一條平台 shadow 連線，結束後立即關閉該連線。
   - 複製失敗時，同一次 review 最多嘗試 2 次，之後的 statement 沿用該錯誤。
3. `rewriteMySQLTableDDLForSession`：把目標 table 與被引用的 table 改寫成各自 database 的 shadow（未指定 database 的 table 用工單選擇的 database）。
4. 每條 statement 各自取一條新連線，以工單選擇的 database 對應的 shadow 為預設 database 執行改寫後的 DDL，用完即關閉。任何時刻一次 review 最多使用一條平台 shadow 連線。
5. 回應後在背景刪除本次建立的所有 shadow database。

### 普通工單 DML（目標端 EXPLAIN）

正式入口為 `runMySQLDMLExplainValidation`：以 `openTicketSQLDB` 開啟目標端連線，預設 database 為工單選擇的 database，對原始 SQL 執行 `sqlreview.CheckExplainWithStats`（`EXPLAIN <sql>`）。不使用 shadow，也不改寫 SQL。

### Change Plan（Hybrid Review）

1. `analyzeMySQLChangePlanReview` 依原始順序逐條分類：
   - DDL：若目標 table、`LIKE` 來源或 FK referenced table 指定了 block 以外的 database → `blocked`；否則 → `prospective`。
   - DML：收集讀寫的所有 table。任一 table 在 block 以外的 database → `blocked`；被前序 statement drop → `blocked`；被前序 DDL 變更 → `prospective`；其他 → `real`。
2. 任一 statement 為 `blocked` 時，Preview 回 422，附 reason code 與 block 位置，不做任何 shadow 工作。
3. `runMySQLProspectiveReview`：每個「連線 + database」建立一個 workspace（複製 block 用到的 table 到 shadow），`prospective` 的 DDL 以 `ApplyDDL` 套用，DML 以 `ValidateDML` 在 shadow 中 `EXPLAIN`。`real` 的 DML 結果為 `skipped`，改由真實資料庫 review。

## 測試資料

整合測試在 `make test-change-plan-integration` 啟動的臨時 MySQL 8.0 容器上建立：

```sql
CREATE DATABASE xdb_one;
CREATE DATABASE xdb_two;
CREATE TABLE xdb_one.t_account (id BIGINT PRIMARY KEY, eth_address VARCHAR(64) NOT NULL);
CREATE TABLE xdb_two.t_account (id BIGINT PRIMARY KEY, user_id BIGINT NOT NULL, KEY idx_user (user_id));
CREATE TABLE xdb_one.t_only (id BIGINT PRIMARY KEY);
CREATE TABLE xdb_two.t_extra (id BIGINT PRIMARY KEY);
```

兩個 database 都有 `t_account`，但定義不同（`eth_address` 只在 `xdb_one`，`user_id` 只在 `xdb_two`），用來確認同名 table 不會混用。shadow 端使用只對 `shadow\_%` 有權限的受限帳號 `maestro_shadow`，與正式環境的權限模型一致。

## 普通工單矩陣

工單選擇的 database 一律為 `xdb_one`。

| # | 情境 | 實際 SQL | 檢測流程 | 預期結果 |
|---|---|---|---|---|
| 1 | DDL，未指定 database | `ALTER TABLE t_only ADD COLUMN note INT` | DDL shadow validation | 通過。只建立 1 個 shadow database（`xdb_one` 的），`note` 欄位出現在該 shadow 的 `t_only` |
| 1 | DDL，未指定 database | `RENAME TABLE t_account TO t_account_bak` | DDL shadow validation | 通過 |
| 2 | DDL，指定多個 database | `RENAME TABLE xdb_two.t_extra TO xdb_two.t_extra_bak; ALTER TABLE xdb_two.t_account ADD COLUMN z INT` | DDL shadow validation | 通過。建立 2 個 shadow database，`z` 欄位出現在 `xdb_two` 的 shadow 的 `t_account` |
| 2 | DDL，同名 table 在兩個 database | `RENAME TABLE t_account TO t_account_bak; RENAME TABLE xdb_two.t_account TO xdb_two.t_account_bak` | DDL shadow validation | 兩條都通過，不會因 `t_account` 同名而撞名 |
| 2 | DDL，搬到另一個 database | `RENAME TABLE t_only TO xdb_two.t_only_moved` | DDL shadow validation | 通過 |
| 2 | DDL，跨 database 的名稱衝突 | 承上，再執行 `RENAME TABLE xdb_two.t_extra TO xdb_one.t_account_bak` | DDL shadow validation | 執行階段失敗，MySQL 錯誤 1050（`t_account_bak` 已由第 1 條建立於 `xdb_one` 的 shadow） |
| 3 | DDL，引用其他 database 的 table | `CREATE TABLE t_like_two LIKE xdb_two.t_account; CREATE TABLE t_child (aid BIGINT, FOREIGN KEY (aid) REFERENCES xdb_two.t_account(id))` | DDL shadow validation | 通過。`t_like_two` 有 `user_id`、沒有 `eth_address`，證明 `LIKE` 用的是 `xdb_two` 的定義 |
| 4 | DML，未指定 database | `UPDATE t_only SET id = id WHERE id = 1`、`DELETE FROM t_only WHERE id = 1` | 目標端 `EXPLAIN`，預設 database `xdb_one` | 通過 |
| 4 | DML，未指定 database（反向） | `INSERT INTO t_extra VALUES (1)` | 目標端 `EXPLAIN`，預設 database `xdb_one` | 失敗。`t_extra` 只存在於 `xdb_two`，證明未指定 database 時使用工單選擇的 database |
| 5 | DML，指定多個 database | `INSERT INTO xdb_two.t_extra VALUES (9)`、`DELETE FROM xdb_two.t_account WHERE id = 1` | 目標端 `EXPLAIN` | 通過 |
| 6 | DML，指定多個 database 且引用 table | `INSERT INTO xdb_two.t_extra SELECT id FROM t_only`、`UPDATE xdb_two.t_account a JOIN t_only o ON o.id = a.id SET a.user_id = o.id` | 目標端 `EXPLAIN` | 通過 |

`verifyCrossDatabaseTicketShadowValidation` 結束時確認 shadow database 全部刪除，且目標端的 `t_account`、`t_only`、`t_extra` 仍在原處（review 不會改動目標端）。

## Change Plan 矩陣

### 單一 SQL block

block database 一律為 `xdb_one`。

| # | 情境 | 實際 SQL | 分析結果 | 預期結果 |
|---|---|---|---|---|
| 1 | DDL，未指定 database | `ALTER TABLE t_only ADD COLUMN note INT` | `prospective` | shadow 驗證通過 |
| 1 | DDL，未指定 database | `CREATE TABLE t_copy LIKE t_account` | `prospective` | shadow 驗證通過 |
| 2 | DDL，指定其他 database | `ALTER TABLE xdb_two.t_extra ADD COLUMN x INT` | `blocked` | 阻擋，`cross_database_dependency_unsupported` |
| 3 | DDL，`LIKE` 其他 database | `CREATE TABLE t_copy LIKE xdb_two.t_account` | `blocked` | 阻擋，`cross_database_dependency_unsupported` |
| 3 | DDL，FK 引用其他 database | `CREATE TABLE t_child (aid BIGINT, FOREIGN KEY (aid) REFERENCES xdb_two.t_account(id))` | `blocked` | 阻擋，`cross_database_dependency_unsupported` |
| 4 | DML，未指定 database、未受前序 DDL 影響 | `UPDATE t_account SET eth_address = ''` | `real` | prospective 結果為 `skipped`，改由真實資料庫 review |
| 5 | DML，指定其他 database | `INSERT INTO xdb_two.t_extra VALUES (1)` | `blocked` | 阻擋，`cross_database_dependency_unsupported` |
| 6 | DML，引用其他 database | `INSERT INTO t_only SELECT id FROM xdb_two.t_extra` | `blocked` | 阻擋，`cross_database_dependency_unsupported` |
| 7 | DDL + DML | `ALTER TABLE t_only ADD COLUMN note INT; UPDATE t_only SET note = 1; CREATE TABLE t_copy LIKE t_account; UPDATE t_account SET eth_address = ''` | `prospective`、`prospective`、`prospective`、`real` | 4 條都有結果。第 2 條在 shadow 驗證通過（`note` 只存在於套用第 1 條後的 shadow），第 4 條為 `skipped` |

### 多個 SQL block

| # | 情境 | 實際 SQL | 分析結果 | 預期結果 |
|---|---|---|---|---|
| 1、4、7 | 兩個 block 修改各自的同名 table | block `xdb_one`：`ALTER TABLE t_account ADD COLUMN a1 INT; UPDATE t_account SET a1 = 1`<br>block `xdb_two`：`ALTER TABLE t_account ADD COLUMN a2 INT; UPDATE t_account SET a2 = 2` | 4 條皆 `prospective` | 4 條都驗證通過，兩個 block 的 `t_account` 互不干擾 |
| 7（反向） | block 之間的變更隔離 | block `xdb_one`：`ALTER TABLE t_account ADD COLUMN a1 INT`<br>block `xdb_two`：`ALTER TABLE t_account ADD COLUMN a2 INT; UPDATE t_account SET a1 = 1` | 3 條皆 `prospective` | 失敗，錯誤指出 `a1` 不存在：`xdb_two` 的 block 看不到 `xdb_one` 的變更 |
| 5、6 | DML 指定另一個 block 的 database | block `xdb_one`：`ALTER TABLE t_account ADD COLUMN a1 INT`<br>block `xdb_two`：`UPDATE xdb_one.t_account SET a1 = 1` | `prospective`、`blocked` | 阻擋，`cross_database_dependency_unsupported` |

`verifyReviewDatabaseMatrixAgainstMySQL` 結束時確認所有 shadow database（含普通工單與 Change Plan 的）都已刪除。

## 連線池上限與多人同時審查

平台 shadow 連線池（`DB_POOL_SHADOW_META_MAX_OPEN`）由所有使用者共用。一次 review 若在持有連線時又等待另一條，會在連線用完時卡住，並連帶阻塞其他人的 review。整合測試 `verifyShadowReviewUnderPoolLimit` 以 `SetMaxOpenConns` 模擬上限，每個情境 15 秒逾時（卡住即失敗）：

| 上限 | 情境 | 實際 SQL | 預期結果 |
|---|---|---|---|
| 1 | Change Plan 1 個 block（對照組） | block `xdb_one`：`ALTER TABLE t_account ADD COLUMN a1 INT` | 通過 |
| 1 | Change Plan 2 個 block | 上述 block，加上 block `xdb_two`：`ALTER TABLE t_account ADD COLUMN a2 INT` | 通過 |
| 1 | Change Plan 3 個 block | 上述 2 個 block，加上 block `xdb_three`：`ALTER TABLE t_account ADD COLUMN a3 INT` | 通過 |
| 1 | 工單 table DDL 加資料庫層級 DDL | `ALTER TABLE t_only ADD COLUMN note INT; CREATE DATABASE xdb_created_by_ticket` | 通過 |
| 2 | Change Plan 2 個 block | 同上 | 通過 |
| 2 | Change Plan 3 個 block | 同上 | 通過 |
| 2 | 工單 table DDL 加資料庫層級 DDL | 同上 | 通過 |
| 1 | 6 個 review 同時進行 | 3 個 3-block Change Plan 與 3 張上述工單並行 | 全部通過 |
| 2 | 6 個 review 同時進行 | 同上 | 全部通過 |

修正前（review 全程持有同一條連線），上限 1 的 2-block Change Plan 與工單、上限 2 的 3-block Change Plan 都會卡住直到逾時；同時進行的 review 也曾因同一毫秒產生相同 shadow database 名稱而失敗（MySQL 錯誤 1007）。現在 shadow database 名稱的時間戳在程序內嚴格遞增。

相關單元測試：

| 測試 | 驗證內容 |
|---|---|
| `TestCloneMySQLDatabaseTablesToShadowUsesOneConnectionAndReleasesIt` | 複製期間只設定一次 `USE`／`foreign_key_checks`，複製結束時已關閉連線 |
| `TestShadowDropAllReleasesCloneConnectionBeforeRetrying` | 上限 1 時，複製失敗後的刪除會先釋放複製連線再重試，2 秒內完成；仍失敗時記錄 `drop shadow database failed` |
| `TestDropShadowDatabaseWarnsOnlyOnFailure` | 刪除失敗才記錄 warn，成功不誤報 |
| `TestGenerateShadowDatabaseNameIsUniqueUnderConcurrency` | 500 個並行產生的同一 database shadow 名稱互不重複，且符合 `shadow_<seed>_<13 位毫秒>` 格式 |

## 單元測試

單元測試不連資料庫，驗證改寫結果與分類規則，執行快速，適合在每次修改時跑。

### DDL 改寫（`TestRewriteMySQLTableDDLForSessionMapsEachSourceDatabase`）

工單選擇的 database 為 `app`，`app` 的 shadow 為 `shadow_app_1`，`other` 的 shadow 為 `shadow_other_1`。

| 實際 SQL | 改寫結果 |
|---|---|
| `RENAME TABLE t_account TO t_account_bak` | ``RENAME TABLE `shadow_app_1`.`t_account` TO `shadow_app_1`.`t_account_bak` `` |
| `RENAME TABLE other.t_account TO other.t_account_bak` | ``RENAME TABLE `shadow_other_1`.`t_account` TO `shadow_other_1`.`t_account_bak` `` |
| `RENAME TABLE app.t_order TO other.t_order` | ``RENAME TABLE `shadow_app_1`.`t_order` TO `shadow_other_1`.`t_order` `` |
| `DROP TABLE t_a, other.t_b` | ``DROP TABLE `shadow_app_1`.`t_a`, `shadow_other_1`.`t_b` `` |
| `CREATE TABLE app.tb1 LIKE other.tb2` | ``CREATE TABLE `shadow_app_1`.`tb1` LIKE `shadow_other_1`.`tb2` `` |
| `CREATE TABLE child (pid INT, FOREIGN KEY (pid) REFERENCES other.parent(id))` | ``CREATE TABLE `shadow_app_1`.`child` (`pid` INT,CONSTRAINT FOREIGN KEY (`pid`) REFERENCES `shadow_other_1`.`parent`(`id`))`` |
| `ALTER TABLE other.child ADD CONSTRAINT fk_p FOREIGN KEY (pid) REFERENCES parent(id)` | ``ALTER TABLE `shadow_other_1`.`child` ADD CONSTRAINT `fk_p` FOREIGN KEY (`pid`) REFERENCES `shadow_app_1`.`parent`(`id`)`` |

### DML 改寫（`TestRewriteMySQLDMLForSessionMapsEachSourceDatabase`）

Change Plan prospective DML 使用。block database 為 `app`。

| 實際 SQL | 改寫結果 |
|---|---|
| `INSERT INTO b.test SELECT id FROM c.tset` | ``INSERT INTO `shadow_b_1`.`test` SELECT `id` FROM `shadow_c_1`.`tset` `` |
| `UPDATE accounts SET active = 1` | ``UPDATE `shadow_app_1`.`accounts` SET `active`=1`` |
| `DELETE FROM b.test WHERE b.test.id = 1` | ``DELETE FROM `shadow_b_1`.`test` WHERE `shadow_b_1`.`test`.`id`=1`` |

### Change Plan 分類（`TestAnalyzeMySQLChangePlanReviewKeepsEachBlockInItsDatabase`）

| 情境 | block 與實際 SQL | 分類結果 |
|---|---|---|
| 單一 1 | `app`：`ALTER TABLE users ADD COLUMN note INT; RENAME TABLE users TO users_bak` | prospective, prospective |
| 單一 1 | `app`：`ALTER TABLE app.users ADD COLUMN note INT` | prospective |
| 單一 2 | `app`：`ALTER TABLE other.users ADD COLUMN note INT; RENAME TABLE users TO other.users; DROP TABLE orders, other.orders` | blocked, blocked, blocked |
| 單一 3 | `app`：`CREATE TABLE users_copy LIKE other.users; CREATE TABLE child (pid INT, FOREIGN KEY (pid) REFERENCES other.parent(id)); ALTER TABLE child ADD CONSTRAINT fk_p FOREIGN KEY (pid) REFERENCES other.parent(id); CREATE TABLE users_copy2 LIKE users` | blocked, blocked, blocked, prospective |
| 單一 4 | `app`：`UPDATE users SET active = 1; DELETE FROM orders WHERE id = 1` | real, real |
| 單一 5 | `app`：`INSERT INTO other.users VALUES (1); DELETE FROM other.orders WHERE id = 1` | blocked, blocked |
| 單一 6 | `app`：`INSERT INTO users SELECT * FROM other.users; UPDATE users JOIN other.orders o ON o.uid = users.id SET users.active = 1` | blocked, blocked |
| 單一 7 | `app`：`ALTER TABLE users ADD COLUMN note INT; UPDATE users SET note = 1; UPDATE orders SET id = id; ALTER TABLE other.orders ADD COLUMN x INT; INSERT INTO users SELECT * FROM other.users` | prospective, prospective, real, blocked, blocked |
| 多 1、4 | `app`：`ALTER TABLE users ADD COLUMN note INT`<br>`other`：`UPDATE users SET active = 1; ALTER TABLE users ADD COLUMN flag INT; UPDATE users SET flag = 1` | prospective, real, prospective, prospective |
| 多 2、3 | `app`：`ALTER TABLE users ADD COLUMN note INT`<br>`other`：`ALTER TABLE app.users ADD COLUMN flag INT; CREATE TABLE copy LIKE app.users` | prospective, blocked, blocked |
| 多 5、6 | `app`：`ALTER TABLE users ADD COLUMN note INT`<br>`other`：`UPDATE app.users SET note = 1; INSERT INTO users SELECT * FROM app.users` | prospective, blocked, blocked |
| 多 7 | `app`：`ALTER TABLE users ADD COLUMN note INT; UPDATE users SET note = 1`<br>`other`：`UPDATE users SET active = 1; ALTER TABLE users DROP COLUMN active; ALTER TABLE app.users ADD COLUMN x INT` | prospective, prospective, real, prospective, blocked |

「多 1、4」中，`other` 的第一條 `UPDATE users` 為 `real`：`app` 的 `ALTER TABLE users` 只影響 `app.users`，不影響 `other.users`。

### 其他相關單元測試

| 測試 | 驗證內容 |
|---|---|
| `TestCloneMySQLDatabaseTablesToShadowKeepsSourceDatabasesApart` | `app.t_account` 與 `other.t_account` 分別建立在各自的 shadow database，並在清理時刪除兩個 shadow |
| `TestPrepareMySQLShadowValidationLimitsCloneAttempts` | 3 條 statement、複製一直失敗時只嘗試 2 次，第 3 條沿用第 2 次的錯誤 |
| `TestMySQLDDLShadowCloneTablesSkipsOnlyKnownAbsentOptionalTables` | 已確認不存在的選擇性 table 不查 `SHOW CREATE TABLE`；database 不存在或名稱被 view 佔用時照舊查詢並回報錯誤 |

## 執行方式

```bash
# 單元測試
cd backend && go test ./internal/handler -run 'MapsEachSourceDatabase|KeepsEachBlockInItsDatabase|KeepsSourceDatabasesApart|LimitsCloneAttempts|SkipsOnlyKnownAbsentOptionalTables|UsesOneConnectionAndReleasesIt|ReleasesCloneConnectionBeforeRetrying|WarnsOnlyOnFailure|IsUniqueUnderConcurrency'

# 真實 MySQL 整合測試（需要 Docker；會啟動並自動刪除臨時容器）
make test-change-plan-integration
```

整合測試位於 `backend/internal/handler/change_plan_integration_test.go` 的 `verifyCrossDatabaseTicketShadowValidation`、`verifyReviewDatabaseMatrixAgainstMySQL`、`verifyShadowReviewUnderPoolLimit`，以及一般工單與 Change Plan 規則一致性的 `verifyChangePlanDDLSharesShadowRules`、`verifyTicketAndChangePlanReviewParity`，由 `TestChangePlanIntegration` 呼叫。整合測試的 shadow 帳號有 `PROCESS` 權限，與正式環境上線要求一致。

## 已知邊界

- 整合測試直接呼叫 review 的核心函式，不經過 HTTP handler、Change Plan Preview API 與 shadow readonly 連線池；shadow 複製、SQL 改寫、Change Plan 分類與 prospective 執行都是正式程式碼。
- 普通工單 DML 的整合測試以 root 帳號連線目標端，正式環境使用 readwrite credential；兩者的 `EXPLAIN` 解析行為相同。
- Change Plan 的 `real` DML 在本矩陣只驗證分類結果與 `skipped`，真實資料庫 review 由普通工單 DML 的 `EXPLAIN` 路徑涵蓋。
- 普通工單 DDL 的存在性檢查只比對目標端現況，不考慮同一張工單前面的 statement。例如前一條才建立的 table，後一條再引用時會被判定為不存在。
