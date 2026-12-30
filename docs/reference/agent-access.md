# Agent 存取資料的權限

Agent 是替提問的人回答問題的帳號（例如聊天機器人）。平台原本只認呼叫者本人的權限，任何能和 agent 對話的人都拿得到 agent 名下的資料。本文說明平台如何依「替誰查」決定 agent 能查什麼，以及 agent 端要怎麼呼叫。

設計背景與分階段計畫見專案狀態；本文只描述現行行為。

## 把帳號設為 agent

在「使用者 › 管理 › 基本資料」把帳號類型設為 Agent（API：`PATCH /users/{id}` 的 `account_type`），並選擇檢查模式（`agent_requester_mode`）：

| 模式 | agent 自己的查詢權限怎麼算 |
|---|---|
| `observe`（預設） | 和設為 agent 之前完全相同（含權限群組與全部權限），所以不會讓原本查得到的查詢失敗。每次查詢會記錄提問者自己有沒有權限 |
| `enforce` | 只算直接授予這個 agent 帳號的查詢權限規則，這份清單就是 agent 的**公共範圍**；權限群組的規則與「全部權限」都不算 |

## 判斷規則

| 檢查 | 規則 |
|---|---|
| 能不能用這條連線 | agent 自己的資料庫範圍要有這條連線。DBA 用它決定 agent 最多碰得到哪些資料庫 |
| 能不能查這張表（Redis 為 key） | agent 自己有（見上表），或提問者有。提問者必須仍有這條連線的資料庫範圍，他名下的規則才算數 |
| deny 規則 | agent 帳號的 deny 規則一律優先（任何人都不能透過 agent 讀）。提問者的 deny 規則在 `enforce` 模式下優先，`observe` 模式只記錄 |
| 提問者有「全部權限」 | 透過 agent 時不跳過規則，一樣逐張表判斷 |
| 敏感欄位 | 一律遮罩，除非提問者本人有生效中的敏感資料存取核准，而且對話是私聊。agent 自己的權限與核准、提問者的常設 `global.sensitive` 權限都不會解除遮罩。這一項不分模式，設為 agent 後立即生效 |
| 沒有提問者，或對應不到 | 只能查 agent 的公共範圍 |

提問者必須是啟用中的一般使用者；agent 帳號不能當提問者。

## 呼叫方式

agent 以自己的帳號呼叫 `POST /api/query`（SQL 與 Redis 相同），另外帶上這些標頭。**只有 agent 帳號帶的標頭會被採用**，一般使用者帶了一律忽略。

| 標頭 | 內容 |
|---|---|
| `X-Maestro-Requester-Union-Id` | 提問者的 Lark union_id。平台以它比對使用者的 Lark Union ID 或 Lark 登入時綁定的 union_id |
| `X-Maestro-Requester-Email` | 提問者的企業信箱，union_id 對應不到時使用（完全相符才算） |
| `X-Maestro-Chat-Type` | `p2p`（私聊）或 `group`。沒有帶或其他值都視為別人看得到的對話 |
| `X-Maestro-Chat-Id`、`X-Maestro-Message-Id` | 聊天室與訊息編號，寫入稽核，供事後對回原訊息 |

這些值平台無法自行驗證，必須由 agent 的執行框架從聊天事件取得後填入，不可以讓模型自己填。open_id 每個 Lark 應用各一套，不能用來對應，請用 union_id。

## 回應

查詢成功時，回應多一個 `agent_request`：

```json
{
  "agent_request": {
    "mode": "observe",
    "chat_type": "group",
    "requester": { "given": true, "resolved": true, "username": "ben" },
    "requester_has_access": false,
    "requester_missing": [{ "database": "shop", "table": "orders" }],
    "notices": [{ "code": "requester_lacks_query_access", "message": "…" }]
  }
}
```

`requester_has_access` 在沒有可辨識的提問者時是 `null`。`notices` 是 agent 需要處理或轉達的事：

| code | 意思 |
|---|---|
| `requester_not_given` | 沒有帶提問者，只套用了 agent 的公共範圍 |
| `requester_not_found` | 對應不到啟用中的平台使用者。請對方先用 Lark 登入平台一次 |
| `requester_lacks_query_access` | 提問者自己沒有這些表的權限（`observe` 模式下資料仍然回傳），訊息附申請連結 |
| `sensitive_masked_not_private` | 結果含敏感欄位，因為不是私聊而遮罩。敏感資料不可在群裡發送 |
| `sensitive_masked_requester_no_access` | 私聊，但提問者沒有生效中的敏感資料存取核准 |
| `sensitive_masked_no_requester` | 私聊，但沒有可辨識的提問者 |

查詢被拒時回 `403`，`code` 為 `agent_query_access_missing`。`error` 是一句可以直接轉達的說明（誰缺哪張表、申請連結，或需要先做什麼），`missing` 列出不能讀的物件，並附同樣的 `agent_request`。

## 事先查詢能查什麼

`GET /api/query/agent/access`（只有 agent 帳號可用，帶同樣的提問者標頭）回傳替這位提問者可以查的範圍，讓 agent 在回答前就能告訴對方哪些查得到、哪些要先申請。加上 `?db_connection_id=N` 只看一條連線。

```json
{
  "agent_request": { "mode": "enforce", "chat_type": "p2p", "requester": { "given": true, "resolved": true, "username": "ben" }, "notices": [] },
  "connections": [
    {
      "id": 4, "name": "shop", "db_type": "mysql",
      "public_all": false,
      "public": [{ "database": "shop", "table": "stores", "effect": "allow", "expires_at": null }],
      "requester_in_scope": true,
      "requester": [{ "database": "shop", "table": "orders", "effect": "allow", "expires_at": "2027-01-15T00:00:00Z" }]
    }
  ]
}
```

- 只列出 agent 自己資料庫範圍內的連線；不在清單裡的連線透過 agent 一律查不到。
- `public` 是 agent 自己的規則（公共範圍，任何人問都能查）；`public_all` 為 `true` 表示 agent 帳號本身可以讀這條連線的全部內容（只會出現在 `observe` 模式且 agent 擁有全部權限時）。
- `requester` 是提問者的規則；`requester_in_scope` 為 `false` 時提問者沒有這條連線的資料庫範圍，他的規則不算數，清單為空。
- `database`、`table` 是樣式，`*` 代表全部；Redis 連線的 `database` 是 DB 編號、`table` 是 key 樣式。`effect` 為 `deny` 的規則優先於 allow。
- 這裡只描述規則；每次查詢執行時仍會實際檢查。一般使用者呼叫會得到 `403 agent_only`，自己的範圍請用 `GET /api/account/access-scopes`。

## 稽核

稽核頁的操作人欄會在 agent 名稱後面顯示「代某人」；用提問者的名字搜尋操作人，也會找出 agent 替他做的查詢。匯出的 CSV 以 `agent 名稱 (for 提問者)` 表示。

`query_execute` 與 `query_blocked` 的 details 多一個 `agent`：檢查模式、提問者的使用者編號與名稱、是否有帶提問者、對話類型、聊天室與訊息編號、提問者自己是否有權限（`requester_access`）、缺少的物件，以及被遮罩的敏感欄位數。

## agent 帳號不能使用的功能

下列功能不會依提問者檢查，所以 agent 帳號不論有什麼權限都不能使用。呼叫時回 `403`，`code` 為 `agent_not_allowed`，`error` 說明原因與替代做法。

| 功能 | 原因 | 替代做法 |
|---|---|---|
| 匯出（建立與下載） | 會把整份結果交出去 | 由提問者自己在 SQL 編輯器申請 |
| SQL 編輯器的管理員模式 | 以讀寫帳號直接執行 | 由 DBA 在平台上操作 |
| 申請敏感資料存取 | 只有提問者本人的核准才會解除遮罩 | 由提問者自己在 SQL 編輯器申請 |
| 建立或修改排程報表 | 沒有人提問也會持續送出資料 | 由有權限的人在平台上設定 |

## 尚未涵蓋

- agent 帳號仍可提交一般工單（DDL、DML、查詢權限）。查詢權限工單核准後規則會授予 agent 帳號本身，等於擴大它的公共範圍，審批時請留意。
- 查詢頻率上限算在 agent 帳號上，所有提問者共用，沒有依提問者分開計算。agent 帳號有自己的一組上限（設定頁「查詢與執行 › 查詢限流」），可以和每人的上限分開調整。
- 表名與欄位名的瀏覽只看 agent 的連線範圍。
- 還不能代提問者申請權限。
- 「事先查詢能查什麼」不包含提問者是否有生效中的敏感資料存取核准。
