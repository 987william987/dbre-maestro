# 前端維護參考

本文件整理前端結構、route guard、API client、多語系與新增頁面時的規則。

## Runtime

| 項目 | 值 |
|---|---|
| Framework | React 18 |
| Build tool | Vite |
| Language | TypeScript |
| Router | React Router |
| Tests | Vitest + Testing Library |
| Icons | `lucide-react` |
| SQL editor | CodeMirror |
| Internationalization | `i18next` + `react-i18next` |

## 主要目錄

| 路徑 | 責任 |
|---|---|
| `frontend/src/App.tsx` | route 定義與 lazy page import |
| `frontend/src/app/router` | route guard |
| `frontend/src/app/layout` | AppShell 與主導覽 |
| `frontend/src/shared/api` | API client、token refresh、SSE parser |
| `frontend/src/shared/auth` | AuthContext、permission helper |
| `frontend/src/shared/i18n` | locale 初始化、LanguageProvider 與三語 bundled resources |
| `frontend/src/shared/types` | 後端 response 對應的 TypeScript types |
| `frontend/src/shared/ui` | 共用 UI 元件 |
| `frontend/src/modules/*/api.ts` | 各功能模組 API wrapper |
| `frontend/src/modules/*/pages` | 各功能頁 |

## Route Guard 模型

前端 route 有兩層保護：

- `ProtectedRoute`：要求使用者已登入
- `RoleRoute`：要求使用者具備指定 permission 之一

`RoleRoute` 只控制頁面可見性與導覽體驗，不是安全邊界。後端 API 必須再次驗證 permission。

## API Client 行為

`frontend/src/shared/api/client.ts` 提供：

- `apiClient.get/post/patch/put/delete`
- `apiClient.download`
- `openEventStream`
- `ApiError`

預設 API prefix 是 `/api`。如果 request 回 `401`，client 會嘗試 refresh access token，再重試一次。refresh 失敗後呼叫 auth failure handler。

SSE 使用 `openEventStream`，目前支援：

- Authorization header
- reconnect
- `event:` / `data:` block parsing
- external abort signal

## 多語系契約

目前支援 `en`、`zh-TW`、`zh-CN`，英文是 fallback。語言偏好寫入 localStorage 的 `dbre-language`，並同步到 `<html lang>`；不放入 URL，也不寫入帳號 API。主要入口如下：

| 路徑 | 責任 |
|---|---|
| `frontend/src/shared/i18n/i18n.ts` | supported locale、英文 fallback、resource 初始化與 storage normalization |
| `frontend/src/shared/i18n/LanguageContext.tsx` | runtime locale state、偏好保存與 `I18nextProvider` |
| `frontend/src/shared/i18n/resources/*.ts` | `en`、`zh-TW`、`zh-CN` 固定 UI 文案 |
| `frontend/src/shared/i18n/LanguageContext.test.tsx` | locale normalization、切換、storage 與完整 key parity gate |

固定 UI 文案使用 `useTranslation()` 與 `t('namespace.key')`。新增或修改 key 時必須同時更新三份 resource；不可依賴英文 fallback 掩蓋漏翻。Component mount/load effect 的 fallback 若不應因語言切換重跑，使用已初始化的 `i18n.t(...)`，不要把 reactive `t` 加進 effect dependency。`GlobalErrorBoundary` 位於 `LanguageProvider` 外層，也直接使用該 i18n instance。

以下內容必須維持原值，不翻譯：

- 使用者輸入與業務資料，例如 ticket title／description、SQL、username、connection／database／table 名稱
- backend、DB 與外部工具回傳的 error、stdout／stderr、stack trace
- API payload、permission、status／mode／phase code、parameter key、OCC version
- `ID`、`SQL`、`IP`、`SSL`、品牌名與技術範例 placeholder

Stable code 可在顯示層映射翻譯，但 routing、比較、filter、mutation 與 API contract 必須繼續使用原始 code。切換語言不得清除表單、改變 route、重新建立 polling／SSE，或額外重讀 API。

## 新增頁面流程

1. 在 `frontend/src/modules/<feature>/api.ts` 建 API wrapper。
2. 在 `frontend/src/shared/types` 補 response / payload type。
3. 在 `frontend/src/modules/<feature>/pages` 建頁面。
4. 在 `frontend/src/App.tsx` 加 lazy import 與 route。
5. 用 `RoleRoute` 指定頁面 permission。
6. 在 AppShell 導覽中加入入口。
7. 依 [前端 Routed Page 測試覆蓋](frontend-routed-page-test-coverage.md) 指定頁面風險等級並補齊最低整合測試。
8. 將固定 UI 文案加入三份 locale resource，並加入至少一個非英文關鍵流程契約測試。

## 權限顯示規則

前端可以依 permission 隱藏頁面、按鈕或欄位，但不能假設隱藏就等於安全。以下情境後端一定要擋：

- 使用者直接打 API URL
- 使用者用 DevTools 修改 request payload
- 使用者有 `users.write` 但不是 all-permissions admin
- 使用者有某頁面讀權限但沒有 DB scope
- 使用者送出敏感查詢、export、ticket execute

## 錯誤處理

後端 JSON 錯誤通常是：

```json
{
  "error": "message"
}
```

前端應優先顯示 `ApiError.message`。對安全限制類錯誤，UI 文案要能讓 DBA/Admin 判斷下一步，例如：

- 缺少 permission
- 缺少 DB scope
- 職責分離限制
- host policy violation
- masking policy blocked
- workflow resolution 缺少 approver / executor

## Build 與測試

```bash
cd frontend
npm ci
npm run lint
npm run build
npm test
```

repo root 也提供：

```bash
make test-frontend
```

每個 route 的 page component 覆蓋狀態、最低測試標準與測試清理原則，見 [前端 Routed Page 測試覆蓋](frontend-routed-page-test-coverage.md)。

## 新增前端功能檢查表

- route 是否在 `App.tsx` 註冊
- page 是否有正確 `RoleRoute`
- API wrapper 是否使用 `apiClient`
- TypeScript type 是否與後端 response 對齊
- loading、empty、error、forbidden 狀態是否可理解
- 固定 UI 文案是否同時提供 `en`、`zh-TW`、`zh-CN`
- 動態資料、backend error、stable code 與 API payload 是否保持原值
- 語言切換是否不清除表單、不改 route、不重建 polling／SSE 或重讀 API
- 長文字、長 SQL、長 instance name 是否不破壞版面
- mutation 成功後是否刷新列表或更新 local state
- 是否需要 SSE 即時更新
