# SQL 審查架構：一般工單與 Change Plan 共用規則

本文說明 MySQL SQL 審查為什麼分成「路由、執行環境、規則評估」三層，以及一般工單與 Change Plan 如何共用同一套規則。規則清單見 [SQL 審查規則（MySQL）](../reference/sql-review-rules.md)。

## 一般工單是「只有一個區塊的 Change Plan」

Change Plan 是為了解決 RD 無法一次把工單提好而誕生：自動拆分 DDL 與 DML、跨多個叢集一起提交。它產生的子工單就是普通的 DDL／DML 工單，理應套用完全相同的審查規則。

兩者的差別在每一條語句要在哪個環境執行或 EXPLAIN，以及能不能處理「語句之間的依賴」。一般工單在影子庫執行前，會逐條以目標庫「現在」的表做存在性檢查，因此同一張工單裡 `CREATE TABLE t ...; ALTER TABLE t ADD INDEX ...` 的第二條會報 `table "t" does not exist`——一般工單不支援依賴同一張工單前面新建的表。Change Plan 的 prospective workspace 不做這個檢查，改在影子庫依序實際套用，才能處理依賴：

| | 一般工單 | Change Plan |
|---|---|---|
| 語句來源 | 一個區塊、一個庫 | 多個區塊、多個庫、DDL 與 DML 混合 |
| DDL 在哪裡執行 | 從目標庫複製出來的影子表；每條語句先以目標庫現況做存在性檢查 | 跨區塊累積的影子表（prospective workspace），可處理前面語句新建的表 |
| DML 拿什麼表 EXPLAIN | 目標庫的真實表 | 不依賴本計畫 DDL 的：真實表；依賴本計畫 DDL 的：影子表 |

唯一特殊的情況是「依賴本計畫 DDL 的 DML」，例如：

```
Stage 1（DDL）：CREATE TABLE tb_lite_partner (...)
Stage 2（DML）：INSERT INTO tb_lite_partner ...
```

用目標庫「現在」的表結構審查 Stage 2 會得到「表不存在」，因此 Change Plan 在影子庫依計畫順序套用 DDL，模擬「執行到這一步時」的表結構再審查後續語句。

## 三層架構：規則只寫一份，「在哪裡跑」由呼叫端決定

```
① 路由：決定每條語句在哪個環境跑（純程式邏輯，不含規則）
     一般工單：DDL → 影子表；DML → 真實表
     Change Plan：依現有的依賴分析（analyzeMySQLChangePlanReview）決定；
                  依賴本計畫 DDL 的 DML → 影子表，其他同一般工單

② 執行環境：提供「執行 DDL」與「EXPLAIN DML」的能力
     影子環境：一般工單 = 從目標庫複製；Change Plan = 跨區塊累積的 workspace
               （兩者都是同一種 mysqlShadowSession）
     真實環境：目標庫的唯讀連線

③ 規則評估：只寫一份，兩邊共用
     靜態規則（buildStaticValidationItems）
     DDL 演算法判斷與索引規則（executeMySQLShadowTableDDL）
     DML 的 EXPLAIN 規則（runTicketSQLReviewWithType 的 DML 路徑）
     把多項結果合併成 pass / warn / error 與訊息（mergeReviewOutcome）
```

兩邊只在第 ① 層不同。新增規則時只改第 ③ 層，兩邊自動生效。

### 依賴本計畫 DDL 的 DML：掃描列數規則延到執行前

這類 DML 在預覽時只能對影子表 EXPLAIN，影子表是空的，掃描列數不可信。規則評估照跑，但與掃描列數有關的規則（`high_row_count`、`full_table_scan`）延到執行前：Change Plan 執行前的 gate 會以真實表重新呼叫一般工單的審查函式（同一套規則）。這是時序上的限制，無法在預覽時判斷。

## 用一致性測試防止兩邊再次分歧

同一段 SQL 分別走一般工單審查，以及「只有一個區塊的 Change Plan」預覽審查，兩邊的規則結果（狀態與訊息）必須一致。之後若有人新增規則卻只接到其中一邊，這個測試會失敗。

實作為整合測試 `verifyTicketAndChangePlanReviewParity`（`change_plan_integration_test.go`，以 `make test-change-plan-integration` 在真實 MySQL 執行）：同一組 DDL（COPY、INSTANT、INPLACE 重建、冗餘索引、超寬複合索引、TEXT 前綴、新建表）逐句比對兩邊的狀態與訊息。靜態規則兩邊呼叫同一個 `buildStaticValidationItems`；不依賴本計畫 DDL 的 DML 兩邊都呼叫 `runTicketSQLReviewWithType`，由 `TestChangePlanPreviewRoutesDMLByDependency` 固定路由。

## 真實提交測試（每次修改程式後的固定流程）

單元測試與整合測試只驗證函式，無法確認 API、規則設定、審批與執行串起來的結果。`make test-sql-review-e2e` 對本機執行中的 Maestro 以 API 提交真實 SQL：

```bash
docker compose up -d --build app   # 確保 app 是最新程式碼
MAESTRO_E2E_USER=<能審批與執行的帳號> MAESTRO_E2E_PASSWORD=<密碼> make test-sql-review-e2e
```

腳本（`backend/test/e2e/sql_review/`）每次建立全新的目標 MySQL（container `maestro-sql-review-e2e-target`，port 13330）並灌入 `fixture.sql`，在 Maestro 登記（或沿用）連線「sql-review-e2e target」，把相關審查規則固定為腳本內的基線，結束時還原原設定。建立的工單與 Change Plan 標題以 `[sql-review-e2e]` 開頭，會留在本機資料庫。

| 組別 | 驗證內容 |
|---|---|
| A | 一般 DDL 工單：靜態規則、演算法判斷（INSTANT／INPLACE／COPY）、索引規則、重建門檻、一般工單不支援語句間依賴 |
| B | 一般 DML 工單：WHERE、`full_table_scan`（含 `type=index`）、`high_row_count` |
| C | 同一段 SQL 送一般工單與 Change Plan 預覽，結果一致；依賴本計畫 DDL 的 DML 延後掃描列數規則 |
| D | 建單保存審查結果、error 拒絕建單；Change Plan 全流程：執行前 gate 保留 warning 並完成、gate 出現 error 時擋下執行 |
| E | 規則結果都帶代碼，且 en、zh-TW、zh-CN 三份前端翻譯檔都有對應翻譯（審查訊息多語系） |

新增或調整審查規則時，在對應組別補案例；案例期望值以「規則基線」為準，不受本機規則頁設定影響。

## 改造前的落差與調整步驟（2026-11-07 已完成）

改造前 Change Plan 的 prospective review 只負責模擬執行順序，後來加到一般工單審查流程的規則沒有同步接進來：

| 語句類型 | 一般工單 | Change Plan（改造前） |
|---|---|---|
| 靜態規則 | ✅ | ✅（同一個函式） |
| DDL 演算法判斷（`ddl_table_rebuild`） | ✅ | ❌ 影子庫只執行 DDL，沒有判斷演算法 |
| DDL 的 4 條索引規則 | ✅ | ❌ 同上 |
| DML 不依賴本計畫 DDL：EXPLAIN 規則 | ✅ | ⚠️ 有跑，但只保留 error，warning 被丟掉 |
| DML 依賴本計畫 DDL | — | 預覽時無法估算掃描列數，執行前以真實表重審（只看 error） |

子工單的審查結果直接沿用 Change Plan 預覽的結果，所以預覽漏掉的檢查，子工單上也看不到。

調整分四步，每一步都可單獨驗證：

1. **DDL 共用**：Change Plan workspace 套用 DDL 時改呼叫 `executeMySQLShadowTableDDL`，演算法判斷與索引規則生效。
2. **結果合併共用**：抽出把一條語句所有檢查結果合併成 pass / warn / error 的函式，兩邊共用，Change Plan 不再只保留 error。
3. **DML 共用**：不依賴本計畫 DDL 的 DML 走一般工單的完整審查並保留全部結果；依賴本計畫 DDL 的 DML 標記掃描列數規則延到執行前。實作時確認 DML 的 EXPLAIN 規則只有 `full_table_scan` 與 `high_row_count`，兩者都依賴掃描列數，對空的影子表沒有意義；而不依賴本計畫 DDL 的 DML 本來就呼叫一般工單的 `runTicketSQLReviewWithType`。因此不另外抽出「傳入 EXPLAIN 執行者」的函式（沒有任何規則會用到影子表的 EXPLAIN），改以路由測試（`TestChangePlanPreviewRoutesDMLByDependency`）固定行為。
4. **一致性測試**，以及執行前 gate 保留 warning：gate 以真實表重審的結果（含 warning）取代子工單的審查結果，執行者在工單詳情可見；只有 error 會擋住執行。

改造後：

| 語句類型 | 一般工單 | Change Plan |
|---|---|---|
| 靜態規則 | ✅ | ✅（同一個函式） |
| DDL 演算法判斷與索引規則 | ✅ | ✅（同一個 `executeMySQLShadowTableDDL`） |
| DML 不依賴本計畫 DDL | ✅ | ✅（同一個 `runTicketSQLReviewWithType`，保留全部結果） |
| DML 依賴本計畫 DDL | — | 預覽時以影子表檢查語法與欄位；掃描列數規則延到執行前以真實表重審，結果（含 warning）寫入子工單審查結果 |

Change Plan 預覽頁的審查訊息也與一般工單一致：通過的語句同樣顯示執行方式附註，「掃描列數不可信」提示附加在原有訊息之後，不再取代。

已知待清理：`ticket.go` 與 `ticket_create_application.go` 仍各有一份 review item 轉換程式，應改用 `ticketReviewResultsFromItems`。
