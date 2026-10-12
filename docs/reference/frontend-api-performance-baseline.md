# 前端頁面 API 效能基線

本文件定義 routed page 的 API latency、request count 與 response payload 基線。數字必須由實際環境 JSON request logs 產生，不以本機 mock 或少量人工請求代替。

## 統計口徑

- `p50/p95 ms`：後端 `request complete.duration_ms`，採 nearest-rank percentile。
- `Avg/p95 bytes`：後端實際寫出的 response bytes，不含瀏覽器靜態資產。
- `Requests/view`：相同 `page_route + page_view` 的 API request 數；polling、retry 與 SSE reconnect 都計入，因為它們是真實負載。
- `Errors`：HTTP status >= 400。
- API path 會移除 query string，numeric ID、`TK-*`、`CP-*` 與 download token 正規化為 `:id`。
- `page_route` 只接受 `/` 開頭、最多 256 bytes 且無控制字元；`page_view` 只接受最多 64 bytes 的英數與 `-`，兩者都不參與授權或 routing。

## Routed Page 盤點

下列 34 個 URL route variants 納入基線；`/`、`/settings`、`/sql-review-rules` 與 catch-all 是 redirect，不獨立計算。

| 領域 | Routes |
|---|---|
| Auth / Account | `/login`、`/setup`、`/dashboard`、`/account/access-scopes`、`/account/sessions` |
| Tickets | `/tickets`、`/tickets/:id`、`/tickets/new`、`/tickets/change-plans`、`/tickets/change-plans/new`、`/tickets/change-plans/:id` |
| Users | `/users`、`/users/groups`、`/users/resources`、`/users/query-access` |
| SQL / Reports | `/sql-editor`、`/scheduled-sql-reports` |
| DBA Tools | `/dba-tools/binlog-export`、`/dba-tools/sessions-management`、`/dba-tools/table-schemas` |
| Connections / Metadata | `/db-connections`、`/db-connections/:id/overview`、`/db-connections/:id/databases`、`/db-connections/:id/accounts`、`/db-metadata/inventory`、`/db-metadata/objects` |
| Governance | `/masking-rules`、`/masking-rules/dsl-guide`、`/sql-review-rules/:engine`、`/audit-logs` |
| Settings | `/settings/workflow`、`/settings/scans`、`/settings/query-execution`、`/settings/integrations` |

Users、DB Connection Detail 與 Settings 雖共用 page component，效能報表仍保留各 URL variant，避免掩蓋不同 API fan-out。

## 產生報表

部署含 `page_route`／`page_view` log 欄位的版本後，建議取 Production 24 小時正常流量；每個 page/API 至少 100 samples，樣本不足者標示為 provisional。

```bash
cd backend
go run ./cmd/request-log-baseline -input /path/to/request-logs.ndjson > /tmp/api-performance-baseline.md
```

也可從 stdin 使用：

```bash
kubectl logs -n <namespace> <pod> --since=24h \
  | go run ./cmd/request-log-baseline > /tmp/api-performance-baseline.md
```

輸出包含兩張表：

1. 每個 page route + normalized API 的 requests、errors、latency p50/p95、payload avg/p95。
2. 每個 page route 的 page views 與 requests/view p50/p95。

## 初始基線狀態

2026-10-12 完成採集能力與 routed page 盤點。現有歷史 logs 沒有 `page_route`／`page_view`，無法可靠反推每頁 request count；第一份 Production 數值基線需在部署後依上述採樣窗產生。既有已知 API 樣本僅可作優化前參考：`GET /api/tickets?limit=20&offset=0` 426 ms、`GET /api/dashboard` 792 ms，不視為 p50／p95。

後續比較必須使用相同環境、相同採樣窗與相同 route/API normalization；若 p95 latency、p95 bytes 或 requests/view 增加 20% 以上，應檢查 release diff 與該 route 的 API fan-out。
