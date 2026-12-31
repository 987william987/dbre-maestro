# 文件截圖

`docs/assets/screenshots/` 的圖片由這裡的腳本產生，不是從真實環境截下來再打碼。畫面上的連線、資料庫、使用者、工單與數字全部是編出來的示範資料，所以圖片裡不會有任何真實名稱。

## 重新產生

需要 Docker、Node.js、Python 3 與本機的 Google Chrome。

```bash
make screenshots
```

這會：

1. 用 `compose.yml` 啟動一套拋棄式的環境：平台本身（API、前端、metadata 資料庫），加上三個示範目標庫（`shop` MySQL、`analytics` PostgreSQL、Redis）。資料庫都放在記憶體，不留任何資料。
2. 執行 `seed.py`，透過平台自己的 API 建立示範使用者、連線與各種狀態的工單（提交 → 審批 → 執行都走真實流程），以及遮罩規則、變更計畫、排程報表、資料表結構同步、資料歸檔與 Binlog 匯出等各功能頁需要的資料。
3. 執行 `capture.mjs`，以示範使用者登入、逐頁截圖到 `docs/assets/screenshots/<語系>/`（目前 30 個畫面，檔名 `01-` 到 `30-`）。
4. 關閉並刪除這套環境。

映像檔已建置過的情況下，整個流程約 7 分鐘。

只想重拍某一張時，保留環境後指定檔名的一部分：

```bash
cd scripts/screenshots
docker compose -f compose.yml up -d --build && python3 seed.py
node capture.mjs slow-queries          # 兩個語系
node capture.mjs slow-queries zh-TW    # 只拍一個語系
node capture.mjs 03-,04-,10-           # 一次重拍幾張（用逗號分隔）
docker compose -f compose.yml down -v
```

`seed.py` 以全新的環境為前提，不能對同一套環境重複執行；要重新建立資料時先 `down -v` 再 `up`。

## 內容

| 檔案 | 用途 |
|---|---|
| `compose.yml` | 示範環境。埠號避開本機開發環境（API `18080`、前端 `15173`） |
| `fixtures/shop-mysql.sql`、`fixtures/analytics-pg.sql` | 示範目標庫的表與資料。`shop` 另外建立空資料庫 `shop_staging`（資料表結構同步的目標），以及連線階段管理頁上出現的三個應用程式帳號 |
| `fixtures/slow-query-demo.sql` | 慢查詢治理頁的示範資料（平常由慢查詢收集程式寫入監控 schema） |
| `fixtures/metadata-demo.sql` | DB Metadata 物件快照的示範數字（正式環境規模的大小與碎片率） |
| `fixtures/partition-demo.sql` | 分區表檢查頁的示範快照（快用完與正常的分區表各幾張；日期以執行當天為基準） |
| `fixtures/meta-grants.sql` | 平台做 MySQL DDL 影子驗證需要的授權 |
| `seed.py` | 建立使用者、連線、查詢權限、工單，以及各功能頁的示範資料 |
| `capture.mjs` | 要拍哪些畫面、用哪個使用者、怎麼操作到那個畫面 |

## 新增或調整畫面

在 `capture.mjs` 的 `SCREENS` 加一筆：檔名、看這個畫面的使用者，以及 `open`（如何到達該畫面）。需要新的示範資料時加在 `seed.py` 或 `fixtures/`，一律用編造的名稱。

每個畫面都會拍繁體中文與英文兩版（淺色）；儀表板另外拍深色版。

畫面上的控制項一律用兩個語系都符合的名稱尋找（見 `capture.mjs` 的 `LABEL`）。除了 `name`、`user`、`open`，每筆還可以設定：

| 欄位 | 用途 |
|---|---|
| `width`、`height` | 視窗大小，預設 1440 × 900。內容較寬或較長的頁面才需要調整 |
| `keepScroll` | 截圖前不把橫向捲動歸零。工單的語句表格比頁面寬，執行方式在最右邊，相關畫面用這個設定 |
| `cleanup` | 截圖後執行的收尾動作。連線階段管理頁用它結束為了截圖而啟動的示範查詢 |

## 哪些資料不是走平台流程產生的

- DB Metadata 物件快照與分區表快照：直接寫入 metadata 資料庫（`fixtures/metadata-demo.sql`、`fixtures/partition-demo.sql`）。掃描排程設在很久以後，不會覆蓋這些資料。
- 慢查詢資料：由 `fixtures/slow-query-demo.sql` 建立，平常由慢查詢收集程式寫入。
- 連線階段管理頁上的查詢：`capture.mjs` 截圖時以示範帳號直接在 `shop-mysql` 執行幾個會跑一陣子的查詢，截完立刻結束。

其餘畫面的資料都由 `seed.py` 透過平台 API 建立。DDL 執行計畫的工單在寫入物件快照之後才提交，所以審查看到的是快照中正式環境規模的列數，平台才會建議 gh-ost。
