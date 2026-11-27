---
status: active
---

# 慢查詢治理搬遷到 maestro（Lambda 只負責收集）

> 狀態：已完成（2026-11-27，M0～M5 皆上線；nonprod 與 prod 同日切換）
> 前置規格：[慢查詢治理（Slow Query Governance）](slow-query-governance.md)
> 相關 repo：`devops/dba_scripts_tool`（`lambdas/aurora_monitor`）

## 目標

慢查詢功能拆成兩層，各自只做一件事：

| 層 | 負責 | 程式 |
|---|---|---|
| 收集 | 訂閱 RDS slow log → 解析 → 正規化並算 `pattern_hash` → 寫入 `<env>_dbms.slow_queries` | Lambda（Python，維持現狀） |
| 治理 | 每小時彙總、復發判定、每日 / 每週摘要卡片、狀態治理（治理頁、Lark 卡片回呼） | maestro（Go，本規格新增前三項） |

現況治理規則分散在兩邊：狀態判定與卡片在 Lambda，改狀態與治理頁在 maestro，改一個規則常要兩個 repo 一起動。搬遷後規則只在 maestro。

### 不在本規格範圍

- **分區維護**（依 `data_retention_policies` 預建 / 刪除 `slow_queries`、`slow_query_hourly`、`long_transaction_events` 的分區）：之後另做成 maestro 的獨立功能。Lambda 的分區維護隨每日排程在 M3 **一併刪除**；在 maestro 功能上線前由 DBA 手動處理。2026-11-27 DBA 已手動補到：`slow_queries`（日分區、保留 30 天）到 **2027-01-31**（`p20270131`），`slow_query_hourly`、`long_transaction_events`（月分區、保留 365 天）到 2027-02（`p202702`）；過期分區每週手動刪除。
- 多副本：maestro 目前單副本，排程不做 leader 選舉。
- 單一依賴：maestro 停機期間彙總與卡片暫停，恢復後補做（見「排程」），不另做備援。
- 長事務告警（另一支 Lambda）。

## 現況盤點與去向

`lambdas/aurora_monitor` 中與治理相關的部分：

| 功能 | 現況（檔案 / 排程，Asia/Taipei） | 去向 |
|---|---|---|
| 正規化與 `pattern_hash` | `parsers.py`，consumer 寫入時已算好（`storage.py` 一併寫入） | 留在 Lambda，不變 |
| 補空 `pattern_hash` | `slow_query_rollup.fill_missing_hashes`，每小時 | **刪除**：只為搬遷資料與舊版 consumer 寫入的列；2026-11-26 查 prod、nonprod 皆 0 筆 |
| 每小時彙總 | `slow_query_rollup.rollup`，每小時 `:10` | maestro |
| 已修復又出現 → 復發 | `slow_query_governance.mark_notified`，每小時 | maestro |
| 標記已推播（`notified_at`） | 同上 | **不搬**：只給每小時卡片用，每小時卡片已於 2026-11-26 關閉（`SLOW_QUERY_HOURLY_CARD=false`）；欄位保留不動 |
| 每小時卡片 | `slow_query_governance.run_hourly` | **不搬**（已關閉） |
| 每日摘要 | `lark_hourly_report.run_daily_digest`，每天 10:00，發「DBA 巡檢與通知」群 | maestro |
| 每週摘要 | `lark_weekly_report`，每週一 09:00，prod 發「数据库优化」群 | maestro（群組改由 Settings 頁設定） |
| 分區維護 | 每日摘要前執行 | **刪除**，之後由 maestro 獨立功能取代（見上） |

## 設計

### 排程

maestro 啟動時開一個背景 goroutine（沿用 `runScheduler` / `runScheduledSQLReportScheduler` 的寫法），依 Asia/Taipei 時間觸發：

| 工作 | 時間 | 內容 |
|---|---|---|
| `rollup` | 每 10 分鐘（2026-11-27 起；原為每小時 `:10`） | 彙總 + 復發判定；治理頁最多落後約 10 分鐘 |
| `daily_digest` | 每天 10:00 | 先跑一次 `rollup`，再發每日摘要 |
| `weekly_digest` | 每週一 09:00 | 先跑一次 `rollup`，再發每週摘要 |

- 執行紀錄寫在 maestro 自己的 DB（新 migration）：`slow_query_job_runs(job, period_key, started_at, finished_at, status, message_id, error)`，`(job, period_key)` 唯一。`period_key` 為該次對應的時段（例：`daily` 用 `2026-11-26`、`weekly` 用 ISO 週 `2026-W48`、`rollup` 用 10 分鐘的格，如 `2026-11-27T09:10`）。
- **不重複發**：發卡片前先寫入 `(job, period_key)`，已存在且成功就跳過；maestro 在 10:00 前後重啟不會重發。
- **漏跑補做**：啟動時檢查今天的 `daily_digest`、本週的 `weekly_digest`，若已過排定時間且沒有成功紀錄，且距排定時間不超過 6 小時，就補發一次；超過就不補（隔太久的摘要沒有意義），只記錄。發送失敗（例如 chat id 未填、Lark 錯誤）記為 failed，窗口內每 15 分鐘重試一次。`rollup` 本身重算最近 3 個整點小時，停機不超過 3 小時會自動補齊；更久的可由手動 API 指定區間重算。
- 每個工作在 Settings 頁單獨開關（見「設定」），搬遷期間用來與 Lambda 並行、切換。

### 每小時彙總（從 `slow_query_rollup.py` 移植）

以整點為邊界、`GROUP BY` 後 upsert，重跑同一區間結果相同（冪等），與 Lambda 同時執行也安全。區間 = `[floor_hour(now) - 3h, floor_hour(now) + 1h)`（CloudWatch subscription 可能延遲或重送）。

```sql
INSERT INTO slow_query_hourly
    (bucket_hour, cluster_identifier, db_instance, dbname, db_user, pattern_hash, engine,
     cnt, sum_duration_ms, max_duration_ms)
SELECT DATE_FORMAT(log_time, '%Y-%m-%d %H:00:00'), cluster_identifier, db_instance, dbname, db_user,
       pattern_hash, ANY_VALUE(engine), COUNT(*), SUM(duration_ms), MAX(duration_ms)
FROM slow_queries
WHERE log_time >= ? AND log_time < ? AND pattern_hash <> ''
GROUP BY 1, cluster_identifier, db_instance, dbname, db_user, pattern_hash
ON DUPLICATE KEY UPDATE engine = VALUES(engine), cnt = VALUES(cnt),
    sum_duration_ms = VALUES(sum_duration_ms), max_duration_ms = VALUES(max_duration_ms);

INSERT INTO slow_query_patterns (pattern_hash, engine, query_pattern, sample_query, first_seen, last_seen)
SELECT pattern_hash, ANY_VALUE(engine), ANY_VALUE(query_pattern), ANY_VALUE(slow_query), MIN(log_time), MAX(log_time)
FROM slow_queries
WHERE log_time >= ? AND log_time < ? AND pattern_hash <> ''
GROUP BY pattern_hash
ON DUPLICATE KEY UPDATE first_seen = LEAST(first_seen, VALUES(first_seen)),
    last_seen = GREATEST(last_seen, VALUES(last_seen));
```

時間以 DB 的 `UTC_TIMESTAMP()` 為準（與 Lambda 的 `db_now` 相同），不用 maestro 主機時間。

### 復發判定

彙總完成後執行（取代 `mark_notified` 的復發部分）：

```sql
UPDATE slow_query_patterns
SET status = 'regressed', status_updated_at = UTC_TIMESTAMP(), status_updated_by = 'auto'
WHERE status = 'resolved' AND last_seen > resolved_at;
```

寫入稽核紀錄（沿用治理頁 PATCH 的 `AuditRepo`，`source = "scheduler"`），每個轉為復發的 pattern 一筆。

### 每日 / 每週摘要（從 `slow_query_governance.py` 移植）

**統計**：沿用 Lambda 的 `STATS_SQL`（以 pattern 為單位，從 `slow_query_hourly` 算「本區間」次數 / 總耗時 / 最大耗時、前一個同長度區間次數、近 7 天出現時數），區間每日 24 小時、每週 7 天；處理中與復發的 pattern 即使區間內沒出現也列出。排除的 user / cluster 只作用在彙總列。

**分類**：直接移植 Lambda `classify_digest`（`classifySlowQueryDigest`；new 且首次出現在區間內 → 新出現、其餘 new → 待分類、known 且靜音到期 → 靜音到期，規則與治理頁的 `slowQueryDisplayStatusSQL` 相同）；新出現 / 待分類 / 靜音到期只列區間內有出現的，resolved 且未再出現不列。各區塊依區間總耗時排序。

**卡片版面**：與目前 v2.3 相同（Lark card JSON 2.0）：
- 摘要列：總筆數、總耗時
- 「需要處理」：復發、新出現、待分類、靜音到期，各取前 10 個，每個 pattern 一列資訊 + 可展開的 SQL（`collapsible_panel`，摘要卡 SQL 截 1000 字）+ 圖示連結（🛠 maestro、📈 Grafana）；超過 10 個附「其餘 N 個」連結到治理頁
- 「已在追蹤」：處理中（7 天未出現提示可標 resolved）、已知只列總數
- 頁尾圖例；顏色：有復發 red、有新出現 orange、否則 blue
- 上限：單卡 200 個元件（巢狀也算）、28 KB，超過時從各區塊尾端減少項目
- 摘要卡不放狀態選單（元件數上限），到治理頁標記

`notification.Client` 目前只送平台自己的卡片格式（`BuildCardContent`），需新增送出原始 card JSON（`msg_type=interactive`，`content` 為完整 JSON 2.0）的方法。發送用 maestro 既有的 Lark app，與目前 Lambda 發卡片的是同一個 app，兩個巡檢群都已有這個 bot。

**連結**：maestro 連結改為相對自身（`<MAESTRO_BASE_URL>/dba-tools/slow-queries?pattern=<hash>`）；Grafana 連結沿用 `aws-aurora-slow-query-cw` 大盤加 `var-pattern`、`var-datasource`。

### 手動 API（`/api/dba-tools/slow-queries/jobs`，`slow_query.write`）

| 方法 | 路徑 | 說明 |
|---|---|---|
| POST | `/rollup` | body `{from, to}`（RFC3339，上限 30 天，依天切段）重算區間；不帶則跑預設區間 |
| GET | `/digest/{daily\|weekly}/preview` | 回傳卡片 JSON，不發送、不重算（比對 / 調版面用；權限 `slow_query.read`） |
| POST | `/digest/{daily\|weekly}/send` | 立即發送（背景執行，回 `202` + `run_id`），算作本期摘要；本期已發回 409，帶 `force=true` 才會另發一次 |
| GET | `/runs` | 最近的執行紀錄 |

### 設定（Settings 頁「慢查詢治理」區塊，存 `platform_settings`）

沿用 `SettingsRepo` 的鍵值設定與 Settings 頁，修改權限與既有平台設定相同，變更寫入稽核紀錄；排程每次執行時讀最新設定，改完不需重啟。

| key | 型別 | 說明 | 初始值（prod / nonprod） |
|---|---|---|---|
| `slow_query_job_rollup_enabled` | bool | 每小時彙總 + 復發判定 | 搬遷時打開 |
| `slow_query_job_daily_digest_enabled` | bool | 每日摘要 | 搬遷時打開 |
| `slow_query_job_weekly_digest_enabled` | bool | 每週摘要 | 搬遷時打開 |
| `slow_query_daily_chat_id` | string | 每日摘要群 | 「DBA 巡檢與通知 - prod」`oc_e5d820e6d32817629642b5ffcb32162a` / 「DBA 巡檢與通知 - nonprod」`oc_688e5b8cf1aa1a4f9bd7cd4bed6f3aab` |
| `slow_query_weekly_chat_id` | string | 每週摘要群（不 fallback 到每日群） | 「数据库优化」`oc_ca81fb80c9ae240bc7946ba108e78ab8` / nonprod 慢查詢群 `oc_305f78a70bf484181fd9041f10f807a5`（皆為目前 Lambda 週報的群） |
| `slow_query_excluded_users` | string list | 不計入摘要的 db_user | 沿用 Lambda `REPORT_EXCLUDED_USERS` |
| `slow_query_excluded_clusters` | string list | 不計入摘要的 cluster（各環境排除自己的 metadata DB 叢集） | 沿用 Lambda `*_REPORT_EXCLUDED_CLUSTERS` |
| `slow_query_grafana_datasource_uid` | string | Grafana 連結的資料來源 | `bfwb7l90dhr0gd` / `bfx3j9mj33v9ce` |

- 開關預設關閉；chat id 為空時對應的摘要不發送並在執行紀錄記錯誤。
- 排程時間固定（彙總每 10 分鐘、每天 10:00、每週一 09:00，Asia/Taipei），不做成設定。
- 彙總每天 144 筆執行紀錄，只保留 7 天（每次排程彙總後刪除 7 天前的彙總紀錄）；摘要紀錄不刪。Settings 頁摘要與彙總的執行紀錄分開顯示。
- Settings 頁顯示各工作最近一次執行結果（來自 `slow_query_job_runs`），並提供「預覽」「立即發送」按鈕（呼叫下方手動 API）。
- `SLOW_QUERY_DSN` 仍走 Secrets Manager（含帳密），未設定時整個區塊顯示未啟用。

### DB 授權

`SLOW_QUERY_DSN` 的帳號目前只有治理頁需要的權限，需補：`SELECT` on `slow_queries`、`INSERT, UPDATE` on `slow_query_hourly`、`slow_query_patterns`（`UPDATE` 已有）。prod 由 DBA 手動授權後再開 `rollup`。

## 搬遷步驟

每一步都可單獨回退（關掉 maestro 對應工作、恢復 Lambda 排程）。

| 步驟 | 內容 | 完成條件 | 狀態 |
|---|---|---|---|
| M0 | Lambda 刪除補 hash（`fill_missing_hashes` 與相關設定） | 兩環境空 hash 仍為 0；每小時排程正常 | ✅ 2026-11-26（dba_scripts_tool !35） |
| M1 | maestro 實作排程、彙總、復發判定、執行紀錄；nonprod 在 Settings 頁開每小時彙總，與 Lambda 並行（同 SQL、冪等，同時寫入結果相同） | 連續 24 小時 `/runs` 皆成功；用 `/rollup` 重算最近 3 天，`slow_query_hourly` 與重算前逐列相同 | ✅ 2026-11-26（!149、!151；2026-11-27 起每 10 分鐘，!153）。重算 3 天逐列比對未執行 |
| M2 | maestro 實作摘要；nonprod 用 `/digest/daily/preview` 與當天 Lambda 每日摘要比對 | 各區塊 pattern 與數字一致 | ✅ 2026-11-27（!150）：10:00 nonprod 兩張卡逐字相同；prod 與 maestro 預覽 pattern、順序、區塊相同，僅產生時間差 1 分鐘的筆數差 |
| M3 | nonprod 切換：Settings 頁開每日、每週摘要；停用 Lambda 的每小時、每日（含分區維護）、每週排程 | 連續 3 天每日摘要、1 次每週摘要由 maestro 發出；DBA 已接手手動分區維護 | ✅ 2026-11-27 切換；每週摘要首次由 maestro 發送為 2026-11-30 |
| M4 | prod 授權後依 M1～M3 切換 | 同上 | ✅ 2026-11-27 與 nonprod 同日切換（`maestro_app_prod` 補 `slow_queries` SELECT、兩張彙總表 INSERT／UPDATE） |
| M5 | Lambda 刪除彙總、摘要、每小時 / 每週報告、分區維護的程式與排程；`aurora_monitor` 只留 consumer 與 subscription sync | Lambda 只剩收集相關程式；README 更新 | ✅ 2026-11-27（dba_scripts_tool !36）；已刪除 `dba-slowquery-report-*` 4 支 Lambda 與 6 個 EventBridge Scheduler 排程 |

## 驗收

- 每小時彙總、復發判定、每日 / 每週摘要全部由 maestro 執行，Lambda 不再寫 `slow_query_hourly` / `slow_query_patterns`。
- maestro 重啟不重發、不漏發（排定時間後 6 小時內重啟會補發）。
- 摘要卡片版面與目前一致，連結開 maestro 治理頁與 Grafana。
- 治理頁、Lark 卡片回呼行為不變。

## 未決事項

- 分區維護的 maestro 獨立功能（另立規格，見 [TODOS](../../TODOS.md)「分區自動擴建與刪除」）；目前所有分區表只由 maestro 物件掃描檢查（Partitions 分頁與修復 SQL），由 DBA 手動擴建與刪除。
- `notified_at` 欄位不再有人寫入，是否在之後的 schema 整理中移除。
