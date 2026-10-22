# Data Archive（資料歸檔）規格

> 狀態：In progress；D1（2026-10-20）、D2–D6（2026-10-21）已完成；D7、D8 已併入 D3–D4 完成；D9 nonprod 驗收與瀏覽器 QA 尚未執行
> UI route：`/dba-tools/data-archive`
> 工具：Percona Toolkit `pt-archiver` 3.7.1（與 pt-osc 同一個已鎖定 checksum 的 tarball）

## 目標

讓 DBA 在平台上建立安全、可重跑的 MySQL／Aurora MySQL 資料歸檔任務，取代在跳板機手動執行 `pt-archiver` 腳本。任務可以一次性執行，也可以依 crontab 定時執行，並可限制每次執行的最長時間。

功能完全仰賴 pt-archiver 原生參數，平台只負責參數組裝、前置檢查、執行生命週期與紀錄，不自行實作資料搬移或節流邏輯。

支援三種模式：

| 模式 | 用途 | pt-archiver 核心參數 |
|---|---|---|
| `purge` | 刪除歷史資料 | `--purge --primary-key-only --bulk-delete` |
| `move_same_instance` | 搬到同一個 Connection 的另一張 table（可跨 database） | `--dest`（同 host）`--bulk-insert` |
| `move_cross_instance` | 搬到另一個 Connection 的 table | `--dest`（不同 host）`--bulk-insert` |

## 已確認決策

- 安全模型比照現有 DBA tool（Session Management、Table Schema Sync）：不進入 Ticket Workflow，靠專用權限、雙邊 DB Scope，以及建立或修改任務前必須通過 preview 取得的一次性 token。
- 權限 `data_archive.read`、`data_archive.execute`，預設授予 `dba` group；Admin 透過 `is_all_permissions` 自動擁有。可在既有頁面權限管理調整。
- 歸檔條件為自由輸入的 WHERE，平台以 TiDB AST 強制檢查，並以 AST 重新輸出的標準化條件保存與執行（檢查的就是執行的）。
- preview 以 `pt-archiver --dry-run` 取得實際會執行的 SQL，並在 reader 上 `EXPLAIN` 第一批 SELECT，顯示 key、type、預估列數。
- 只使用 pt-archiver 原生控制：`--sentinel`、`--run-time`。**不實作** replica lag 或 `Threads_running` watchdog。
- 一律 `--no-safe-auto-increment`：所有目標皆為 MySQL 8.0／Aurora MySQL 3，auto-increment 計數器已持久化，刪除最大 ID 不會造成重啟後 ID 重用。不支援 MySQL 5.7 以下。
- 搬移模式一律 `--bulk-insert`（pt-archiver 會強制同時使用 `--bulk-delete` 與 `--commit-each`，確保 insert 成功後才刪除 source）。dest 只在建立任務或更換 dest 時必須是空的，且同一張 dest 同時只能屬於一個任務。
- 節流預設值沿用既有 `spot_order` 腳本：`--limit 5000`、`--commit-each`、`--sleep-coef 0.1`。使用者可在範圍內調整。
- 排程支援標準 5 欄 crontab 與時區；可選「最長執行分鐘數」，對應 `--run-time`，時間到 pt-archiver 自行結束。
- 定時任務每次觸發前重驗權限、Scope、連線與表結構，任一不通過即跳過該次並記錄原因。
- 並行限制：同一張 source table 只能有一個非終態 run（重複觸發回 409）；同一台 MySQL instance（以 `@@server_uuid` 辨識，跨實例搬移同時鎖 source 與 dest）只能有一個 running run；全平台最多 2 個 running run。後兩項之後可放寬。
- preview token 有效 10 分鐘、只能使用一次。
- 第一版不發送通知；後續另規劃 DBA tool 全域通知渠道（見 `docs/TODOS.md`）。
- 功能旗標 `data_archive_enabled` 預設關閉；關閉時阻止建立任務、手動執行與排程觸發，不中斷已在執行的 run。

## 不在範圍內

- 歸檔到檔案或 S3（`--file`）：review 時發現 pt-archiver 寫檔強制套用 `:utf8` 編碼（原始碼約第 6987 行）會改壞二進位欄位、無法依時間切檔、匯出非增量，決定移除。已知坑點記錄於 `docs/TODOS.md`。
- PostgreSQL、Redis 及其他 engine（pt-archiver 只支援 MySQL）。
- MySQL 5.7 以下。
- 還原已歸檔資料。
- 依 foreign key 連帶歸檔子表。
- replica lag、`Threads_running` 或任何自建節流 watchdog。
- 自動建立 dest table 或自動 ALTER dest schema（可先用 Table Schema Sync 建表）。
- 接手已有資料的 archive table（dest 建立時必須為空）。
- 通知、多副本部署（與現有 DBA tool 相同，平台以單副本為前提）。

## 設計決策紀錄

### 為什麼不實作 watchdog

pt-archiver 3.7.1 沒有 `--max-load` 與 pause file；`--max-lag`／`--check-replica-lag` 依賴 binlog replication，無法量測 Aurora replica lag。**已知風險**：Aurora 上沒有自動 lag 保護，DBA 需以 `--limit`、`--txn-size`、`--sleep`／`--sleep-coef`、`--run-time` 與人工 Stop 控制負載。

### D1 實測結果：`--bulk-insert` 與二進位欄位（2026-10-20）

以 runtime image 內的 pt-archiver 3.7.1 對隔離 MySQL 8.0（`--local-infile=1`）實測，參數同規格（`--bulk-insert --charset utf8mb4 --commit-each`）：

| 欄位 | `--bulk-insert` | 逐列 INSERT（不加 `--bulk-insert`） |
|---|---|---|
| `VARCHAR` utf8mb4（中文、日文、emoji、tab、反斜線） | 逐位元組相同 | 逐位元組相同 |
| `BLOB`、`VARBINARY`、`BINARY`、`BIT` | **損壞**：被當成 Latin-1 再編碼為 UTF-8，例如 `0x80FF00` → `0xC280C3BF00` | 逐位元組相同 |

結論：搬移模式拒絕含二進位欄位的 source table。不改用逐列 INSERT 作為替代，因為逐列 INSERT 遇到重複 PK 會報錯，失去強制中斷後自動接續的能力。

### 指定 index 的規則（D2 發現、D4 實測，2026-10-21）

- `purge` 加上 `--primary-key-only` 時，source DSN 的 `i=<index>` 會被忽略，第一批 SELECT 仍為 `FORCE INDEX(PRIMARY) ... ORDER BY id`。D4 以真實 pt-archiver 驗證：改用 `--columns <PK 欄位 + index 欄位>` 取代 `--primary-key-only` 後，SELECT 改走 `FORCE INDEX(<index>)`，20,000 列中符合條件的 2,001 列全數刪除、其他列不動。runner 在每次執行前從即時 schema 組出這組欄位；index 已不存在則該次 run 失敗。
- `--bulk-delete` 以「本批第一列到最後一列的 index 範圍 + 使用者條件 + `LIMIT n`」刪除（原始碼約第 6788–6800 行），沒有 `ORDER BY`。index 非 unique 時，邊界上相同 key 的列可能落在範圍內卻沒被本批讀取。`purge` 只會刪到符合條件的列，沒有正確性問題；搬移模式則可能刪掉未被 insert 的列。因此**搬移模式只允許 PRIMARY 或 UNIQUE index**，非 unique 在 preview 回 `source_index_not_unique`；未指定 index 時 pt-archiver 預設使用 PRIMARY。

### 為什麼搬移模式使用 `--bulk-insert` 且不加 `--ignore`

- pt-archiver 每批先 commit dest（原始碼第 7427 行）再 commit source（第 7431 行）；`--bulk-insert` 另外強制使用 bulk delete，確保 insert 成功後才刪除 source。因此不會出現「dest 沒寫進去、source 已刪除」。
- `--bulk-insert` 以 `LOAD DATA LOCAL INFILE` 寫入；MySQL 對 `LOCAL` 的預設行為等同 `IGNORE`，重複 PK 的列會被略過。強制中斷發生在兩次 commit 之間時，重跑會遇到「已寫入 dest、尚未從 source 刪除」的同一批資料，略過後再刪除 source，正好可以自動接續。
- 略過的代價是：若 dest 原本就有同 PK 但內容不同的列，source 那列會被略過後刪除。以「dest 建立時必須為空、且只屬於一個任務」排除這種情況。
- `LOAD DATA LOCAL` 也會把型別轉換錯誤降為 warning，因此 dest 欄位的型別、charset、collation 必須與 source 完全一致。
- `--bulk-insert` 每批在 `TMPDIR` 建立一個暫存檔（大小約為一批資料），平台把 `TMPDIR` 指向 run 的 0700 工作目錄，run 結束時一併清除。

## 架構與資料流

```text
React /dba-tools/data-archive
  ├─ Preview ─────────► POST /api/dba-tools/data-archive/preview
  │                        WHERE AST 檢查與標準化 → dest 檢查 → pt-archiver --dry-run
  │                        → reader EXPLAIN 第一批 SELECT → 10 分鐘一次性 token
  ├─ 建立/修改任務 ────► POST/PUT .../tasks（必須帶 preview token）
  ├─ 立即執行 ─────────► POST .../tasks/{id}/runs → queued run（同 source 已有非終態 run 則 409）
  └─ Stop ────────────► POST .../runs/{id}/stop → stop_requested

Scheduler（1 分鐘）── ClaimDue → 重驗 → 建立 queued run 或 skipped run
Runner（poll 1 秒）── claim queued run → instance／全平台並行檢查 → 啟動 pt-archiver
  ├─ work dir 0700：defaults file（F=，0600）、sentinel、TMPDIR（bulk-insert 暫存）
  ├─ 解析 --progress / --statistics / --why-quit
  └─ 終態 + head/tail log + audit → 刪除 work dir
```

## pt-archiver 參數對照

所有模式共用：

- `--source h=<writer>,P=<port>,D=<db>,t=<table>,F=<defaults_file>[,i=<index>]`
- `--where '<AST 標準化後的條件>'`
- `--limit <limit>`（預設 5000，範圍 1–20000）
- `--commit-each`（固定）
- `--sleep-coef <coef>`（預設 0.1，範圍 0–5）或 `--sleep <seconds>`（範圍 0–60，二擇一）
- `--charset utf8mb4`（固定，比照 pt-osc）
- `--sentinel <work_dir>/sentinel`、`--pid <work_dir>/pt-archiver.pid`（固定）
- `--statistics --why-quit --progress <progress_every>`（固定；`progress_every` 預設 10000）
- `--run-time <N>m`（只在設定最長執行分鐘數時加入，範圍 1–1440）
- `--no-version-check`、`--no-safe-auto-increment`（固定）

各模式額外參數：

| 模式 | 額外參數 |
|---|---|
| `purge` | `--purge --primary-key-only --bulk-delete` |
| `move_same_instance` | `--dest h=<same writer>,P=<port>,D=<dest_db>,t=<dest_table>,F=<defaults_file>,L=1 --bulk-insert` |
| `move_cross_instance` | `--dest h=<dest writer>,P=<port>,D=<dest_db>,t=<dest_table>,F=<dest_defaults_file>,L=1 --bulk-insert` |

`L=1` 讓 DBD::mysql 啟用 `mysql_local_infile`。pt-archiver process 的環境變數 `TMPDIR` 設為 run 的工作目錄。

Credential 一律使用 Connection 的 `readwrite` role（`DBConnectionRepo.ResolveCredential`），密碼只寫入 0600 defaults file，不出現在 argv 或 environment。

## 共用安全執行元件 `internal/toolexec`（D1）

把 `backend/internal/onlineddl/adapter.go` 目前未匯出的安全 helper 搬到新 package `backend/internal/toolexec`，onlineddl 改為 import，行為不變：

- client defaults file 產生（`renderClientConfig`、`quoteConfig`）
- 環境變數過濾（`sanitizedEnvironment`）
- 密碼遮罩（`redact`）
- 有上限的輸出緩衝（`limitedBuffer`）；新增「保留開頭與結尾各 N bytes」的模式供 Data Archive 使用
- process group 終止（SIGTERM → 寬限 → SIGKILL）

此搬移是獨立 commit，**既有 onlineddl adapter 測試必須不修改即通過**（回歸保護）。

## WHERE 條件檢查與標準化

平台把條件包成 `SELECT 1 FROM <source_table> WHERE (<expr>)` 以 TiDB parser 解析，通過以下規則才接受：

1. 只能有一個 statement；不得包含註解、`;`、user variable 指派。
2. WHERE 不得為空；運算式必須至少引用一個 source table 的實體欄位（拒絕 `1=1`、`TRUE`、`1` 這類恆真條件）。
3. 不得包含 subquery、aggregate、window function，以及 `SLEEP`、`BENCHMARK`、`GET_LOCK`、`LOAD_FILE` 等有副作用或可阻塞的函式。
4. 允許 `NOW()`、`CURDATE()`、`UNIX_TIMESTAMP()`、`INTERVAL` 等時間函式，讓排程可用相對時間。
5. 引用的欄位必須存在於 source table（由 readonly metadata 驗證）。
6. 長度上限 4096 bytes。

通過後以 AST restore 產生標準化條件，**保存並交給 pt-archiver 的是標準化後的版本**；preview 顯示標準化結果供使用者確認。pt-archiver 以字串拼接 `WHERE (<expr>)`（原始碼第 6725、6803 行），標準化可確保檢查與執行的是同一段 SQL。

## Preview 與一次性 token

`POST /api/dba-tools/data-archive/preview` 依序執行，任一步失敗即回傳 stable error code：

1. 功能旗標開啟、pt-archiver readiness 正常。
2. 使用者有 `data_archive.execute`，且 source（以及 `move_cross_instance` 的 dest）都在 DB Scope 內。
3. source（與 dest）Connection 為 MySQL 且 `SELECT VERSION()` ≥ 8.0；source table 存在且有 PRIMARY KEY。
4. WHERE 條件檢查與標準化。
5. `move_*` 的 dest 檢查：
   - dest table 存在且不是 source 本身。
   - source 每個欄位在 dest 都有同名欄位，且 `COLUMN_TYPE`、`CHARACTER_SET_NAME`、`COLLATION_NAME` 完全相同（忽略 comment、default）。
   - dest 有 PRIMARY KEY 或 UNIQUE KEY。
   - dest 的 `@@local_infile = 1`。
   - 建立任務或更換 dest 時：dest 必須為空（`SELECT 1 FROM dest LIMIT 1` 無結果），且未被其他未刪除任務指定為 dest。
   - source 含 `BINARY`、`VARBINARY`、`BLOB` 系列、`BIT` 或 binary collation 欄位時拒絕（D1 實測 `--bulk-insert` 會改壞這些欄位，見「D1 實測結果」）。
6. 執行 `pt-archiver ... --dry-run`，擷取它會執行的 SELECT／INSERT／DELETE 語句。
7. 在 readonly endpoint 對 dry-run 印出的第一批 SELECT 執行 `EXPLAIN`，回傳 `key`、`type`、`rows`；`type = ALL` 時顯示警告但不阻擋。
8. 產生 10 分鐘、只能使用一次的 token，綁定 actor、完整 request 正規化後的 hash、source／dest `CREATE TABLE` 的 hash。

Response 範例：

```json
{
  "preview_token": "…",
  "expires_at": "2026-10-20T08:10:00Z",
  "normalized_where": "(`created_time` <= 1790070480000) AND (`status` = 5)",
  "explain": { "key": "idx_created_time_account", "type": "range", "estimated_rows": 1250000 },
  "dry_run_statements": ["SELECT /*!40001 SQL_NO_CACHE */ ...", "LOAD DATA LOCAL INFILE ...", "DELETE FROM ..."],
  "warnings": [],
  "dest_check": { "compatible": true, "unique_key": "PRIMARY", "empty": true, "local_infile": true }
}
```

## 資料模型（migration `101_data_archive`，合併前確認編號未被其他分支佔用）

```sql
CREATE TABLE data_archive_tasks (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    name VARCHAR(128) NOT NULL,
    mode VARCHAR(32) NOT NULL COMMENT 'purge|move_same_instance|move_cross_instance',
    source_connection_id BIGINT UNSIGNED NOT NULL,
    source_database VARCHAR(64) NOT NULL,
    source_table VARCHAR(64) NOT NULL,
    source_index VARCHAR(64) NULL,
    dest_connection_id BIGINT UNSIGNED NULL,
    dest_database VARCHAR(64) NULL,
    dest_table VARCHAR(64) NULL,
    dest_owner_key VARCHAR(255) NULL COMMENT '未刪除的 move 任務為 connection:db.table，刪除時清為 NULL',
    where_clause TEXT NOT NULL COMMENT 'AST 標準化後的條件',
    tool_options JSON NOT NULL COMMENT 'limit, sleep_coef|sleep, progress_every, run_time_minutes',
    schedule_type VARCHAR(16) NOT NULL COMMENT 'once|cron',
    cron_expression VARCHAR(64) NULL,
    timezone VARCHAR(64) NOT NULL DEFAULT 'UTC',
    is_active TINYINT(1) NOT NULL DEFAULT 1,
    next_run_at DATETIME(6) NULL,
    source_schema_sha256 CHAR(64) NOT NULL,
    dest_schema_sha256 CHAR(64) NULL,
    created_by BIGINT UNSIGNED NOT NULL,
    updated_by BIGINT UNSIGNED NOT NULL,
    version INT UNSIGNED NOT NULL DEFAULT 1,
    created_at DATETIME(6) NOT NULL,
    updated_at DATETIME(6) NOT NULL,
    deleted_at DATETIME(6) NULL,
    PRIMARY KEY (id),
    UNIQUE KEY uk_data_archive_tasks_dest_owner (dest_owner_key),
    KEY idx_data_archive_tasks_due (is_active, next_run_at),
    KEY idx_data_archive_tasks_source (source_connection_id, source_database, source_table),
    CONSTRAINT fk_data_archive_tasks_source FOREIGN KEY (source_connection_id) REFERENCES db_connections(id),
    CONSTRAINT fk_data_archive_tasks_dest FOREIGN KEY (dest_connection_id) REFERENCES db_connections(id),
    CONSTRAINT fk_data_archive_tasks_created_by FOREIGN KEY (created_by) REFERENCES users(id),
    CONSTRAINT fk_data_archive_tasks_updated_by FOREIGN KEY (updated_by) REFERENCES users(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE data_archive_runs (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    task_id BIGINT UNSIGNED NOT NULL,
    trigger_type VARCHAR(16) NOT NULL COMMENT 'manual|schedule',
    triggered_by BIGINT UNSIGNED NULL,
    status VARCHAR(32) NOT NULL COMMENT 'queued|running|stop_requested|succeeded|time_limit_reached|stopped|failed|interrupted|skipped',
    skip_reason VARCHAR(64) NULL,
    task_snapshot JSON NOT NULL COMMENT '執行當下的任務設定（不含密碼）',
    active_source_key VARCHAR(255) NULL COMMENT '非終態時為 connection:db.table，終態清為 NULL',
    source_instance_uuid CHAR(36) NULL,
    dest_instance_uuid CHAR(36) NULL,
    tool_version VARCHAR(64) NULL,
    rows_selected BIGINT UNSIGNED NULL,
    rows_inserted BIGINT UNSIGNED NULL,
    rows_deleted BIGINT UNSIGNED NULL,
    why_quit VARCHAR(255) NULL,
    exit_code INT NULL,
    forced_kill TINYINT(1) NOT NULL DEFAULT 0,
    error_code VARCHAR(64) NULL,
    error_message TEXT NULL,
    output_head MEDIUMTEXT NULL COMMENT '輸出前 64KB，已遮罩密碼',
    output_tail MEDIUMTEXT NULL COMMENT '輸出後 64KB，已遮罩密碼',
    stop_requested_by BIGINT UNSIGNED NULL,
    queued_at DATETIME(6) NOT NULL,
    started_at DATETIME(6) NULL,
    completed_at DATETIME(6) NULL,
    version INT UNSIGNED NOT NULL DEFAULT 1,
    PRIMARY KEY (id),
    UNIQUE KEY uk_data_archive_runs_active_source (active_source_key),
    KEY idx_data_archive_runs_task (task_id, queued_at),
    KEY idx_data_archive_runs_status (status, queued_at),
    CONSTRAINT fk_data_archive_runs_task FOREIGN KEY (task_id) REFERENCES data_archive_tasks(id),
    CONSTRAINT fk_data_archive_runs_triggered_by FOREIGN KEY (triggered_by) REFERENCES users(id),
    CONSTRAINT fk_data_archive_runs_stop_user FOREIGN KEY (stop_requested_by) REFERENCES users(id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE data_archive_run_events (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    run_id BIGINT UNSIGNED NOT NULL,
    event_type VARCHAR(32) NOT NULL COMMENT 'progress|phase|stop',
    rows_processed BIGINT UNSIGNED NULL,
    message VARCHAR(512) NULL,
    created_at DATETIME(6) NOT NULL,
    PRIMARY KEY (id),
    KEY idx_data_archive_run_events_run (run_id, id),
    CONSTRAINT fk_data_archive_run_events_run FOREIGN KEY (run_id) REFERENCES data_archive_runs(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
```

另於同一個 migration：

- seed `data_archive.read`、`data_archive.execute` 權限並授予 `dba` group（比照 `089_table_schema_management.up.sql`）。
- Settings 新增 `data_archive_enabled`（預設 0）。

每個 run 最多保留 1000 筆 events，超過時刪除最舊的 progress events（phase／stop 類事件保留）。

### Run 狀態機

```text
            ┌──────────── skipped（排程重驗失敗／上一次 run 未結束）
 (trigger) ─┤
            └─► queued ──claim──► running ──┬── exit 0 + no more rows ──────► succeeded
                  │                  │      ├── exit 0 + time exceeded ─────► time_limit_reached
                  │                  │      ├── exit 0 + retries exceeded ──► failed (retries_exceeded)
                  │                  │      ├── exit 0 + 無法辨識 why_quit ─► failed (unknown_exit_reason)
                  │                  │      └── exit ≠ 0 ───────────────────► failed (tool_exit_nonzero)
                  │                  └─ stop ─► stop_requested ──┬── exit 0 + sentinel ──► stopped
                  │                                              └── 120 秒未退出 ──────► stopped (forced_kill=1)
                  └─ backend 重啟時仍為 queued／running／stop_requested ───────────────► interrupted
```

pt-archiver 3.7.1 在「沒有更多資料、時間到、sentinel、重試次數用完」四種情況都 `return 0`（原始碼第 7381–7400 行），因此終態**只能**依 `--why-quit` 輸出判斷，對照表如下，無法辨識一律判失敗：

| `--why-quit` 輸出 | 狀態 | error_code |
|---|---|---|
| `Exiting because there are no more rows.` | `succeeded` | — |
| `Exiting because time exceeded.` | `time_limit_reached` | — |
| `Exiting because sentinel file ... exists.` | `stopped` | — |
| `Exiting because retries exceeded.` | `failed` | `retries_exceeded` |
| 缺少或無法辨識 | `failed` | `unknown_exit_reason` |
| 非 0 exit code | `failed` | `tool_exit_nonzero` |

三種模式重跑都可以接續：`purge` 已刪除的列不再存在；`move_*` 已搬走的列不在 source，中斷造成的重複列由 `LOAD DATA LOCAL` 略過後刪除。

## 執行器

- 新增 `backend/internal/dataarchive` package：adapter（argv 組裝、啟動、輸出解析）、runner（claim／終態）、scheduler、WHERE validator、preview service。安全執行使用 `internal/toolexec`。
- 並行鎖：
  - `active_source_key` 在建立 run 時填入，DB unique key 保證同一張 source table 只有一個非終態 run；衝突時 API 回 `409 source_busy`，不建立 run；排程觸發則記錄 `skipped`（`skip_reason = source_busy`）。
  - claim 時查詢 source（跨實例時也查 dest）的 `@@server_uuid`，寫入 `source_instance_uuid`／`dest_instance_uuid`；同一個 uuid 已有 running run，或全平台 running run 已達 2 個時，run 留在 `queued` 等待下一輪 claim。檢查與 claim 在同一個 DB transaction 內以 `SELECT ... FOR UPDATE` 序列化。
- Stop：API 將 run 改為 `stop_requested`，runner 每 2 秒輪詢 DB，看到後建立 sentinel 檔；pt-archiver 處理完當前批次後退出。120 秒內未退出則以 `toolexec` 終止 process group，狀態為 `stopped` 並記錄 `forced_kill = 1`。
- startup 時把所有 `queued`／`running`／`stop_requested` run 標為 `interrupted` 並清除 `active_source_key`；不自動恢復。
- 輸出：stdout／stderr 合併，保存前 64KB 與後 64KB（遮罩密碼），開頭可看到 pt-archiver 印出的參數與語句；解析 `--progress` 行寫 progress event；解析 `--statistics` 取得 SELECT／INSERT／DELETE 筆數；依上表解析 `--why-quit`。

## 排程

- 沿用 `backend/internal/job/cron_schedule.go` 的 `ValidateCronExpression`／`NextCronTime` 與時區。
- 新增 `runDataArchiveScheduler`（1 分鐘 ticker），以 `next_run_at` 條件更新的 `ClaimDue` 模式取得到期任務，避免重複觸發；建立 run 後重新計算 `next_run_at`。
- 觸發前重驗（排程以任務 `updated_by` 為對象；手動執行以按下執行的使用者為對象）：
  1. 功能旗標開啟、pt-archiver readiness 正常。
  2. 對象使用者仍為 active，且仍有 `data_archive.execute`。
  3. 對象使用者對 source（與 dest）的 DB Scope 仍有效；Connection 存在且為 MySQL 8.0 以上。
  4. source／dest `CREATE TABLE` 的 hash 與保存值一致；不一致時重跑 dest 相容檢查（不含「dest 必須為空」），通過則更新保存的 hash，不通過則跳過。
- 重驗失敗或同 source 已有非終態 run：建立 `skipped` run 並寫入 `skip_reason`，不重試，等下一次排程。`skip_reason` 為 `user_inactive`、`permission_revoked`、`scope_revoked`、`source_busy`、`revalidation_failed`，或重驗回傳的 stable code（例如 `data_archive_disabled`、`tool_unavailable`、`schema_incompatible`）。
- 伺服器停機期間錯過的多個到期時間只補跑一次：claim 時直接把 `next_run_at` 推到「現在之後」的下一個 cron 時間；claim 不調整任務 `version`，避免排程觸發讓使用者正在編輯的任務產生 OCC 衝突。
- `schedule_type = once` 的任務只有手動執行，沒有 `next_run_at`。

## API

所有 route 在 `requireAuth`、`RequireActiveUser`、`InjectPermissions` 之後，並對 source／dest 套用 DB Scope；無權看到的任務一律回 404，避免洩漏 ID。

| Method | Path | 權限 | 說明 |
|---|---|---|---|
| GET | `/api/dba-tools/data-archive/readiness` | read | 功能旗標、pt-archiver 版本 |
| POST | `/api/dba-tools/data-archive/preview` | execute | 見「Preview 與一次性 token」 |
| GET | `/api/dba-tools/data-archive/tasks` | read | 分頁列表，可依 mode／connection／is_active 篩選 |
| POST | `/api/dba-tools/data-archive/tasks` | execute | 建立任務，必須帶 `preview_token` |
| GET | `/api/dba-tools/data-archive/tasks/{id}` | read | 任務詳情與最近 20 筆 run |
| PUT | `/api/dba-tools/data-archive/tasks/{id}` | execute | 修改任務，必須帶新的 `preview_token` 與 `version`（OCC） |
| POST | `/api/dba-tools/data-archive/tasks/{id}/activate`、`/deactivate` | execute | 啟用／停用排程 |
| DELETE | `/api/dba-tools/data-archive/tasks/{id}` | execute | soft delete 並清除 `dest_owner_key`；有非終態 run 時拒絕 |
| POST | `/api/dba-tools/data-archive/tasks/{id}/runs` | execute | 立即執行一次（先重驗）；同 source 已有非終態 run 回 `409 source_busy` |
| GET | `/api/dba-tools/data-archive/runs/{id}` | read | run 狀態、統計、head/tail log |
| GET | `/api/dba-tools/data-archive/runs/{id}/events` | read | progress events |
| POST | `/api/dba-tools/data-archive/runs/{id}/stop` | execute | 要求停止 |

所有 mutation 寫入 audit（`AuditRepo.Log`），內容包含任務 ID、模式、source／dest 識別與標準化條件，不寫入密碼。

## 前端

- `frontend/src/modules/data-archive/{api.ts,pages/,components/}`；route 以 `RoleRoute` 保護，加入 AppShell `dbaTools` 導航、page help 與 en／zh-TW／zh-CN i18n。
- 任務列表：名稱、模式、source → dest、排程、最近一次 run 狀態、啟用開關。
- 建立／修改頁：模式選擇 → source／dest 選擇 → WHERE editor → 參數 → 排程 → Preview（顯示標準化條件、EXPLAIN、dry-run 語句、警告、dest 檢查、token 剩餘時間）→ 確認建立。Preview 後任何欄位變動都會讓 token 失效。
- 送出前確認視窗需輸入 source table 名稱。
- Run 詳情：狀態、統計數字、progress 事件、head/tail log、Stop 按鈕；狀態與進度改由 SSE `data_archive.run.updated` 通知後重新讀取，不再輪詢。
- 頁面固定說明：Aurora 上沒有自動 lag 保護。
- Settings 頁新增 pt-archiver readiness 與功能旗標。

## 實作階段

```text
D1 Foundation ──► D2 Preview ──► D3 Task/Run ──► D4 Runner(purge) ──► D5 Scheduler ──► D6 Frontend
                                                       │
                                                       └──► D7 move_same_instance ──► D8 move_cross_instance
D9 驗收（D6–D8 完成後）
```

| 階段 | 內容 |
|---|---|
| D1 | 抽出 `internal/toolexec`（獨立 commit，onlineddl 測試不改即過）；兩個 Dockerfile 安裝 `pt-archiver`；migration 101；權限 seed；Settings 旗標與 readiness；route skeleton；以真實 binary 驗證 `--bulk-insert` 對二進位欄位的影響，結論寫回本規格 |
| D2 | WHERE validator 與標準化、dest 檢查、`--dry-run`、EXPLAIN、preview token |
| D3 | task／run／event repository、OCC、`active_source_key` 與 `dest_owner_key` unique、startup interrupt；preview 補上「dest 已被其他任務佔用」檢查與修改任務規則；任務 CRUD、手動建立 queued run、run 查詢與 stop API（原階段表未指派任務 API，於 D3 補上，供 D4 runner 使用） |
| D4 | adapter 與 runner：`purge`、Stop／sentinel／forced kill、`--run-time`、why-quit 對照、輸出保存、instance 並行鎖 |
| D5 | scheduler、重驗、`skipped` 紀錄、schema hash 更新 |
| D6 | 前端頁面、i18n、routed page 測試（Settings 旗標與 readiness 區塊已於 D1 完成：前端 Settings 以明確欄位組 payload，未同步欄位會在每次儲存時把旗標重設為關閉） |
| D7 | `move_same_instance`：`--bulk-insert`、`L=1`、`TMPDIR` |
| D8 | `move_cross_instance`：雙邊 Scope、dest defaults file、dest instance 鎖 |
| D9 | nonprod 百萬列驗收與文件同步 |

排序理由：`purge` 只需單一連線，先用它把 preview、狀態機、runner、排程、停止與日誌這些共用骨架驗證完整，後面兩個模式只需擴充參數與前置檢查。`toolexec` 放在最前面，因為它改動既有 onlineddl，越早獨立驗證越好。

## 驗收條件

在 nonprod Aurora MySQL 3 建立 1,000,000 列、`id` 為 1–1,000,000 的測試表：

1. `purge` 條件 `id > 500000`：完成後 source 剩餘 500,000 列，`rows_deleted` = 500,000，`id = 1000000` 也已刪除。
2. `purge` 執行中按 Stop：run 為 `stopped`；重新執行後接續完成，總刪除數仍為 500,000。
3. 最長執行 1 分鐘的排程任務：該次 run 為 `time_limit_reached`，下一次排程自動接續，最終 `succeeded`。
4. `move_same_instance` 搬移 500,000 列到同 instance 另一個 database 的空表：dest 新增 500,000 列，source 減少 500,000 列，兩邊 PK 集合不重疊且聯集等於原始資料，dest 內容與原始資料逐列相同。記錄每秒搬移列數。
5. `move_same_instance` 執行中強制終止 backend process：run 為 `interrupted`；重跑自動完成，dest 無重複列、source 無殘留符合條件的列，總列數等於原始資料。
6. `move_cross_instance` 搬移 500,000 列到另一個 Connection：結果同第 4 點；使用者對 dest 沒有 DB Scope 時 preview 回 403。記錄每秒搬移列數。
7. preview 拒絕以下 dest：非空表、已被其他任務指定、`@@local_infile = 0`、欄位 charset 或 collation 與 source 不同。
8. WHERE 為 `1=1`、空字串、含 subquery、含 `SLEEP(1)` 時，preview 全部拒絕並回對應 error code。
9. 任務 `updated_by` 被移除 `data_archive.execute` 後，下一次排程產生 `skipped` run，`skip_reason = permission_revoked`。
10. 同一張 source table 已有 running run 時，手動再觸發一次：API 回 `409 source_busy`，沒有建立新 run。
11. 兩個 Connection 指向同一台 Aurora writer（cluster endpoint 與 instance endpoint）各自觸發 run：第二個停在 `queued`，前一個結束後才開始。
12. 功能旗標關閉時，建立任務、手動執行、排程觸發全部被拒絕或跳過；已在執行的 run 不受影響。
13. 輸出 log、audit、API response 中都找不到 connection 密碼；run 結束後工作目錄（含 bulk-insert 暫存檔）已刪除。
14. 含 `BLOB` 與 `VARBINARY` 欄位的表：依 D1 結論，搬移後內容逐位元組相同，或 preview 明確拒絕。

## 測試計畫

| 層級 | 內容 | 預估數量 |
|---|---|---|
| Unit（回歸） | `toolexec` 搬移後，既有 onlineddl adapter 測試不修改即通過；另補 redact、env 過濾、head/tail 截斷 | +6 |
| Unit | WHERE validator 規則正反案例，與標準化輸出等於執行字串 | +22 |
| Unit | argv 組裝：三種模式、參數範圍、`L=1`、`TMPDIR`、密碼不在 argv | +10 |
| Unit | why-quit 對照表每一列、缺少 why-quit、非 0 exit | +7 |
| Unit | dest 檢查：非空、已被佔用、local_infile、charset、collation、型別、無 unique key | +8 |
| Unit | 排程重驗每一項失敗的 skip_reason，與 hash 更新 | +8 |
| Repository | 狀態機轉換、OCC、`active_source_key`／`dest_owner_key` unique、instance 並行 claim、startup interrupt | +14 |
| Handler | 權限、雙邊 Scope、404 不洩漏 ID、409 source_busy、preview token 過期／重用／被竄改 | +16 |
| Integration | runtime image 內真實 pt-archiver + 隔離 MySQL 8（兩個 instance）：purge 接續、Stop、forced kill、run-time、move 中斷重跑、bulk-insert 二進位欄位 | +8 |
| Frontend | routed page：列表、建立流程、preview 失效與 token 倒數、409 提示、run 詳情即時更新（SSE）、Stop、權限 | +12 |

Integration 比照 `backend/Dockerfile` 的 `online-ddl-integration` target 新增 `data-archive-integration` target。

## 回滾計畫

- 功能旗標 `data_archive_enabled` 關閉即停止所有新 run 與排程；已執行中的 run 可在頁面 Stop。
- 程式回滾：revert 相關 commits；migration 101 的 down 只刪除新增的三張 table、權限與 Settings 欄位，不影響其他功能。`toolexec` 搬移為獨立 commit，可單獨保留或還原。
- 已執行的 `purge` 與 `move_*` 無法由平台回滾；`move_*` 的資料仍在 dest，可人工搬回。

## 已知限制

- Aurora 上沒有自動 replica lag 或負載保護，只能靠參數與人工 Stop。
- 平台以單副本部署為前提；scheduler 與 runner 未做 leader election（見 `docs/TODOS.md`）。
- 不支援沒有 PRIMARY KEY 的 source table，不支援 MySQL 5.7 以下。
- dest 必須在建立任務時為空，無法接手既有的 archive table。
- dest 需開啟 `local_infile`。
- 搬移模式不支援含二進位欄位（`BLOB`、`VARBINARY`、`BINARY`、`BIT`、binary collation）的 table；`purge` 不受影響。
- 搬移模式依賴 `LOAD DATA LOCAL` 略過重複 PK 才能自動接續；dest 的獨佔性由平台保證，若有人在平台外手動寫入 dest，同 PK 的 source 列可能被略過後刪除。

## 檔案參考

| 檔案 | 變更 |
|---|---|
| `backend/internal/toolexec/` | 新 package：從 onlineddl 搬出的安全執行 helper |
| `backend/internal/onlineddl/adapter.go` | 改為 import `toolexec`，行為不變 |
| `Dockerfile`、`backend/Dockerfile` | `install` 並 `COPY` `bin/pt-archiver`；新增 `data-archive-integration` target |
| `backend/migrations/101_data_archive.{up,down}.sql` | 新 table、權限 seed、Settings 欄位 |
| `backend/internal/dataarchive/` | 新 package：adapter、runner、scheduler、validator、preview |
| `backend/internal/repository/data_archive.go` | task／run／event repository |
| `backend/internal/handler/data_archive.go` | API handlers |
| `backend/internal/handler/settings.go` | readiness 與功能旗標 |
| `backend/cmd/server/main.go` | 註冊 routes、啟動 runner 與 scheduler |
| `frontend/src/modules/data-archive/` | 新模組 |
| `frontend/src/App.tsx`、`frontend/src/app/layout/AppShell.tsx` | route、導航、page help |
| `frontend/src/shared/i18n/resources/{en,zh-TW,zh-CN}.ts` | 文案 |
| `docs/reference/backend-api-and-permissions.md` | 新 API 與權限 |
| `docs/PROJECT_STATUS.md` | 各階段完成後更新 |
