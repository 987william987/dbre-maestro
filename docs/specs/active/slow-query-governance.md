# 慢查詢治理（Slow Query Governance）

狀態：實作中（2026-11-17）

## 背景

慢查詢由 `dba_scripts_tool/lambdas/aurora_monitor` 收集到 meta DB 的 `<env>_dbms` schema（prod `mainnet_dbms`、測試 `testnet_dbms`，與 maestro 自己的 DB 在同一台 MySQL）。每個 SQL pattern 以 `pattern_hash`（正規化後 SQL 的 MD5，32 碼小寫 hex）識別，並有治理狀態。Lambda 每小時 / 每日發 Lark 卡片（由 maestro 同一個 Lark app 發送）。

本功能在 maestro 提供：治理頁（清單、詳情、趨勢圖、改狀態）與 Lark 卡片按鈕回呼（認領 / 已知 / 已修復）。圖表用前端既有的 recharts 自畫，不嵌 Grafana。

## 資料來源（唯讀結構，由 Lambda 維護，maestro 不建表、不做 migration）

`<schema>.slow_query_patterns`（每個 pattern 一列）

| 欄位 | 型別 | 說明 |
|---|---|---|
| pattern_hash | CHAR(32) PK | |
| engine | VARCHAR(32) | `aurora-mysql` / `aurora-postgresql` |
| query_pattern | MEDIUMTEXT | 正規化 SQL |
| sample_query | MEDIUMTEXT | 一筆原始 SQL |
| first_seen / last_seen | DATETIME(3) | UTC |
| status | ENUM('new','optimizing','known','resolved','regressed') | 預設 new |
| owner | VARCHAR(64) | |
| ticket_url | VARCHAR(512) | |
| note | VARCHAR(1024) | |
| mute_until | DATETIME NULL | known 的靜音到期 |
| resolved_at | DATETIME NULL | |
| status_updated_at | DATETIME NULL | |
| status_updated_by | VARCHAR(64) | |
| notified_at | DATETIME NULL | Lambda 用，maestro 不寫 |

`<schema>.slow_query_hourly`（每小時彙總）：`bucket_hour DATETIME`、`cluster_identifier`、`db_instance`、`dbname`、`db_user`、`pattern_hash`、`engine`、`cnt INT`、`sum_duration_ms DECIMAL`、`max_duration_ms DECIMAL`；PK `(bucket_hour, cluster_identifier, db_instance, dbname, db_user, pattern_hash)`，索引 `(pattern_hash, bucket_hour)`。

時間一律 UTC 存放；API 回傳 RFC3339（UTC，`Z`）。

## 設定

- `SLOW_QUERY_DSN`：連到 aurora_monitor schema 的完整 MySQL DSN，格式同 `DB_DSN`，database 為 prod `mainnet_dbms`、測試 `testnet_dbms`（例：`<app_user>:<password>@tcp(<host>:3306)/mainnet_dbms?parseTime=true&charset=utf8mb4&loc=UTC`）。與 `DB_DSN` 等 DB 存取設定一樣放在 AWS Secrets Manager 的 secret payload，本機開發可用環境變數；啟動時先讀環境變數，`AWS_SM_ENABLE=true` 時 payload 中非空的值會覆蓋。啟動時以 MySQL driver 解析，無法解析或缺 database name 即啟動失敗（錯誤訊息不含 DSN 與密碼），並一律強制 `parseTime=true`、`loc=UTC`。空字串表示未啟用。
- 設定後另開一個小型連線池（max open 5、max idle 2），查詢不加 schema 前綴的 `slow_query_patterns`／`slow_query_hourly`；DSN 可重用已授權的 app user（見「DB 授權」）。
- 未啟用時 `GET /status` 回 `200 {"enabled": false}`，其他 API 回 `404 {"error":"slow query governance is not enabled"}`。不使用 5xx，避免前端共用 apiClient 顯示全域「服務暫時無法使用」與觸發 5xx 告警。前端先呼叫 `/status`，未啟用時只顯示中性提示，不呼叫其他 API。

## 權限

新 migration 新增 `slow_query.read`、`slow_query.write`（category 沿用 data archive 的寫法），授權給 `dba` 群組；admin（全權限群組）自動擁有。

## API（`/api/dba-tools/slow-queries`，掛 `requireAuth`、`RequireActiveUser`、`InjectPermissions`）

共通查詢參數：`from`、`to`（RFC3339；預設 `to=now`、`from=to-24h`；`to-from` 上限 90 天）。

| 方法 | 路徑 | 權限 | 說明 |
|---|---|---|---|
| GET | `/status` | read | 是否已啟用，回傳 `{"enabled": true}` 或 `{"enabled": false}`，一律 200 |
| GET | `/summary` | read | 各顯示狀態數量與總量 |
| GET | `/trend` | read | 每小時總耗時 / 次數，依顯示狀態分組；可帶 `pattern`（hash 前綴）只看單一 pattern |
| GET | `/daily-new` | read | 每天新出現 pattern 數 |
| GET | `/clusters` | read | 範圍內有慢查詢的 cluster 清單（篩選用），回傳 `{"items": ["..."]}` |
| GET | `/patterns` | read | pattern 清單（分頁） |
| GET | `/patterns/{hash}` | read | 單一 pattern 詳情（完整 SQL） |
| GET | `/patterns/{hash}/trend` | read | 單一 pattern 每小時趨勢 |
| PATCH | `/patterns/{hash}` | write | 改狀態與治理欄位 |

### 顯示狀態（display_status）

| display_status | 條件 |
|---|---|
| `new` | status='new' 且 first_seen 在範圍內 |
| `untriaged` | status='new' 且 first_seen 早於範圍起點 |
| `optimizing` | status='optimizing' |
| `known` | status='known' 且（mute_until IS NULL 或 mute_until >= NOW()） |
| `mute_expired` | status='known' 且 mute_until < NOW() |
| `resolved` | status='resolved' |
| `regressed` | status='regressed' |

前端標示與 Lark 卡片一致：🆕 新出現、🟡 待分類、🔧 處理中、✅ 已知可忽略、⏰ 靜音到期、✔️ 已修復、🔁 復發。

### GET /summary

```json
{"counts": {"new": 3, "untriaged": 8, "optimizing": 1, "known": 2, "mute_expired": 0, "resolved": 5, "regressed": 0},
 "total_cnt": 1429, "total_sec": 1505.55}
```

`new` / `untriaged` / `mute_expired` 只算範圍內有出現（slow_query_hourly 有列）的 pattern；`optimizing` / `known` / `resolved` / `regressed` 為全部數量。`total_cnt` / `total_sec` 為範圍內所有 pattern 的總和。

### GET /trend?pattern=

```json
{"items": [{"bucket_hour": "2026-11-17T01:00:00Z", "display_status": "untriaged", "cnt": 30, "total_sec": 18.46}]}
```

### GET /daily-new

```json
{"items": [{"day": "2026-11-16", "count": 10}]}
```

`day` 以 UTC+8 日期分組（`DATE(first_seen + INTERVAL 8 HOUR)`）。

### GET /patterns

參數：`status`（逗號分隔的 display_status，可省略；未知值回 400）、`cluster`、`q`（符合 `^[0-9a-f]{4,32}$` 視為 hash 前綴，否則對 query_pattern 做 `LIKE %q%`）、`sort`（`total_sec` 預設 / `cnt` / `avg_sec` / `max_sec` / `last_seen`）、`limit`（預設 50，超過 200 截為 200）、`offset`；未知 `sort` 回 400。只列範圍內有出現的 pattern，**但** optimizing / regressed 即使範圍內沒出現也要列（統計為 0）；帶 `cluster` 篩選時這類無統計的列不列出（無法判斷屬於哪個 cluster）。`/trend` 的 `pattern` 與 `q` 一樣只接受 4～32 碼小寫 hex。

```json
{"total": 37, "items": [{
  "pattern_hash": "44c48623c8fc2a41bf642668cf010878", "engine": "aurora-mysql",
  "status": "new", "display_status": "untriaged",
  "owner": "", "ticket_url": "", "note": "", "mute_until": null, "resolved_at": null,
  "first_seen": "2026-11-16T06:30:00Z", "last_seen": "2026-11-17T01:10:00Z",
  "clusters": ["aws-tyo-v2-history-mysql-prod"], "users": ["jphistoryserverv2rw"],
  "cnt": 3, "total_sec": 19.3, "avg_sec": 6.43, "max_sec": 10.0,
  "active_hours": 2, "persistence_pct": 8,
  "query_preview": "select id, user_id, ... (前 300 字)"}]}
```

`persistence_pct = round(active_hours / max(範圍小時數, 1) * 100)`。

### GET /patterns/{hash}

清單欄位 + `query_pattern`（完整）、`sample_query`、`status_updated_at`、`status_updated_by`。`{hash}` 必須是 32 碼小寫 hex，否則 400；不存在 404。

### GET /patterns/{hash}/trend

```json
{"items": [{"bucket_hour": "2026-11-17T01:00:00Z", "cnt": 3, "total_sec": 19.3, "max_sec": 10.0}]}
```

### PATCH /patterns/{hash}

```json
{"status": "optimizing", "owner": "william", "ticket_url": "https://...", "note": "加索引", "mute_until": "2026-12-17T00:00:00Z"}
```

- `status` 必填，只接受 `new` / `optimizing` / `known` / `resolved`（`regressed` 只由 Lambda 設定）。
- `known` 沒帶 `mute_until` 時預設 NOW()+30 天；改成非 `known` 狀態時清除 `mute_until`；`resolved` 一律設 `resolved_at = NOW()`；其他狀態不動 `resolved_at`。
- `owner` / `ticket_url` / `note` 沒帶就維持原值，有帶才覆寫。NOW() 由應用程式以 UTC 傳入，不依賴 MySQL session time zone。
- `owner` ≤ 64、`ticket_url` ≤ 512（空字串或 http/https URL）、`note` ≤ 1024。
- 一律寫 `status_updated_at = NOW()`、`status_updated_by = <maestro 使用者名稱>`。
- 寫 maestro 稽核紀錄（AuditRepo.Log）：action `slow_query_status_update`、resource `slow_query_pattern`，details 含 `pattern_hash`、`old_status`、`new_status`、`source`（`web` / `lark`）。
- 回傳更新後的詳情。

## Lark 卡片按鈕

Lambda 卡片每個 pattern 一個 JSON 2.0 `overflow`（「⋯」選單，建議）。三個選項共用 `behaviors: [{"type":"callback","value":{...}}]`，value 不帶 status；選到的狀態由 Lark 放在 `event.action.option`（`optimizing` / `known` / `resolved`，`event.action.tag` 為 `overflow`）：

```json
{"action": "slow_query_status", "pattern_hash": "<32 碼>"}
```

舊卡片的按鈕（`button`，value 自帶 `"status": "optimizing" | "known" | "resolved"`）仍照常接受。狀態取值：value 的 `status` 非空就用它，否則用 `option`；不屬於三者或 hash 不是 32 碼小寫 hex 一律 toast error、不改資料。HTTP callback 與長連線兩條入口都會解析 `option`。

maestro 的 `HandleLarkCardAction` 在解析工單 action **之前**辨識 `action == "slow_query_status"`：

1. 以 operator（open_id / union_id）用 `GetByLarkOperator` 找 maestro 使用者；找不到或沒有 `slow_query.write` → toast error（「請先綁定 Lark 帳號」/「沒有權限」），不改資料。
2. 依 status 更新（規則同 PATCH）：`optimizing` 時 `owner = 使用者名稱`（認領）；`known` 的 `mute_until = NOW()+30 天`；`resolved` 設 `resolved_at`。
3. 寫稽核紀錄；回傳 toast success（例：「已將 pattern 44c48623c8fc 標記為處理中」），**不回傳 card**（卡片內容不變）。

## DB 授權（maestro 帳號，需 DBA 手動執行）

```sql
GRANT SELECT ON mainnet_dbms.slow_query_patterns TO 'maestro_app_prod'@'%';
GRANT SELECT ON mainnet_dbms.slow_query_hourly TO 'maestro_app_prod'@'%';
GRANT UPDATE (status, owner, ticket_url, note, mute_until, resolved_at, status_updated_at, status_updated_by)
  ON mainnet_dbms.slow_query_patterns TO 'maestro_app_prod'@'%';
```

測試環境同理（`testnet_dbms`、測試版 maestro 的帳號）。

## 前端

- 路由 `/dba-tools/slow-queries`（`RoleRoute` 需 `slow_query.read`），導覽放在 DBA Tools 群組；支援 `?pattern=<hash>` 直接開啟該 pattern 詳情（Lark 卡片連結用）。
- 版面：時間範圍（24h / 7d / 30d）→ 狀態數量卡片（點擊即篩選）→ 兩張圖（每小時總耗時依狀態堆疊、每天新出現 pattern 數）→ 篩選列（狀態、cluster、搜尋）→ pattern 清單（每頁 20 筆，與其他列表頁一致）→ 詳情（完整 SQL 可複製、範例 SQL、統計、單一 pattern 趨勢圖、治理表單；沒有 `slow_query.write` 時表單唯讀）。
- 三種語系（en / zh-TW / zh-CN）。
