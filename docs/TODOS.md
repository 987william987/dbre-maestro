# 工程待辦

## 1. 拆分 `ticket.go` 檔案

**What：** 把 `backend/internal/handler/ticket.go`（目前 4400+ 行）依職責拆成多個檔案（例如 execution/stop/registry、review、CRUD 各自獨立）。

**Why：** 檔案過大會降低可維護性，新功能持續堆加在同一個檔案上會讓它更難改。

**Pros：** 職責邊界清楚、日後改動時 diff 更小更好審查、降低合併衝突機率。

**Cons：** 純重構工作，短期沒有功能價值；拆分過程中容易誤動到不相關的邏輯，需要仔細切割。

**Context：** 2026-08 的工單執行容錯強化（`TicketExecutionRegistry` + `TerminateExecution`）review 時發現這個檔案已經過大，決定這次先把新程式碼放進 `ticket.go`（避免跟事故修復的改動混在一起難以審查），檔案拆分留到後續獨立處理。

**Depends on / blocked by：** 無強制依賴，但建議在工單執行容錯強化上線穩定後再進行，避免同時間有兩組大改動。

---

## 2. 補齊多副本部署 readiness

**What：** 平台目前以單副本部署，多個 runtime 元件仍依賴單一 process。擴成多副本前，需要逐項處理：

- `TicketExecutionRegistry`：改用集中式狀態或保證 stop request 路由到執行工單的 pod。
- SQL Editor active query registry：確保 cancel request 能找到原查詢所在 pod 與 DB backend identifier。
- SSE event broker：加入跨 pod event distribution，避免不同 pod 的 client 收不到事件。
- Ticket scheduler、Scheduled SQL Report、DB Metadata inventory/object jobs：確認具備 leader election、distributed lock 或可重入設計，避免同一輪工作重複執行。
- Migration：改由獨立 Job 執行，application containers 設定 `RUN_MIGRATIONS_ON_STARTUP=false`。

**Why：** 單副本下 process-local 狀態與 background jobs 都在同一個 server 內，行為可預期。直接增加 replica 會讓 stop/cancel 找不到狀態、SSE 遺失事件、排程重複執行，並可能讓多個 pod 同時搶 migration。

**Pros：** 提前記錄下來，避免未來擴容時被遺忘，直到某次事故才發現這個限制。

**Cons：** 目前規模下沒有急迫性，過早設計容易變成過度工程。

**Context：** `TicketExecutionRegistry`、active query registry 與 SSE broker 明確是 process-local；background jobs 也由每個 app process 啟動。在完成上述改造前，單副本是必要部署前提，不應只調高 `replicaCount`。

**Depends on / blocked by：** 需要先有實際擴容到多副本的計畫才需要動工，目前無明確時程。

---

## 3. 評估 Lark 卡片顯示 Online DDL 執行摘要

**What：** 評估是否在執行階段卡片加入 gh-ost／pt-osc mode、status 或 progress 摘要。

**Why：** 第一版刻意維持現有簡單工單狀態，避免 Online DDL UI 導入時同時改動通知內容與既有 reviewer／executor 卡片語意。

**Context：** 2026-10-05 確認不納入 O7 與首版發佈；既有 Lark 收件人、重疊角色兩張卡、stage 與狀態同步邏輯均不得因後續實作改變。

**Depends on / blocked by：** Online DDL O8 真實工具與 Testnet 驗收完成後再評估。

---

## 4. 將 Change Plan Coordinator 改為事件喚醒加低頻補償掃描

**What：** Change Plan child ticket 在 transaction commit 後，若具有 `source_change_plan_item_id`，以內部 wakeup 通知 Coordinator 立即 reconcile 對應 Plan。保留低頻 DB recovery sweep，處理服務重啟、漏事件與背景工作狀態變更；sweep 改用 keyset pagination 或有時間預算的批次掃描，不再固定只處理最早 20 筆 active Plan。

**Why：** 現行 Coordinator 每 2 秒查詢依提交時間排序的前 20 筆 active Plan。這會重複掃描長時間等待審批或執行的 Plan，並可能讓第 21 筆以後的 Plan 長期無法推進。普通工單 SSE 是後端對瀏覽器的 best-effort UI 通知，沒有持久化或重播能力，不能作為後端工作流的可靠事件來源。

**方案邊界：**

- DB 仍是 Plan、Stage 與 child ticket 狀態的唯一事實來源。
- 內部 wakeup 只負責降低狀態推進延遲；事件遺失時必須由 recovery sweep 最終補回。
- 不直接復用 user-scoped SSE broker 作為 Coordinator queue；ticket commit 可分別觸發 SSE 與內部 wakeup。
- 同一 Plan 的短時間重複 wakeup 應合併，並維持既有 conditional update／idempotency 邊界。
- 單副本第一階段可使用 bounded process-local queue；多副本前必須改用跨 pod event distribution、DB claim/lease 或其他具等價語意的機制。

**驗收：** child ticket 狀態改變後可立即推進對應 Plan；遺失 wakeup 或重啟後 recovery sweep 仍會收斂；超過 20 筆長時間 active Plan 時，新 Plan 不會 starvation；事件重複、亂序或 queue 滿載不會重複建立 ticket 或跳過 Stage gate。

**Depends on / blocked by：** 單副本可獨立實作；多副本版本依賴「補齊多副本部署 readiness」中的跨 pod event distribution 與 background worker ownership 決策。

---

## 5. 強化 my2sql rollback 的同表交易歸屬判定

**What：** 在既有 database + AST target table filter 之外，強化 my2sql rollback 對原工單交易的歸屬驗證。第一階段評估對可精準對應的單表 DML 將 generated statement count 與原執行 `rows affected` 不一致改為 generation failed；第二階段評估 GTID、transaction metadata 或其他可由執行連線取得的識別資訊，避免納入相同 table 的並行寫入。

**Why：** 目前已避免同一 database 的其他 table 混入，但 binlog 起訖點仍是 server-wide position。其他連線若在該時間窗修改相同 table，table filter 無法區分交易；現行筆數不一致只維持 `medium` confidence，仍允許建立 rollback ticket。

**方案邊界：**

- 不把 table filter 誤稱為 transaction-level isolation。
- row-count fail-closed 只能先套用語意可精準對應的 SQL；`INSERT IGNORE`、`ON DUPLICATE KEY UPDATE`、multi-table DML 與 trigger side effects 必須分別定義計數語意。
- 不因 rollback generation 驗證失敗回滾或改變已成功的原工單；只將 rollback record 標為 failed。
- `UPDATE`／`DELETE` 仍優先使用 `prior_backup`；my2sql 保留給 `INSERT` 與受控 fallback。

**驗收：** 同 database 不同 table 不會出現在輸出；可精準對應的筆數不一致時不可建立 rollback ticket；相同 table 並行寫入 fixture 能證明不會被錯誤歸屬，或在無法證明時明確 fail closed；既有原工單執行結果不受 rollback generation 成敗影響。

**Depends on / blocked by：** transaction-level 方案需先確認 Aurora/MySQL binlog、GTID 設定及 my2sql 可提供的 metadata；在此之前維持 beta 與 DBA 人工核對要求。

---

## 6. 補上 Redis 工單的影響範圍審查

**What：** Redis 工單建單前檢測目前只做命令白名單與參數個數檢查（`backend/internal/sqlreview/redis_check.go` 的 `CheckRedisTicketCommand`），不看實際資料。需要為大範圍命令補上類似 DDL 審查「資料表列數／大小」的影響範圍資訊：

- `ZREMRANGEBYSCORE`／`ZREMRANGEBYRANK`：顯示 `ZCARD` 與預估刪除數（`ZCOUNT`／rank 區間）。
- `LTRIM`：顯示 `LLEN` 與預估移除數。
- `XTRIM`：顯示 `XLEN` 與預估移除數。
- `DEL`／`UNLINK`：顯示 key 型別、元素數與 `MEMORY USAGE`，提示大 key。
- `RENAME`：檢查目標 key 是否已存在，避免無聲覆蓋。

**Why：** 2026-10 白名單擴充到 P0／P1／P2 命令後，單一命令就可能刪除大量元素或覆蓋既有 key，審批者目前只看得到命令文字。

**Pros：** 審批者能判斷實際影響；高風險命令可設定門檻後轉為 warning 或 error。

**Cons：** 審查時要用 readonly credential 連線 Redis，增加建單延遲；大 key 的 `MEMORY USAGE` 本身也有成本，需要設定 `SAMPLES`。

**Context：** 本次先只擴充白名單、不加審查，屬刻意延後。

**Depends on / blocked by：** 無。

---

## 7. 多分頁共用 SSE 連線

**What：** 每個平台分頁都會在 `frontend/src/app/layout/AppShell.tsx` 開一條 `/api/events/stream` SSE 長連線。改為同一瀏覽器的多個分頁只保留一條 SSE，例如用 `BroadcastChannel` 或 Web Locks 選出 leader 分頁負責連線，再把事件轉發給其他分頁。

**Why：** HTTP/1.1 下 Chrome 對同一個 `host:port` 最多只開 6 條連線。開到 6 個以上分頁後，連線全被 SSE 佔住，新頁面的 document 請求會一直卡在 `(pending)`，看起來像整個平台掛掉。2026-10 本地 Vite dev server（HTTP/1.1）已實際發生。

**Pros：** 不受分頁數影響；server 端的 SSE 連線數也跟著減少。

**Cons：** 需要處理 leader 分頁關閉後的交接與重連，增加前端 realtime 層的複雜度。

**Context：** 正式環境如果經 HTTP/2 入口，就不會受 6 條上限影響，所以這個問題主要出現在本地開發與 HTTP/1.1 部署。另一個較輕的替代方案是讓開發環境的 proxy 支援 HTTP/2。

**Depends on / blocked by：** 無。

---

## 8. MySQL DDL shadow 驗證：流水線複製與孤兒 shadow 庫清理

**What：**

- 讓 shadow 複製的「讀目標端」和「寫 shadow 庫」同時進行。目標端維持單一連線、依序執行 `SHOW CREATE TABLE`，寫入 shadow 庫的 `CREATE TABLE` 交給另一個 goroutine。
- 補一個背景任務，定期刪除超過一定時間仍存在的 `shadow_*` 資料庫。

**Why：** 一張 79 條 `RENAME TABLE` 的工單，審查時間超過 server 45 秒的 `WriteTimeout`，前端收到 502。2026-10 已經做了這些優化：共用 shadow session、跳過確定不存在的表、背景刪除 shadow 庫、列數與大小改成批次查詢。複製階段仍然是讀和寫串行。另外，shadow 庫改成在回應之後才刪除，如果服務在刪除前重啟，就會留下孤兒庫，目前沒有任何回收機制。

**Pros：** 複製階段的耗時接近讀、寫兩者中較慢的那一個，而且不增加目標端的並發。孤兒庫不會在平台 DB 裡越積越多。

**Cons：** 流水線需要處理 goroutine 之間的錯誤傳遞和取消。清理任務必須準確辨識「已經沒有人在用」的 shadow 庫，避免刪到正在進行中的審查。

**Context：** 相關程式在 `backend/internal/handler/ticket_review.go`（`cloneMySQLDatabaseTablesToShadow`、`runMySQLDDLShadowValidation`）。建議先看生產環境 `mysql ddl shadow validation complete` log 裡的 `load_create_table_ms` 和 `clone_tables_ms`，確認流水線的效益是否值得。

**Depends on / blocked by：** 無。
