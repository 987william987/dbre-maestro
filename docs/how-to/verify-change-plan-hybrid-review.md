# 驗證 Change Plan Hybrid Review

本手冊用於 Change Plan 在 Testnet 的 shadow comparison 與啟用驗收。未保存可追溯結果前，不應在 Production 開啟 Settings › Query Execution 的「啟用變更計畫建立」（platform setting `change_plan_creation_enabled`）。

## 本機整合 Gate

```bash
make test-change-plan-integration
```

測試會啟動彼此隔離的 MySQL 8 Meta DB 與 target DB，並在結束時移除 containers、network 與 volumes。涵蓋 DML-only trusted Review、CREATE／ALTER 後 DML、INSERT SELECT、JOIN、DROP／RENAME 阻擋、多 target workspace 隔離與 cleanup、block 內跨 database 阻擋、shadow 連線池上限 1／2 下的多 block 與多人同時 review（不得卡死），以及 submit transaction rollback／concurrency、permission／scope revoke、Stage barrier 與 execution precheck failure 零 execution。Lifecycle fixture 另驗證 child execution failure 收斂、剩餘 child 收尾、Admin Retry、executing child Withdraw conflict、failure continuation、concurrent coordinator 與最終 DB constraint 不再接受 `blocked/cancelled`。

## Testnet 驗收紀錄

每次驗收保存以下資料：

```text
環境／cluster：
MySQL／Aurora engine version：
application image tag／commit：
change_plan_creation_enabled（Settings）：
操作者：
開始／結束時間（含 timezone）：
Plan／child ticket refs：
Review snapshot／precheck 結果：
Audit／notification／application log reference：
結論與未解問題：
```

## 第一階段：Shadow Comparison

1. 在 Settings 關閉「啟用變更計畫建立」並儲存（立即生效，不需重新部署）。
2. 以 `POST /api/change-plans/preview` 驗證 DML-only、CREATE -> DML、ALTER -> DML、DROP／RENAME 後引用、INSERT SELECT／JOIN 與多 target。此時 Create／Update／draft Submit 必須回傳 `503` 與 `change_plan_creation_disabled`。
3. 對相同未受 Schema 變更影響的 DML，比較 Single Ticket SQL Review 與 Change Plan `real / trusted` 結果；statement status、message 與 scan rows 應一致。
4. 對 prospective DML 確認 `scan_rows=null`、`untrusted` 且 UI 明示執行前會重新 Review。DROP／RENAME 後無效引用必須在提交前阻擋並定位原 SQL block；block 內指定其他 database 的 SQL（例如在 `a` 的 block 寫 `ALTER TABLE b.t`）必須以 `cross_database_dependency_unsupported` 阻擋。
5. 確認 Preview 後 target DB 沒有新表／新欄位，temporary shadow schema 已清除，log 不含 credential 或完整敏感 SQL。

## 第二階段：啟用建立

1. 在 Settings 開啟「啟用變更計畫建立」並儲存（立即生效，不需重新部署）。
2. 提交 trusted、untrusted precheck 通過、提交前 Review 失敗、execution precheck 失敗四組 Plan，保存 Plan、child tickets、Review snapshots、audit 與通知對照；不可恢復錯誤應為 `failed`，未知或可恢復平台問題應為 `needs_admin_attention`。
3. 確認 Submit 一次建立全部 child tickets；重送相同 hash 不重複建單。通知失敗不得回滾已提交交易。
4. 先審批後續 Stage，確認所有 execution 入口仍拒絕越過 current Stage。上游 failed／rejected／stopped／interrupted 後，下游不得執行。
5. 撤銷 submitter／executor permission 或 DB Scope，確認 materialization／execution gate fail closed；precheck failure 時 target SQL 未執行且沒有 execution record。
6. 重啟 application，確認 active Plan 繼續收斂，不重複建立 child ticket。

## 關閉與回退

在 Settings 關閉「啟用變更計畫建立」後，新的 Create／draft Update／draft Submit 必須立即被拒絕；Preview、List、Detail、Withdraw、Retry、既有 active Plan Coordinator 與 child ticket execution gate 必須繼續運作。`/cancel` 只保留為 Withdraw 相容 alias。不得透過 down migration 回退已有 Plan 資料；異常時採 forward fix。

任一 workspace cleanup failure、duplicate child ticket、Stage barrier 繞過、credential 洩漏或 precheck 後仍執行 SQL 都必須停止 rollout。
