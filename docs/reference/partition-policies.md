# 分區策略（Partition Policies）

替已經是分區表的 MySQL 資料表設定策略：最後一個分區快用完時，平台自動建立接下來的分區；也可以設定保留期限，把過期的舊分區刪除，或換出成獨立的資料表。
入口在「DBA 工具 › 分區管理」。

## 平台做什麼

- 讀取分區、建立、刪除與換出都使用連線的**讀寫帳號**（readwrite），與原生 DDL 工單相同。

- 每條策略每天檢查一次，從設定的小時（Asia/Taipei）起。檢查時**讀取目標庫上資料表實際的分區**，不使用 DB Metadata 的快照。
- **存檔不會觸發檢查**：新增、修改或重新啟用策略時，如果當天的檢查時間已經過了，當天就不再檢查，第一次檢查是隔天的那個時間；還沒到則是當天。要馬上檢查請用「立刻檢查」。
- 需要建立分區時，平台以連線的**讀寫帳號直接執行 `ALTER TABLE`，不經過工單**。授權來自設定策略的人（需要 `partition_policies.manage`）。
- 每次檢查都留下一筆執行紀錄（結果、原因、執行的 SQL）；有動作、被擋下或失敗時另寫入稽核日誌（`partition_policy_run`）。策略的新增、修改、刪除也寫入稽核日誌。
- 多個 app instance 同時運行時，以資料庫中的「今天已檢查」標記搶占，同一條策略一天只會被排程檢查一次。

## 支援的資料表

| 條件 | 說明 |
|---|---|
| 分區方式 | `RANGE`、`RANGE COLUMNS`（單一欄位） |
| 分區鍵是時間 | `TO_DAYS`、`UNIX_TIMESTAMP`、`TO_SECONDS`、`YEAR`、date／datetime／timestamp 欄位，或存時間戳／Snowflake ID 的整數欄位（判斷方式與[分區巡檢](db-metadata.md)相同） |
| 分區鍵是自增主鍵 | `RANGE(id)` 且該欄位是 `AUTO_INCREMENT` |
| 至少兩個有上界的分區 | 用最後兩個上界推算下一個分區的寬度 |

不支援：`LIST`／`HASH`／`KEY`、有子分區的表、分區鍵不是上述兩類的表、PostgreSQL。這些表無法建立策略，API 回 `422` 並說明原因。

## 設定

| 欄位 | 時間型 | 自增主鍵型 |
|---|---|---|
| `lead_value`（1–3650） | 最後上界距今少於這個天數時建立 | 目前的 `AUTO_INCREMENT` 距最後上界不足這麼多個分區的寬度時建立 |
| `create_count`（1–24） | 每次建立幾個分區。最後上界已經過期時會補到超過今天 | 同左，補到超過目前的 ID |
| `run_hour`（0–23） | 每天從幾點起檢查（Asia/Taipei），預設 3 |
| `enabled` | 停用後不再檢查；分區巡檢頁的告警不受影響 |

平台自動決定、不需要設定：

- **寬度**：沿用最後兩個上界的間隔（整月、整年或固定長度）。
- **名稱**：依最後幾個分區的名稱推算，接續同一套規則，例如 `p202612` → `p202701`、`part_2027_01`（以上界命名）→ `part_2027_02`、`p009` → `p010`。推不出規律時使用平台預設（以分區開始時間命名，如 `p202701`），預覽會標示 `name_inferred: false`。
- **語句**：沒有 `MAXVALUE` 分區用 `ADD PARTITION`；有的話用 `REORGANIZE PARTITION <maxvalue> INTO (...)` 把它切開，`MAXVALUE` 分區保留在最後。

## 保留與刪除舊分區

每條策略可以選擇「全部保留」（預設）或「刪除超過保留期限的分區」。每日檢查先建立分區，再處理保留，兩部分各留一筆執行紀錄（`action` 為 `create`／`drop`）。

| 欄位 | 說明 |
|---|---|
| `retention_mode` | `none`（預設，不處理）、`drop`（刪除）或 `exchange`（換出成獨立資料表，見下節） |
| `retention_unit`＝`days` | 整個分區的資料都早於 `retention_value` 天（上界 ≤ 現在 − N 天）才算過期。只適用分區鍵是時間的表 |
| `retention_unit`＝`partitions` | 只保留最近 `retention_value` 個**已結束**的分區，更早的算過期。時間型與自增主鍵型都適用 |
| `retention_auto` | `false`（預設）：平台只列出過期的分區，等 DBA 確認。`true`：每日檢查時直接執行 `DROP PARTITION` |

「已結束」的分區：時間型是上界已經過去；自增主鍵型是 `AUTO_INCREMENT` 已經到達或超過上界。**正在寫入的分區、之後的分區、`MAXVALUE` 分區，以及資料表最新的一個分區永遠不會被刪除。**

確認流程（`retention_auto = false`）：

1. 每日檢查發現過期的分區時，記錄一筆 `awaiting_confirmation`（`message` 是分區名稱、`sql_text` 是語句），不執行任何語句。清單的狀態篩選「有分區待確認刪除」可以找出這些策略。
2. DBA 在策略面板看到過期分區的清單（名稱、上界、MySQL 估計的列數）與語句，按「確認刪除」。
3. 平台重新讀取資料表，**只有當過期的分區和 DBA 確認的清單完全相同時才執行**；不同則回 `409 expired_set_changed`，什麼都不刪。

「立刻檢查」對 `retention_auto = true` 的策略會直接刪除，確認視窗會說明。刪除與建立一樣設定 `lock_wait_timeout`，等不到鎖就放棄。

依自增主鍵分區的表不能用 `days`：預覽的 `retention.reason_code` 與儲存時的錯誤代碼都是 `retention_days_needs_time_key`（`422`）。

## 換出成獨立資料表（`retention_mode = exchange`）

過期的分區不刪除，而是變成一張獨立的資料表，資料原封不動；之後要保留多久由 DBA 自行處理。確認流程、`retention_auto`、過期的判斷都和刪除相同，`POST /{id}/drop-expired` 也用來確認換出。

- 資料表名稱是 `<資料表>_<分區名>`，例如 `t_order_p202401`。
- `archive_database`：歸檔資料表放在哪個資料庫，留空是資料表自己的資料庫。必須是**同一個連線上已經存在**的資料庫；平台不建立資料庫。
- 每個分區依序執行四句，逐一設定 `lock_wait_timeout`：

  ```sql
  CREATE TABLE archive.t_order_p202401 LIKE app.t_order;
  ALTER TABLE archive.t_order_p202401 REMOVE PARTITIONING;
  ALTER TABLE app.t_order EXCHANGE PARTITION p202401 WITH TABLE archive.t_order_p202401;
  ALTER TABLE app.t_order DROP PARTITION p202401;
  ```

  `EXCHANGE` 只交換中繼資料、不搬動資料列（本機實測 30 萬列約 0.007 秒）。

失敗與中斷：

| 情況 | 平台的處理 |
|---|---|
| `EXCHANGE` 之前失敗（例如等不到鎖） | 剛建立的歸檔資料表是空的，平台移除它；分區不變，下次重試 |
| `EXCHANGE` 之後、`DROP PARTITION` 失敗 | 資料已在歸檔資料表，**不會被移除**。下次檢查看到「歸檔資料表存在、分區是空的」，只補做 `DROP PARTITION`（預覽標示 `resumes`） |
| 多個分區做到一半失敗 | 已完成的分區維持完成，執行紀錄的訊息寫明做到哪一個 |

平台不處理的情況（`retention.reason_code`，`detail` 帶名稱）：

| 代碼 | 情況 |
|---|---|
| `archive_database_missing` | 歸檔資料庫不存在 |
| `archive_table_exists` | 歸檔資料表的名稱已經被使用，而分區裡還有資料。平台不覆蓋也不沿用不是它剛建立的資料表 |
| `archive_name_too_long` | `<資料表>_<分區名>` 超過 64 個字元 |
| `instant_ddl_blocks_exchange` | 資料表做過 INSTANT 的欄位變更（加欄位或刪欄位）。MySQL 8.0 在整張表重建之前拒絕 `EXCHANGE PARTITION`（錯誤 1731） |

**INSTANT 欄位變更與 EXCHANGE**（本機 MySQL 8.0.46 實測）：INSTANT 之後才建立的分區同樣受影響；`REBUILD PARTITION` 單一分區沒有用；整張表 `OPTIMIZE TABLE` 或 `ALTER TABLE … ENGINE=InnoDB`（大表以 DDL 工單走 gh-ost／pt-osc）之後就能換出，策略不需要修改。平台以 `information_schema.INNODB_TABLES` 的 `INSTANT_COLS`／`TOTAL_ROW_VERSIONS` 事先判斷；讀寫帳號沒有 `PROCESS` 權限時看不到，改由 `EXCHANGE` 本身的錯誤 1731 辨識（執行紀錄為 `failed`、同一個原因代碼，剛建立的空歸檔表會被移除）。

執行紀錄的 `reason_code` 是 `exchange`（刪除則是 `drop`）。

## 平台不會自己處理的情況

| `reason_code` | 情況 | 處理方式 |
|---|---|---|
| `maxvalue_has_rows` | `MAXVALUE` 分區已經有資料。切開會搬動資料 | 以 DDL 工單處理（大表用 gh-ost／pt-osc）；清空後策略自動恢復 |
| `table_missing` | 資料表不存在或已不是分區表 | 刪除策略或修正資料表 |
| `not_range`／`unsupported_key`／`subpartitioned`／`interval_unknown` | 見「支援的資料表」 | 以 DDL 工單維護 |
| `connection_deleted` | 連線已刪除 | 刪除策略 |
| `lock_wait_timeout` | 資料表忙碌，`ALTER` 等不到 metadata lock 而放棄。沒有任何變更 | 隔天的檢查會再試，或按「立刻檢查」 |
| `connect_failed`／`read_failed`／`execute_failed` | 連不上、讀取或執行失敗；`message` 帶原因 | 依訊息處理 |

`MAXVALUE` 分區是否為空，是直接查該分區（`SELECT 1 FROM t PARTITION (p) LIMIT 1`），不使用 `information_schema` 的估計列數。
`ALTER` 執行前設定 `lock_wait_timeout`，使用「DDL 原生等鎖秒數」設定，與原生 DDL 工單相同。

## API

Base：`/api/dba-tools/partition-policies`。需要對該連線有 DB Scope。

| Method / Path | 權限 | 說明 |
|---|---|---|
| `GET /` | `partition_policies.read` | 策略清單，每筆帶最近一次執行紀錄 `last_run` |
| `GET /{id}/runs` | `partition_policies.read` | 最近 50 筆執行紀錄 |
| `POST /preview` | `partition_policies.manage` | 以即時分區計算這組設定現在會做什麼：`decision`（`action`＝`none`／`create`／`blocked`、`sql`、`partitions`）、`can_save` |
| `POST /` | `partition_policies.manage` | 建立。同一張表已有策略回 `409 policy_exists`；無法維護的表回 `422` 與原因代碼 |
| `PUT /{id}` | `partition_policies.manage` | 修改 `lead_value`、`create_count`、`run_hour`、`enabled` |
| `DELETE /{id}` | `partition_policies.manage` | 刪除策略與其執行紀錄；已建立的分區不受影響 |
| `POST /{id}/run` | `partition_policies.manage` | 立刻檢查一次，需要時直接執行。回傳建立部分的執行紀錄；有設定保留時另帶 `drop_run` |
| `POST /{id}/drop-expired` | `partition_policies.manage` | 確認刪除過期的分區。body `{"partitions": [...]}` 是預覽顯示的名稱；與目前過期的分區不同時回 `409 expired_set_changed` |

執行紀錄的 `outcome`：`no_action`（分區足夠／沒有過期的分區）、`executed`（已執行，`message` 是建立或刪除的分區名稱、`sql_text` 是語句）、`awaiting_confirmation`（有過期的分區等待確認）、`blocked`、`failed`。`no_action` 與 `awaiting_confirmation` 不寫入稽核日誌。

預覽（`POST /preview`）的請求可帶保留設定，回應多一個 `retention`：`action`（`off`／`none`／`drop`／`blocked`）、`partitions`（名稱、上界、估計列數）、`sql`、`closed`（已結束的分區數）、`kept`。

連不上目標庫與帳號被拒的回應沿用[統一的連線失敗回應](backend-api-and-permissions.md)（`424 target_unreachable`、`422 target_account_rejected`）。

## 相關：工單的執行計畫

人工以 DDL 工單做同一件事時，`REORGANIZE PARTITION` 一般會交給 gh-ost／pt-osc。例外是「只把 `MAXVALUE` 分區切成數個、最後一個仍是 `MAXVALUE`」而且該分區是空的：建立執行計畫時平台會到目標庫確認，確認後選原生執行（原因 `partition_split_empty_maxvalue`），因為這種情況不搬動資料。

## 資料表

- `partition_policies`：每張表一筆（`uk_partition_policies_table`）。`key_kind` 是建立當下判斷的分區鍵類型（`time`／`auto_increment`），決定 `lead_value` 的單位。
- `partition_policy_runs`：執行紀錄，隨策略刪除。`action` 區分建立與刪除（migration `120`）。
- 保留設定在 `partition_policies` 的 `retention_mode`、`retention_value`、`retention_unit`、`retention_auto`（migration `120`）與 `archive_database`（migration `121`）。
