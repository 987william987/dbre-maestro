# 本機開發教學

這份教學會帶你從零啟動 DBRE Maestro，本機打開 UI，並完成一次最基本的驗證流程。

## 你會完成什麼

你會把整個系統在本機跑起來，進入前端，並確認 backend / frontend / Meta DB 都正常工作。

## What you'll need

- Docker 與 Docker Compose
- `make`
- 一份可用的 `.env`

## Step 1: 準備環境變數

把 `.env.example` 複製成 `.env`，至少補齊以下值：

```dotenv
MYSQL_APP_PASSWORD=changeme_app
MYSQL_ROOT_PASSWORD=changeme_root
DBRE_ENCRYPTION_KEY=BASE64_32_BYTE_KEY
JWT_SECRET=long-random-string
```

這一步完成後，app 才能正常解密 DB 連線設定並簽發 JWT。

## Step 2: 啟動整個系統

執行：

```bash
make dev
```

這一步會啟動：

- MySQL
- Go backend
- Vite frontend

做到這裡，你就已經有一個可打開的系統了。

## Step 3: 驗證服務是否正常

打開：

- 前端：`http://localhost:5173`
- 健康檢查：`http://localhost:8080/api/health`

如果健康檢查正常，你會看到 API 回應；如果前端正常，你會看到登入或 setup 畫面。

## Step 4: 完成初始化或登入

若是第一次啟動，先走 `/setup` 建立初始管理員帳號；若資料已存在，直接登入。

登入後可先確認：

- 預設導頁是否正常
- 左側導航是否依權限顯示

## Step 5: 做第一個工作流驗證

至少選一個最短路徑驗證：

### 選項 A：看 Settings

如果你有 `settings.read`：

1. 打開 `/settings`
2. 確認 SQL Editor timeout 與 metadata scan 欄位可顯示

### 選項 B：看 SQL Editor

如果你有 `sql_editor.query`：

1. 打開 `/sql-editor`
2. 確認頁面初始化成單一 tab，預設 SQL 是：

   ```sql
   SELECT 1;
   ```

3. 若已有 DB connection，可執行一次查詢

### 選項 C：看 Tickets

如果你有 ticket workspace 權限：

1. 打開 `/tickets`
2. 確認列表可正常載入

## 本機開發注意事項

### 同時開太多分頁會讓頁面卡在載入中

每個登入後的分頁都會保持一條即時事件長連線（`/api/events/stream`）。本機 Vite dev server（`localhost:5173`）走 HTTP/1.1，Chrome 對同一 origin 最多只開 6 條連線；同時開約 5 個以上分頁時，連線會被占滿，新請求只能排隊，頁面會停在「Loading...」、重新整理也沒有反應，後端 log 也看不到這些請求。

處理方式：

- 把 `localhost:5173` 的分頁關到剩 1～2 個後再重新整理。
- 需要多開時，改用另一個 Chrome 設定檔或無痕視窗，它們有各自的連線額度。

這是已知的本機限制，不是程式錯誤；正式環境若經由 HTTP/2 的 ALB／ingress 提供服務，通常不會遇到。

### 以下功能預設關閉，需要時到 Settings 開啟

新建立的 Meta DB 沒有這些設定值，一律視為關閉。到 Settings › Query Execution 開啟後儲存即生效，不需重啟服務：

| 功能 | Settings 開關 | 設定 key | 關閉時的行為 |
|---|---|---|---|
| Online DDL：gh-ost | 啟用 gh-ost DDL 執行 | `ddl_ghost_enabled` | DDL 工單的執行方式只能選 Native，gh-ost 顯示為 disabled |
| Online DDL：pt-osc | 啟用 pt-osc DDL 執行 | `ddl_ptosc_enabled` | 同上，pt-osc 顯示為 disabled |
| 資料歸檔（pt-archiver） | 啟用資料歸檔 | `data_archive_enabled` | 仍可檢視既有任務，但無法建立任務、手動執行或排程觸發 |
| 變更計畫（Change Plan） | 啟用變更計畫建立 | `change_plan_creation_enabled` | Preview 可用；建立、draft 修改與提交回傳 `change_plan_creation_disabled` |

Online DDL 與資料歸檔另外需要 image 內有對應工具；Settings 頁面會在開關下方顯示工具是否可用及版本。

## What you built

你現在已經在本機跑起：

- React 前端
- Go API
- MySQL Meta DB
- 受控的治理工作台骨架

下一步建議依你要做的工作閱讀：

- [架構總覽](../explanation/architecture-overview.md)
- [SQL Editor 參考](../reference/sql-editor.md)
- [Tickets 參考](../reference/tickets.md)
- [設定與環境變數](../reference/configuration.md)
