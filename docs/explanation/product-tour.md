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

## DDL 執行計畫

MySQL 的 DDL 工單核准後，平台替每一句語句排好執行方式，執行人可以逐句調整，全部確認後才能執行。

### 每一句的執行方式

語句表格比頁面寬，這張圖是捲到最右邊的樣子：左邊是審查時看到的表大小與審查訊息，最右邊是這一句的執行方式。INSTANT 的加欄位直接原生執行；會在大表上建索引或重建表的語句，平台建議交給 gh-ost。圖中第三句由 DBA 改成 pt-osc。

![DDL 執行計畫](../assets/screenshots/zh-TW/10-execution-plan.png)

### 選擇執行方式與工具參數

每一句都可以在原生、gh-ost、pt-osc 之間切換。工具在設定中停用，或目標庫不符合工具的條件時，選項會標示原因。

![選擇執行方式](../assets/screenshots/zh-TW/11-execution-mode-select.png)

選了 gh-ost 或 pt-osc 後可以調整這一句的參數（負載門檻、chunk size、延遲上限等），按「儲存到計畫」才生效；輪到這一句時平台會先跑一次 Dry-run，通過才交給工具。

![gh-ost 參數](../assets/screenshots/zh-TW/12-online-ddl-parameters.png)

### 執行前檢查

按下執行後、真正送出前，平台先檢查目標表有沒有被其他連線佔住 metadata lock，以及有沒有開太久的交易。對 ADD／DROP COLUMN 還可以先預熱統計資訊，估算執行時會擋表多久。

![執行前檢查](../assets/screenshots/zh-TW/13-ddl-precheck.png)

## 變更計畫

把一次變更拆成有先後順序的階段，可以跨不同的資料庫。每個階段是一張工單，各自審批；前一個階段完成後，下一個階段才能執行。圖中第一階段已完成，第二階段等待執行，第三階段等待審批。

![變更計畫](../assets/screenshots/zh-TW/24-change-plan.png)

## SQL Editor

唯讀查詢。左側選連線與資料庫，查詢受查詢權限與遮罩規則約束，並有筆數上限與逾時保護。

![SQL Editor](../assets/screenshots/zh-TW/05-sql-editor.png)

細節見 [SQL Editor](../reference/sql-editor.md)。

### 管理員模式

有管理員權限的使用者可以把 SQL Editor 切換成所選連線的管理員主控台，以讀寫帳號直接下指令。啟用與每一次執行都會留下稽核紀錄。

![SQL Editor 管理員模式](../assets/screenshots/zh-TW/14-sql-editor-admin-mode.png)

## 資料存取與遮罩

### 申請查詢權限

要查詢某個資料庫或資料表，先在新增工單選「查詢權限」：選擇期限，再列出要存取的實例、資料庫與資料表。核准後權限自動生效，到期自動失效。

![申請查詢權限](../assets/screenshots/zh-TW/25-query-access-request.png)

### 遮罩規則

遮罩規則依欄位名稱套用到所有 MySQL 與 PostgreSQL 連線，可選擇完全遮罩、保留前後幾碼、email、雜湊等模式。白名單用來排除名稱相同但不敏感的特定欄位。Redis 沒有欄位，改以 key prefix 標記敏感資料。

![遮罩規則](../assets/screenshots/zh-TW/15-masking-rules.png)

### 遮罩後的查詢結果

查詢結果中命中規則的欄位會以遮罩後的值顯示，欄位標題以紅色與盾牌圖示標出。

![遮罩後的查詢結果](../assets/screenshots/zh-TW/16-sql-editor-masked-result.png)

### 申請暫時查看敏感欄位

確實需要看到原始值時，在查詢結果上方按「敏感資料存取」，選擇期限並說明原因。

![申請敏感資料存取](../assets/screenshots/zh-TW/17-sensitive-access-request.png)

申請會成為一張工單，由工作流程規則指定的審批人處理。審批人看得到申請的 SQL、原因、期限，以及涉及哪些敏感欄位。核准後，申請人在期限內查詢這些欄位會看到原始值。

![敏感資料存取工單](../assets/screenshots/zh-TW/18-sensitive-access-ticket.png)

### 匯出查詢結果

從 SQL Editor 匯出同樣要提出申請並說明原因。核准後，申請人在工單上下載 CSV；下載連結有期限。

![匯出工單](../assets/screenshots/zh-TW/26-export-ticket.png)

## 排程報表

固定時間執行一段唯讀 SQL，把結果以 CSV 傳給指定的收件者。畫面左側是報表的設定，右側是報表清單與所選報表的執行紀錄。

![排程報表](../assets/screenshots/zh-TW/30-scheduled-sql-reports.png)

細節見 [Scheduled SQL Reports](../reference/scheduled-sql-reports.md)。

## DB Metadata

排程掃描各連線的表：列數、資料與索引大小、INSTANT 版本數，以及碎片率與可回收空間。碎片率 30% 以上標黃、50% 以上標紅，且可回收空間達 1 GiB 才上色。

![DB Metadata 物件](../assets/screenshots/zh-TW/06-db-metadata.png)

細節見 [DB Metadata](../reference/db-metadata.md)。

### 分區表檢查

同一個掃描也會記錄分區表。分區快用完（預設剩不到 30 天）、已超出範圍，或 MAXVALUE 分區已經有資料的表排在最前面；展開後可以看到各分區與建議的修復 SQL。

![分區表檢查](../assets/screenshots/zh-TW/19-partition-check.png)

## 慢查詢治理

依 pattern 彙總慢查詢，追蹤每個 pattern 的處理狀態（待分類、處理中、已知可忽略、已修復、復發）、負責人與趨勢。

![慢查詢治理](../assets/screenshots/zh-TW/07-slow-queries.png)

## DBA 工具

### 連線階段管理

即時列出一個實例上的連線：使用者、來源、狀態、已執行多久與正在執行的 SQL，可以取消查詢或終止連線。平台自己的連線與系統連線受保護，不能終止。

![連線階段管理](../assets/screenshots/zh-TW/20-session-management.png)

### 資料表結構

匯出選定資料表的 CREATE TABLE 語句，可以先預覽再下載；也可以把表結構同步到另一個資料庫，同步工作列在下方。

![資料表結構](../assets/screenshots/zh-TW/21-table-schemas.png)

### 資料歸檔

以 pt-archiver 分批刪除或搬移符合條件的舊資料。任務可以手動執行或依 cron 排程，每次執行的結果與處理列數都留在執行紀錄中。

![資料歸檔](../assets/screenshots/zh-TW/22-data-archive.png)

### Binlog 匯出

從 MySQL binlog 取出指定時間或 position 範圍內的資料變更，產生正向 SQL 與回滾 SQL。完成的任務可以直接預覽或下載。

![Binlog 匯出](../assets/screenshots/zh-TW/23-binlog-export.png)

細節見 [MySQL Binlog Export](../reference/mysql-binlog-export.md)。

## 資料庫連線

平台連到哪些資料庫、各角色用哪組憑證（手動或 AWS Secrets Manager），以及最近一次連線測試的結果。

![資料庫連線](../assets/screenshots/zh-TW/08-db-connections.png)

細節見 [DB Connections](../reference/db-connections.md)。

## SQL 審查規則

每條規則可以開關、調整嚴重程度（error 擋住提交、warning 只提醒）與門檻。MySQL 與 PostgreSQL 各有自己的分頁與設定。

![SQL 審查規則](../assets/screenshots/zh-TW/09-sql-review-rules.png)

## 權限與流程

### 工作流程規則

每一種工單由哪個權限群組審批、哪個群組執行，可以對所有連線設定，也可以針對單一連線另訂規則。每條規則下方會列出目前實際符合條件的審批人與執行人。

![工作流程規則](../assets/screenshots/zh-TW/27-workflow-rules.png)

細節見 [Workflow Rules](../reference/workflow-rules.md)。

### 使用者與權限群組

權限以群組為單位：群組有哪些成員、哪些功能權限、可以碰哪些資料庫連線。圖中開啟的是 DBA 群組。

![使用者與權限群組](../assets/screenshots/zh-TW/28-users-auth-groups.png)

細節見 [Users and RBAC](../reference/users-and-rbac.md)。

### 稽核日誌

誰在什麼時候對哪個資源做了什麼。可以依操作、資源類型、操作者與時間篩選，並匯出。圖中篩選的是工單相關的紀錄。

![稽核日誌](../assets/screenshots/zh-TW/29-audit-logs.png)
