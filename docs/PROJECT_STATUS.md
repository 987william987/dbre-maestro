# 專案目前狀態

> 最後更新：2026-12-16
> 本文件提供新 session 的快速上下文，不取代程式碼、reference 文件或 Git history。已完成工作的細節看對應的 reference 文件與 Git history，這裡只留現況。

## 專案目的

DBRE Maestro 是資料庫治理平台，集中管理 SQL 查詢、DDL／DML／Redis 工單、權限與審批、敏感資料遮罩、資料庫連線、Metadata、通知與稽核。前端是 React + Vite + TypeScript，後端是 Go；正式交付由根目錄 `Dockerfile` 產生單一 application image。

## 目前基線

2026-12-16 在本機驗證：

- 後端：`go vet ./...`、`go test ./...` 通過。全速平行時 `my2sql` 的兩個 5 秒逾時測試偶爾失敗，`-p 2` 或單獨執行皆通過。
- 前端：`npm run lint` 0 errors、0 warnings；`npm test` 58 個檔案、650 個測試通過；`npm run build` 通過（Vite 仍有單一 chunk 超過 500 kB 的 warning）。
- 真實提交測試：`make test-sql-review-e2e` 168/168 通過（MySQL 與 PostgreSQL 的審查、提交、執行計畫、執行，以及幾項平台行為）。
- 整合測試：`make test-change-plan-integration`（含 Lark 卡片動作權限）、`make test-db-metadata-bloat-integration` 通過。
- Migration 最新為 `121`。
- `AppErrorBoundary` 測試會刻意把 `NotFoundError` 的 stack trace 寫到 stderr；suite 通過時不是測試失敗。

新增或刪除測試後請更新上面的數字。

## 已具備的功能

| 領域 | 現況 | 文件 |
|---|---|---|
| 工單 | DDL、DML、Redis、Query Access、SQL Export、Sensitive Access；審批、執行、撤回、停止；MySQL 與 PostgreSQL | [Tickets](reference/tickets.md)、[Workflow Rules](reference/workflow-rules.md) |
| SQL 審查 | 靜態規則、MySQL DDL 影子表驗證與原生演算法探測、DML EXPLAIN；MySQL 與 PostgreSQL 規則分開設定 | [SQL 審查規則](reference/sql-review-rules.md)、[架構](explanation/sql-review-architecture.md) |
| DDL 執行 | 執行計畫自動建議 Native／gh-ost／pt-osc；整單、逐句、定時與審批後自動執行；原生 DDL 等鎖保護與重試 | [Tickets](reference/tickets.md#有執行計畫的-ddl-工單)、[Online DDL spec](specs/active/20261005-online-ddl-execution-spec.md) |
| Change Plan | 多階段變更計畫、Hybrid Review、Stage gate 與生命週期收尾 | [Change Plan spec](specs/active/20261006-change-plan-spec.md) |
| MySQL Rollback | `prior_backup` 與 my2sql 產生回滾語句（beta） | [MySQL Rollback](reference/mysql-rollback.md) |
| SQL Editor | 唯讀查詢、Explain、取消、查詢權限、遮罩、匯出、管理模式 | [SQL Editor](reference/sql-editor.md) |
| Lark 整合 | 通知、互動式工單卡片（審批、確認計畫、執行、暫停／恢復／取消、重試）、OAuth | [通知架構](explanation/notification-architecture-rest-vs-sse.md)、[Tickets](reference/tickets.md) |
| DB Connections | 多角色憑證（手動或 AWS Secrets Manager）、endpoint 白名單 | [DB Connections](reference/db-connections.md) |
| DB Metadata | AWS Inventory、物件快照（大小、INSTANT 版本、碎片率）、分區巡檢、帳號掃描 | [DB Metadata](reference/db-metadata.md) |
| DBA 工具 | Binlog Export、Session Management、Table Schema Management、慢查詢治理；Data Archive（pt-archiver，預設關閉，環境驗收未做） | [Binlog Export](reference/mysql-binlog-export.md)、各 [active spec](specs/active/) |
| 治理 | 使用者與 RBAC、DB Scope、遮罩規則、稽核日誌、Scheduled SQL Reports | [Users 與 RBAC](reference/users-and-rbac.md)、[Masking](reference/masking-and-dsl.md) |
| 前端 | 三語（English／繁中／簡中）、Light／Dark／System 與五種色彩主題 | [前端維護](reference/frontend-maintenance.md) |

畫面可看[畫面導覽](explanation/product-tour.md)。

## 最近完成（2026-12）

- **12-24** 進行中的變更計畫重新檢查時不再連目標庫：含 PostgreSQL 項目的計畫每 2 秒重新預審一次，原本連 MySQL 語句也重驗（讀目標庫的表結構、在影子驗證庫建庫套用再刪除），既是不必要的負擔，也會在語句執行後因 Duplicate column 把計畫卡成「需要管理員處理」。現在這個檢查只做連線範圍、靜態審查與 preview hash；MySQL 語句沿用送出時的審查結果，子工單執行前的檢查不變。e2e 補 PC1。
- **12-24** 文件截圖由 10 個畫面擴充到 31 個（執行計畫與工具參數、執行前檢查、SQL Editor 管理員模式、遮罩與敏感欄位申請、分區表檢查、DBA 工具各頁、變更計畫、工作流程規則、權限群組、稽核日誌、排程報表），見[畫面導覽](explanation/product-tour.md)。製作截圖時發現並修正的介面問題：連線階段管理的操作按鈕折行、保護原因與 SQL 展開按鈕未翻譯、分區表修復提示仍寫外部工具不支援分區操作、排程報表啟用中顯示「已完成」、資料表結構同步工作顯示連線編號。
- **12-24** 刪除 DB 連線時一併刪除只適用於它的工作流程規則。原本是把規則的連線清空，而沒有連線的規則適用所有連線，刪除一個連線可能讓它的專屬規則（例如測試連線的免審批、自動執行）接管其他連線的工單。
- **12-24** 已刪除的 DB 連線不再佔用名稱（migration `118`：唯一性只算未刪除的連線，需 MySQL 8.0.13 以上）；已刪除的連線在工單、變更計畫、儀表板統計、稽核紀錄、Lark 卡片與通知上顯示為「名稱（已刪除 日期）」，同名的新舊連線與多次刪除重建都分得出來；SQL 編輯器的查詢歷史與已儲存查詢，連線已不可用時標示。
- **12-31** Agent 代理模型，第 4 步：未遮罩資料的收回。未遮罩的敏感資料交給 agent 時（查詢結果、含敏感欄位的匯出檔），平台記錄這次交付（`agent_disclosures`，migration 126）並回傳收回期限；agent 撤回訊息後以 `POST /query/agent/disclosures/{id}/recalled` 回報，`GET /query/agent/disclosures` 列出待收回的項目。保留時間在設定頁調整（`agent_unmasked_retention_minutes`，預設 5 分鐘）。每分鐘檢查逾期未回報的交付並寫入稽核 `agent_sensitive_recall_overdue`。交付紀錄無法建立時不送出未遮罩的資料。平台無法自行撤回聊天訊息，也無法確認 agent 真的撤回，只能看到它是否回報。e2e 補 G22。
- **12-31** Agent 代理模型，第 3 步：顯示「經由 agent」。工單 API 回傳 `submitted_via_agent_name`，工單頁在提交步驟註明「由 某 agent 代為提交」；Lark 審批卡片與通知的提交者加註；稽核頁的操作人顯示「某人 經由 agent」，明細摘要新增 Via Agent，用 agent 的名稱搜尋會找出它以別人名義做的事，CSV 以 `(via agent)` 表示。另外：查詢歷史、常用查詢、連線管理清單改以提問者的身分處理，agent 代查的查詢記進提問者的查詢歷史；變更計畫新增 `submitted_via_agent_id`（migration 125），它產生的階段工單帶上同一個 agent，清單與詳情頁標示。Lark 方案文檔改寫為代理模型。e2e 補 G20、G21。
- **12-31** Agent 代理模型，第 2 步：工單、變更計畫、敏感資料存取申請、匯出申請與下載改為**以提問者的身分處理**（`RequireActiveUser` 中切換身分：之後檢查的是提問者的權限，建立的工單屬於提問者）。工單新增 `submitted_via_agent_id`（migration 124）記下代為提交的 agent；稽核自動加上 `via_agent`。查詢憑證 `query_context_token` 改屬於提問者，agent 代查後可接著代為申請。沒有提問者時回 `403 agent_requester_required`（`observe` 模式下工單與變更計畫仍以 agent 自己的名義，避免發版中斷）。含敏感欄位的匯出檔只能在私聊下載。白名單新增撤回工單、變更計畫、查詢歷史、常用查詢、連線管理清單、敏感存取與匯出。尚未做：工單頁／Lark 卡片／稽核頁顯示「經由 agent」、收回機制。e2e 補 G17–G19，改寫 G10、G14。
- **12-30** Agent 改為「代理」模型，第 1 步：(1) agent 帳號只能呼叫白名單內的 API（查詢、查詢歷史與常用查詢、列出連線與資料表、連線管理清單、提交／追蹤／撤回 `query_access`／`ddl`／`dml` 工單與變更計畫），其餘回 `403 agent_not_allowed`；檢查放在 `RequireActiveUser`，涵蓋所有需要登入的 API，一般使用者不經過。(2) 提問者的權限等同他自己登入平台：含全部權限；連線改為「agent 的公共範圍或提問者的資料庫範圍」任一方即可，agent 帳號不需要擁有提問者會用到的連線。(3) 敏感欄位只在私聊、且整句都靠提問者自己的權限查到時，依提問者本人看得到的顯示；經由公共範圍查到的一律遮罩。(4) `GET /query/connections`、資料表清單、`/query/agent/access` 同樣認兩邊的連線範圍。尚未做：以提問者的名義提交工單、敏感資料存取與匯出的申請、收回機制。e2e 補 G13–G16，G9 改寫。規則見 [agent-access](reference/agent-access.md)。
- **12-30** 稽核明細的 Agent 摘要修正：沒有提問者時不再記錄也不再顯示「提問者缺少哪些表」（原本會把查到的每張表都列進去）；摘要內容改為跟著介面語言顯示。
- **12-30** 使用者面板的 agent 說明改成現行規則：原本寫「除了檢查 agent 自己的權限，也會檢查提問者的權限」，是改採「agent 自己有或提問者有」之前的說法。欄位名稱由「提問者沒有權限時」改為「檢查模式」，選項改為「觀察：agent 沿用現有權限」「強制：agent 只剩公共範圍」。`users-and-rbac` 的對應段落同步更新。
- **12-30** agent 帳號有自己的查詢上限：設定頁「查詢與執行 › 查詢限流」新增「每個 agent 同時執行查詢上限」「每個 agent 每分鐘查詢上限」，agent 帳號的查詢改用這組上限，被限流時訊息註明是所有提問者共用的上限。尚未儲存過時等於每人的上限，所以發版不改變任何帳號的額度；不帶這兩個欄位的儲存請求保留原值。e2e 補 G12。
- **12-30** 稽核頁可以看出 agent 替誰查：操作人欄在 agent 名稱後顯示「代某人」（沒有提問者時顯示「未指明提問者」），明細摘要列出提問者、對話、是否有權限與被遮罩的欄位數；用提問者的名字搜尋操作人也會找出 agent 替他做的查詢；CSV 匯出以 `agent (for 提問者)` 表示。
- **12-30** Agent 存取資料的權限控管，第四步：`GET /query/agent/access` 讓 agent 事先查詢「替這位提問者能查什麼」（每條連線的公共範圍與提問者的規則），只有 agent 帳號可用。第一階段到此完成；第二階段（代提問者申請、agent 頻率上限、稽核頁篩選）尚未開始。e2e 補 G11。
- **12-30** Agent 存取資料的權限控管，第三步：不會依提問者檢查的功能拒絕 agent 帳號（匯出的建立與下載、SQL 編輯器管理員模式、申請敏感資料存取、建立或修改排程報表），回 `403 agent_not_allowed` 並說明原因與替代做法。e2e 補 G10。
- **12-30** Agent 存取資料的權限控管，第二步：agent 的查詢（SQL 與 Redis）以標頭帶上提問者，表的權限由「agent 自己的規則（公共範圍）或提問者的規則」決定，連線範圍仍須 agent 自己有；敏感欄位只在提問者本人有生效中的核准且私聊時才不遮罩；回應與稽核帶上提問者資訊。規則與介面見 [agent-access](reference/agent-access.md)。與原方案的差異：不是「agent 與提問者都要有」，而是以提問者的權限為主、agent 只保留公共範圍；`enforce` 模式下 agent 只算直接授予它的規則。尚未做：匯出／管理員模式／排程報表的限制、提問者能查什麼的 API、代申請。e2e 補 G2–G9。
- **12-30** Agent 存取資料的權限控管，第一階段第一步：使用者新增帳號類型（`account_type`：`user`／`agent`）與提問者檢查模式（`agent_requester_mode`：`observe`／`enforce`），migration 123；使用者 API 可讀寫，使用者頁的管理面板可設定，列表標示 agent，agent 擁有全部權限或 `global.sensitive` 時顯示警告。**這一步只記錄設定，查詢的檢查還沒有依提問者判斷**（下一步）。e2e 補 G1。
- **12-30** 新建立的 MySQL／PostgreSQL 連線自動加入物件掃描與帳號掃描的清單（原本要到設定頁手動勾選，容易漏掉）；之後仍可取消勾選。刪除連線時兩份清單都會移除（原本只清物件掃描，留在帳號掃描清單的已刪除連線會讓設定頁無法儲存）。e2e 補 F6。
- **12-30** 工單詳情的語句錯誤訊息：平台重啟、執行崩潰、連線中斷時後端一律把結果標為 `outcome_unknown`，前端卻優先顯示線上 DDL 工具專用的「Online DDL 失敗…工具錯誤」，DML 語句也被這樣說明。改為先依中斷原因說明（服務重啟、崩潰、連線中斷、服務關閉），其餘才是線上 DDL 工具的說明。
- **12-30** 卡片內的表格改用卡片外框（續）：Binlog 匯出的「Binlog 檔案」、工單詳情（大卡片拆成概覽、查詢權限或 SQL 內容或語句結果、其他詳情等卡片；範圍與操作不是表格，接在上一張卡片底部）、新增工單的審查結果。工單詳情另外：「展開全部 SQL」改為表頭最左欄的圖示；一行放得下的短語句維持單行、不可展開；展開時 SQL 欄維持收合時的寬度；「其他詳情」的兩個區塊各有標題帶。頁首那一列（標題、狀態、工單號、返回列表）移除：標題改為概覽的第一欄，標題與描述預設一行、過長時可展開；「回滾」「重新提交」移到操作區；頂端路徑在工單與變更計畫詳情頁的列表一段改為連結。概覽不再重複提交者、審批者、執行者（審批流程已有）。審批流程的每個步驟顯示時間（提交、審批或拒絕、開始執行與耗時、完成；失敗或停止時在執行步驟標示結束時間；撤回時間在提交步驟），資料取自工單既有的時間欄位（`approved_at`、`withdrawn_at` 原本前端沒有使用）。步驟之間的連接線依進度變色（走到的綠色，停住或尚未走到的灰色）。語句結果的錯誤訊息預設一行、可展開。共用的審查訊息（`ReviewMessages`，工單詳情、新增工單、新增變更計畫都使用）的展開控制由訊息下方的一行文字改為第一行旁邊的箭頭，有隱藏行時顯示行數。執行步驟的時間標示「開始」與結束狀態並對齊。後端：中斷狀態的工單也寫入 `completed_at`。共用 `CARD_TABLE_CLASS`。共用表頭原本使用 Tailwind 不認得的 `bg-editor-toolbar`，所以沒有底色，固定在上方時會被資料列穿透，改為 `bg-panel`。新增工單頁的審查結果不再把整頁撐寬。
- **12-30** 工單列表的狀態篩選改為可複選，`GET /api/tickets` 的 `status` 可用逗號給多種狀態；列表可由網址帶入狀態（`/tickets?status=…`）。儀表板「最近需要關注」「久未處理」「最近失敗」三張清單加上「View all」，跳到工單列表並帶入對應的狀態（「久未處理」的時間條件與排序不帶入）。
- **12-30** 儀表板：卡片內的表格改用卡片本身的外框（5 張）；各列卡片統一為左右等寬；平台營運的三張工單清單改為顯示 5 筆；「存取範圍包含個人授權與群組授權」移到頁面的「?」說明。
- **12-30** 連線下拉選單統一：`DropdownSelect` 的分組標題顯示數量並可收合（選項超過 30 個時預設收合，搜尋時展開）；連線階段管理、排程報表、使用者頁篩選、工作流程規則的連線選單改為依資料庫類型分組（原本把類型寫在名稱後的括號）；SQL 編輯器連線選單的列距改成和其他選單相同。`groupConnectionOptions` 移到 `shared/lib`。
- **12-30** 設定頁「掃描」：帳號掃描與物件掃描的「納入的資料庫連線」由每個連線一張卡片改為可搜尋的勾選清單（固定高度、只看已選、依類型分組、計數），並可「選取／取消目前顯示的全部」。PickList 移到 `shared/ui` 並新增 `onToggleMany`。儲存的資料格式不變。新連線不會自動納入任何一種掃描（既有行為，未改）。
- **12-30** 設定頁 MySQL 回滾：開關獨立一行，回滾引擎補上欄位標籤，三個欄位對齊。
- **12-30** 設定頁「查詢與執行」由九個區塊整理成三個：SQL 編輯器（查詢逾時、每人限流、管理員控制台逾時、匯出逾時）、工單執行（變更計畫、Online DDL 工具、原生 DDL 等鎖保護、MySQL 回滾）、資料歸檔。欄位與儲存行為不變。
- **12-30** SQL 編輯器的連線選擇：還沒選連線時，左側只有一個帶邊框與箭頭的下拉選單（原本是沒有箭頭的「Select assets」，下方還有看似可用的物件搜尋框），並附一行說明；選好後才出現物件搜尋與庫表清單。選單內的連線依類型分組並顯示數量，超過 30 個時分組預設收合，搜尋時自動展開。「Run」停用時說明要先選連線。
- **12-30** 變更計畫（與階段）的狀態標籤改用和工單相同的配色：原本兩個頁面各自寫了一份，用主題的綠與紅，和工單的狀態標籤色調不同。
- **12-30** 工單與變更計畫詳情頁的路徑以編號結尾（原本停在「所有工單」「所有變更計畫」），瀏覽器分頁標題也改為編號。
- **12-29** 側邊欄收合的動畫由 360ms 縮短為 200ms（文字淡入淡出按比例縮短）：寬度每變一格右側內容就重排一次，儀表板每次收合瀏覽器的工作量由約 150ms 降到約 110ms。
- **12-29** 減少粗體：11–13px 的半粗體 316 處改為中等粗細（標題元素除外），14px 以下的粗體 30 處改為半粗體。逐頁量測半粗體以上的文字由 24% 降到 14%（參考設計為 8%）。
- **12-29** 顏色與圓角整理：成功、警示、危險色調深到 4.5:1 以上；預設主題在深色模式的主題色改為近白色並新增 `brand-fg`（主題色上的文字），44 處 `bg-brand text-white` 改用它；控制項圓角 114 處由 6px 改為 8px；沒有指定顏色的邊框統一用 `--border`。逐頁量測：淺色對比不足的文字 1.2% → 0.4%，6px 圓角的元件 18% → 3%。之後再把 `--success`、`--warning` 調深一階，讓 10px 的狀態標籤在自己的淡色底上也達 4.5:1（0.25%，剩下的是停用按鈕與提示文字）。
- **12-29** 補上進場動畫與過場：下拉選單、彈出選單、日期選擇器、右側面板、對話框、提示訊息出現時有 140–220ms 的進場動畫（`motion-pop`、`motion-overlay`、`motion-toast`）；輸入框、按鈕、連結、表格列的顏色變化有 150ms 過場；捲軸改為細的樣式。只有進場，沒有退場動畫；系統設定減少動態效果時停用。
- **12-29** 文字對比：表頭改為 12px、中等粗細的 `text-muted`（原為 11px 的 `text-faint`，對比 2.6:1）；39 處小字標籤由 `text-faint` 改為 `text-muted`；`--text-muted`、`--faint` 的灰階調深；通知數字標記改用固定的紅底。逐頁量測（38 頁）對比不足的文字由 7.4% 降到 1.2%（深色 4.4% → 0.1%），剩下的是狀態標籤與紅色的刪除按鈕。
- **12-29** 側邊欄底部不再重複顯示帳號、權限群組與登出：帳號資訊與登出統一在右上角的帳號選單；頂端區域名稱前的圖示移除。
- **12-29** 修正需要輸入 TOTP 的登入一律被記成密碼登入：MFA 驗證紀錄記下發起的登入方式（migration 122 的 `auth_method`、`auth_provider`），驗證通過後的登入階段沿用它。Cloudflare、未信任 MFA 的 Authentik、Lark 登入在帳號選單、登入階段與稽核中原本都顯示為密碼。
- **12-29** 登入設定改為逐欄位、環境變數優先於設定頁：Lark（App ID／Secret、登入開關、站點、Redirect）、OIDC（Authentik）、Cloudflare 的每個欄位，環境變數（含 Secrets Manager）有值就用它並在設定頁鎖住，其餘欄位由設定頁管理；開關只在 true 時、等於預設值的顯示名稱／Scopes／站點不算有設定。Lark App ID／Secret 由登入、通知、卡片共用同一份生效值。設定的讀取與儲存回應都不再帶回任何密鑰。啟動時 log 列出被覆寫的欄位與設定頁值不同的欄位。Cloudflare 登入（MR !182）因此也能在 Settings › 整合設定。
- **12-29** 介面文字不再轉全大寫：共用的可排序表頭（物件頁、使用者頁、慢查詢治理共 28 個欄位）與各頁的欄位標籤、區塊標題改為一般寫法；SQL 編輯器直式結果的欄位名稱照資料庫原樣顯示（原本被轉成全大寫）。7 個右側面板拿掉標題上方的小字。保留全大寫的只有類型縮寫、資料庫類型、狀態標籤等本身是縮寫的內容。規則寫入 ui-design-guidelines §3.2、§3.4。
- **12-28** Users › 查詢權限：手動授權由列表上方的單列表單改為右側面板（與建立使用者、權限群組一致，可 ESC／點外側關閉）。一次可選多個對象、多筆範圍、每筆多張資料表，後端新增 `POST /users/query-access-rules/batch`：全部成功或全部不建立、一次最多 200 條、對象已持有的規則跳過並回報。編輯仍針對單一規則。
- **12-28** 修正生產兩次 OOM 重啟（容器上限 4 GB）：讀取工單詳情時 `SELECT *` 會把該工單每一句的整份回滾語句（每句搬十幾萬列時約 6–7 MB，數百句合計數 GB）讀進記憶體，而執行中的詳情頁每完成一句就重抓一次。改為詳情只讀回滾的狀態與大小（`ListByTicket` 不含 `rollback_sql_encrypted`），查看回滾與建立回滾工單時才讀取選定的幾筆；新增 `GET /tickets/{id}/progress`，執行中的 DML 工單詳情頁只抓進度並合併同時到達的更新。本機重現：3 個分頁輪詢時多佔的記憶體由約 190 MB 降為 0，單次請求 78 ms → 14 ms。回滾視窗同步調整：清單只列每句的狀態與大小，逐句點開才讀取內容（超過 256 KB 只顯示開頭）；建立回滾工單前先以大小判斷，所選合計超過 15 MB 回 `422 rollback_ticket_too_large`。影響 0 列的語句回滾狀態改為 `no_changes`，不再是原因空白的失敗；my2sql 失敗而 stderr 為空時改帶 stdout 最後一行或結束碼。
- **12-28** 分區策略第三階段（migration `121`）：保留方式新增「換出成獨立資料表」。過期的分區以 `EXCHANGE PARTITION` 換成 `<資料表>_<分區名>`（可指定同一連線上的歸檔資料庫），資料保留，再移除空分區。換出前失敗會移除剛建立的空表；換出後失敗則保留歸檔表，下次只補做移除分區。歸檔資料庫不存在或名稱已被使用時平台不處理並說明。做過 INSTANT 欄位變更的表在 MySQL 8.0 不能 EXCHANGE（錯誤 1731），平台事先偵測並說明要重建整張表。
- **12-28** 分區策略第二階段（migration `120`）：每條策略可設定保留期限（保留幾天的資料，或保留最近幾個已結束的分區），過期的分區以 `DROP PARTITION` 刪除。預設需要 DBA 確認：每日檢查只列出過期的分區（`awaiting_confirmation`），DBA 在面板確認後平台重新讀表，清單相同才執行；也可以逐條開啟自動刪除。正在寫入的分區、之後的分區與 `MAXVALUE` 永遠不刪。
- **12-28** 分區策略（第一階段，migration `119`）：DBA 替分區表設定「提前多久、一次建幾個」，平台每天讀取目標庫的實際分區，需要時以讀寫帳號直接執行 `ALTER TABLE`（不經過工單），並留下執行紀錄與稽核。沒有 `MAXVALUE` 用 `ADD PARTITION`，有則切開空的 `MAXVALUE` 分區；`MAXVALUE` 已有資料、非 RANGE、有子分區等情況平台不處理並說明原因。新權限 `partition_policies.read`／`.manage`（預設給 DBA）。工單的執行計畫同步新增例外：只切開空的 `MAXVALUE` 分區時選原生。見 [分區策略](reference/partition-policies.md)。
- **12-27** Users 頁：四個分頁加上搜尋與下拉篩選（條件記在網址上，顯示符合筆數）；管理面板改為內部分頁、儲存列固定在底部並顯示未儲存的修改數；重設 MFA、停用／啟用、刪除統一為「確認後立刻生效」，不再有「標記後還要按儲存」的操作。`Esc` 與按面板外側可關閉（有未儲存的修改先詢問），資料庫連線與遮罩規則的面板、確認框一併支援。「權限與範圍」改成一張勾選表格（每個功能一列）與連線勾選清單，從權限群組繼承的項目顯示為已勾並鎖住；面板加寬到 960px。權限群組、連線與群組成員改用同一個勾選清單（搜尋、只看已選、固定高度）；以 1,000 個連線、100 個群組、300 個使用者的假資料實測，面板內容高度約 1,630px、勾選反應約 8ms。規範見 [UI 設計規範 §3.4](explanation/ui-design-guidelines.md)。
- **12-24** 平台用不了的連線統一回應：各入口原本對同一種情況回 `422`／`500`／`502` 不等，也分不出「連不上」與「帳號被拒」。現在連不上回 `424 target_unreachable`、帳號或 TLS 被拒回 `422 target_account_rejected`，訊息帶連線名稱與下一步；連線測試逐個帳號寫出原因。e2e 補 U 組（MySQL／PostgreSQL／Redis 共 5 個案例）。規則見 [API 參考](reference/backend-api-and-permissions.md)。
- **12-24** 第二輪誤回 `5xx`：DBA 工具對目標庫的操作（資料表結構匯出／同步預覽、DDL 統計預熱、資料歸檔預覽、Binlog 匯出、連線階段的取消／終止）在目標庫回報「不存在」「沒有權限」「語句被拒」「沒開 binlog」「連線已結束」時回對應的 `4xx` 並帶出原因；PostgreSQL 的 Metadata 搜尋略過讀不到的資料庫（`skipped_databases`），不再整個失敗。
- **12-24** 呼叫端可自行處理的錯誤不再回 `5xx`：查表結構時資料庫或表不存在回 `404`（生產 3 天 12 筆 `500`）、名稱重複回 `409`、匯出下載時資料庫拒絕 SQL 回 `422` 並帶出原因、資料歸檔表清單的名稱檢查回 `400`；瀏覽器自行中斷的請求在 request log 記為 `499`。規則見 [API 參考](reference/backend-api-and-permissions.md)。
- **12-23** 查詢權限與敏感欄位查詢權限工單的 Lark 卡片顯示申請說明，敏感欄位工單另外列出命中的敏感欄位與存取期限，審批人不必開平台即可判斷。
- **12-23** SQL 匯出下載改為邊讀邊寫（記憶體用量與匯出大小無關，沒有筆數上限），每個 DB 連線同時最多 2 個匯出；中途失敗時切斷連線並記錄已送出的列數。PostgreSQL 的 JSON／JSONB、陣列、UUID、範圍型別在 SQL Editor 與匯出檔改為顯示資料庫自己的文字（原本是 `map[k:1]`、`[1 2 3]`、16 個數字）。
- **12-22** 分區語句（整句只有分區操作的 `ALTER TABLE`）的執行計畫不再等人選方式（原本因沒有演算法探測結果被判為需人工，審批後自動執行不會啟動，testnet `TK-20261222-125821000-46BB01`）：針對既有分區的操作（DROP／TRUNCATE／ADD／EXCHANGE PARTITION 等）一律原生，且不可改選 gh-ost／pt-osc（實測兩個工具會回報成功但資料未刪，回 `partition_native_only`）；重新切分（PARTITION BY、REMOVE PARTITIONING、REORGANIZE、COALESCE、REBUILD）原生執行會搬動整張表並擋住寫入，不論表大小都交給外部工具（執行人可改為原生）。審查的演算法探測改把 `ALGORITHM`／`LOCK` 子句放在語句最前面（放在分區子句後是語法錯誤），其他變更與 `PARTITION BY`／`REMOVE PARTITIONING` 寫在同一句時也能依探測結果自動選方式；只能原生的分區語句不做探測。Metadata 物件採集改在關閉 `information_schema_stats_expiry` 的連線上讀取表與資料庫大小：重建表後頁面不再顯示最多 24 小時前的大小與可回收空間。
- **12-16** Objects 頁顯示碎片率與可回收空間（migration `115`）；內建審批群組 `data_owner`、`security` 補上 `tickets.read`（migration `116`）；以示範資料自動產生文件截圖（`make screenshots`）；新增工單頁在 1440px 寬視窗溢出的修正；深色模式選取反白。Git 歷史移除誤提交的 `frontend/node_modules` 與 `backend/.gocache`，所有 commit hash 已改寫。
- **12-14** DB 連線憑證可改由 AWS Secrets Manager 提供（migration `114`）；PostgreSQL 審查規則獨立設定（migration `113`）；PostgreSQL 工單可建庫、刪庫；工單類型不接受的語句逐句標示；只改表註解的 ALTER 自動確認為原生；MR !166 review 的項目全部修正（Dry-run 期間停止、PostgreSQL 改名與改 owner 限表層級、CTE 檢查 WHERE、重試套用分權規則、卡片等鎖重試、卡片重發、`pg_blocking_ddl` 漏報、API token 不能恢復工具）。
- **12-09** PostgreSQL 工單支援常用 DDL／DML，加上等鎖上限、擋讀寫寫法的審查提醒（migration `112`）與 INVALID 索引提示；審查後直接送單重用影子表驗證結果；目標庫不允許建 trigger 時不建議 pt-osc；只有可能影響資料的語句需要人確認；慢查詢的排除設定套用到治理頁。
- **12-08** Dry-run 改在輪到該句時才跑、失敗可重試、清理 Dry-run 留下的暫存表；API token 不能開始執行工單；DBA 群組不可刪除；SQL Editor 管理模式請求中斷時終止資料庫端語句；自動執行開始時不再通知執行人。
- **12-07** DDL 執行計畫（migration `110`、`111`）：平台為每句 DDL 建議執行方式，整單、逐句、定時與審批後自動執行都依計畫進行。

## 已知限制與尚未接入項目

- 平台以單副本部署為前提；多副本限制見 [工程待辦](TODOS.md) 第 2 項。
- DDL 執行計畫在 Testnet 還有未驗收的項目（卡片在工具執行中的暫停／恢復／取消、審批後自動執行的重新檢查與自動重試、Dry-run 暫存表清理等），見 [工程待辦](TODOS.md) 第 12 項。本機 e2e 的 gh-ost 因 Docker 連接埠對應一律失敗，gh-ost 相關行為只能在 Testnet 驗。
- Change Plan 的子工單不產生執行計畫，仍全部以 Native 執行。
- 外部工具執行期間的 Lark 卡片定時更新由行程內的計時器負責，服務重啟後不會接續，直到工單狀態改變或有人按「重新整理」。
- PostgreSQL 工單沒有影子表驗證、DML 沒有 EXPLAIN 檢查與回滾語句，見 [工程待辦](TODOS.md) 第 14 項。
- MySQL 的碎片率取自 `DATA_FREE`，只算整塊空出的區段，零散刪除留下的半空頁面不計入，是下限；PostgreSQL 是估計值。
- AWS Secrets Manager 憑證：認證失敗時不會主動重讀 secret，輪替後最多約 1 分鐘內新連線可能失敗。
- Data Archive 已完成到頁面與排程（D1–D6），以 `data_archive_enabled` 預設關閉，環境驗收尚未執行，見 [Data Archive 規格](specs/active/20261020-data-archive-spec.md)。
- 根目錄 `make lint` 只執行 Go lint，尚未納入前端 ESLint；application image build 也沒有把 ESLint 當成 gate。
- 尚未導入瀏覽器 E2E 與視覺回歸測試；目前決定延後，不是遺漏。`make screenshots` 用 Playwright 操作真實頁面，但只產生截圖、不做斷言。

## 下一步

1. 完成 DDL 執行計畫在 Testnet 的驗收清單（[工程待辦](TODOS.md) 第 12 項）。
2. 分區自動擴建與刪除，**2027-01 月底前**要上線或再手動補一次 `slow_queries` 分區（[工程待辦](TODOS.md) 第 11 項）。
3. 依 [Change Plan Hybrid Review 驗收手冊](how-to/verify-change-plan-hybrid-review.md) 執行 Testnet shadow comparison 與 rollout 驗收。
4. 依 [Online DDL 驗收手冊](how-to/verify-online-ddl-execution.md) 執行 Aurora Testnet 分階段驗收並保存可追溯結果。
5. 在 Aurora Testnet 執行 Table Schema Management smoke checklist 並保存驗收結果。
6. 評估將前端 lint gate 接入 Makefile 與 application image build。
7. 長期技術債與部署準備事項見 [工程待辦](TODOS.md)。

## Canonical 文件

- 模組位置與修改入口：[專案導覽](explanation/project-map.md)
- 系統邊界與資料流：[架構總覽](explanation/architecture-overview.md)
- UI 目標態：[UI 設計規範](explanation/ui-design-guidelines.md)
- 現行 API 與權限：[後端 API 與權限對照](reference/backend-api-and-permissions.md)
- 前端測試標準：[前端 Routed Page 測試覆蓋](reference/frontend-routed-page-test-coverage.md)
- 文件分類與完整索引：[文件總覽](README.md)
- 尚未排程的工程工作：[工程待辦](TODOS.md)

## Session 交接

- 已提交的事實以 Git history 與 canonical 文件為準。
- 尚未完成的短期工作可在 session 結束時使用 `context-save` 保存，新 session 使用 `context-restore` 恢復。
- checkpoint 是本機交接資料，不可取代 repository 內的狀態與 reference 文件。
