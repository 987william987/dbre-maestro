# 畫面導覽

[English](product-tour.en.md) | **繁體中文**

用截圖快速看過 DBRE Maestro 的主要畫面。圖中的連線、資料庫、使用者、工單與數字全部是示範資料，由 [`scripts/screenshots`](../../scripts/screenshots/README.md) 自動產生；畫面改版後執行 `make screenshots` 即可更新。

英文介面的同一組截圖放在 [`docs/assets/screenshots/en/`](../assets/screenshots/en/)，檔名相同；英文說明見[英文版導覽](product-tour.en.md)。

## 儀表板

登入後的首頁：自己提交的工單與狀態、待處理的工單、可提單的資料庫範圍與即將到期的查詢權限。

![儀表板（淺色）](../assets/screenshots/zh-TW/01-dashboard.png)

深色模式：

![儀表板（深色）](../assets/screenshots/zh-TW/01-dashboard-dark.png)

## 提交工單

選擇工單類型、目標實例與資料庫，貼上 SQL 後先跑「SQL 審查」。審查會在影子表上實際執行 DDL，列出每一句的結果、目標表的列數與大小，以及原生執行方式是否會擋寫入或重建表。有 error 不能提交，warning 可以說明理由後提交。

![提交工單與 SQL 審查](../assets/screenshots/zh-TW/02-submit-ticket.png)

細節見 [Tickets](../reference/tickets.md) 與 [SQL 審查規則](../reference/sql-review-rules.md)。

## 審核工單

審批人看到的工單：上方是審批流程目前走到哪一步，下方是每一句 SQL 與審查結果，最下面核准或拒絕（拒絕必須填原因）。

![審核工單](../assets/screenshots/zh-TW/03-review-ticket.png)

## 工單詳情

執行完成的工單：誰提交、誰審批、誰執行，以及每一句的審查狀態與執行結果。DDL 工單會依執行計畫逐句執行，需要時交給 gh-ost／pt-osc。

![工單詳情](../assets/screenshots/zh-TW/04-ticket-detail.png)

## SQL Editor

唯讀查詢。左側選連線與資料庫，查詢受查詢權限與遮罩規則約束，並有筆數上限與逾時保護。

![SQL Editor](../assets/screenshots/zh-TW/05-sql-editor.png)

細節見 [SQL Editor](../reference/sql-editor.md)。

## DB Metadata

排程掃描各連線的表：列數、資料與索引大小、INSTANT 版本數，以及碎片率與可回收空間。碎片率 30% 以上標黃、50% 以上標紅，且可回收空間達 1 GiB 才上色。

![DB Metadata 物件](../assets/screenshots/zh-TW/06-db-metadata.png)

細節見 [DB Metadata](../reference/db-metadata.md)。

## 慢查詢治理

依 pattern 彙總慢查詢，追蹤每個 pattern 的處理狀態（待分類、處理中、已知可忽略、已修復、復發）、負責人與趨勢。

![慢查詢治理](../assets/screenshots/zh-TW/07-slow-queries.png)

## 資料庫連線

平台連到哪些資料庫、各角色用哪組憑證（手動或 AWS Secrets Manager），以及最近一次連線測試的結果。

![資料庫連線](../assets/screenshots/zh-TW/08-db-connections.png)

細節見 [DB Connections](../reference/db-connections.md)。

## SQL 審查規則

每條規則可以開關、調整嚴重程度（error 擋住提交、warning 只提醒）與門檻。MySQL 與 PostgreSQL 各有自己的分頁與設定。

![SQL 審查規則](../assets/screenshots/zh-TW/09-sql-review-rules.png)
