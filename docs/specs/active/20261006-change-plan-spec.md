# Change Plan 規格

> 狀態：Hybrid H1-H8 與 Lifecycle L1-L7 已完成本機驗證；Testnet rollout 尚未執行
> UI routes：`/tickets`、`/tickets/new`、`/tickets/change-plans`、`/tickets/change-plans/new`、`/tickets/change-plans/:id`

> 目前程式基線是 H1-H8 簡化 Hybrid Review：提交前完成 Review、一次建立所有 child tickets，並由 persisted Stage gate 強制執行順序。C1-C7 只保留歷史脈絡與 legacy 相容說明。

## 目標

讓 RD／DBA 能一次輸入同一項服務上線所需的多組 DDL、DML，在提交前完成 Hybrid Review 並確認 Stage 拆分。提交時一次建立全部普通 DDL／DML child tickets，審批可預先進行，但後端必須依 Stage 強制執行順序；只有提交時無法可靠估算的 `untrusted` DML，在 Stage eligible 時以真實 schema 重跑 precheck。

Change Plan 是 ticket 上層的編排資源，不是新的 `ticket_type`，不直接審批或執行 SQL，也不提供跨 ticket transaction 或全域 rollback。

## 為什麼需要

現行一張 ticket 只有一種 `ticket_type`，`ticket_executions.seq` 只保證單張 ticket 內的 statement 順序。跨 ticket 的依賴只能寫在標題或描述中，平台不會阻止下游工單提前執行。新服務上線時，依賴尚未建立 schema 的 DML 也無法提前完成現行 SQL Review，造成 RD 必須等待前一張 DDL 完成後再回來建下一張工單。

完成後應達成：

- 使用者只需輸入與確認一次完整變更內容。
- 平台在後端強制 Stage barrier，不依賴人工閱讀標題判斷順序。
- 每張 materialized ticket 仍經過現行 SQL Review、DB Scope、workflow、audit、通知與執行流程。
- 既有六條建單路徑的 API、權限與行為保持相容。

## 已確認決策

- `Change Plan` 是獨立的上層編排資源與頁面，不加入 `TicketType` enum。
- Change Plan 第一版只接受 DDL、DML；Redis、Query Access、SQL Export、Sensitive Query Access 一律拒絕。
- UI 使用兩步驟獨立頁面：SQL Input、Stage Preview。
- 平台可解析、分類並建議 Stage，但使用者提交前必須確認結果；平台不得自行猜測無法由 SQL 證明的業務依賴。
- 正式 invariant 為 `1 Plan Stage = 1 Plan Item = 1 Child Ticket`；Preview 與 Create 都必須拒絕多 item Stage。
- Change Plan 提交時一次建立所有 child tickets，每張 ticket 依既有 workflow 獨立審批；下一 Stage 只能在前一 Stage child ticket `completed` 後執行。
- child ticket 建立與執行 gate 重驗 submitter active 狀態、`tickets.apply`、DB Scope、connection type 與 SQL hash。
- workflow 在 Plan submit 建立 child ticket 時依當下 Settings 解析並保存 snapshot。
- 採共用 DDL/DML application service；不以 localhost HTTP 呼叫 `POST /api/tickets`，也不複製建單邏輯。
- 第一版不支援任意依賴圖、跨 Plan dependency、加入既有 ticket、skip failed Stage 或自動 rollback。

## 不可改變的既有行為

| 入口 | 允許類型 | 本功能要求 |
|---|---|---|
| `POST /api/tickets` | DDL、DML、Redis、Query Access | request、response、status、Review、workflow、audit、通知不變 |
| `POST /api/tickets/review` | DDL、DML、Redis | 行為與錯誤語意不變 |
| SQL Editor export API | SQL Export | 不接入 Change Plan，不改建立流程 |
| SQL Editor sensitive access API | Sensitive Query Access | 不接入 Change Plan，不改建立流程 |
| `/tickets/new?ticket_type=query_access...` | Query Access shortcut／renew | query string、prefill 與 submit 行為不變 |
| Ticket reapply | 既有 ticket type | navigation state 與表單行為不變 |

`NewTicketPage` 只負責 Single Ticket，必須保留現有 component state 與 API。Change Plan 清單與建立流程使用獨立 routes，不得把兩套複雜表單狀態合併在同一 component。

## 架構與資料流

```text
Single Ticket UI -----------------> POST /api/tickets ---------+
                                                              |
                                                              v
                                                     DDL/DML Application Service
                                                              ^
                                                              |
Change Plan UI -> Plan API -> Plan Repo -> Coordinator --------+
                     |                         |
                     |                         +-- revalidate actor/scope/hash
                     |                         +-- run real SQL Review
                     |                         `-- materialize ordinary ticket
                     |
                     `-- Plan / Stage / Item state only

Redis / Query Access / SQL Editor special flows remain outside this service extraction.
```

共用 service 第一版只封裝 DDL/DML 的建立流程：輸入驗證、DB Scope、connection type、SQL Review、ticket/review results 保存、workflow snapshot、audit、通知與 realtime publish。HTTP handler 負責 JSON binding、request context 與 HTTP error mapping；Coordinator 在呼叫 service 前重驗 active user、`tickets.apply` 與 SQL hash，並傳入明確 actor 與 `source=change_plan`，不得模擬 JWT 或 trusted user header。

既有 `POST /api/tickets` 在抽取前後必須保持相同 observable behavior。若現行流程存在非原子 side effect，重構階段不得順便改變；Change Plan 所需冪等性由獨立 materialization key 解決。

## Stage 語意

```text
Stage 1: Item A -> Child Ticket A
             |
             | Ticket A completed
             v
Stage 2: Item C -> Child Ticket C (可提前審批，此時才允許執行)
             |
             v
Stage 3: Item D
```

Stage 只有前一個 Stage，不提供任意 dependency。每個 Stage 只能有一個 item 與一張 child ticket；多句同 type、connection、database 的連續 SQL 可保留在該 item 內。

Plan 狀態語意為：`active` 是正常進行；`needs_admin_attention` 是可由 Admin／DBA 處理後 Retry 的暫時性平台或環境問題；`failed` 是 Review/precheck 或 child ticket 已產生不可恢復的終態，原 Plan 不可 resume；`withdrawn` 是提單人主動撤回；`completed` 是全部完成。

## SQL 分析與 Review

Plan preview 使用既有 SQL parser 拆分 statement，僅接受能確定分類為 DDL 或 DML 的 SQL。Redis command、查詢授權語意、SELECT-only export 或未知 statement 必須回傳 stable error，不建立 draft。

初始分析分兩層：

1. 所有 item 執行 parser、類型政策與可在不依賴未來 schema 下完成的靜態檢查。
2. 當 item 所在 Stage eligible 時，呼叫與 `POST /api/tickets` 相同的完整 Review pipeline；只有完整 Review 通過才能 materialize ticket。

Plan 保存 normalized SQL 與 SHA-256。preview 後任何 title、SQL、target、type、Stage 或順序變更，都使既有分析結果失效。materialize 前重新計算 hash；不一致時標記 `review_failed`，不得使用舊結果。

第一版不以 shadow schema 模擬整份 Plan。未來可增加 plan-time prospective review，但不得取代 eligible 時針對真實 schema 的完整 Review。

## 2026-10-08 提交前 Hybrid Review 修訂（H1-H8 已完成）

### 修訂原因

Deferred review 雖然能在前置 DDL 完成後使用真實 schema 與 optimizer statistics，但提交 Change Plan 時只完成 parser 與靜態檢查。語法、物件或欄位問題可能在數個 Stage 後才被發現，使「提交成功」不代表整份計畫可建立工單，也迫使使用者透過 continuation Plan 修正原本提交前即可發現的問題。

本修訂的目標是把可預先發現的 SQL 問題移到提交前處理，同時不把沒有資料與統計資訊的 shadow table 當成可靠的 `scan_rows` 來源。

### 方案比較與決策

#### 方案 A：現行 deferred review

流程是提交時只做 parser／類型／靜態 preview，等 Stage dependency 完成後才以真實 schema 執行完整 SQL Review；Review 通過才建立該 Stage 的 child ticket。

優點：

- 前置 DDL 已實際完成，Review 看見的 table、column、index 與 partition 最接近正式執行狀態。
- 前置 DML 若已改變資料量，後續 EXPLAIN 使用的 statistics 比提交時更接近實際狀態。
- 不需要長時間管理整份 Plan 的 shadow workspace，也不會把空 shadow table 的 rows estimate 當成真實資料量。
- Child ticket 建立時可直接復用現行 DDL／DML application service、workflow、audit 與通知。
- 權限、DB Scope、connection type 與 workflow 都在真正 materialize 時使用最新狀態。

缺點：

- 「提交成功」只代表 Plan 已保存，不代表全部 SQL 能通過 Review。
- 語法、錯誤物件名稱、DROP／RENAME 後的無效引用等可預先發現的問題，可能在數個 Stage 後才暴露。
- Review failure 發生時 Plan 已進入執行流程，只能 blocked 並建立 continuation Plan，修正成本高。
- 下游 ticket 尚不存在，reviewer 無法提前審批，部署流程被迫把審批也串行化。
- 使用者只看到第一張 child ticket 的進度時，容易誤以為整份 Plan 已通過驗證。
- Materialization、workflow resolution 或通知等建單問題也延後到 Stage eligible 才出現。

#### 方案 B：純提交前 Plan Review

流程是在提交前以 prospective shadow 模擬完整 Stage 順序，所有 SQL Review 通過後一次建立全部 child tickets；提交後不再執行真實 schema precheck。

優點：

- 語法、物件、欄位與靜態規則問題可在原 SQL Block 當場修正。
- 提交代表整份 Plan 已完成一次完整驗證，使用者預期較一致。
- 可一次建立全部 child tickets，所有 reviewer 能提前完成審批。
- Plan 提交後不會再因原始 SQL 本來就有問題而延遲 blocked。
- Stage Preview 可在提交前完整顯示每句 SQL 的驗證結果。

缺點：

- Shadow 只有 schema，沒有真實資料與 optimizer statistics；`scan_rows`、selectivity 與 full-scan 成本可能不準確。
- 前序 INSERT／UPDATE／DELETE 不會真的在 shadow 執行，無法反映它們對後續 DML cardinality 的影響。
- 新增／刪除 index、修改 partition 或 predicate column 後，既不能沿用舊 schema EXPLAIN，也不能信任空 shadow table 的 rows estimate。
- Trigger、constraint、資料內容與跨表資料關係造成的 runtime failure，EXPLAIN／schema-only shadow 無法完整證明。
- Review 後到正式執行前仍可能有其他工單改變 schema 或資料分布。
- PostgreSQL 目前沒有與 MySQL 等價的 prospective shadow pipeline。
- 若將未知 rows 當作 0 或 pass，會產生比現行方案更危險的 false negative。

#### 方案 C：簡化 Hybrid（採用）

流程是在提交前盡量復用現行完整 Review；只有受前序 DDL 影響、無法在真實物件上可靠 EXPLAIN 的 DML 才使用 prospective shadow 並標記 `scan_rows untrusted`。全部 child tickets 在提交時建立；flagged DML 到 Stage eligible 時再對真實 schema 執行現行 Review precheck。

優點：

- 大部分 SQL 直接使用已驗證的現行 Review pipeline，不另建平行規則引擎。
- 可預先發現的語法、物件與 DROP／RENAME 引用錯誤會在提交前阻擋並可直接修改。
- 未受前序 DDL 影響的 DML 仍使用真實 DB EXPLAIN，不犧牲現有 rows estimate。
- Future-schema DML 不偽造精確度；未知 rows 明確顯示為 `untrusted` 並要求 DBA 關注。
- Stage eligible 後只重驗 flagged DML，能以真實 schema 補齊提交時無法取得的 EXPLAIN。
- 一次建立全部 child tickets，可提前獨立審批，同時由後端 dependency gate 保證執行順序。
- Child ticket 的 reviewer、executor、workflow snapshot、audit 與通知仍維持普通工單邊界。

缺點：

- 需要可靠分析每句 DML 的 read/write objects，以及前序 DDL 是否影響其 column、index 或 partition。
- `scan_rows untrusted` 的 ticket 仍可能在執行前 precheck 進入 blocked；Hybrid 降低 late failure，但不能承諾提交後只剩 DB execution failure。
- Review 結果有「提交前 prospective」與「執行前 real-schema precheck」兩個階段，UI 與 audit 必須清楚區分。
- 一次建立大量 child tickets 會同時產生既有 workflow 通知，需要接受通知數量增加。
- 第一版仍無法完整處理 trigger、資料內容 constraint、statistics drift 與複雜跨 database dependency。

#### 選擇簡化 Hybrid 的理由

1. 主要痛點是「可預先發現的 SQL 問題太晚出現」，不需要為此放棄真實 DB EXPLAIN。
2. 現行 Review 已涵蓋 parser、類型政策、靜態規則、metadata、EXPLAIN 與 DDL shadow；最小且一致的做法是復用它，只補 future-schema routing 與可信度，而不是重寫 Review engine。
3. 純 shadow 無法提供可信 statistics；明確標記 unknown 比建立看似精確但錯誤的 `scan_rows` 更安全。
4. 只重驗 flagged DML 能把延後 Review 的範圍縮到無法提前可靠判斷的少數案例，不讓全部 Plan 回到現行 deferred UX。
5. 全部 child tickets 提前建立可讓審批並行，而 individual workflow 與 execution dependency 分離後，不需引入高風險的 Plan-level approval。
6. 第一版不計算 VALUES 數量、不複製資料、不注入 statistics、不做 schema fingerprint，將複雜度限制在解決當前問題所需的最小範圍。
7. DROP／RENAME 後引用不存在物件屬 deterministic error，必須提交前阻擋；rows estimate 不可靠則屬 uncertainty，應 warning 加執行前 precheck。兩者不應混成同一種 Review 結果。

不移除 Change Plan。即使 child tickets 改為一次建立，仍需要上層 aggregate 負責整批預覽、Stage dependency、整體進度、取消、續接與 audit；只在 ordinary ticket 增加關聯欄位會重新形成一個隱性的 Plan。

### 簡化 Hybrid 規則

提交前按原始 Stage 順序分析 SQL，盡可能直接呼叫現行 DDL／DML SQL Review pipeline：

| 情況 | 提交前處理 |
|---|---|
| DML 引用的物件未受前序 DDL 影響 | 使用真實 DB 執行現行完整 Review 與 EXPLAIN |
| 前序 DDL 只修改不影響 DML access path 的 comment／default 等屬性 | 沿用真實 DB Review |
| CREATE 後引用新 table，或 ADD／RENAME column 後引用新欄位 | 以 prospective shadow 驗證語法與物件；`scan_rows = null` 且標記 `untrusted` |
| ADD／DROP／修改 index、partition、predicate column type／collation | 以 prospective shadow 驗證；不得沿用舊 schema 的 rows estimate，標記 `untrusted` |
| RENAME 後引用新名稱 | shadow 驗證並標記 `untrusted` |
| 既有 table 上的 INSERT／UPDATE／DELETE 後再執行 DML，且沒有前序 DDL | DML 只改資料、不改 schema；後續語句仍對真實物件執行既有 EXPLAIN | `real`／`trusted`；不因前序 DML 切換 prospective |
| DROP table／column 後仍引用舊物件，或 RENAME 後仍引用舊名稱 | 明確阻擋提交 |
| Shadow 無法建立或無法證明引用關係 | 明確阻擋提交，不得降級為通過 |

### SQL 順序與依賴案例矩陣

SQL 語法與 statement 數量沒有有限的排列總數；本節窮舉的是會改變 Review 決策的等價行為類別。實作只要完整覆蓋這些類別，不需要為每種 SQL 寫法建立特例。

#### CREATE 後接 DML

| 執行順序 | 真實／Shadow Review 判斷 | 提交前結果 |
|---|---|---|
| `CREATE TABLE t` → `INSERT INTO t VALUES ...` | 真實 DB 尚無 `t`；shadow 可驗證 schema／column／constraint 結構，但 rows 無統計 | 允許，`scan_rows untrusted` |
| `CREATE TABLE t` → 大量 `INSERT VALUES` | 同上；第一版不計算 VALUES 數量 | 允許並 warning，由 DBA 關注 SQL 規模 |
| `CREATE TABLE t` → `INSERT INTO t SELECT ... FROM existing_s` | Target 使用 shadow；若 source 未受前序變更，可對 source 使用真實統計 | Target `untrusted`；source 沿用真實 Review |
| `CREATE TABLE t` → `INSERT ... SELECT`，source 也受前序 DDL | Target 與 source 都無可靠真實 EXPLAIN | 允許前必須 shadow 證明物件；整句 `untrusted` |
| `CREATE TABLE t` → `UPDATE/DELETE t` | 新表初始為空，但 shadow 不反映可能的前序資料變更 | 允許，`untrusted`，eligible 時真實 precheck |
| `CREATE TABLE t` → INSERT → `UPDATE/DELETE t` | Shadow 不執行 INSERT，後序 rows 可能被嚴重低估 | 後序 DML `untrusted`，不得使用 shadow rows=0 |
| `CREATE TABLE AS SELECT` → `UPDATE/DELETE` | 新表實際資料量取決於 SELECT，schema-only shadow 無法估算 | `untrusted`；若 shadow 無法安全模擬 CTAS 則阻擋 |
| `CREATE TABLE LIKE s` → DML | 新 target 初始為空，但仍沒有 statistics | `untrusted` |
| CREATE 含 FK／check／generated column → DML | EXPLAIN 不保證驗證所有資料內容與 runtime constraint | 可執行性通過仍須 warning；正式執行可能失敗 |

#### ALTER 現有表後接 DML

| 前序 ALTER 類型 | 舊真實 DB EXPLAIN 可信度 | 提交前結果 |
|---|---|---|
| 修改 comment／default，或新增未被 DML 使用的 nullable column | 高，predicate／index／partition 未變 | 沿用現行真實 Review |
| 擴大未參與 predicate／join／index 的 column | 通常可用，但需由 dependency analyzer 證明無關 | 沿用真實 Review |
| 新增 DML 將引用的 column | 真實 DB 尚無欄位，無法 EXPLAIN | Shadow 驗證，`untrusted` |
| rename column，DML 使用新名稱 | 真實 DB 仍只有舊名稱 | Shadow 驗證，`untrusted` |
| rename column 後 DML 仍使用舊名稱 | 未來 schema 明確不存在該欄位 | 阻擋提交 |
| drop column 後 DML 仍引用該欄位 | 舊 DB 可能錯誤通過，但未來必定失敗 | 阻擋提交 |
| 修改 predicate／join column type、charset 或 collation | 比較語意、selectivity 或 index usability 可能改變 | Shadow 驗證，`untrusted` |
| add index | 舊 EXPLAIN 可能過度悲觀，無法表示未來 access path | Shadow 驗證，`untrusted` |
| drop index | 舊 EXPLAIN 可能過度樂觀，是高風險 false negative | Shadow 驗證，`untrusted`，不得沿用舊 rows |
| 修改 index columns／order／prefix | Access path 與 selectivity 已改變 | Shadow 驗證，`untrusted` |
| 新增／移除 PK 或 unique | INSERT／UPDATE 成本與 runtime conflict 條件改變 | Shadow 驗證，`untrusted` |
| 修改 generated column 或 expression index | Optimizer expression matching 可能改變 | Shadow 驗證，`untrusted` |
| add/drop/reorganize partition | Partition pruning 與掃描範圍改變 | Shadow 驗證，`untrusted` |
| 新增／移除 FK 或 check constraint | Rows estimate 可能相近，但 runtime 語意改變 | Shadow 驗證並 warning，不宣稱能排除資料錯誤 |

#### DROP、TRUNCATE、RENAME 與重新建立

| 執行順序 | 提交前結果 |
|---|---|
| `DROP TABLE t` → 對 `t` 執行 DML | 阻擋提交 |
| `DROP COLUMN c` → DML 引用 `c` | 阻擋提交 |
| `TRUNCATE t` → UPDATE／DELETE `t` | Shadow 可證明物件存在，但 rows 受前序／外部資料變動影響；標記 `untrusted` |
| `TRUNCATE t` → INSERT `t` | Shadow 驗證並標記 `untrusted` |
| `RENAME t TO t2` → DML 使用 `t2` | Shadow 驗證，`untrusted` |
| `RENAME t TO t2` → DML 仍使用 `t` | 阻擋提交 |
| `DROP t` → 重新 `CREATE t` → DML | 必須視為新 table，不得沿用被刪除舊表的 statistics；`untrusted` |

#### 只有連續 DML，沒有 DDL

| 執行順序 | 風險與結果 |
|---|---|
| 多筆互不影響資料量／分布的 DML | 各句可沿用現行真實 Review |
| 大量 INSERT → 後續 UPDATE／DELETE 同表 | 提交時真實表尚未增加資料，後序 rows 可能低估；後序標記 `untrusted` |
| 大量 DELETE → 後續 UPDATE／DELETE | 提交時 rows 可能高估；安全上較保守，但結果不再準確，後序標記 `untrusted` |
| UPDATE indexed／predicate column → 後續依該欄位篩選 | 資料分布與 selectivity 可能改變；後序標記 `untrusted` |
| INSERT SELECT → 後續 DML | 插入量取決於 SELECT；後序標記 `untrusted` |
| 多次 UPDATE／DELETE 的 predicate 重疊 | 後序 affected／scan rows 無法只靠初始狀態推算；標記 `untrusted` |

#### 跨表、子查詢與跨 database

| 情況 | 提交前結果與邊界 |
|---|---|
| `INSERT INTO t SELECT ... FROM s` | 必須同時追蹤 write target `t` 與 read source `s`；未受影響的 `s` 可使用真實 Review |
| `UPDATE a JOIN b`／multi-table UPDATE | `a`、`b` 與所有 join tables 都是 dependencies；任一受前序變更即整句 `untrusted` |
| `DELETE a FROM a JOIN b`／multi-table DELETE | 同上，不能只分析被刪除的 target |
| Subquery／CTE | 必須抽取所有 read tables；任一 future-schema dependency 都會使整句 `untrusted` |
| FK referenced table | Shadow 必須包含 referenced schema；無法證明時阻擋 |
| Trigger | EXPLAIN 看不到 trigger 成本與副作用；第一版不宣稱覆蓋，須 warning 或依既有 unsupported policy 阻擋 |
| View 或其底層 table 受前序變更 | 第一版若不能完整解析 view dependency，阻擋而非降級通過 |
| 跨 database DDL／DML dependency | 第一版不建立跨 database prospective workspace。每個 block 只處理自己的 database：未指定 database 的 table 屬於 block 的 database；DDL 的目標表、`LIKE` 來源表、FK referenced table，或 DML 讀寫的任何 table，只要指定其他 database 就阻擋（`cross_database_dependency_unsupported`）。跨 database 的變更須拆成各自 database 的 block |

#### 與後序 DDL 的順序

| 執行順序 | Review 判斷 |
|---|---|
| DML → 後序 ALTER／DROP／RENAME | 前面的 DML 只受更早 Stage 影響，不能用尚未執行的後序 DDL 改寫其 Review 環境 |
| DDL A → DML → DDL B | DML 只使用套用 A、尚未套用 B 的 prospective schema |
| DDL A → DDL B → DML | DML 使用依序套用 A、B 後的 prospective schema |
| 不同 connection 或 database 的 SQL 交錯 | 每個 target 維護獨立 prospective state，不得讓一個 target 的 DDL 影響另一個 target |

依賴分析必須涵蓋 DML 的 write targets 與所有 read sources，而不只是工單選定的 database 或主要 target table。無法完整抽取 dependency 時採 fail closed：阻擋提交，不以一般 warning 放行。

第一版不計算 `INSERT VALUES` 數量、不複製資料到 shadow、不注入 optimizer statistics，也不以 shadow 的 `rows=0` 代表安全。`scan_rows untrusted` 是允許提交的 warning，必須在 Stage Preview、child ticket detail 與執行畫面讓 DBA 看見。

當含有 `scan_rows untrusted` 的 DML Stage eligible 時，只對這些 DML 以當時真實 schema 重跑現行 SQL Review／EXPLAIN：

- 通過後才解除 execution dependency gate。
- 阻擋規則命中時使用 `blocked / execution_precheck_failed`，不得標為 `execution_failed`，因為 SQL 尚未執行。
- 權限撤銷、connection 停用或上游 rejected／withdrawn／failed 使用各自的 blocked reason，不得混為 SQL Review failure。
- 真正送到 DB 執行後失敗，才使用 execution failure 語意。

### Child ticket、審批與執行順序

Change Plan 提交成功時，一次建立全部普通 DDL／DML child tickets。每張 ticket 仍獨立套用原本的 workflow resolution、reviewer／executor、review results、audit、通知與狀態機；普通 Single Ticket 行為不變。

審批不強制依 Stage 串行。不同 Stage 的 reviewer 可以提前各自審批，已審批的下游 ticket 停在既有待執行狀態；後端 dependency gate 必須拒絕前置 Stage 尚未全部 completed 的執行要求。Plan 不提供一次核准全部工單的權限捷徑，因為不同 child tickets 可能有不同 connection、database、workflow 與 reviewer。

未來若增加「Approve all eligible tickets」，只能是逐張執行既有 approve transition 的批次 UI：每張仍須獨立驗權、寫 audit、更新通知並回報部分失敗，不得以 Plan-level approval 取代原 workflow。

### Schema fingerprint 的取捨

Schema fingerprint 是對正規化物件定義（例如 `SHOW CREATE TABLE`）計算的摘要，用來比較提交時預期結構與執行前真實結構，發現期間有人額外新增欄位、刪除索引或修改分區。它不包含資料內容與 optimizer statistics。

第一版不實作 fingerprint。MySQL 會正規化 DDL，`AUTO_INCREMENT` 等易變屬性也可能造成無業務影響的 hash 差異；在 canonicalization 規則成熟前加入 fingerprint 容易產生 false positive。第一版以 flagged DML 的真實 schema execution precheck 覆蓋主要風險。Fingerprint、完整 environment drift 分類與未受影響 DML 的執行前重驗列為後續強化。

### 本修訂取代的目標態

實作本修訂時，將取代本文較早章節中的以下第一版目標，但在完成 migration 與 gate 前，這些仍描述現行程式：

- 「尚不具備完整 Review 條件的內容不是 ticket」。
- 「前置 Stage 完成後才建立 child ticket」。
- 「第一版不以 shadow schema 模擬整份 Plan」。
- 驗收標準中「依賴 DML 在前置完成前不存在於 tickets」。

不被取代的邊界包括：Change Plan 不是 `ticket_type`、不提供跨 ticket transaction／rollback、普通工單流程不變、child ticket 個別 workflow／audit／通知不變，以及後端強制 Stage execution barrier。

## 資料模型

### `change_plans`

- `id`、可讀 plan number、title、description
- `submitter_id`
- `status`: `draft | active | needs_admin_attention | failed | withdrawn | completed`
- `current_stage_position`
- `stable_error_code`、不含 credential／完整 SQL 的 error summary
- `created_at`、`submitted_at`、`completed_at`、`updated_at`

### `change_plan_stages`

- `id`、`change_plan_id`
- `position`，同 Plan 唯一且從 1 連續遞增
- `name`
- `status`: `waiting | active | needs_admin_attention | failed | withdrawn | completed`
- timestamps

### `change_plan_items`

- `id`、`change_plan_stage_id`、`position`
- `ticket_type`: 僅 `ddl | dml`，由 DB constraint／後端雙重限制
- `db_connection_id`、`database_name`
- `title`、`description`、`sql_content`、`sql_sha256`
- item 終態與 precheck 狀態維持現行 H8 contract；L2 實作前必須盤點實際 enum 與 DB constraint，不在文件預造未實作的 item 狀態。
- nullable unique `ticket_id`
- unique immutable `materialization_key`
- `stable_error_code`、安全 error summary、timestamps

一個 Stage 必須對應一個 item 與一張 ticket。item 可包含多句 SQL，但所有 statement 必須是相同 ticket type、connection 與 database。SQL Input 由有順序的 SQL blocks 組成，每個 block 明確綁定 connection 與 database。後端保持原始 statement 順序，只有連續且 ticket type、connection、database 三者都相同的 statement 才合併；任一屬性改變就建立下一個 Stage。後面再次出現相同 target/type 時不得合併回較早的 Stage。

`tickets` 新增 nullable unique `source_change_plan_item_id`，一般建單永遠為 `NULL`。Plan materialization 在同一 transaction 內建立 ticket、寫入此來源欄位並綁定 item；unique constraint 是最終防重邊界。外鍵禁止刪除已 materialized ticket。Plan 提交後不可修改 SQL、target、type、Stage 或順序；需要修改時取消未 materialize Plan 並建立新版本，避免 approval 與 hash 語意模糊。

## 冪等與恢復

- Coordinator 只 claim eligible item，使用 conditional update 防止同一 process 重複處理。
- `materialization_key` 與 `tickets.source_change_plan_item_id` 必須由 Meta DB unique constraint 保護；重試時若已存在 ticket，回讀並補齊 item link，不再建立第二張。
- process 在 Review、ticket insert、workflow 或 link 任一階段中斷時，startup recovery 將遺留 `reviewing/materializing` item 重新排隊並以 materialization key reconcile。
- 通知與 realtime publish 為 ticket transaction 後 side effect；失敗可記錄並重試，但不得因此建立第二張 ticket。
- 平台目前以單 application replica 為基線；多副本前 Coordinator claim 必須改為集中式 lease，記入 `docs/TODOS.md`。

## 權限與可見性

- 建立、preview、提交、撤回自己的 Change Plan 使用既有 `tickets.apply`；Retry `needs_admin_attention` 只允許 Admin／DBA。
- connections/databases 必須沿用 Tickets 的 DB Scope 過濾。
- Plan submit 與每次 materialize 都重驗 active user、`tickets.apply` 與每個 target 的 DB Scope。
- submitter 可查看自己的 Plan；其他使用者只透過既有 ticket access 查看其有權限的 child ticket。第一版不提供跨角色的完整 Plan 管理頁。
- ticket reviewer／executor 身份、收件人與 Lark 卡片完全由 child ticket 當下 workflow 決定，Plan 不增加或替換收件人。
- audit 分別記錄 plan create／submit／withdraw／retry／fail／complete，以及每張 ticket 原有 audit；自動收尾 child ticket 的 actor 必須是 system，不得偽裝 submitter／reviewer。

## API

```text
GET  /api/change-plans
POST /api/change-plans/preview
POST /api/change-plans
PATCH /api/change-plans/{id}
GET  /api/change-plans/{id}
GET  /api/change-plans/{id}/continuation
POST /api/change-plans/{id}/submit
POST /api/change-plans/{id}/withdraw
POST /api/change-plans/{id}/retry
```

`preview` 接受 plan info 與有順序的 `sql_blocks`，也保留 default target + raw SQL 的相容輸入；回傳依原始順序產生的 statement classification、normalized target、唯讀 Stages、靜態檢查結果與 preview hash。`POST /api/change-plans` 建立 draft，`PATCH` 只更新使用者自己的 draft。`submit` 要求最新 preview hash，原子凍結 Plan；重複 submit 必須冪等。

failed Plan 的 detail 顯示每個 item 的原始 SQL；失敗項目預設展開並顯示 target 與 stable error。`continuation` 只接受 `failed` Plan 並產生可編輯輸入：排除 completed item，保留失敗、自動 withdrawn／rejected item 與所有後續 Stage。使用者重新 Preview 後才建立帶 `source_change_plan_id` 的新 Plan，原 Plan 不可修改。

Detail header 只顯示 Plan title、Plan No.、狀態與操作。Description 與完整 continuation family 顯示於 Overview；family 從根 Plan 展開所有 descendants 並標示目前節點。blocked 摘要只顯示失敗 Stage 與 `SQL Review`／`Execution` 階段，點擊後定位到該 Stage；完整 Review 或 child ticket execution error 僅在 Stage 內顯示。

SQL Input preview request：

```json
{
  "title": "order-service v2 release",
  "description": "optional",
  "sql_blocks": [
    {
      "position": 1,
      "db_connection_id": 12,
      "database_name": "orders",
      "sql_content": "CREATE TABLE ...;"
    },
    {
      "position": 2,
      "db_connection_id": 18,
      "database_name": "analytics",
      "sql_content": "INSERT INTO ...;"
    }
  ]
}
```

主要 request shape：

```json
{
  "title": "order-service v2 release",
  "description": "optional",
  "preview_hash": "sha256",
  "stages": [
    {
      "position": 1,
      "name": "Create schema",
      "items": [
        {
          "position": 1,
          "ticket_type": "ddl",
          "db_connection_id": 12,
          "database_name": "orders",
          "title": "Create order tables",
          "sql_content": "CREATE TABLE ...;"
        }
      ]
    }
  ]
}
```

Preview response 至少包含 normalized stages/items、逐 statement classification／message、`full_review_status`（`passed | deferred | failed`）與 `preview_hash`。List 使用 server-side pagination；detail 回傳 Plan、Stage、Item 及已 materialize ticket 的最小摘要，不複製完整 Ticket Detail response。

Preview error 若能確定來自單一 `sql_blocks` 項目，response 必須以從 1 起算的 `block_position` 指出原始區塊，讓 UI 在該 SQL Block 內顯示錯誤；Plan 級限制或無法歸屬的錯誤不得虛構區塊位置。

第一版 limits：最多 20 個 Stage、100 個 item、每 item 100 個 statement、單 item SQL 256 KiB、整份 Plan SQL 1 MiB。title／description 沿用現有 ticket 長度限制；若現行 DB schema 未設明確上限，C3 必須先定義一致的後端限制，不得只依賴前端。

所有 API 使用 authentication、active user、`tickets.apply` 與 DB Scope。後端只接受 DDL/DML item；其他 ticket type 回傳 `unsupported_change_plan_ticket_type`。

主要 stable error codes：

- `unsupported_change_plan_ticket_type`
- `mixed_or_unknown_statement`
- `invalid_stage_order`
- `preview_stale`
- `submitter_inactive`
- `submitter_permission_revoked`
- `connection_scope_revoked`
- `sql_changed`
- `sql_review_failed`
- `upstream_ticket_blocked`
- `materialization_failed`
- `change_plan_limit_exceeded`

## UI

Tickets 側欄提供四個獨立入口：`All Tickets`、`New Single Ticket`、`All Change Plans`、`New Change Plan`。`/tickets` 與 `/tickets/new` 不顯示模式切換；Change Plan 清單與建立流程分別使用 `/tickets/change-plans` 與 `/tickets/change-plans/new`。舊 `/tickets?view=change-plans` 相容導向獨立清單 route。

Change Plan 是 Beta 功能。All Change Plans 與 New Change Plan 標題旁顯示黃色 `Beta` 標記與 Help 圖示；完整風險、SQL 順序與唯讀 Stage Preview 說明放在 Help popover，不重複顯示 banner 或小標題。

現行 C1-C7 使用兩步驟 full-page flow：

1. `SQL Input`：Plan title／description，以及有順序的 SQL blocks；每個 block 使用 searchable connection/database 選單與 CodeMirror。使用者只在此步驟新增、刪除或調整 block 順序。
2. `Stage Preview`：唯讀顯示後端依順序拆出的 type、可展開 SQL、connection、database 與靜態 Review 狀態；不提供新增 Stage、移動 item 或修改 target，使用者確認後直接提交。頁面必須明示完整 SQL Review 會延後到各 Stage dependency 完成、準備建立 child ticket 時執行，避免把靜態 preview 誤認為普通工單 Review。

Hybrid 完成後仍維持相同兩步驟與唯讀 Stage Preview，但第二步改為呈現提交前 Hybrid Review 結果、scan rows confidence 與 blocked 原因；不得繼續顯示「完整 Review 將延後」的現行文案。

Detail 頁以垂直 timeline 顯示 Stage barrier 與已建立的 child ticket。頁面需處理 empty、loading、permission revoked、review failed、needs admin attention、failed、withdrawn 與 stale response。

## 架構演進與實作 Gates

本節依實際時間順序閱讀：C1-C7 是目前已完成的 deferred Review 架構；原規劃的 C8 因產品決策改變而停止，不再依舊方案執行。H1-H8 則是從現況遷移到提交前簡化 Hybrid Review 的後續工作。兩組編號代表前後兩代架構，不是同時進行或內容重複的兩份待辦。

### 第一代：Deferred Review（C1-C8）

#### C1：既有行為保護測試

- 補 DDL／DML create 的成功、Review failure、DB Scope denied、connection type mismatch、workflow resolution、review persistence、audit actor 與 response contract 測試。
- 明確執行 Redis、Query Access、SQL Editor Export、Sensitive Access 既有測試。
- Gate：不修改 production code；相關測試與 `go test ./...` 通過。

#### C2：DDL/DML Application Service 抽取

- 只抽 DDL/DML，現有 handler 保留 HTTP binding/error mapping/timing log。
- Redis、Query Access 與 SQL Editor handlers 不移入 service。
- Gate：C1 測試結果完全一致；API snapshot、status、workflow、audit 與通知無回歸。

#### C3：Plan Foundation

- 新增 migrations、model、repository、狀態轉移與 permission/scope-safe API skeleton。
- 完成 unique constraints、conditional transitions、list/detail owner isolation。
- Gate：repository lifecycle、越權讀取、非法 type、非法 transition 與 migration up/down 測試通過；尚不 materialize ticket。

#### C4：Preview、分類與 Stage 編排

- 復用既有 parser，建立 DDL/DML classification、preview hash、Stage validation。
- Gate：mixed SQL、unknown statement、跨 connection/database、stale preview、空 Stage、重複 position、超限 request 測試通過。

#### C5：Deferred Review 與 Materialization

- Coordinator 完成 eligible 判斷、權限重驗、真實 SQL Review、冪等 ticket 建立與 upstream blocker propagation。
- Gate：DDL -> dependent DML、同 Stage 多 item、Review fail、scope revoked、crash/retry、duplicate claim、notification failure 均有 integration test，且不產生重複 ticket。

#### C6：Change Plan UI

- 加入兩步驟頁面、draft/preview/submit、detail timeline 與 recoverable errors；後續已拆成獨立側欄 routes。
- Gate：既有 New Ticket routed-page tests 全過；新增多 target block、唯讀 Stage Preview、SQL 展開、deferred status、submit error、stale request、detail polling/cleanup 測試。

#### C7：端到端整合與操作狀態

- 使用真實 Meta DB fixture 驗證 Plan submit、Stage 1 ticket completed 後 Stage 2 materialize，以及 blocked/cancel/restart recovery。
- Gate：確認 reviewer/executor/Lark 收件人與直接建立相同 ticket 時一致；原始 SQL Editor export/sensitive flow 專項回歸通過。

#### C8：舊方案收尾（已停止）

- 原定內容是 canonical 文件、完整 gates 與 deferred Review Testnet smoke。
- 2026-10-08 決定改採提交前 Hybrid Review，因此不再單獨執行舊 C8，也不把 C1-C7 deferred Review 宣告為最終架構。
- C1-C7 仍是目前 production baseline；其完整回歸與文件清理併入 H8，在 Hybrid 遷移完成前不得刪除其測試或相容邏輯。

### 第二代：Hybrid Review 遷移（H1-H8）

以下 Gates 是由現行 C1-C7 deferred Review 遷移至簡化 Hybrid 的執行順序。每輪必須可獨立驗證；前一輪未通過不得進入下一輪。H1-H8 未全部完成前，C1-C7 仍是 production baseline，不得把 Hybrid 標示為已上線。

#### H1：Review 分類契約與 MySQL 依賴分析

狀態：2026-10-08 已完成。分類器保持未接線的純 domain analysis，不影響現行 Change Plan deferred Review 或 Single Ticket SQL Review。

- 建立純 domain contract：`real`、`prospective`、`blocked`，以及 `trusted`、`untrusted`、`not_applicable` scan rows confidence。
- 以 MySQL AST 依 statement 原始順序抽取 DML write target 與 read sources，涵蓋 INSERT SELECT、UPDATE／DELETE JOIN、subquery 與 CTE；狀態以 connection + database 隔離。
- 追蹤 CREATE、ALTER、DROP、TRUNCATE、RENAME 與先前 DML 對後續 Review 可信度的影響。DROP 後引用舊物件、RENAME 後引用舊名分類為 `blocked`；無法完整解析時 fail closed。
- 本輪不連 DB、不建立 shadow、不改 API／migration／coordinator，也不改現行 deferred Review 行為。
- Gate：依賴案例矩陣具 table-driven tests；至少驗證未受影響 DML、CREATE -> DML、ALTER -> DML、DROP／RENAME、DDL/DML 交錯、INSERT SELECT、JOIN、跨 database 與無法判定案例。

#### H2：有界 Prospective Shadow Review

狀態：2026-10-08 已完成底層 workspace 與驗證 adapter，尚未接入 Preview API。真實 MySQL 8 fixture 已驗證依序套用、來源 schema 不變與 terminal cleanup。

- 復用現有 MySQL DDL shadow validation 的連線、credential、timeout、temporary schema 命名與清理邊界，不建立第二套無界生命週期。
- 同一 connection + database 的 statements 依序套用至同一 workspace；不同 target 完全隔離。
- `real` DML 走既有真實 DB Review；`prospective` DML 只用 shadow 驗證語法、欄位與物件，回傳 `scan_rows = null`、confidence `untrusted`。
- shadow 建立、套用或清理失敗時 fail closed；不得回退成 deferred Review 或 warning 放行。本輪不改提交與 child ticket materialization。
- Gate：測試覆蓋順序、target 隔離、清理、timeout 與 failure；真實 MySQL fixture 驗證 CREATE／ALTER -> DML、RENAME 與 DROP 後引用。

#### H3：提交前 Plan Review API

狀態：2026-10-08 已完成。MySQL Preview 已接入 H1/H2；Create 會以當前 SQL 與 Review rule config 重算並核對 hash。PostgreSQL statements 暫時維持 `deferred`，H5/H6 尚未開始。

- Preview 執行 H1/H2，逐 statement 回傳 review mode、status、confidence、stable reason、scan rows 與必要 warning。
- Preview hash 納入 canonical SQL、target、拆分順序與 Review 設定版本；修改 SQL／target 或規則後舊 hash 不得提交。
- 任一 `blocked` 或 Review error 阻止提交，並保留 `block_position`，讓 UI 把錯誤放回正確 SQL block。
- 保留現行 request limits、DB Scope 與 DDL/DML-only 邊界；普通 ticket Review API 不變。
- Gate：handler tests 驗證成功、blocked、shadow failure、scope denied、stale hash、錯誤定位與資訊不洩漏。

#### H4：Review Snapshot 與 Migration

狀態：2026-10-08 已完成。提交時的逐 statement Review 結果已保存為 immutable snapshot；本輪未改變 child ticket 建立時機或既有 Stage execution gate。

- 保存提交時 Review mode、status、confidence、reason、reviewed SQL hash 與 execution precheck 標記；不保存 credential 或 temporary schema。
- migration 具 up/down、index 與既有資料 backfill；C1-C7 Plan 明確標為 legacy deferred，不得誤認為已 Review。
- 已提交 snapshot 不可被後續 preview 覆寫。
- Gate：migration up/down、legacy row、round-trip、immutable snapshot、concurrent submit 與 rollback tests 通過；本輪仍不改 child ticket 建立時機。

資料契約：

- `change_plan_items.review_snapshot_state` 區分 `legacy_deferred`、`deferred`、`snapshotted`。migration 前既有 C1-C7 items 一律 backfill 為 `legacy_deferred`；新 PostgreSQL deferred items 為 `deferred`；具 Hybrid Review snapshot 的 MySQL items 為 `snapshotted`。
- `change_plan_review_snapshots` 以 `(change_plan_item_id, statement_seq)` 唯一保存 SQL hash、Review mode/status、scan rows/confidence、stable reason/result message、execution precheck 標記與 Review 時間。另以 nullable locator 保存原始 SQL block、原始 statement 序號與起始行號；既有 snapshot 沒有 locator 時維持 Stage-local statement fallback。
- snapshot 只能由伺服器依 Preview／Create Review 產生，API client 無法寫入。draft 更新會整體重建並重新 Review；Plan 提交後 conditional draft update 會拒絕修改，因此已提交 snapshot 不可覆寫。
- snapshot 不保存 credential、temporary schema 或其他連線秘密。H5 前 coordinator 仍沿用 C1-C7 的 deferred child ticket materialization 時機。

#### H5：提交時一次建立所有 Child Tickets

狀態：2026-10-08 已完成。新 Plan submit 會先完成只讀 Preview／workflow resolution，再以單一 Meta DB transaction 建立全部 child tickets、Review results、workflow snapshots、item links 與 Plan/Stage 狀態；通知、audit 與 realtime publish 在 commit 後執行。H6 execution gate 尚未完成，因此 H5-H6 不得拆開部署。

- Plan submit 在單一 Meta DB transaction 內凍結 Plan、保存 Review snapshot，並為全部 items 建立普通 DDL／DML child tickets。
- 復用既有 application service，維持 workflow、reviewer／executor、audit actor、通知收件人與 review result 格式。
- unique materialization key 防止 submit retry 或 crash recovery 產生重複 ticket；通知仍是 transaction 後 side effect。
- Redis、Query Access、SQL Editor Export／Sensitive Access 不進入此路徑。
- Gate：比較相同輸入由單一工單與 Change Plan 建立後的 contract；驗證全建成功或全不建立、冪等 submit 與通知失敗。

實作邊界：

- transaction 以 Plan row `FOR UPDATE` 串行化 submit；只有 owner、`draft` 狀態與相同 preview hash 可以建立 tickets。retry／concurrent submit 不會產生重複 child ticket。
- 每個 item 的 `source_change_plan_item_id` 與既有 unique constraint 是第二層冪等防線。任一 ticket、Review result、workflow snapshot 或 item link 寫入失敗會回滾整批。
- child ticket 的 workflow resolution 仍使用普通 DDL／DML 工單 resolver；Review result 來自提交時重新驗證的 Hybrid Preview，不重新對 prospective DML 使用不存在的真實 schema。
- transaction commit 後才執行 ticket audit、通知與 realtime publish；這些 side effects 失敗不回滾已提交業務交易。
- C1-C7 legacy deferred Plan 的 coordinator 相容路徑暫時保留，待 H8 migration／rollout 收尾後再評估清理。

#### H6：Stage Execution Gate 與真實 Schema Precheck

狀態：2026-10-08 已完成。整單、單句、workflow auto 與 scheduled execution 均在建立 execution／切換 executing 前共用 persisted Stage gate；repository OCC 另以 current Stage 條件封住 check-to-update race。

- child tickets 可提前審批，但所有 execution 入口都必須阻止前置 Stage 未完成的 item 執行。
- 只有 `untrusted` DML 在 Stage eligible 時重跑既有真實 DB SQL Review／EXPLAIN，通過後才解鎖 execution。
- precheck 不通過時記為 `blocked / execution_precheck_failed`；SQL 未送至 DB，不得標為 `execution_failed` 或自動 retry。
- 執行時仍重驗 user／connection／DB Scope 與既有 eligibility；上游 failed／rejected／cancelled 阻擋下游。
- Gate：涵蓋先審批後等待、上游完成解鎖、precheck blocked、重複請求、權限撤銷與 restart，並證明 blocked 時未呼叫 DB execution。

實作邊界：

- migration `096` 在 item 保存 `not_required`／`pending`／`passed`／`failed` 與 precheck 時間；既有具 `requires_execution_precheck` snapshot 的 items backfill 為 `pending`。
- standalone tickets 不受 Change Plan gate 影響。Change Plan ticket 只有 Plan `active`、Stage 為 current `active`、item 為 `ticket_created` 時 eligible。
- gate 每次重驗 execution actor active 狀態、所需 permission 與 connection DB Scope。workflow auto execution 使用 submitter 的 active／`tickets.apply`／scope 邊界。
- `untrusted` DML 在第一次 eligible execution 前重跑既有真實 DB SQL Review；通過保存 `passed`，重複請求不重跑。失敗原子 block item／Stage／Plan 並保存 `execution_precheck_failed`，ticket 保持未執行狀態。
- execution precheck 錯誤必須使用 snapshot locator 指回原始 SQL block／行號／statement；prospective MySQL 錯誤不得顯示 `shadow_*` temporary schema。這些規則只屬 Change Plan，不改 Single Ticket SQL Review contract。
- `StartExecution` 與 manual statement claim 的 SQL 也要求來源 item 位於 current active Stage，避免 gate 後 Plan cancel／狀態改變的競態。

#### H7：建立與 Detail UI

狀態：2026-10-08 已完成。建立頁會在提交前呈現逐 statement Hybrid Review 與 scan rows confidence；清單、建立頁與詳情頁均保留 Beta 識別，詳情頁可直接追蹤全部 child tickets、Stage barrier 與 execution precheck 結果。

- All Change Plans 與 New Change Plan 標題顯示 `Beta` 標記與 Help popover，文案與位置遵循本規格 UI 章節。
- 建立頁呈現逐 statement Review；`untrusted` 明示 scan rows 不可信且執行前會重驗，blocked error 定位到原 SQL block。
- Detail 在提交後立即列出全部 child tickets，區分 approval、waiting upstream、precheck、executable、running 與 terminal。
- precheck failure 與 DB execution failure 使用不同文案；普通 Tickets 清單維持精簡 CP 標記，Single Ticket 流程不變。
- Gate：routed-page tests 覆蓋 Beta 警示在兩個建立步驟及清單／詳情標記、trusted/untrusted/blocked、錯誤定位、全部 child tickets、Stage waiting、precheck failure、poll cleanup 與權限狀態；既有 Ticket tests 全過。

#### H8：整合驗收、Rollout 與 Canonical 文件

狀態：2026-10-08 已完成本機實作與自動驗證；Aurora Testnet 的 shadow comparison／啟用證據尚待依操作手冊執行，因此目前不得宣告 Production rollout 完成。

- 真實 MySQL + Meta DB fixture 驗證 CREATE／ALTER -> DML、DML-only、DROP／RENAME、INSERT SELECT／JOIN 及多 target 隔離。
- 驗證 submit crash/retry、restart、權限撤銷、通知失敗、上游 execution failure 與 precheck failure；不得重複建單或越過 Stage。
- feature flag 先在 Testnet shadow mode 比對新舊結果，再啟用 Hybrid submit；關閉新建立時既有 Plan 仍可收斂。
- 同步 tickets reference、API／permission map、routed-page coverage、PROJECT_STATUS 與 Testnet checklist，清理被 Hybrid 取代的現況敘述。
- Gate：完整 Go／frontend／integration gates 與 `git diff --check` 通過；Testnet 保存 trusted、untrusted precheck 通過、提交前 blocked、precheck blocked 四種 audit 對照。

實作邊界：

- platform setting `change_plan_creation_enabled=false`（Settings › Query Execution，未設定時視為 false，每次請求讀取、不需重啟；原 `CHANGE_PLAN_CREATION_ENABLED` 環境變數已於 2026-10-29 移除）是 shadow mode：Preview 保持可用，Create／draft Update／draft Submit 回傳 `change_plan_creation_disabled`；List、Detail、Withdraw／Retry、既有 active Plan 收斂與 execution gate 不受影響。
- 本機 Compose 預設開啟以支援開發；非 Compose 部署預設關閉，必須在 Testnet 保存 [Hybrid Review 驗收紀錄](../../how-to/verify-change-plan-hybrid-review.md) 後才可逐環境開啟。
- integration fixture 使用彼此隔離的 MySQL 8 Meta DB 與 target DB；submit rollback／concurrency、restart、權限撤銷、notification failure、upstream failure 與 precheck failure 由 integration 或直接 domain/coordinator tests 共同覆蓋。

### 第三代：Lifecycle 狀態收斂（L1-L7，已完成本機驗證）

L1-L7 只可修改 Change Plan 資源、coordinator、專屬 API／UI，以及帶有 `source_change_plan_item_id` 的 child tickets。不修改普通工單 transition table、HTTP endpoints、capability 或 UI；Redis、Query Access、SQL Editor Export／Sensitive Access 不進入此路徑。

#### L1：行為保護與 Stage invariant

狀態：2026-10-09 已完成。Preview/Create handler 與 repository 均強制一個 Stage 只能包含一個 item；普通工單 production state machine 未修改，並新增獨立 lifecycle contract test。

- 先為普通 DDL／DML 的 Withdraw、Reject、Execute、Retry 與列表／詳情建立回歸基線，並重跑其他 ticket type 專項測試。
- Preview/Create 後端強制 `1 Stage = 1 Item = 1 Child Ticket`；多 item、空 Stage、不連續 position 回傳 stable 4xx，不建立 Plan。
- Gate：production migration 與 lifecycle code 仍為零；普通工單 contract tests 全過，直接 API 無法建立多 item Stage。

#### L2：Migration 098 與 domain status

狀態：2026-10-09 已完成。Migration 098 採 legacy/new 雙值過渡，完成可判定資料 backfill；domain 已加入新 Plan／Stage statuses，repository 已提供尚未接線的 conditional `RetryNeedsAdminAttention`。現行 coordinator 與 Cancel API 繼續使用 legacy 值，待 L4／L5 切換。

- Plan 引入 `needs_admin_attention | failed | withdrawn`，Stage 引入對應終態；新程式不再寫入 `blocked | cancelled`。
- 過渡 migration 先允許 legacy 與新值；`cancelled -> withdrawn`，可確定的 terminal failure -> `failed`，暫時性／無法安全分類的 legacy `blocked` -> `needs_admin_attention`。L7 確認無 legacy row 後才收緊 constraint。
- Domain transition 用 conditional update 拒絕 terminal -> active，並將 Retry 限制在 `needs_admin_attention`。
- Gate：migration up/down、backfill 分類、constraint 與 concurrent transition repository tests 通過；本輪尚不改 coordinator。

#### L3：原子 terminalization 與 child ticket 收尾

狀態：2026-10-09 已完成 repository/domain foundation，尚未接入 coordinator 或 HTTP API。Plan row lock、child ownership join、conditional ticket updates、Plan／Stage terminal transition 與 system audit 均在同一 transaction；回傳的 post-commit transition result 由 L4／L5 caller 用於 best-effort Lark／SSE 同步。

- 新增 Change Plan repository service，在同一 Meta DB transaction 內鎖定 Plan，重驗 child 所屬關係，再以 conditional update 處理尚未執行的 child tickets。
- Plan `failed`／`withdrawn` 時：`pending_review -> withdrawn`，`approved | pending_execution -> rejected`；既有 terminal 狀態保留。`executing` 不自動 Stop 也不偽裝撤銷；主動 Withdraw 遇到 executing 必須整筆 409。
- 只處理 `source_change_plan_item_id IS NOT NULL` 且確實屬於目標 Plan 的 tickets。原因寫入 Plan 編號與失敗 Stage，audit actor 為 system；commit 後才 best-effort 更新既有 Lark card 與 SSE，不改收件人邏輯。
- Gate：全部 child 狀態矩陣、所屬關係防護、race／rollback／重試冪等、system audit 與 side-effect failure tests 通過。

#### L4：Coordinator 失敗分類

狀態：2026-10-09 已完成。Coordinator 與 execution precheck 均依 stable error code 分流；不可恢復錯誤使用 L3 原子 terminalization，可恢復或未知錯誤進入 `needs_admin_attention`。交易提交後才 best-effort 同步受影響 child ticket 的 Lark 卡片與 SSE。

- SQL Review／execution precheck 失敗，或 child ticket 進入 `failed | rejected | withdrawn | stopped | interrupted`，將 Plan 終結為 `failed` 並呼叫 L3 收尾。
- 只有可安全重試的平台或環境問題，例如權限撤銷、connection 不可用、workflow 需管理員處理，才進入 `needs_admin_attention`。
- 分類必須來自 stable error code，不解析 error message；未知錯誤 fail closed 為 `needs_admin_attention`，避免把可恢復問題誤宣告成不可恢復。
- Gate：coordinator table-driven tests 覆蓋所有 stable codes、restart 與重複 event，且不改普通 ticket 終態映射。

#### L5：Withdraw、Retry 與 Continuation API

狀態：2026-10-09 已完成。新增 owner-scoped Withdraw、Admin／DBA Retry 與 failed-only Continuation；舊 `/cancel` 保留為 Withdraw 相容 alias。Retry 會先重驗 blocker，Continuation 不修改來源 Plan。

- `POST /{id}/withdraw`：僅 owner 可撤回 `draft | active | needs_admin_attention`；有 executing child 回 409。保留舊 cancel route 的相容策略必須先以 route tests 確認，不直接移除已公開 API。
- `POST /{id}/retry`：僅 Admin／DBA 可對 `needs_admin_attention` 操作；先重驗原 blocker，成功才 conditional transition 回 `active`。
- `GET /{id}/continuation`：只接受 `failed`，排除 completed item，包含失敗 item、自動 withdrawn／rejected items 及後續 Stages，新 Plan 保存 `source_change_plan_id`；原 Plan immutable。
- Gate：owner/admin 邊界、ID disclosure、illegal status、executing conflict、continuation family 與 audit tests 通過。

#### L6：列表與詳情 UI

狀態：2026-10-09 已完成。列表 filter／badge 已改用新 lifecycle statuses；Detail 依 owner 與 Admin／DBA 邊界提供 Withdraw、Retry、Continuation，mutation 409 會保留錯誤並重新載入真實狀態。普通 Tickets 頁未新增 Plan actions。

- badge/filter 只顯示新狀態語意；`needs_admin_attention` 只對 Admin／DBA 顯示 Retry，`failed` 顯示 Create continuation，`withdrawn` 無 continuation。
- active Plan 提供 Withdraw，確認對話明示尚未執行 child tickets 會收尾；409 保留頁面真實狀態並重新 fetch。
- 失敗 Stage 可定位，詳細 error 只在 Stage 內顯示；普通 Tickets 列表與 Detail 仍只保留現有 CP 標記，不加入 Plan actions。
- Gate：routed-page tests 覆蓋狀態、權限、actions、409/stale response 與 continuation；全部 Single Ticket 與其他 routed-page tests 通過。

#### L7：整合、constraint 收緊與文件

狀態：2026-10-09 已完成。本機隔離 MySQL 8 Meta DB fixture 已驗證新 lifecycle 收斂與 099 最終 constraint；Testnet rollout 仍須依操作手冊執行。

- 真實 Meta DB fixture 驗證 execution failure -> Plan failed -> remaining children 收尾、admin retry、withdraw 409、continuation 斷點與 concurrent coordinator。
- 確認無 legacy `blocked | cancelled` rows 後，收緊 DB constraints；同步 API／permission reference、routed-page coverage、PROJECT_STATUS 與操作文件。
- Gate：`go test ./...`、frontend lint/test/build、Change Plan integration fixture 與 `git diff --check` 全過；特別證明普通 DDL／DML／Redis／Query Access 與 SQL Editor special flows 的 response、transition、audit、notification 無變化。

## 測試矩陣

| Layer | 重點 |
|---|---|
| Unit | classification、hash、Stage validation、terminal mapping、stable errors |
| Repository | constraints、owner isolation、conditional claim、idempotency、recovery |
| Handler | auth、permission、DB Scope、request limits、error mapping |
| Integration | Review -> ticket -> workflow -> Stage advance、crash/retry、revocation |
| Frontend | 兩步驟狀態、navigation、多 target input、唯讀 preview、直接 submit、errors、poll cleanup、既有頁面相容 |
| Smoke | 真實 MySQL DDL -> dependent DML、audit 與通知收件人 |

所有測試名稱應表達業務意圖，例如「前置 DDL 未完成時不得執行依賴 DML child ticket」，而不是只驗證函式回傳值。

## Hybrid 最終驗收標準

1. 使用者能一次提交至少兩個 Stage、混合 DDL/DML 的 Change Plan。
2. 提交前完成 real／prospective Review；DROP／RENAME 後引用無效物件等確定錯誤會阻止提交。
3. 提交成功後一次建立所有 child tickets；依賴 DML 可提前審批，但前置 Stage completed 前不得執行。
4. `scan_rows untrusted` 清楚呈現，Stage eligible 時以真實 schema precheck；不通過時標為 `execution_precheck_failed`，且 SQL 不會送到 DB。
5. submitter 權限、connection 或 DB Scope 被撤銷後，既有下游 child ticket 不得通過 execution gate。
6. child ticket 的 workflow snapshot、audit actor、通知收件人與相同輸入直接建單一致；Review 結果沿用既有格式並額外保存 Hybrid confidence／precheck metadata。
7. 任一 upstream terminal failure 都阻止後續 Stage；第一版沒有 skip。
8. DDL/DML/Redis/Query Access 直接建單與 SQL Editor Export/Sensitive Access 的既有回歸測試全部通過。
9. Change Plan API 後端拒絕 Redis、Query Access、SQL Export、Sensitive Query Access。
10. SQL Input、Stage Preview 持續顯示 Beta warning，清單與詳情顯示 Beta 標記。
11. submit／restart／retry 不會為同一 item 建立兩張 ticket；完整 Go、frontend 與 integration gates 通過，文件與實際 routes／權限一致。

## Rollback

- UI 與 routes 可透過單一 feature flag 關閉新 Plan 建立；已 materialize 的普通 ticket 不受影響，仍依既有流程完成。
- 一般關閉只禁止建立／提交新 Plan；既有 active Plan 的 Coordinator 繼續收斂。緊急停用 Coordinator 時，Plan 保持原狀態並在 UI 顯示平台維護訊息，不新增未定義的 `paused` 狀態；恢復後由 idempotent recovery 繼續。
- migration down 只允許在確認不存在 Plan 資料與 ticket link 後執行；正式環境預設採 forward fix。
- C2 application service 抽取若出現回歸，可讓 `POST /api/tickets` 回到原 handler orchestration；不得回退已建立 ticket 資料。

## 不在範圍內

- Redis、Query Access、SQL Export、Sensitive Query Access Change Plan。
- 任意依賴圖、跨 Plan dependency、加入既有 ticket。
- 同 Stage 固定執行順序；需要順序時拆 Stage。
- Plan-level approval、Plan-level executor、批次代替 reviewer 決策。
- 自動執行 child ticket、跳過 failed/rejected ticket、全域 rollback。
- shadow 複製真實資料、注入 optimizer statistics、跨資料庫 transaction、跨 target 原子性。
- 修改已提交 Plan；第一版以取消後建立新 Plan 取代。
- Lark Change Plan summary card；child ticket 維持既有卡片與收件人。

## 第一代歷史工時估算

下表是 C1-C8 原方案的歷史估算，不適用於 H1-H8 Hybrid 遷移；Hybrid 以各 Gate 實際盤點後另行估算。

| Gate | 內容 | 初估 |
|---|---|---:|
| C1-C2 | 相容性測試與 DDL/DML service 抽取 | 1.5-2.0 天 |
| C3-C4 | schema、API foundation、preview/stages | 2.0-2.5 天 |
| C5 | Coordinator、deferred Review、recovery | 2.5-3.5 天 |
| C6 | 兩步驟 UI 與 detail | 2.0-3.0 天 |
| C7-C8 | integration、smoke、文件與完整 gate | 1.5-2.0 天 |
| 合計 | 不含 Testnet 等待時間 | 9.5-13.0 天 |
