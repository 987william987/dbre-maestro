# 架構總覽

DBRE Maestro 的核心目標，是把資料庫治理拆成一個獨立的控制平面：使用者在平台上查詢資料、送審工單、套用脫敏規則與管理權限；平台再以受控方式連到外部 MySQL、PostgreSQL 與 Redis。

## 系統解決的問題

如果直接把正式資料庫帳密交給所有工程師，常見問題會集中在三類：

- 查詢權限與操作權限混在一起，難以區分誰可以看、誰可以改
- 敏感欄位缺少統一遮罩策略，查詢結果容易外洩
- 變更流程分散在聊天、腳本與人工操作，缺少可追溯的審批與執行紀錄

DBRE Maestro 把這些能力集中在同一個工作台裡，並用 RBAC、DB Scope、Ticket Workflow、Realtime Notification 與 Audit Log 做閉環。

## 整體組成

```text
+------------------+       HTTP        +----------------------+
| React Frontend   | <---------------> | Go API Server        |
| Vite             |                   | chi + handlers       |
+------------------+                   +----------+-----------+
                                                 |
                                                 | sqlx
                                                 v
                                      +----------------------+
                                      | Meta DB (MySQL)      |
                                      | users / tickets /    |
                                      | settings / metadata  |
                                      +----------------------+
                                                 |
                           +---------------------+----------------------+
                           |                     |                      |
                           v                     v                      v
                 +----------------+   +--------------------+   +----------------+
                 | MySQL targets  |   | PostgreSQL targets |   | Redis targets  |
                 +----------------+   +--------------------+   +----------------+
```

## 前端責任

前端主要負責：

- route guard 與導航可見性控制
- SQL Editor 的 tab 工作區狀態隔離
- Ticket / Masking / Settings 等頁面操作
- 暫時錯誤提示、即時事件接收與結果展示

前端不是權限最終來源。所有關鍵動作仍由後端再次驗證 permission 與 DB Scope。

## 後端責任

後端主要負責：

- JWT 驗證、使用者狀態驗證、permission injection
- 各功能頁對應 API 與動作 permission gate
- Ticket workflow、審核、執行與通知
- SQL Editor 查詢、timeout 注入、脫敏分析與結果遮罩
- Metadata 掃描與快照持久化
- 設定、RBAC、DB Scope 與 Audit Log 管理

路由集中定義在 `backend/cmd/server/main.go`，這是理解整個產品 surface 的最佳入口。

## Meta DB 與外部 DB 的分工

平台自己的 MySQL Meta DB 儲存：

- 使用者、Auth Group、Permissions、DB Scope
- Tickets、Ticket scopes、Review results、Execution logs
- Masking rules、Whitelist、SQL review rules
- Query history、Saved queries、Export artifacts
- Platform settings
- AWS inventory / object metadata snapshots

外部資料庫則只用於：

- SQL Editor 查詢
- Ticket review 前的 SQL 檢測與 scope 分析
- DDL / DML / Redis 工單執行
- Metadata 讀取

也就是說，頁面展示大多數治理資料時，查的是平台自己的 Meta DB；只有實際查詢、執行、metadata 掃描時才連外部 DB。

## Connection Pool Profile

平台不只維護一種連線池，而是按用途拆成不同 profile：

- `query`：SQL Editor 查詢與其他 read path
- `exec`：Ticket execute
- `metadata`：background metadata scan
- `scoped_pg_query`：PostgreSQL 跨 database 臨時查詢
- `shadow_target`：MySQL shadow validation 讀取審查目標端
- `shadow_meta`：MySQL shadow validation 在平台 Meta DB 建立與使用 shadow 庫

這樣做的目的是避免長查詢、工單執行與背景掃描互相搶同一組連線。

## 即時更新模型

通知、工單列表 / 詳情、變更計畫詳情，以及 Binlog 匯出、資料表結構同步、資料歸檔的工作狀態目前不是純輪詢模式，而是：

- 先用 REST 取得初始化資料
- 再透過 `GET /api/events/stream` 建立 SSE
- 後端發送 `notification.created`、`ticket.updated`、`change_plan.updated`、`binlog_export.job.updated`、`table_schema.sync_job.updated`、`data_archive.run.updated`

這讓鈴鐺通知與工單狀態切換可以即時反映，又保留 REST 作為重整與重連補償來源。

在 server 端，REST 與 SSE 目前共用同一台 HTTP server，沒有額外拆獨立 SSE server；但 timeout 策略有明確分流：

- 一般 REST request：保留 `requestTimeout = 45s`
- 一般 HTTP response：保留 `WriteTimeout = 45s`
- `GET /api/events/stream`：不套一般 request timeout，且僅在該 SSE request 內清除 write deadline

這樣可以避免 SSE 長連線被一般 API timeout 模型誤傷，同時不犧牲其他 REST API 的保護性。

目前事件 broker 是 app process 內記憶體實作，適合單機或單副本；若未來做多副本部署，需要再補跨節點事件分發。

## SQL Editor 的限制與定位

SQL Editor 目前是「受控讀取介面」，不是通用 SQL console。核心限制包括：

- 只允許單一 statement
- 只允許唯讀查詢類型
- MySQL 與 PostgreSQL 會在 session 層注入 timeout
- 匯出、敏感權限申請與查詢結果，都是以目前 tab 的資料源上下文為基礎

這些限制是刻意設計，用來避免把查詢介面誤用成變更通道。

## Ticket 與 SQL Editor 的分工

平台把資料庫互動分成兩條路徑：

- `SQL Editor`：讀取資料、Explain、Export、Sensitive Access
- `Tickets`：DDL / DML / Redis 變更工單與執行流轉

這個切分的目的，是讓查詢與變更在權限、流程與審計上清楚分開。

## DB Connections 讀寫拆分

DB Connections 已拆成 read / write endpoint：

- readonly endpoint：主要供 SQL Editor、export、metadata read path 使用
- readwrite endpoint：主要供 DDL / DML / Redis ticket execute 使用

如果只配置單一 host / port，系統會把 readwrite 預設回退到 readonly。

## Metadata 掃描模型

Metadata 目前有兩條背景掃描：

- `Inventory scan`：從 AWS API 拉 RDS / ElastiCache 等雲端資產快照
- `Object scan`：實際連進選定 DB connections，抓資料庫物件快照

展示時讀的是快照，不是每次進頁面都即時直連外部資料庫。這可降低 UI 請求延遲，也讓掃描範圍與頻率可控。

## 遮罩與語法分析

系統在幾個路徑都盡量優先使用 parser，而不是單純 heuristic：

- SQL Editor statement 限制與查詢分析
- Ticket review 與 statement 拆分
- Sensitive column lineage 分析
- SQL review rule 的部分 AST 檢查

Masking rule 本身則不是 SQL parser 問題，而是 DSL / 規則引擎問題：它根據欄位匹配與查詢分析結果決定套用哪一種 mask mode。

## 取捨

這個架構的主要取捨是：

- 好處：權限清楚、審計完整、資料遮罩集中、行為較可控
- 代價：不是直接連 DB 的萬用工具；部分能力必須經過工單或審批，操作步驟較多

對 DBRE / DBA 場景來說，這是有意識的取捨。平台優先解的是治理與風險控制，不是提供最大自由度。

## 相關文件

- [權限模型](permission-model.md)
- [通知與工單更新架構](notification-architecture-rest-vs-sse.md)
- [後端 API 與權限對照](../reference/backend-api-and-permissions.md)
- [SQL Editor](../reference/sql-editor.md)
- [Tickets](../reference/tickets.md)
- [DB Connections](../reference/db-connections.md)
- [DB Metadata](../reference/db-metadata.md)
