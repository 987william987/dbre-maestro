# Data Archive（資料歸檔）規格

> 狀態：Draft；尚未開始實作
> UI route：`/dba-tools/data-archive`
> 工具：Percona Toolkit `pt-archiver` 3.7.1（與 pt-osc 同一個已鎖定 checksum 的 tarball）

## 目標

讓 DBA 在平台上建立安全、可重跑的 MySQL／Aurora MySQL 資料歸檔任務，取代在跳板機手動執行 `pt-archiver` 腳本。任務可以一次性執行，也可以依 crontab 定時執行，並可限制每次執行的最長時間。

支援四種模式：

| 模式 | 用途 | pt-archiver 核心參數 |
|---|---|---|
| `purge` | 刪除歷史資料 | `--purge` |
| `move_same_instance` | 搬到同一個 Connection 的另一張 table（可跨 database） | `--dest`（同 host） |
| `move_cross_instance` | 搬到另一個 Connection 的 table | `--dest`（不同 host） |
| `export_s3` | 匯出到 S3，不刪 source | `--file /dev/fd/3 --no-delete` |

「歸檔到 S3 並清除 source」不提供單一模式，而是以兩個原生步驟組合完成：先 `move_*` 到 archive table，再對 archive table 執行 `export_s3`，可選擇最後對 archive table 執行有 PK 上界的 `purge`。原因見「設計決策紀錄」。

## 已確認決策

- 安全模型比照現有 DBA tool（Session Management、Table Schema Sync）：不進入 Ticket Workflow，靠專用權限、雙邊 DB Scope，以及建立或修改任務前必須通過 preview 取得的一次性 token。
- 權限 `data_archive.read`、`data_archive.execute`，預設授予 `dba` group；Admin 透過 `is_all_permissions` 自動擁有。可在既有頁面權限管理調整。
- 歸檔條件為自由輸入的 WHERE，平台以 TiDB AST 強制檢查；preview 以 `EXPLAIN` 顯示預估列數與使用的 index，不跑 `COUNT(*)`。
- 只使用 pt-archiver 原生控制：`--sentinel`、`--stop`（平台以建立 sentinel 檔實作）、`--run-time`。**不實作** replica lag 或 `Threads_running` watchdog。
- 一律加上 `--no-safe-auto-increment`。所有目標皆為 MySQL 8.0／Aurora MySQL 3，auto-increment 計數器已持久化，刪除最大 ID 那一列不會造成重啟後 ID 重用；開啟該選項只會無謂保留一列。不支援 MySQL 5.7 以下。
- 節流預設值沿用既有 `spot_order` 腳本：`--limit 5000`、`--commit-each`、`--sleep-coef 0.1`；`purge` 另加 `--primary-key-only --bulk-delete`。使用者可在範圍內調整。
- 排程支援標準 5 欄 crontab 與時區；可選「最長執行分鐘數」，對應 `--run-time`，時間到 pt-archiver 自行結束。
- 定時任務每次執行前重驗權限、Scope、連線、條件 hash 與 dest schema，任一不通過即跳過該次並記錄原因。
- `export_s3` 僅支援「匯出不刪」，資料經 pipe 串流 gzip 後以 S3 multipart 上傳，本地不落地任何資料檔。
- S3 bucket、prefix、region 為 Settings 全域設定；認證使用 AWS default credential chain（與既有 RDS／ElastiCache／SecretsManager 呼叫一致）；SSE-S3 加密；保存期限交給 bucket lifecycle，平台不刪物件。
- dest table 必須事先存在（可用 Table Schema Sync 建立），平台不自動建表；preview 檢查欄位相容與 PK／unique key。
- 並行限制第一版：同一張 source table 只能有一個 active run；同一個 MySQL instance（正規化 writer host:port）只能有一個 active run；全平台最多 2 個 active run。後續可放寬後兩項。
- 第一版不發送通知；後續另規劃 DBA tool 全域通知渠道設定。
- 功能旗標 `data_archive_enabled` 預設關閉；關閉時阻止建立任務、手動執行與排程觸發，不中斷已在執行的 run。

## 不在範圍內

- PostgreSQL、Redis 及其他 engine（pt-archiver 只支援 MySQL）。
- 還原已歸檔資料（S3 檔案可用 `LOAD DATA INFILE` 自行載回，平台不提供 UI）。
- 依 foreign key 連帶歸檔子表。
- replica lag、`Threads_running` 或任何自建節流 watchdog。
- 「匯出到 S3 並同時刪除 source」的單一模式。
- 自動建立 dest table 或自動 ALTER dest schema。
- `--bulk-insert`（需要 `LOAD DATA LOCAL INFILE` 與本地暫存檔，Aurora 也常關閉 `local_infile`）。
- 通知、多副本部署（與現有 DBA tool 相同，平台以單副本為前提）。

## 設計決策紀錄

### 為什麼不實作 watchdog

pt-archiver 3.7.1 沒有 `--max-load` 與 pause file；`--max-lag`／`--check-replica-lag` 依賴 binlog replication，無法量測 Aurora replica lag。自建 watchdog 會增加平台複雜度，決定先只用原生控制。**已知風險**：Aurora 上沒有自動 lag 保護，DBA 需以 `--limit`、`--txn-size`、`--sleep`／`--sleep-coef`、`--run-time` 與人工 Stop 控制負載。

### 為什麼 S3 匯出不支援刪除 source

比較過三種方案：

| 方案 | 本地暫存 | 一致性保證 | 資料遺失風險 |
|---|---|---|---|
| 寫本地檔，分段以 sentinel 切斷後上傳 | 有（每段數 GB） | 平台切段 | 無 |
| 先 `export_s3`，再對 source 跑相同條件的 `purge` | 無 | 平台凍結條件與核對筆數 | 兩次執行間資料被 UPDATE 時會刪掉未匯出的列 |
| **`move` 到 archive table，再 `export_s3`** | **無** | **pt-archiver 原生 insert→delete** | **無** |

pt-archiver 寫 `--file` 時在開始執行就決定檔名並以 append 開檔（原始碼約第 6402、6984 行），無法依時間自動切檔。串流到 S3 時若同時刪除 source，上傳失敗會造成「source 已刪、S3 沒收到」，所以串流只用於不刪的匯出。archive table 只由搬移任務寫入，匯出後再 purge 時以 `pk <= 匯出時記錄的最大 PK` 限制範圍，可避免刪到之後才搬入、尚未匯出的資料。

## 架構與資料流

```text
React /dba-tools/data-archive
  ├─ Preview ─────────► POST /api/dba-tools/data-archive/preview
  │                        WHERE AST 檢查 → pt-archiver --dry-run → readonly EXPLAIN
  │                        → dest/S3 檢查 → 60 秒一次性 token
  ├─ 建立/修改任務 ────► POST/PUT .../tasks（必須帶 preview token）
  ├─ 立即執行 ─────────► POST .../tasks/{id}/runs → 建立 queued run
  └─ Stop ────────────► POST .../runs/{id}/stop → stop_requested

Scheduler（1 分鐘）── ClaimDue → 重驗 → 建立 queued run 或 skipped run
Runner（poll 1 秒）── claim queued run → 並行鎖 → 啟動 pt-archiver
  ├─ 0600 defaults file（F=）、sentinel 檔、work dir 0700（只放控制檔，不放資料）
  ├─ export_s3：ExtraFiles pipe → --file /dev/fd/3 → gzip → S3 multipart
  ├─ 解析 --progress / --statistics / --why-quit，寫 progress events
  └─ 終態 + head/tail log + audit
```

## pt-archiver 參數對照

所有模式共用：

- `--source h=<writer>,P=<port>,D=<db>,t=<table>,F=<defaults_file>[,i=<index>]`
- `--where '<validated_where>'`
- `--limit <limit>`（預設 5000，範圍 1–20000）
- `--commit-each`（固定）
- `--sleep-coef <coef>`（預設 0.1，範圍 0–5）或 `--sleep <seconds>`（範圍 0–60，二擇一）
- `--charset utf8mb4`（固定，比照 pt-osc）
- `--sentinel <work_dir>/sentinel`、`--pid <work_dir>/pt-archiver.pid`（固定）
- `--statistics --why-quit --progress <progress_every>`（固定；`progress_every` 預設 10000）
- `--run-time <N>m`（只在設定最長執行分鐘數時加入，範圍 1–1440）
- `--no-version-check`（固定，避免連外）
- `--no-safe-auto-increment`（固定，不提供開啟）

各模式額外參數：

| 模式 | 額外參數 |
|---|---|
| `purge` | `--purge --primary-key-only --bulk-delete` |
| `move_same_instance` | `--dest h=<same writer>,P=<port>,D=<dest_db>,t=<dest_table>,F=<defaults_file> --ignore` |
| `move_cross_instance` | `--dest h=<dest writer>,P=<port>,D=<dest_db>,t=<dest_table>,F=<dest_defaults_file> --ignore` |
| `export_s3` | `--file /dev/fd/3 --no-delete --header` |

`--ignore` 讓 dest 以 `INSERT IGNORE` 寫入：若 run 在 dest commit 後、source delete 前中斷，重跑時重複的列會被略過，不會因 duplicate key 失敗。

Credential 一律使用 Connection 的 `readwrite` role（`DBConnectionRepo.ResolveCredential`），密碼只寫入 0600 defaults file，不出現在 argv 或 environment，沿用 `backend/internal/onlineddl/adapter.go` 的 `renderClientConfig`、`sanitizedEnvironment`、`redact` 與 process group 清理。

## WHERE 條件檢查

平台把條件包成 `SELECT 1 FROM <source_table> WHERE <expr>`，以 TiDB parser 解析，通過以下規則才接受：

1. 只能有一個 statement；不得包含註解、`;`、user variable 指派。
2. WHERE 不得為空；運算式必須至少引用一個 source table 的實體欄位（拒絕 `1=1`、`TRUE`、`1` 這類恆真條件）。
3. 不得包含 subquery、aggregate、window function，以及 `SLEEP`、`BENCHMARK`、`GET_LOCK`、`LOAD_FILE` 等有副作用或可阻塞的函式。
4. 允許 `NOW()`、`CURDATE()`、`UNIX_TIMESTAMP()`、`INTERVAL` 等時間函式，讓排程可用相對時間。
5. 引用的欄位必須存在於 source table（由 readonly metadata 驗證）。
6. 長度上限 4096 bytes。

條件以 SHA-256 保存為 `where_sha256`，排程重驗時比對。

## Preview 與一次性 token

`POST /api/dba-tools/data-archive/preview` 依序執行，任一步失敗即回傳 stable error code：

1. 功能旗標開啟、pt-archiver readiness 正常。
2. 使用者有 `data_archive.execute`，且 source（以及 `move_cross_instance` 的 dest）都在 DB Scope 內。
3. Connection 為 MySQL 且 `SELECT VERSION()` ≥ 8.0（`move_cross_instance` 的 dest 也要檢查）；source table 存在且有 PRIMARY KEY。
4. WHERE 條件檢查。
5. 以 readonly endpoint 執行 `EXPLAIN SELECT <pk_columns> FROM <table> WHERE <expr>`，回傳 `key`、`type`、`rows`。`type = ALL` 時顯示警告但不阻擋。
6. 執行 `pt-archiver ... --dry-run`（不連寫入），擷取它會執行的 SELECT／DELETE／INSERT 語句供使用者確認。
7. `move_*`：dest table 存在；source 每個欄位在 dest 都有同名欄位，且 `COLUMN_TYPE` 相同（忽略 comment、default）；dest 有 PRIMARY KEY 或 UNIQUE KEY；dest 不可與 source 是同一張 table。
8. `export_s3`：Settings 已設定 S3 bucket／region，且以 `HeadBucket` 確認可存取。
9. 產生 60 秒 token，綁定 actor、完整 request 正規化後的 hash、source／dest table 的 `CREATE TABLE` hash。

Response 範例：

```json
{
  "preview_token": "…",
  "expires_at": "2026-10-20T08:01:00Z",
  "explain": { "key": "idx_created_time", "type": "range", "estimated_rows": 1250000 },
  "dry_run_statements": ["SELECT /*!40001 SQL_NO_CACHE */ ...", "DELETE FROM ..."],
  "warnings": ["full_table_scan"],
  "dest_check": { "compatible": true, "unique_key": "PRIMARY" }
}
```

## 資料模型（migration `101_data_archive`）

```sql
CREATE TABLE data_archive_tasks (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    name VARCHAR(128) NOT NULL,
    mode VARCHAR(32) NOT NULL COMMENT 'purge|move_same_instance|move_cross_instance|export_s3',
    source_connection_id BIGINT UNSIGNED NOT NULL,
    source_database VARCHAR(64) NOT NULL,
    source_table VARCHAR(64) NOT NULL,
    source_index VARCHAR(64) NULL,
    dest_connection_id BIGINT UNSIGNED NULL,
    dest_database VARCHAR(64) NULL,
    dest_table VARCHAR(64) NULL,
    where_clause TEXT NOT NULL,
    where_sha256 CHAR(64) NOT NULL,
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
    status VARCHAR(32) NOT NULL COMMENT 'queued|running|stop_requested|succeeded|stopped|time_limit_reached|failed|interrupted|skipped',
    skip_reason VARCHAR(64) NULL,
    task_snapshot JSON NOT NULL COMMENT '執行當下的任務設定（不含密碼）',
    active_source_key VARCHAR(255) NULL COMMENT '非終態時為 connection:db.table，終態清為 NULL',
    target_instance_key VARCHAR(255) NULL,
    tool_version VARCHAR(64) NULL,
    rows_selected BIGINT UNSIGNED NULL,
    rows_inserted BIGINT UNSIGNED NULL,
    rows_deleted BIGINT UNSIGNED NULL,
    why_quit VARCHAR(255) NULL,
    exit_code INT NULL,
    error_code VARCHAR(64) NULL,
    error_message TEXT NULL,
    output_head MEDIUMTEXT NULL COMMENT '輸出前 64KB，已遮罩密碼',
    output_tail MEDIUMTEXT NULL COMMENT '輸出後 64KB，已遮罩密碼',
    s3_bucket VARCHAR(255) NULL,
    s3_key VARCHAR(1024) NULL,
    s3_compressed_bytes BIGINT UNSIGNED NULL,
    s3_sha256 CHAR(64) NULL,
    max_exported_pk JSON NULL COMMENT 'export_s3 匯出的最大 PK，供後續 purge 設上界',
    heartbeat_at DATETIME(6) NULL,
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
    event_type VARCHAR(32) NOT NULL COMMENT 'progress|phase|stop|s3_part',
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
- Settings 新增 `data_archive_enabled`（預設 0）、`data_archive_s3_bucket`、`data_archive_s3_prefix`、`data_archive_s3_region`。

每個 run 最多保留 1000 筆 events，超過時刪除最舊的 progress events（phase／stop 類事件保留）。

### Run 狀態

| 狀態 | 意義 |
|---|---|
| `queued` | 等待 runner claim |
| `running` | pt-archiver 執行中 |
| `stop_requested` | 使用者要求停止，已建立 sentinel，等待 pt-archiver 處理完當前批次退出 |
| `succeeded` | exit 0，`why_quit` 表示沒有更多符合條件的列 |
| `time_limit_reached` | exit 0，`why_quit` 表示 `--run-time` 到期；下次排程會接續 |
| `stopped` | 因 sentinel 結束 |
| `failed` | 非 0 exit、S3 上傳失敗或啟動前檢查失敗 |
| `interrupted` | 平台重啟時仍在執行；不自動恢復，下次排程或人工重跑接續 |
| `skipped` | 排程觸發時重驗失敗、並行鎖衝突或上一次 run 仍在執行 |

`purge` 與 `move_*` 重跑天然可接續：已處理的列不再符合條件或已不在 source。`export_s3` 重跑會重新匯出全部符合條件的列，產生新的 S3 物件。

## 執行器

- 新增 `backend/internal/dataarchive` package：adapter（argv 組裝、啟動、輸出解析）、runner（claim／heartbeat／終態）、scheduler、WHERE validator、preview service。
- adapter 沿用 `onlineddl.CommandAdapter` 的安全做法，但不共用 onlineddl 的 run table 與狀態機。
- 並行鎖：
  - `active_source_key` 以 DB unique key 保證同一張 source table 只有一個非終態 run。
  - 同 instance 一個、全平台兩個，由 runner 在 claim 時以 DB 查詢加 in-process lock 判斷（比照 `onlineddl.TargetLocks`）；不符合時手動 run 留在 `queued` 等待，排程 run 直接 `skipped`。
- Stop：API 將 run 改為 `stop_requested`，runner 每 2 秒輪詢 DB，看到後建立 sentinel 檔；pt-archiver 處理完當前批次後退出。若 120 秒內未退出，對 process group 送 SIGTERM，再 10 秒後 SIGKILL，狀態為 `stopped` 並記錄 `forced_kill`。
- Heartbeat 每 5 秒；startup 時把所有 `queued`／`running`／`stop_requested` run 標為 `interrupted` 並清除 `active_source_key`。
- 輸出：stdout／stderr 合併，保存前 64KB 與後 64KB（遮罩密碼）；解析 `--progress` 行寫 progress event；解析 `--statistics` 取得 SELECT／INSERT／DELETE 筆數；解析 `--why-quit` 決定 `succeeded` 或 `time_limit_reached`。

### `export_s3` 串流

1. runner 以 `os.Pipe()` 建立 pipe，寫入端放在 `exec.Cmd.ExtraFiles[0]`，pt-archiver 參數為 `--file /dev/fd/3`。
2. 讀取端經 `gzip.Writer` 送入 S3 `CreateMultipartUpload`／`UploadPart`（每 part 16MB 緩衝於記憶體，最多同時 1 個 part 在上傳）／`CompleteMultipartUpload`，`ServerSideEncryption=AES256`。
3. 讀取時依 `--header` 的欄位順序解析每列的 PK 值，追蹤最大 PK 存入 `max_exported_pk`。
4. pt-archiver 非 0 exit 或上傳失敗：呼叫 `AbortMultipartUpload`，run 為 `failed`，S3 不留下不完整物件。
5. 物件路徑：`<prefix>/<connection_id>/<database>/<table>/<run_id>-<YYYYMMDDTHHMMSSZ>.tsv.gz`。

**技術前置驗證（D1 必須先完成）**：在 runtime image 內確認 pt-archiver 能以 append 模式開啟 `/dev/fd/3` 並持續寫入。若失敗，改用 work dir 內的 named pipe（FIFO，磁碟上為 0 byte 節點，不存放資料），其餘流程不變。

## 排程

- 沿用 `backend/internal/job/cron_schedule.go` 的 `ValidateCronExpression`／`NextCronTime` 與時區。
- 新增 `runDataArchiveScheduler`（1 分鐘 ticker），以 `next_run_at` 條件更新的 `ClaimDue` 模式取得到期任務，避免重複觸發；啟動 run 後重新計算 `next_run_at`。
- 每次觸發前重驗：
  1. 功能旗標開啟、pt-archiver readiness 正常。
  2. 任務 `updated_by` 使用者仍為 active，且仍有 `data_archive.execute`。
  3. 該使用者對 source（與 dest）的 DB Scope 仍有效；Connection 存在且為 MySQL。
  4. `where_sha256` 與保存的條件一致。
  5. source／dest `CREATE TABLE` 的 hash 與建立任務時一致；不一致時重跑 dest 相容檢查，不相容則跳過。
  6. `export_s3`：S3 設定存在。
- 重驗失敗或上一次 run 仍未結束：建立 `skipped` run 並寫入 `skip_reason`，不重試，等下一次排程。
- `schedule_type = once` 的任務只有手動執行，沒有 `next_run_at`。

## API

所有 route 在 `requireAuth`、`RequireActiveUser`、`InjectPermissions` 之後，並對 source／dest 套用 DB Scope；無權看到的任務一律回 404，避免洩漏 ID。

| Method | Path | 權限 | 說明 |
|---|---|---|---|
| GET | `/api/dba-tools/data-archive/readiness` | read | 功能旗標、pt-archiver 版本、S3 是否已設定 |
| POST | `/api/dba-tools/data-archive/preview` | execute | 見「Preview 與一次性 token」 |
| GET | `/api/dba-tools/data-archive/tasks` | read | 分頁列表，可依 mode／connection／is_active 篩選 |
| POST | `/api/dba-tools/data-archive/tasks` | execute | 建立任務，必須帶 `preview_token` |
| GET | `/api/dba-tools/data-archive/tasks/{id}` | read | 任務詳情與最近 20 筆 run |
| PUT | `/api/dba-tools/data-archive/tasks/{id}` | execute | 修改任務，必須帶新的 `preview_token` 與 `version`（OCC） |
| POST | `/api/dba-tools/data-archive/tasks/{id}/activate`、`/deactivate` | execute | 啟用／停用排程 |
| DELETE | `/api/dba-tools/data-archive/tasks/{id}` | execute | soft delete；有非終態 run 時拒絕 |
| POST | `/api/dba-tools/data-archive/tasks/{id}/runs` | execute | 立即執行一次（會先跑排程同樣的重驗） |
| GET | `/api/dba-tools/data-archive/runs/{id}` | read | run 狀態、統計、S3 物件、head/tail log |
| GET | `/api/dba-tools/data-archive/runs/{id}/events` | read | progress events |
| POST | `/api/dba-tools/data-archive/runs/{id}/stop` | execute | 要求停止 |

所有 mutation 寫入 audit（`AuditRepo.Log`），內容包含任務 ID、模式、source／dest 識別與 `where_sha256`，不寫入密碼。

## 前端

- `frontend/src/modules/data-archive/{api.ts,pages/,components/}`；route 以 `RoleRoute` 保護，加入 AppShell `dbaTools` 導航、page help 與 en／zh-TW／zh-CN i18n。
- 任務列表：名稱、模式、source → dest、排程、最近一次 run 狀態、啟用開關。
- 建立／修改頁：模式選擇 → source／dest 選擇 → WHERE editor → 參數 → 排程 → Preview（顯示 EXPLAIN、dry-run 語句、警告、dest 檢查）→ 確認建立。Preview 後任何欄位變動都會讓 token 失效。
- `purge` 與 `move_*` 的確認視窗需輸入 source table 名稱才能送出。
- Run 詳情：狀態、統計數字、progress 事件、head/tail log、S3 物件資訊、Stop 按鈕；非終態時每 2 秒 polling。
- 頁面固定顯示說明：Aurora 上沒有自動 lag 保護。
- Settings 頁新增 pt-archiver readiness 與 S3 設定區塊。

## 實作階段

```text
D1 Foundation ──► D2 Preview ──► D3 Task/Run ──► D4 Runner(purge) ──► D5 Scheduler ──► D6 Frontend
                                                       │
                                                       ├──► D7 move_same_instance ──► D8 move_cross_instance
                                                       └──► D9 export_s3
D10 驗收（D6–D9 完成後）
```

| 階段 | 內容 |
|---|---|
| D1 | 兩個 Dockerfile 安裝 `pt-archiver`；migration 101；權限 seed；Settings 欄位與 readiness；route skeleton；`/dev/fd/3` 寫入驗證 |
| D2 | WHERE validator、EXPLAIN、`--dry-run`、preview token |
| D3 | task／run／event repository、OCC、並行 unique key、startup interrupt |
| D4 | adapter 與 runner：`purge`、Stop／sentinel、`--run-time`、輸出解析與保存 |
| D5 | scheduler、重驗、`skipped` 紀錄 |
| D6 | 前端頁面、Settings 區塊、i18n、routed page 測試 |
| D7 | `move_same_instance`：dest 相容檢查、`--ignore` |
| D8 | `move_cross_instance`：雙邊 Scope、dest 獨立 defaults file |
| D9 | `export_s3`：pipe 串流、gzip、multipart、max PK 追蹤、abort 清理 |
| D10 | nonprod 百萬列驗收與文件同步 |

排序理由：`purge` 只需單一連線，先用它把 preview、狀態機、runner、排程、停止與日誌這些共用骨架驗證完整，後面三個模式只需擴充參數與前置檢查。

## 驗收條件

1. 在 nonprod Aurora MySQL 建立 1,000,000 列、`id` 為 1–1,000,000 的測試表，`purge` 任務條件為 `id > 500000`（包含最大 `id`）：完成後 source 剩餘 500,000 列，`rows_deleted` = 500,000，`id = 1000000` 那一列也已刪除。
2. 同一個 `purge` 任務在執行中按 Stop：run 狀態為 `stopped`，重新執行後接續完成，總刪除數仍為 500,000，沒有重複刪除或遺漏。
3. 設定最長執行 1 分鐘的排程任務：該次 run 為 `time_limit_reached`，下一次排程自動接續，最終完成。
4. `move_same_instance` 搬移 500,000 列到同 instance 另一個 database 的 table：dest 新增 500,000 列，source 減少 500,000 列，兩邊 PK 集合不重疊且聯集等於原始資料。
5. `move_same_instance` 在執行中強制終止 backend process 後重跑：run 被標為 `interrupted`，重跑以 `--ignore` 完成，dest 無重複列、source 無殘留符合條件的列。
6. `move_cross_instance` 搬移 500,000 列到另一個 Connection：結果同第 4 點；使用者對 dest 沒有 DB Scope 時 preview 回 403。
7. `export_s3` 匯出 1,000,000 列：S3 物件解壓後列數為 1,000,000（加 1 行 header），可用 `LOAD DATA INFILE ... IGNORE 1 LINES` 載回且資料一致；source 列數不變；執行期間容器內除控制檔外沒有任何資料檔產生。
8. `export_s3` 執行中按 Stop：S3 不留下未完成物件（multipart 已 abort）。
9. WHERE 為 `1=1`、空字串、含 subquery、含 `SLEEP(1)` 時，preview 全部拒絕並回對應 error code。
10. 任務建立者被移除 `data_archive.execute` 後，下一次排程產生 `skipped` run，`skip_reason = permission_revoked`。
11. 同一張 source table 已有 running run 時，手動再觸發一次：新 run 停在 `queued`，前一個結束後才開始。
12. 功能旗標關閉時，建立任務、手動執行、排程觸發全部被拒絕或跳過；已在執行的 run 不受影響。
13. 輸出 log、audit、API response 中都找不到 connection 密碼。

## 測試計畫

| 層級 | 內容 | 預估數量 |
|---|---|---|
| Unit | WHERE validator 規則（每條規則正反案例） | +20 |
| Unit | argv 組裝（四種模式、參數範圍、密碼不在 argv） | +12 |
| Unit | 輸出解析：progress、statistics、why-quit（成功、time limit、sentinel） | +8 |
| Unit | 排程重驗每一項失敗的 skip_reason | +8 |
| Repository | 狀態機轉換、OCC、active_source_key unique、startup interrupt | +12 |
| Handler | 權限、雙邊 Scope、404 不洩漏 ID、preview token 過期／重用／被竄改 | +15 |
| Integration | 隔離 MySQL 8 fixture：purge 接續、Stop、run-time、move 中斷重跑、export 串流（S3 用 MinIO 或 fake） | +8 |
| Frontend | routed page：列表、建立流程、preview 失效、run 詳情 polling、Stop、權限 | +10 |

## 回滾計畫

- 功能旗標 `data_archive_enabled` 關閉即停止所有新 run 與排程；已執行中的 run 可在頁面 Stop。
- 程式回滾：revert 相關 commits；migration 101 的 down 只刪除新增的三張 table、權限與 Settings 欄位，不影響其他功能。
- 已執行的 `purge` 與 `move_*` 無法由平台回滾；`move_*` 的資料仍在 dest，可人工搬回。

## 已知限制

- Aurora 上沒有自動 replica lag 或負載保護，只能靠參數與人工 Stop。
- 平台以單副本部署為前提；scheduler 與 runner 未做 leader election（與其他 DBA tool 相同，見 `docs/TODOS.md`）。
- `export_s3` 重跑會產生新的完整匯出物件，不做增量。
- 不支援沒有 PRIMARY KEY 的 source table。
- 不支援 MySQL 5.7 以下：固定使用 `--no-safe-auto-increment`，在舊版本上可能造成重啟後 ID 重用。

## 檔案參考

| 檔案 | 變更 |
|---|---|
| `Dockerfile`、`backend/Dockerfile` | `install` 並 `COPY` `bin/pt-archiver` |
| `backend/migrations/101_data_archive.{up,down}.sql` | 新 table、權限 seed、Settings 欄位 |
| `backend/internal/dataarchive/` | 新 package：adapter、runner、scheduler、validator、preview、s3 streamer |
| `backend/internal/repository/data_archive.go` | task／run／event repository |
| `backend/internal/handler/data_archive.go` | API handlers |
| `backend/internal/handler/settings.go` | readiness 與 S3 設定 |
| `backend/cmd/server/main.go` | 註冊 routes、啟動 runner 與 scheduler |
| `backend/go.mod` | 新增 `github.com/aws/aws-sdk-go-v2/service/s3` |
| `frontend/src/modules/data-archive/` | 新模組 |
| `frontend/src/App.tsx`、`frontend/src/app/layout/AppShell.tsx` | route、導航、page help |
| `frontend/src/shared/i18n/resources/{en,zh-TW,zh-CN}.ts` | 文案 |
| `docs/reference/backend-api-and-permissions.md` | 新 API 與權限 |
| `docs/PROJECT_STATUS.md` | 各階段完成後更新 |
