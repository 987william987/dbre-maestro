# Agent 存取資料的權限

Agent 是替提問的人做事的帳號（例如聊天機器人）。它自己只有一份「公共範圍」；提問者有平台帳號時，用的是提問者本人的權限。本文是現行行為，也是 agent 對接的依據。

## 三條規則

1. **agent 自己只有公共範圍**：DBA 直接授予 agent 帳號的連線與資料表。任何人問都能查，敏感欄位永遠遮罩。
2. **提問者有平台帳號時，用提問者的權限**：能查的是「提問者自己的權限」加上「公共範圍」。提問者的權限和他自己登入平台時相同，包含「全部權限」。
3. **agent 只能做白名單裡的事**，其餘一律拒絕。

## 把帳號設為 agent

在「使用者 › 管理 › 基本資料」把帳號類型設為 Agent（API：`PATCH /users/{id}` 的 `account_type`），並選擇檢查模式（`agent_requester_mode`）。模式只決定 agent 自己的公共範圍怎麼算：

| 模式 | 公共範圍 |
|---|---|
| `observe`（預設） | agent 帳號現有的全部權限（含權限群組與全部權限）。用於切換期間：原本查得到的照常查得到，同時記錄提問者自己有沒有權限 |
| `enforce` | 只有直接授予 agent 帳號的查詢權限規則。權限群組的規則與「全部權限」都不算 |

## 白名單

| 可以做的事 | API |
|---|---|
| 查詢資料 | `POST /api/query`、`POST /api/query/cancel`、`GET /api/query/constraints` |
| 回報已撤回敏感資料、列出待撤回的項目 | `POST /api/query/agent/disclosures/{id}/recalled`、`GET /api/query/agent/disclosures` |
| 查詢歷史與常用查詢 | `GET /api/query/history`、`GET`／`POST /api/query/saved-queries`、`DELETE /api/query/saved-queries/{id}` |
| 列出連線、資料庫、資料表與欄位 | `GET /api/query/connections`、`GET /api/query/agent/access`、`GET /api/db-connections`（連線管理清單）、`GET /api/db-connections/{id}/metadata/...`、`GET /api/db-metadata/{inventory,objects,partitions}` |
| 申請敏感資料存取、申請匯出並下載匯出檔 | `POST /api/query/sensitive-access`、`POST /api/exports`、`GET /api/exports/{id}/download` |
| 提交工單（只限 `query_access`、`ddl`、`dml`）與提交前的 SQL 預審 | `POST /api/tickets`、`POST /api/tickets/review`、`GET /api/tickets/connections[/{id}/databases]` |
| 查看工單狀態與進度、撤回工單 | `GET /api/tickets`、`GET /api/tickets/{id}`、`GET /api/tickets/{id}/progress`、`POST /api/tickets/{id}/withdraw` |
| 變更計畫：預覽、建立、修改草稿、提交、查看、撤回 | `GET`／`POST /api/change-plans`、`POST /api/change-plans/preview`、`GET`／`PATCH /api/change-plans/{id}`、`GET /api/change-plans/{id}/continuation`、`POST /api/change-plans/{id}/submit`、`POST /api/change-plans/{id}/withdraw` |
| 自己的登入階段 | `/api/auth/me`、`/api/auth/logout`、`/api/auth/sessions` |

其餘 API 對 agent 帳號一律回 `403`，`code` 為 `agent_not_allowed`，`error` 說明原因與該由誰處理。審批、執行、停止、重試或取消執行中的變更計畫、管理員模式、排程報表，以及其他管理功能都在白名單之外。白名單放在所有需要登入的 API 都會經過的檢查點（`middleware.RequireActiveUser`），新增的 API 預設也是拒絕；一般使用者不經過這個檢查。

## 以誰的名義

| 功能 | 以誰的名義處理 |
|---|---|
| 工單、變更計畫、敏感資料存取申請、匯出申請與下載、查詢歷史、常用查詢、連線管理清單 | **提問者**。請求整個以提問者的身分處理：檢查的是提問者的功能權限與連線範圍，建立的工單屬於提問者（提交者是他，之後的通知、撤回、核准後的權限都算在他身上） |
| 查詢、列出連線與資料表、「能查什麼」 | agent，並加上提問者的權限（見下一節） |
| db-metadata（inventory、objects、partitions） | agent 帳號自己 |

以提問者的名義處理時：

- 工單與變更計畫記下代為提交的 agent（`submitted_via_agent_id`，API 另有 `submitted_via_agent_name`）；變更計畫產生的各階段工單也帶上同一個 agent。
- agent 替提問者執行的查詢記在提問者的查詢歷史裡。
- 稽核的操作人是提問者，details 多一個 `via_agent`（agent 的編號與名稱、對話類型、聊天室與訊息編號）。
- 查詢回應裡的 `query_context_token` 屬於提問者，所以 agent 替他查過之後，可以接著以他的名義申請敏感資料存取或匯出。
- 沒有帶提問者或對應不到時回 `403`，`code` 為 `agent_requester_required`，說明要帶上提問者，或請對方先用 Lark 登入平台一次。例外：`observe` 模式下，工單與變更計畫仍以 agent 帳號自己的名義處理，和設為 agent 之前相同；敏感資料存取與匯出一律需要提問者。
- 匯出檔含敏感欄位時只能在私聊下載，否則回 `403 sensitive_export_not_private`。

## 查詢時的判斷

一句查詢裡的每張表（Redis 為 key）都要通過下面兩條路的其中一條，有一張不通過就整句拒絕。

| | 連線 | 資料表 |
|---|---|---|
| 提問者本人 | 連線在提問者的資料庫範圍內，且他有 SQL 編輯器的查詢權限 | 提問者的查詢權限規則允許，或他有全部權限 |
| 公共範圍 | 連線在 agent 帳號的資料庫範圍內 | agent 的規則允許（見上方模式） |

- agent 帳號不需要擁有提問者會用到的連線。
- 拒絕規則：agent 帳號上的拒絕規則一律優先（任何人都不能透過 agent 讀）；提問者的拒絕規則在 `enforce` 模式下優先，`observe` 模式只記錄。
- 提問者必須是啟用中的一般使用者。沒有帶提問者、對應不到，或帳號已停用時，只剩公共範圍。

## 敏感欄位

| 資料怎麼查到的 | 群聊 | 私聊 |
|---|---|---|
| 經由公共範圍（有任何一張表不是靠提問者自己的權限） | 遮罩 | 遮罩 |
| 全部靠提問者自己的權限，他本人看不到原值 | 遮罩 | 遮罩 |
| 全部靠提問者自己的權限，他本人看得到原值（`global.sensitive`、全部權限，或有生效中的敏感資料存取核准） | 遮罩 | 顯示原值 |

agent 帳號自己的權限與核准不會解除遮罩。

## 呼叫方式

agent 以自己的帳號呼叫，另外帶上這些標頭。**只有 agent 帳號帶的標頭會被採用**，一般使用者帶了一律忽略。

| 標頭 | 內容 |
|---|---|
| `X-Maestro-Requester-Union-Id` | 提問者的 Lark union_id。平台以它比對使用者的 Lark Union ID 或 Lark 登入時綁定的 union_id |
| `X-Maestro-Requester-Email` | 提問者的企業信箱，union_id 對應不到時使用（完全相符才算） |
| `X-Maestro-Chat-Type` | `p2p`（私聊）或 `group`。沒有帶或其他值都視為別人看得到的對話 |
| `X-Maestro-Chat-Id`、`X-Maestro-Message-Id` | 聊天室與訊息編號，寫入稽核，供事後對回原訊息 |

這些值平台無法自行驗證，必須由 agent 的執行框架從聊天事件取得後填入，不可以讓模型自己填。open_id 每個 Lark 應用各一套，不能用來對應，請用 union_id。白名單裡的每一個呼叫都應該帶上，不只查詢：工單、申請與下載都靠它決定以誰的名義處理。

## 回應

查詢成功時，回應多一個 `agent_request`：

```json
{
  "agent_request": {
    "mode": "enforce",
    "chat_type": "group",
    "requester": { "given": true, "resolved": true, "username": "ben" },
    "requester_has_access": false,
    "requester_missing": [{ "database": "report", "table": "daily_summary" }],
    "notices": [{ "code": "requester_lacks_query_access", "message": "…" }]
  }
}
```

`requester_has_access` 是提問者是否靠自己的權限就能查這句（沒有可辨識的提問者時是 `null`）；為 `false` 而查詢仍然成功，代表有表是經由公共範圍查到的。`notices` 是 agent 需要處理或轉達的事：

| code | 意思 |
|---|---|
| `requester_not_given` | 沒有帶提問者，只套用了公共範圍 |
| `requester_not_found` | 對應不到啟用中的平台使用者。請對方先用 Lark 登入平台一次 |
| `requester_lacks_query_access` | 提問者自己沒有這些表的權限（表在公共範圍時資料仍然回傳），訊息附申請連結 |
| `sensitive_masked_not_private` | 結果含敏感欄位，因為不是私聊而遮罩。敏感資料不可在群裡發送 |
| `sensitive_masked_public_scope` | 私聊，但資料是經由公共範圍查到的，公共範圍一律遮罩 |
| `sensitive_masked_requester_no_access` | 私聊，但提問者本人看不到原值。可以在 SQL 編輯器申請敏感資料存取 |
| `sensitive_masked_no_requester` | 私聊，但沒有可辨識的提問者 |
| `sensitive_unmasked_recall_required` | 結果含未遮罩的敏感資料。只能在這個私聊傳送，並在期限前撤回訊息、回報平台（見「未遮罩資料的收回」） |

查詢被拒時回 `403`：

| code | 意思 |
|---|---|
| `agent_connection_not_in_scope` | 這條連線既不在公共範圍，提問者也不能用。`error` 說明誰缺什麼、下一步是什麼 |
| `agent_query_access_missing` | 有資料表兩條路都不通過。`error` 是一句可以直接轉達的說明（誰缺哪張表、申請連結），`missing` 列出不能讀的物件 |

兩者都附同樣的 `agent_request`。

## 事先查詢能查什麼

`GET /api/query/agent/access`（只有 agent 帳號可用，帶同樣的提問者標頭）回傳替這位提問者可以查的範圍。加上 `?db_connection_id=N` 只看一條連線。

```json
{
  "agent_request": { "mode": "enforce", "chat_type": "p2p", "requester": { "given": true, "resolved": true, "username": "ben" }, "notices": [] },
  "connections": [
    {
      "id": 4, "name": "shop", "db_type": "mysql",
      "agent_in_scope": true, "public_all": false,
      "public": [{ "database": "report", "table": "daily_summary", "effect": "allow", "expires_at": null }],
      "requester_in_scope": true, "requester_all": false,
      "requester": [{ "database": "shop", "table": "orders", "effect": "allow", "expires_at": "2027-01-15T00:00:00Z" }]
    }
  ]
}
```

- 列出 agent 的公共範圍與提問者自己能用的連線，兩者聯集。
- `agent_in_scope`：連線在 agent 的資料庫範圍內；`public` 是公共範圍的規則，`public_all` 表示 agent 帳號可以讀這條連線的全部內容（只會出現在 `observe` 模式）。
- `requester_in_scope`：提問者自己能在這條連線查詢；`requester` 是他的規則，`requester_all` 表示他有全部權限。
- `database`、`table` 是樣式，`*` 代表全部；Redis 連線的 `database` 是 DB 編號、`table` 是 key 樣式。`effect` 為 `deny` 的規則優先於 allow。
- 這裡只描述規則，每次查詢執行時仍會實際檢查。

`GET /api/query/connections` 與資料表清單（`/api/db-connections/{id}/metadata/...`）同樣認兩邊的連線範圍。

## 未遮罩資料的收回

未遮罩的敏感資料交給 agent 之後，會由 agent 在私聊傳給提問者，並留在聊天裡。平台沒有發那則訊息，無法自己收回；它做的是告訴 agent 期限、記錄交付，並讓逾期未回報的情況看得到。

- 查詢回應含未遮罩的敏感欄位時，`agent_request` 多一個 `disclosure`，`notices` 多一則 `sensitive_unmasked_recall_required`：

  ```json
  { "disclosure": { "id": 12, "recall_due_at": "2026-12-31T03:00:00Z", "recall_after_seconds": 300, "report_to": "/api/query/agent/disclosures/12/recalled" } }
  ```

- 下載含敏感欄位的匯出檔時，回應標頭帶 `X-Maestro-Disclosure-Id` 與 `X-Maestro-Recall-Due-At`。
- 保留時間在設定頁「查詢與執行 › 查詢限流」的「Agent 發出未遮罩資料的保留時間」（`agent_unmasked_retention_minutes`，預設 5 分鐘，1 到 10080）。
- agent 要做的事：記下自己發出的訊息，在期限前撤回，再呼叫 `POST /api/query/agent/disclosures/{id}/recalled`（可帶 `{"message_ids": [...]}`，重複回報無妨）。`GET /api/query/agent/disclosures` 列出還沒回報的項目，供重啟後接續。
- 交付紀錄無法建立時，平台不會送出未遮罩的資料（回 `500`）。
- 稽核：回報寫入 `agent_sensitive_recalled`（`late` 表示是否超過期限）；每分鐘檢查一次，逾期未回報的寫入 `agent_sensitive_recall_overdue`，每筆一次。

收回只能縮短資料留在聊天裡的時間；對方已經看到、複製或截圖的收不回來。Lark 對機器人撤回訊息有時間限制（由 Lark 管理員設定），保留時間要設在那個限制之內。

## 查詢頻率上限

agent 帳號有自己的一組上限（設定頁「查詢與執行 › 查詢限流」），和每人的上限分開調整。上限算在 agent 帳號上，所有提問者共用；超過時回 `429`，訊息會註明。

## 稽核

稽核頁的操作人欄有兩種標示：agent 的查詢顯示「agent 代 某人」；agent 以某人的名義做的事（工單、申請、匯出）記在那個人名下，顯示「某人 經由 agent」。用人名搜尋操作人會找出 agent 替他做的事，用 agent 的名稱搜尋會找出它替所有人做的事。匯出的 CSV 以 `agent (for 提問者)` 與 `提問者 (via agent)` 表示。

工單詳情在「提交」步驟註明「由 某 agent 代為提交」；Lark 審批卡片與通知的提交者也會加註。

`query_execute` 與 `query_blocked` 的 details 多一個 `agent`：檢查模式、提問者的使用者編號與名稱、是否有帶提問者、對話類型、聊天室與訊息編號、提問者自己是否有權限（`requester_access`）、缺少的物件，以及被遮罩的敏感欄位數。

## 尚未涵蓋

- 「事先查詢能查什麼」不包含提問者是否看得到敏感欄位的原值。
