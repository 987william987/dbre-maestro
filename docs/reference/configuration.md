# 設定與環境變數

本文件整理本機開發與容器啟動時會用到的主要設定來源、環境變數與限制。

## 設定來源

目前專案主要有四層設定來源：

1. `.env`
2. `docker-compose.yml`
3. AWS Secrets Manager（EKS/devops 環境）
4. 平台內的 `Settings` 頁面與 `platform_settings` 表

責任分工如下：

- `.env`：僅供本機 `make dev` / Docker Compose 讀取；檔案已被 Git ignore，不應提交
- `docker-compose.yml`：把 `.env` 的值映射進 container
- AWS Secrets Manager：EKS/devops 環境提供 `DB_DSN`、`MIGRATION_DSN`、`DBRE_ENCRYPTION_KEY`、`JWT_SECRET`，以及選填的 `SLOW_QUERY_DSN`
- `platform_settings`：平台運行中可調整的產品設定，例如 SQL Editor timeout 與 metadata scan

## 本機 Secret 與必選策略

本機 `make dev` 的 `.env` 至少要提供以下 Secret：

| 變數 | 用途 | 備註 |
|---|---|---|
| `MYSQL_APP_PASSWORD` | Meta DB app user 密碼 | `make dev` 會注入 mysql 與 app |
| `MYSQL_ROOT_PASSWORD` | Meta DB root 密碼 | migration / 初始化用途 |
| `DBRE_ENCRYPTION_KEY` | 加密 DB 連線密碼、敏感設定 | 32-byte AES key，base64 編碼 |
| `JWT_SECRET` | JWT 簽章密鑰 | 任意高熵字串 |

`MFA_ENFORCEMENT` 不是 Secret，不需要放進 AWS Secrets Manager，但每個環境都必須明確確認策略：

| 變數 | 用途 | 可選值 |
|---|---|---|
| `MFA_ENFORCEMENT` | MFA 強制策略 | `disabled` 或 `required_for_admins` |

Docker Compose 已將 `MFA_ENFORCEMENT` 映射到 app container；部署環境應透過 ArgoCD values、ConfigMap 或等價的 runtime env 設定。程式在未設定時會依 `APP_ENV` fallback：production 為 `required_for_admins`，其他環境為 `disabled`，但部署檢查不應依賴隱含 fallback。

## 可選項

| 變數 | 用途 | 預設 |
|---|---|---|
| `PORT` | App 服務 port | `8080` |
| `APP_BASE_URL` | 前端站台 base URL，供通知內工單連結使用 | `http://localhost:5173` |
| `MIGRATION_DSN` | migration 專用 DSN | 若未指定，跟 app DSN 同邏輯 |
| `RUN_MIGRATIONS_ON_STARTUP` | 啟動 app server 前是否自動執行 migration | `true` |
| `AWS_SM_ENABLE` | 啟用 AWS Secrets Manager 讀取敏感設定 | `false` |
| `AWS_SM_REGION` | AWS Secrets Manager region | 無 |
| `AWS_SM_SECRET_ID` | AWS Secrets Manager secret id | 無 |
| `LARK_WEBHOOK_URL` | Lark webhook fallback | 僅在未配置 Settings 內的 Lark App 時使用 |
| `LARK_OAUTH_SCOPES` | Lark OAuth 授權 URL 顯式要求的 scopes，逗號分隔 | `directory:employee.base.enterprise_email:read` |
| `LARK_OAUTH_REQUIRE_ENTERPRISE_EMAIL` | Lark OAuth 是否要求企業信箱 | `true` |
| `LARK_OAUTH_ENTERPRISE_EMAIL_DOMAINS` | 允許登入的企業信箱 domain，逗號分隔 | `example.com` |
| `SSO_OIDC_ENABLED`、`SSO_OIDC_ISSUER_URL`、`SSO_OIDC_CLIENT_ID`、`SSO_OIDC_CLIENT_SECRET`、`SSO_OIDC_REDIRECT_URL`、`SSO_OIDC_DISPLAY_NAME`、`SSO_OIDC_SCOPES`、`SSO_OIDC_TRUST_MFA` | OIDC SSO（Authentik）瀏覽器登入。逐欄位優先於 Settings 頁：有設定的欄位在設定頁唯讀，其餘由設定頁管理。規則見 `auth-and-sessions.md`「登入設定：環境變數優先於設定頁」 | 無，未設定即由設定頁管理 |
| `SSO_OIDC_BEARER_ISSUER_URL` | 接受 IdP 簽發的 OIDC token 作為 Bearer（CLI 用途）的 issuer，須與 discovery `issuer` 完全相同；細節見 `auth-and-sessions.md` | 無，未設定即關閉 |
| `SSO_OIDC_BEARER_AUDIENCES` | 上述 token 允許的 client id，逗號分隔；與 issuer 必須同時設定 | 無 |
| `SSO_CLOUDFLARE_ENABLED`、`SSO_CLOUDFLARE_ISSUER_URL`、`SSO_CLOUDFLARE_CLIENT_ID`、`SSO_CLOUDFLARE_CLIENT_SECRET`、`SSO_CLOUDFLARE_REDIRECT_URL` | 與既有 SSO 並存的 Cloudflare 瀏覽器登入。逐欄位優先於 Settings 頁：有設定的欄位在設定頁唯讀，其餘由設定頁管理。規則見 `auth-and-sessions.md`「登入設定：環境變數優先於設定頁」 | 無，未設定即關閉 |
| `SSO_CLOUDFLARE_BEARER_ISSUER_URL`、`SSO_CLOUDFLARE_BEARER_AUDIENCES` | 接受 Cloudflare 簽發的 CLI token；兩者必須同時設定 | 無，未設定即關閉 |
| `REFRESH_COOKIE_SECURE` | 非 production 環境強制 refresh cookie Secure | production 永遠強制 Secure |
| `DB_CONNECTION_HOST_POLICY_ENFORCEMENT` | DB Connection host policy 模式 | `off`；可設 `warn` 或 `enforce` |
| `DB_CONNECTION_HOST_ALLOWLIST` | 允許的 DB/Redis host pattern，逗號分隔 | 無；例如 `*.rds.amazonaws.com,*.cache.amazonaws.com` |
| `DB_CONNECTION_CIDR_ALLOWLIST` | 允許的解析 IP CIDR，逗號分隔 | 無；例如 `10.0.0.0/16` |
| `DB_CONNECTION_CIDR_DENYLIST` | 禁止的解析 IP CIDR，逗號分隔 | 無；建議至少包含 metadata / loopback 網段 |
| `SLOW_QUERY_DSN` | 慢查詢治理連到 aurora_monitor schema 的 MySQL DSN（格式同 `DB_DSN`，database 為 prod `mainnet_dbms`、測試 `testnet_dbms`）；部署環境放在 Secrets Manager payload；無法解析或缺 database name 時啟動失敗，程式一律強制 `parseTime=true`、`loc=UTC`；需另外授權，見「Meta DB 帳號權限」 | 空字串，慢查詢治理停用：`/status` 回 `{"enabled":false}`，其他慢查詢 API 回 404 |
| `AWS_PROFILE` | DB metadata inventory 使用的 AWS profile | `default` |
| `AWS_SDK_LOAD_CONFIG` | 啟用 shared config | Compose 預設 `1` |

## AWS Secrets Manager payload

EKS/devops 環境建議設定：

```text
AWS_SM_ENABLE=true
AWS_SM_REGION=ap-northeast-1
AWS_SM_SECRET_ID=<secret-id>
```

Secret JSON 至少需要：

```json
{
  "DB_DSN": "<app_user>:<password>@tcp(<host>:3306)/maestro?parseTime=true&charset=utf8mb4&loc=UTC",
  "MIGRATION_DSN": "maestro_migration:<password>@tcp(<host>:3306)/maestro?parseTime=true&charset=utf8mb4&loc=UTC",
  "DBRE_ENCRYPTION_KEY": "BASE64_32_BYTE_KEY",
  "JWT_SECRET": "long-random-string",
  "SLOW_QUERY_DSN": "<app_user>:<password>@tcp(<host>:3306)/mainnet_dbms?parseTime=true&charset=utf8mb4&loc=UTC"
}
```

`SLOW_QUERY_DSN` 選填，啟用慢查詢治理時才需要（測試環境 database 改為 `testnet_dbms`）。它和其他 secret 一樣先讀環境變數；`AWS_SM_ENABLE=true` 時，payload 中非空的 `SLOW_QUERY_DSN` 會覆蓋環境變數，省略或空字串則保留環境變數的值。`SSO_CLOUDFLARE_CLIENT_SECRET` 選填，規則相同，啟用 Cloudflare 登入時才需要。`MIGRATION_DSN` 可省略；省略時會 fallback 到 `DB_DSN`。正式環境建議提供獨立 migration DSN。

DB pool 參數不是 secret，仍由 env / ConfigMap / values 管理。

## Meta DB 帳號權限

`DB_DSN` 與 `MIGRATION_DSN` 應使用不同帳號。

App runtime 帳號只負責服務日常讀寫 Meta DB：

```sql
CREATE USER '<app_user>'@'%' IDENTIFIED BY '<app_password>';

GRANT SELECT, INSERT, UPDATE, DELETE
ON maestro.*
TO '<app_user>'@'%';
```

若要啟用 MySQL DDL shadow validation，DBA/SRE 需在帳號建置時預先授權 app user 建立 shadow schema 內的暫存物件：

```sql
GRANT SELECT, INSERT, UPDATE, DELETE, CREATE, DROP, REFERENCES, ALTER
ON `shadow\_%`.*
TO '<app_user>'@'%';
```

`<app_user>` 必須與該環境 `DB_DSN` 使用的帳號一致；目前 Testnet 使用 `maestro_app_nonprod`，Production 使用 `maestro_app_prod`。本機 Compose 的 `maestro_app` 只適用於本機容器。

另需 `GRANT PROCESS ON *.* TO '<app_user>'@'%';`，供 DDL 審查讀取 shadow 表的 InnoDB `TABLE_ID` 判斷是否重建表；未授權時 `ddl_table_rebuild` 只能判斷演算法，無法判斷 INPLACE 是否重建。

這組權限只適用於平台建立的 `shadow_%` 暫存 schema。`CREATE`／`DROP`／`REFERENCES`／`ALTER` 與 `INSERT` 支援 DDL shadow validation（包含 rename）；`SELECT`／`INSERT`／`UPDATE`／`DELETE` 則讓 Change Plan Hybrid Review 能對改寫後的 DML 執行 `EXPLAIN`。MySQL 即使不實際執行 DML，仍會在 `EXPLAIN` 階段檢查對應權限。

若設定 `SLOW_QUERY_DSN` 啟用慢查詢治理（DSN 可重用 app user），DBA 需手動授權 app user 讀取 aurora_monitor 的表並只更新治理欄位（以 prod 為例；測試環境改用 `testnet_dbms` 與測試版帳號）：

```sql
GRANT SELECT ON mainnet_dbms.slow_query_patterns TO 'maestro_app_prod'@'%';
GRANT SELECT ON mainnet_dbms.slow_query_hourly TO 'maestro_app_prod'@'%';
GRANT UPDATE (status, owner, ticket_url, note, mute_until, resolved_at, status_updated_at, status_updated_by)
  ON mainnet_dbms.slow_query_patterns TO 'maestro_app_prod'@'%';
```

Migration 帳號只負責 `maestro` schema migration，不負責管理其他帳號授權，也不需要 `WITH GRANT OPTION`：

```sql
CREATE USER 'maestro_migration'@'%' IDENTIFIED BY '<migration_password>';

GRANT SELECT, INSERT, UPDATE, DELETE,
      CREATE, ALTER, DROP, INDEX, REFERENCES
ON maestro.*
TO 'maestro_migration'@'%';
```

## Migration 啟動策略

`RUN_MIGRATIONS_ON_STARTUP=true` 時，app server 啟動前會先用 `MIGRATION_DSN` 執行 `backend/migrations`。這是預設值，適合本機開發與單副本測試環境。

`RUN_MIGRATIONS_ON_STARTUP=false` 時，Deployment Pod 啟動不會自動跑 migration。多副本環境必須使用這個設定，並改由 Kubernetes Job 執行：

```bash
/app/maestro -migrate-only
```

修改 `RUN_MIGRATIONS_ON_STARTUP` 後需要重啟 Pod 才會生效。

單副本部署可設定 `RUN_MIGRATIONS_ON_STARTUP=true`。獨立 migration Job 是擴成多副本前的目標方案。

## DB Pool Profile 環境變數

外部資料源的連線池依 profile 拆分，所有參數都由 env 注入：

### Query

| 變數 | 預設 |
|---|---|
| `DB_POOL_QUERY_MAX_OPEN` | `10` |
| `DB_POOL_QUERY_MAX_IDLE` | `5` |
| `DB_POOL_QUERY_CONN_MAX_LIFETIME` | `5m` |
| `DB_POOL_QUERY_CONN_MAX_IDLE_TIME` | `2m` |

### Exec

| 變數 | 預設 |
|---|---|
| `DB_POOL_EXEC_MAX_OPEN` | `3` |
| `DB_POOL_EXEC_MAX_IDLE` | `1` |
| `DB_POOL_EXEC_CONN_MAX_LIFETIME` | `5m` |
| `DB_POOL_EXEC_CONN_MAX_IDLE_TIME` | `2m` |

### Metadata

| 變數 | 預設 |
|---|---|
| `DB_POOL_METADATA_MAX_OPEN` | `1` |
| `DB_POOL_METADATA_MAX_IDLE` | `1` |
| `DB_POOL_METADATA_CONN_MAX_LIFETIME` | `2m` |
| `DB_POOL_METADATA_CONN_MAX_IDLE_TIME` | `1m` |

### Scoped PostgreSQL Query

| 變數 | 預設 |
|---|---|
| `DB_POOL_SCOPED_PG_QUERY_MAX_OPEN` | `2` |
| `DB_POOL_SCOPED_PG_QUERY_MAX_IDLE` | `1` |
| `DB_POOL_SCOPED_PG_QUERY_CONN_MAX_LIFETIME` | `2m` |
| `DB_POOL_SCOPED_PG_QUERY_CONN_MAX_IDLE_TIME` | `1m` |

### Shadow Target（審查讀取目標端）

| 變數 | 預設 | 上限 |
|---|---|---|
| `DB_POOL_SHADOW_TARGET_MAX_OPEN` | `1` | `8` |
| `DB_POOL_SHADOW_TARGET_MAX_IDLE` | `1` | |
| `DB_POOL_SHADOW_TARGET_CONN_MAX_LIFETIME` | `2m` | |
| `DB_POOL_SHADOW_TARGET_CONN_MAX_IDLE_TIME` | `1m` | |

`shadow_target` 是 shadow validation 讀取**目標端**（`SHOW CREATE TABLE`、存在性檢查）的連線池，依 DB connection 與 credential 分開計算。維持 `1` 可確保每個目標端同時最多只有一條審查用連線。

此 profile 舊稱 `shadow_validation`。未設定 `DB_POOL_SHADOW_TARGET_*` 時，仍會讀取舊的 `DB_POOL_SHADOW_VALIDATION_*`，並在啟動時記錄 deprecation warning；兩者都設定時以新名稱為準。請改用新名稱。

### Shadow Meta（平台 Meta DB 上的 shadow 庫）

| 變數 | 預設 | 上限 |
|---|---|---|
| `DB_POOL_SHADOW_META_MAX_OPEN` | `4` | `16` |
| `DB_POOL_SHADOW_META_MAX_IDLE` | `2` | |
| `DB_POOL_SHADOW_META_CONN_MAX_LIFETIME` | `2m` | |
| `DB_POOL_SHADOW_META_CONN_MAX_IDLE_TIME` | `1m` | |

`MAX_OPEN` 超過上限時，服務啟動會失敗並指出變數名稱。

`shadow_meta` 是平台在 Meta DB（`DB_DSN`）上建立與使用 `shadow_*` 暫存 database 的連線池，全平台共用。每次 review 同一時間最多只使用一條連線：複製 table 結構時連續使用同一條，之後每條 statement 各自取用並在用完後關閉，不會在持有連線時再等待另一條。因此 `MAX_OPEN` 只決定可同時進行的 shadow 操作數；超過時其他 review 會排隊等待，不會互相卡死。調高此值不會增加目標端連線數。

`DB_SHADOW_READONLY_POOL_ENABLED` 預設為 `false`。設為 `true` 時，MySQL DDL shadow validation 會依 DB connection 與 readonly credential 重用來源連線；不影響 SQL Editor、Metadata、Export 或工單正式執行使用的 pool。

### Change Plan Rollout

| 變數 | 預設 | 說明 |
|---|---:|---|

本機 `docker-compose.yml` 預設為 `true`，方便開發；Testnet／Production 必須在 deployment values 明確設定。無效布林值會讓 server 啟動失敗，避免拼字錯誤意外開啟功能。

## Compose 的實際行為

`make dev` 會使用專案根目錄的 `docker-compose.yml`。Compose 會自動讀取根目錄 `.env`，並將文件列出的 process-level env 映射到 `app` container。EKS 部署不會讀取此 `.env`；EKS 的 runtime env 與 secrets 由 ArgoCD values / Kubernetes Secret 或 AWS Secrets Manager 提供。

Compose 會：

- 讀取根目錄 `.env`
- 把需要的值展開到 `app` service 的 `environment`
- 將 `${HOME}/.aws` 掛進 container，供 inventory scan 使用
- 將所有 `DB_POOL_*` profile 參數映射進 app container

所以只有 `.env` 而不寫入 `docker-compose.yml` 並不等於 app 一定吃得到。前提是該變數必須先被 Compose 映射到 container 環境中。

## App 層固定 timeout

目前 server process 還有 HTTP 層 timeout：

| 項目 | 值 |
|---|---|
| `requestTimeout` | `45s` |
| `writeTimeout` | `45s` |

這是 API 層的 timeout，不等同於 SQL Editor 查詢 timeout，也不直接等同 ticket execute timeout。

### 長請求 timeout 特例

`GET /api/events/stream`、`GET /api/exports/{id}/download` 與 legacy `GET /api/exports/download/{token}` 行為與一般短請求 REST API 不同：

- route middleware 不套用一般 `requestTimeout = 45s`
- 主 server 仍保留 `writeTimeout = 45s`
- handler 會在單一 request 內清除 write deadline，避免長連線或大型 export 被錯誤中斷
- export download 的查詢熔斷由 `sql_export_*_timeout*` settings 控制

也就是說，目前不是把整個 server 的 timeout 全部拿掉，而是只讓 SSE stream 與 export download 走例外路徑；其他 REST API 仍保有原本的 timeout 保護。

## 時間與時區

平台的時間處理規則如下：

- DB schema 新欄位一律使用 `DATETIME(6)`
- App 寫入 DB 時顯式傳入 UTC 時間，不依賴 session timezone
- 前端讀取後，預設依 browser timezone 顯示

詳細規範與盤點請參考：

- [時間欄位與時區規範](time-handling.md)

## 平台 Settings 控制的項目

以下值不是從 `.env` 直接給 UI，而是寫在 Meta DB 的 `platform_settings`：

| Key | 預設值 | 用途 |
|---|---|---|
| `sql_editor_app_timeout_seconds` | `30` | SQL Editor `/api/query` app timeout |
| `sql_editor_mysql_max_execution_time_ms` | `25000` | MySQL session `max_execution_time` |
| `sql_editor_postgres_statement_timeout_ms` | `25000` | PostgreSQL session `statement_timeout` |
| `sql_export_app_timeout_seconds` | `30` | SQL Export download query app timeout |
| `sql_export_mysql_max_execution_time_ms` | `25000` | SQL Export MySQL session `max_execution_time` |
| `sql_export_postgres_statement_timeout_ms` | `25000` | SQL Export PostgreSQL session `statement_timeout` |
| `lark_app_id` | `""` | Lark App ID |
| `lark_app_secret` | `""` | Lark App Secret，加密保存且不會回填明文 |
| `lark_oauth_enabled` | `false` | 是否顯示並啟用 Lark OAuth 登入 |
| `lark_oauth_site` | `lark` | OAuth 站點，`lark` 或 `feishu` |
| `lark_oauth_redirect_url` | `""` | Lark app 後台允許的 OAuth callback URL |
| `require_non_sensitive_export_review` | `true` | 普通 SQL Export 是否需要審批 |
| `db_metadata_inventory_enabled` | `true` | 是否啟用 inventory scan |
| `db_metadata_inventory_regions` | `[]` | AWS 掃描 region 清單 |
| `db_metadata_inventory_engines` | `aurora-mysql, aurora-postgresql, redis` | engine 篩選 |
| `db_metadata_inventory_cron` | `0 9 * * *` | inventory scan cron |
| `db_metadata_object_enabled` | `true` | 是否啟用 object scan |
| `db_metadata_object_enabled_connection_ids` | `[]` | object scan 目標連線 |
| `db_metadata_object_cron` | `0 10 * * *` | object scan cron |
| `db_metadata_cron_timezone` | `Asia/Taipei` | metadata scan cron 時區 |

## AWS 本機驗證

若要在本機驗證 inventory scan：

1. 在主機上配置好 AWS CLI profile
2. 在根目錄 `.env` 設定 `AWS_PROFILE=your-profile`，或用 shell environment 單次覆寫
3. 執行 `make dev`

Compose 會把 `${HOME}/.aws` 以唯讀方式掛到 container，因此 app 可以沿用本機 profile。若 profile 使用 AWS SSO，啟動前先在主機執行：

```bash
aws sso login --profile your-profile
```

`.env` 適合固定使用同一個 profile：

```dotenv
AWS_PROFILE=your-profile
```

單次覆寫可直接執行：

```bash
AWS_PROFILE=your-profile make dev
```

Shell environment 的值優先於 `.env`。本機不要把長期 AWS access key 寫入 `.env`；EKS 應使用 IRSA，不掛載人工 profile。

### SSO profile 與 static credentials 衝突

同一個 profile 不應同時出現在：

- `~/.aws/config` 的 SSO profile
- `~/.aws/credentials` 的 static credentials section

AWS CLI 與 Go AWS SDK 的 credential provider precedence 可能不同。AWS CLI 可能成功使用 SSO，但 Go SDK 優先讀到同名的過期 static credentials，導致 Inventory Sync 回傳：

```text
InvalidClientTokenId: The security token included in the request is invalid
```

先確認 profile 在 host 上可用：

```bash
aws sts get-caller-identity --profile your-profile
aws rds describe-db-clusters --profile your-profile --region ap-northeast-1 --max-items 1
```

若 CLI 成功但 app 仍回 `InvalidClientTokenId`，備份 `~/.aws/credentials`，移除其中與 SSO profile 同名的 stale static credentials section，再重新登入：

```bash
aws sso login --profile your-profile
```

Inventory job 每次執行都會重新載入 AWS config，下一次排程即可使用新的 SSO credentials。若要立即確認 container 設定仍正確，可選擇執行 `docker compose up -d --force-recreate app`；不需要重新 build image。

## Lark 通知與 OAuth 設定建議

Lark App 憑證同時用於通知與 OAuth 登入。通知目前有兩種來源，優先順序如下：

1. `Settings` 頁的 `Lark App ID` + `Lark App Secret`
2. process env `LARK_WEBHOOK_URL` fallback

建議：

- 正式環境優先使用 `Settings` 頁的 App 模式，才能定向通知 submitter、reviewer、executor
- `LARK_WEBHOOK_URL` 保留作相容或過渡用途；它只能做 webhook 廣播，無法依使用者定向送達
- 定向通知會使用使用者資料上的 `lark_recipient`，值必須是可投遞的 Lark `open_id`

Lark OAuth 登入的開關、站點與 redirect URL 也在 Settings 頁管理：

- `lark_oauth_enabled`
- `lark_oauth_site`
- `lark_oauth_redirect_url`

OAuth identity 寫入平台 user 時，只接受 Lark 回傳的 `enterprise_email`。personal email 不會寫入 `users.email`，也不會拿來匹配既有使用者。預設部署要求企業信箱存在，且 domain 必須符合：

```dotenv
LARK_OAUTH_REQUIRE_ENTERPRISE_EMAIL=true
LARK_OAUTH_ENTERPRISE_EMAIL_DOMAINS=example.com
LARK_OAUTH_SCOPES=directory:employee.base.enterprise_email:read
```

`LARK_OAUTH_ENTERPRISE_EMAIL_DOMAINS` 支援逗號分隔。設定 `example.com` 時，`<user>@example.com` 與 `<user>@staff.example.com` 會通過，其他 domain 會被拒絕。

`LARK_OAUTH_SCOPES` 會寫入 Lark OAuth authorize URL。若 Lark app 後台已開通企業郵箱權限，但授權頁仍只顯示基本身份權限，應確認這個 env 是否包含 `directory:employee.base.enterprise_email:read`。

OAuth 登入只使用 `GET /open-apis/authen/v1/user_info` 回傳的 `enterprise_email` 匹配平台 user。`user_info.email` 可能是 personal email，不會用來匹配 `users.email`。若 Lark app 未開通或尚未發布可回傳 `enterprise_email` 的欄位權限，即使登入者完成 OAuth 授權，平台仍會因企業郵箱缺失而拒絕登入。

這兩個 enterprise email policy 是 deploy env，不是 Settings。原因是它們屬於部署安全邊界，不能讓有 Settings 權限的使用者在平台內自行放寬登入 domain。

## DB Connections 讀寫 endpoint

DB Connections 已支援雙 endpoint：

- readonly：SQL Editor、metadata、export 等 read path 使用
- readwrite：ticket execute 使用

若只配置單一 host / port，系統會把 readwrite 預設回退到 readonly。

## DB Connection Host Policy

DB Connection host policy 用來限制平台可連線的 DB / Redis endpoint，避免有 DB connection 管理權限的使用者把後端 Pod 當成內網探測或 SSRF 工具。

範例：

```dotenv
DB_CONNECTION_HOST_POLICY_ENFORCEMENT=warn
DB_CONNECTION_HOST_ALLOWLIST=*.rds.amazonaws.com,*.cache.amazonaws.com,*.db.example.com
DB_CONNECTION_CIDR_ALLOWLIST=10.0.0.0/16,10.1.0.0/24
DB_CONNECTION_CIDR_DENYLIST=127.0.0.0/8,169.254.0.0/16,::1/128

LARK_OAUTH_REQUIRE_ENTERPRISE_EMAIL=true
LARK_OAUTH_ENTERPRISE_EMAIL_DOMAINS=example.com
LARK_OAUTH_SCOPES=directory:employee.base.enterprise_email:read
```

`DB_CONNECTION_HOST_POLICY_ENFORCEMENT` 支援：

- `off`：不檢查；未設定時的預設值
- `warn`：記錄 policy violation，但允許建立、更新與連線
- `enforce`：命中 violation 時拒絕建立、更新或連線

檢查範圍包含：

- 新增 / 修改 DB Connection 時的 readonly / readwrite endpoint
- SQL Editor、metadata、export、scheduled report、ticket execute、metadata sync 等 runtime 連線前的 resolved endpoint
- MySQL、PostgreSQL、Redis connection

這是第一階段保護：程式會在連線前檢查 host 與 DNS 解析結果。它尚未接管 MySQL / PostgreSQL / Redis driver 的 custom dialer，因此不是最終 socket 層保證。若安全要求提高，後續可再加第二階段 custom dialer。

## 範例

```dotenv
MYSQL_APP_PASSWORD=changeme_app
MYSQL_ROOT_PASSWORD=changeme_root
DBRE_ENCRYPTION_KEY=BASE64_32_BYTE_KEY
JWT_SECRET=long-random-string
MFA_ENFORCEMENT=disabled
AWS_PROFILE=default

DB_POOL_QUERY_MAX_OPEN=10
DB_POOL_QUERY_MAX_IDLE=5
DB_POOL_EXEC_MAX_OPEN=3
DB_POOL_METADATA_MAX_OPEN=1
DB_POOL_SCOPED_PG_QUERY_MAX_OPEN=2
DB_POOL_SHADOW_TARGET_MAX_OPEN=1
DB_POOL_SHADOW_META_MAX_OPEN=4

DB_CONNECTION_HOST_POLICY_ENFORCEMENT=warn
DB_CONNECTION_HOST_ALLOWLIST=*.rds.amazonaws.com,*.cache.amazonaws.com,*.db.example.com
DB_CONNECTION_CIDR_ALLOWLIST=10.0.0.0/16,10.1.0.0/24
DB_CONNECTION_CIDR_DENYLIST=127.0.0.0/8,169.254.0.0/16,::1/128
```

## 相關文件

- [平台 Settings](settings.md)
- [登入安全與 Session](auth-and-sessions.md)
- [AWS EKS 部署流程](../how-to/deploy-to-aws-eks.md)
- [本機開發教學](../tutorials/getting-started-local-dev.md)
- [架構總覽](../explanation/architecture-overview.md)
