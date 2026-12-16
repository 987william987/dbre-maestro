# DB Metadata

DB Metadata 模組把外部資料庫資產資訊同步成平台內可查的快照，分成 Inventory 與 Objects 兩條線。

## 兩類快照

| 類型 | 資料來源 | 用途 |
|---|---|---|
| Inventory | AWS API | 雲端實例、cluster、engine、endpoint 總覽 |
| Objects | 實際 DB connection metadata | database / schema / table 等物件快照 |

## 頁面入口

| 頁面 | Route | 權限 |
|---|---|---|
| Inventory | `/db-metadata/inventory` | `db_metadata.read` |
| Objects | `/db-metadata/objects` | `db_metadata.read` |
| Partitions | `/db-metadata/partitions` | `db_metadata.read` |

## 展示資料來源

這兩個頁面展示時，查的是平台 Meta DB 中的 snapshot，不是每次打開頁面都去即時掃外部 DB。

這個設計的好處是：

- UI 較穩定
- 避免每次開頁面都直連所有實例
- 可接受掃描失敗與重試，不會直接卡住頁面

## Inventory API

### `GET /api/db-metadata/inventory`

Query parameters：

| 參數 | 型別 | 預設 |
|---|---|---|
| `engine` | `string` | 空 |
| `limit` | `number` | `200` |

回傳會額外計算：

- `mapping_status`
- `mapping_connections`

目前 mapping 主要用 endpoint 與 DB Connections 的 readonly / readwrite host 做比對。

## Object API

### `GET /api/db-metadata/objects`

Query parameters：

| 參數 | 型別 | 預設 |
|---|---|---|
| `db_connection_id` | `number` | 空 |
| `limit` | `number` | `0` |

Object list 在輸出前還會再經過設定過濾：

- `db_metadata_object_enabled`
- `db_metadata_object_enabled_connection_ids`

若 object scan 關閉，或未選任何 connection，頁面結果會是空集合。

每筆 object 帶 `instant_row_versions`（InnoDB `TOTAL_ROW_VERSIONS`，分區表取各分區最大值）。MySQL 8.0.29 以前或非 MySQL 為 `null`。上限 64：達到後 `ALGORITHM=INSTANT` 會失敗、未指定演算法的 ALTER 會重建表；Objects 頁 ≥52 標黃、≥58 標紅。重建表（gh-ost／pt-osc 的 `ENGINE=InnoDB`，或小表 `ALTER TABLE … FORCE`）可歸零。

### 碎片率（可回收空間）

每筆 object 另帶 `fragmentation_bytes`（重建表可拿回的空間）與 `fragmentation_ratio`（0–1）；沒有量測時為 `null`，畫面顯示「—」。資料來自同一次排程掃描（migration `115`）。

| 資料庫 | 來源 | 比例 | 限制 |
|---|---|---|---|
| MySQL | `information_schema.TABLES.DATA_FREE`：表空間中整塊空出來的區段，資料與索引合計 | `DATA_FREE ÷ (資料 + 索引 + DATA_FREE)` | 只算整塊空出的區段（範圍刪除、刪索引後）；零散刪除留下的半空頁面不計入，實測刪除分散的 60% 列後數值不變，所以是下限。表與索引無法分開 |
| PostgreSQL | 依統計資訊估算（`pg_stats` 欄位寬度、`reltuples`、fillfactor）表與 B-tree 索引「應佔的頁數」，與實際頁數相比；分區加總到父表 | `估計碎片 ÷ (資料 + 索引)`，另有 `table_fragmentation_ratio`、`index_fragmentation_ratio` 與 `index_fragmentation_bytes` | 估計值，需要 `ANALYZE` 過的統計資訊（沒有則不量測）；TOAST 壓縮的欄位與去重後的索引（PG 13+，重複值多的索引）會被低估；運算式索引與非 B-tree 索引不估。不需要 extension，也不讀表資料 |

Objects 頁新增「碎片率」與「可回收空間」兩欄，皆可排序。碎片率 ≥30% 標黃、≥50% 標紅，但只在可回收空間達 1 GiB 時才上色：小表的比例常因預先配置的空間而偏高（例如 4 MB 的表顯示 53%），沒有處理的必要。處理方式：MySQL 用 `OPTIMIZE TABLE` 或重建表（gh-ost／pt-osc），PostgreSQL 用 pg_repack 或 `VACUUM FULL`，索引可用 `REINDEX CONCURRENTLY`。

估算的準確度由 `make test-db-metadata-bloat-integration` 對真實 PostgreSQL 驗證（刪除 60% 列的表估為約 60%）。

## Partition API

### `GET /api/db-metadata/partitions`

Query parameter：`db_connection_id`（選填）。與 Object API 套用相同的 object scan 範圍過濾。回傳 `items`、`total`、`connection_options`、`alert_days`、`suggest_count`。

每筆為一張 MySQL 分區表：分區方式、運算式、子分區方式、分區鍵欄位型別與是否自增、`AUTO_INCREMENT`，以及各分區名稱／上界（`PARTITION_DESCRIPTION`）／估計列數。`assessment` 在讀取時依當下時間與設定計算，並依 critical → warning → ok → info 排序：

| 類型 | 判斷 |
|---|---|
| 時間型 RANGE（`TO_DAYS`、`UNIX_TIMESTAMP`、`TO_SECONDS`、`YEAR`、`RANGE COLUMNS` 的 date/datetime/timestamp 單欄，或整數欄位存秒／毫秒時間戳、Snowflake ID（`(unix_ms - db_metadata_snowflake_epoch_ms) << db_metadata_snowflake_shift`，預設對應常見 Snowflake ID 產生器的 `1600000000000` 與 `22`，例如 `t_order` 的 `RANGE(id)`）：至少兩個上界、都落在 1971–2200 年且同一時刻，例如皆為 UTC+8 午夜） | 最後上界距今少於 `db_metadata_partition_alert_days` 天為 critical；無 MAXVALUE 且已過期代表寫入會失敗（ERROR 1526） |
| 自增主鍵 RANGE | `AUTO_INCREMENT` 距最後上界不足一個分區寬度為 critical |
| 其他數字型 RANGE | 最後一個有上界的分區已有資料為 warning |
| 任一 RANGE | MAXVALUE 分區已有資料為 critical |
| LIST／HASH／KEY | info，僅列出 |

critical／warning 會附修復 SQL：依最後兩個上界推算週期（整月／整年或固定間隔），產生 `db_metadata_partition_suggest_count` 個新分區（過期時補到超過今天）；有 MAXVALUE 用 `REORGANIZE PARTITION`，否則 `ADD PARTITION`。分區名稱為自動產生，需依命名慣例調整。

分區巡檢在 object scan 同一次執行、同一連線中以獨立查詢收集，並以 `information_schema_stats_expiry = 0` 取得即時的 `AUTO_INCREMENT` 與分區列數；分區查詢失敗時保留上一次的分區快照，不影響 object 快照。

## Object Scan 支援資料庫

目前 object snapshot 支援：

- `mysql`
- `postgres`
- `postgresql`

Redis 不會進 object snapshot 清單。

## PostgreSQL 掃描注意事項

PostgreSQL metadata 掃描目前會避開 AWS RDS 的 `rdsadmin` database，因為那是 AWS 系統庫，不適合作為一般 metadata 掃描目標。

## 去重與匹配

目前 inventory 與 objects 是 snapshot 模型，平台以掃描結果入庫後再展示。這代表：

- 前端展示大多來自平台 MySQL 中的 snapshot
- 不會在每次打開頁面時同步直連所有外部 DB
- 掃描失敗會記錄在後端日誌，而不是直接把錯誤灌進 UI 清單

若未來遇到：

- 重複實例
- endpoint 改名
- 實例下線

匹配邏輯應以穩定識別資訊優先，再退回 endpoint / host 比對；但目前實作仍以最小改動為主，主要依 connection host 與 snapshot endpoint 對照。

## 掃描排程

後端啟動時會啟動兩個 background jobs：

- `DBMetadataInventoryJob`
- `DBMetadataObjectJob`

掃描時間由 Settings 的 cron 表達式決定。

## 相關設定

| Key | 用途 |
|---|---|
| `db_metadata_inventory_enabled` | 是否啟用 inventory scan |
| `db_metadata_inventory_regions` | 掃描 region |
| `db_metadata_inventory_engines` | 掃描 engine 類型 |
| `db_metadata_inventory_cron` | inventory scan cron，例如 `0 9 * * *` |
| `db_metadata_object_enabled` | 是否啟用 object scan |
| `db_metadata_object_enabled_connection_ids` | object scan 目標 connection |
| `db_metadata_object_cron` | object scan cron，例如 `0 10 * * *` |
| `db_metadata_cron_timezone` | metadata scan cron 時區 |

## 相關文件

- [平台 Settings](settings.md)
- [DB Connections](db-connections.md)
- [架構總覽](../explanation/architecture-overview.md)
