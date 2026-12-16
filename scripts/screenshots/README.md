# 文件截圖

`docs/assets/screenshots/` 的圖片由這裡的腳本產生，不是從真實環境截下來再打碼。畫面上的連線、資料庫、使用者、工單與數字全部是編出來的示範資料，所以圖片裡不會有任何真實名稱。

## 重新產生

需要 Docker、Node.js、Python 3 與本機的 Google Chrome。

```bash
make screenshots
```

這會：

1. 用 `compose.yml` 啟動一套拋棄式的環境：平台本身（API、前端、metadata 資料庫），加上三個示範目標庫（`shop` MySQL、`analytics` PostgreSQL、Redis）。資料庫都放在記憶體，不留任何資料。
2. 執行 `seed.py`，透過平台自己的 API 建立示範使用者、連線與各種狀態的工單（提交 → 審批 → 執行都走真實流程）。
3. 執行 `capture.mjs`，以示範使用者登入、逐頁截圖到 `docs/assets/screenshots/<語系>/`。
4. 關閉並刪除這套環境。

只想重拍某一張時，保留環境後指定檔名的一部分：

```bash
cd scripts/screenshots
docker compose -f compose.yml up -d --build && python3 seed.py
node capture.mjs slow-queries
docker compose -f compose.yml down -v
```

## 內容

| 檔案 | 用途 |
|---|---|
| `compose.yml` | 示範環境。埠號避開本機開發環境（API `18080`、前端 `15173`） |
| `fixtures/shop-mysql.sql`、`fixtures/analytics-pg.sql` | 示範目標庫的表與資料 |
| `fixtures/slow-query-demo.sql` | 慢查詢治理頁的示範資料（平常由慢查詢收集程式寫入監控 schema） |
| `fixtures/metadata-demo.sql` | DB Metadata 物件快照的示範數字（正式環境規模的大小與碎片率） |
| `fixtures/meta-grants.sql` | 平台做 MySQL DDL 影子驗證需要的授權 |
| `seed.py` | 建立使用者、連線、查詢權限與工單 |
| `capture.mjs` | 要拍哪些畫面、用哪個使用者、怎麼操作到那個畫面 |

## 新增或調整畫面

在 `capture.mjs` 的 `SCREENS` 加一筆：檔名、看這個畫面的使用者，以及 `open`（如何到達該畫面）。需要新的示範資料時加在 `seed.py` 或 `fixtures/`，一律用編造的名稱。

每個畫面都會拍繁體中文與英文兩版（淺色）；儀表板另外拍深色版。
