"""SQL 審查真實提交測試：對執行中的 Maestro（本機 docker compose）以 API 提交真實 SQL，
確認一般工單與 Change Plan 套用同一套審查規則，並走完建單、審批、執行前 gate、執行流程。

由 run.sh 啟動：run.sh 會先建立全新的目標 MySQL 並灌入 fixture.sql。
測試開始時把 MySQL 審查規則固定為 RULE_BASELINE，結束時還原成原本設定，
所以本機規則頁的調整不會影響結果，也不會被測試改掉。

只用標準函式庫。環境變數：
  MAESTRO_API_URL        預設 http://localhost:8080/api
  MAESTRO_E2E_USER       登入帳號（需能審批與執行目標連線的工單，例如 admin）
  MAESTRO_E2E_PASSWORD   登入密碼
  E2E_TARGET_HOST        Maestro app 連目標庫用的 host，預設 host.docker.internal
  E2E_TARGET_PORT        目標庫 port，預設 13330
  E2E_TARGET_PASSWORD    目標庫 root 密碼，預設 e2e_root
  E2E_CONNECTION_NAME    平台上的測試連線名稱，預設 sql-review-e2e target（原連線被刪除後需換名稱）
  E2E_GROUPS             要跑的組別，預設 A,B,C,D,F,P,U,M（M：分區策略，平台自己建立接下來的分區；U：平台用不了的連線，各入口要分出「連不上」與「帳號被拒」；P：PostgreSQL 常用 DDL／DML 的審查與實際執行；F：管理模式終止語句、DBA 群組不可刪等平台行為）
"""

import datetime
import json
import os
import re
import socket
import subprocess
import sys
import time
import urllib.error
import urllib.request

BASE = os.environ.get("MAESTRO_API_URL", "http://localhost:8080/api").rstrip("/")
DB = "e2e_app"
# 平台的連線名稱不可與已刪除的連線重複；連線被刪除後，用 E2E_CONNECTION_NAME 指定新名稱。
CONNECTION_NAME = os.environ.get("E2E_CONNECTION_NAME", "sql-review-e2e target")
TITLE = "[sql-review-e2e]"

# 測試依賴的規則設定。除 high_row_count 門檻外與 migration 預設一致：fixture 只有 2 萬列，
# 走索引的範圍條件（user_id BETWEEN 1 AND 5，約 200 列）要超過門檻才能驗證 warning，
# 範圍再大 optimizer 會放棄索引改掃全表（見 B7）。只有 D5 會在流程中暫時把 high_row_count 改成 error。
RULE_BASELINE = {
    "alter_add_not_null_without_default": ("warning", None),
    "ddl_no_comment": ("warning", None),
    "ddl_table_rebuild": ("warning", 5000000),
    "dml_no_where": ("error", None),
    "full_table_scan": ("error", None),
    "high_row_count": ("warning", 100),
    "max_composite_index_columns": ("warning", 5),
    "max_index_count": ("warning", 6),
    "max_text_index_prefix_length": ("warning", 20),
    "prohibit_column_charset": ("warning", None),
    "prohibit_ddl_algorithm_lock": ("error", None),
    "prohibit_redundant_index": ("warning", None),
    "prohibit_utf8mb3": ("error", None),
    "require_bigint_unsigned_primary_key": ("warning", None),
    "require_column_not_null": ("warning", None),
    "require_primary_key": ("error", None),
    "require_standard_columns": ("warning", None),
}

# PostgreSQL 規則與 MySQL 分開設定（engine=postgresql）。
PG_RULE_BASELINE = {
    "dml_no_where": ("error", None),
    "pg_blocking_ddl": ("warning", None),
}

COMPLIANT = (
    "CREATE TABLE t_ok (`id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT COMMENT 'pk', `v` INT NOT NULL DEFAULT 0 COMMENT 'v', "
    "`db_created_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) COMMENT 'c', "
    "`db_updated_at` DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3) COMMENT 'u', "
    "`is_deleted` TINYINT NOT NULL DEFAULT 0 COMMENT 'd', PRIMARY KEY (`id`), KEY `idx_v` (`v`)) "
    "ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='ok'"
)
PARTNER = (
    "CREATE TABLE IF NOT EXISTS `tb_lite_partner` (`id` BIGINT NOT NULL AUTO_INCREMENT COMMENT 'id', "
    "`name` VARCHAR(64) NOT NULL COMMENT 'name', `invite_code` VARCHAR(64) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL COMMENT 'code', "
    "`creator` BIGINT DEFAULT NULL COMMENT 'creator', PRIMARY KEY (`id`), UNIQUE KEY `uk_lite_partner_name` (`name`)) "
    "ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci COMMENT='partner'"
)

token = None
connection_id = None
results = []
seen_issues = []  # 所有審查 API 回傳的 issues，最後檢查代碼與前端翻譯


def call_as(as_token, method, path, body=None, headers=None):
    """Like call(), but as another user (or anonymously with None) instead of the suite's login."""
    global token
    saved, token = token, as_token
    try:
        return call(method, path, body, headers=headers)
    finally:
        token = saved


def call(method, path, body=None, timeout=180, headers=None):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(BASE + path, data=data, method=method, headers={"Content-Type": "application/json", **(headers or {})})
    if token:
        req.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            raw = resp.read().decode()
            return resp.status, (json.loads(raw) if raw else None)
    except (TimeoutError, socket.timeout):
        return 0, "client gave up"
    except urllib.error.HTTPError as e:
        raw = e.read().decode()
        try:
            return e.code, json.loads(raw)
        except ValueError:
            return e.code, raw


def must(status, body, what):
    if status >= 300:
        raise RuntimeError(f"{what} failed: HTTP {status} {json.dumps(body, ensure_ascii=False)[:400]}")
    return body


def login():
    global token
    user, password = os.environ.get("MAESTRO_E2E_USER"), os.environ.get("MAESTRO_E2E_PASSWORD")
    if not user or not password:
        sys.exit("MAESTRO_E2E_USER and MAESTRO_E2E_PASSWORD are required")
    body = must(*call("POST", "/auth/login", {"username": user, "password": password}), "login")
    token = body.get("access_token") or body.get("token")


def ensure_connection():
    """Reuse the e2e connection across runs; run.sh recreates the target with the same host/port/password."""
    global connection_id
    body = must(*call("GET", "/db-connections"), "list connections")
    for conn in body.get("connections", []):
        if conn["name"] == CONNECTION_NAME:
            connection_id = conn["id"]
            return
    body = must(*call("POST", "/db-connections", {
        "name": CONNECTION_NAME, "db_type": "mysql",
        "host": os.environ.get("E2E_TARGET_HOST", "host.docker.internal"),
        "port": int(os.environ.get("E2E_TARGET_PORT", "13330")),
        "username": "root", "password": os.environ.get("E2E_TARGET_PASSWORD", "e2e_root"),
        "ssl_mode": "disable", "database_name": DB,
    }), "create connection")
    connection_id = body["id"]


def set_rule(name, severity, threshold=None, enabled=True, engine="mysql"):
    payload = {"severity": severity, "enabled": enabled}
    if threshold is not None:
        payload["threshold"] = threshold
    must(*call("PATCH", f"/sql-review-rules/{name}?engine={engine}", payload), f"update {engine} rule {name}")


def pin_rules():
    original = {}
    for engine, baseline in (("mysql", RULE_BASELINE), ("postgresql", PG_RULE_BASELINE)):
        rules = {r["rule_name"]: r for r in must(*call("GET", f"/sql-review-rules?engine={engine}"), f"list {engine} rules")["rules"]}
        for name, (severity, threshold) in baseline.items():
            original[(engine, name)] = rules[name]
            set_rule(name, severity, threshold, engine=engine)
    return original


def restore_rules(original):
    for (engine, name), rule in original.items():
        set_rule(name, rule["severity"], rule.get("threshold"), rule["enabled"], engine=engine)


# ---------- 審查 API ----------

def ticket_review(ticket_type, sql):
    s, b = call("POST", "/tickets/review", {"sql_content": sql, "ticket_type": ticket_type, "db_connection_id": connection_id, "database_name": DB})
    if s != 200:
        return f"http_{s}", json.dumps(b, ensure_ascii=False)[:300]
    rank = {"error": 2, "warn": 1}
    seen_issues.extend(i for r in b.get("results", []) for i in r.get("issues") or [])
    statuses = [r.get("status") for r in b.get("results", [])]
    status = max(statuses, key=lambda x: rank.get(x, 0), default="pass")
    return (status if status in rank else "pass"), "\n".join(r.get("message") or "" for r in b.get("results", []))


def plan_preview(sql, title="preview"):
    s, b = call("POST", "/change-plans/preview", {"title": f"{TITLE} {title}", "default_db_connection_id": connection_id, "default_database_name": DB, "sql_content": sql})
    if s != 200:
        return f"http_{s}", json.dumps(b, ensure_ascii=False)[:400], [], b
    statements = [st for stage in b["stages"] for item in stage["items"] for st in item["statements"]]
    seen_issues.extend(i for st in statements for i in st.get("issues") or [])
    return b["full_review_status"], "\n".join(st.get("message") or "" for st in statements), statements, b


def table_stats_problems(tables, message):
    """e2e 連線沒有 metadata 快照：表格列數／大小要用規則讀到的估計值，不能空白；訊息不再重複列數。"""
    table = next((t for t in tables or [] if t.get("table_name") == "t_order"), None)
    if not table or table.get("row_count") is None or table.get("data_size_bytes") is None:
        return [f"table stats missing: {tables}"]
    if "約" in (message or ""):
        return [f"message repeats the row count: {message}"]
    return []


def lines(text):
    return [line for line in text.split("\n") if line.strip()]


def check(case, problems, detail=""):
    results.append((case, not problems, "; ".join(problems)))
    if problems and detail:
        print(f"\n--- {case} detail ---\n{detail}\n")


def expect(case, status, text, want_status=None, has=(), lacks=()):
    problems = []
    if want_status and status != want_status:
        problems.append(f"status={status} want {want_status}")
    problems += [f"missing: {h}" for h in has if h not in text]
    problems += [f"unexpected: {l}" for l in lacks if l in text]
    check(case, problems, text)


# ---------- A：一般 DDL 工單審查 ----------

def group_a():
    alter = "ALTER TABLE t_order "
    expect("A1 合規建表", *ticket_review("ddl", COMPLIANT), "pass")
    expect("A2 tb_lite_partner 類建表（靜態規則）", *ticket_review("ddl", PARTNER), "warn",
           ["建議加上欄位", "主鍵欄位 id 不是 BIGINT UNSIGNED", "欄位 creator 未宣告 NOT NULL", "欄位 invite_code 在欄位層級指定"])
    utf8 = COMPLIANT.replace("t_ok", "t_utf8").replace("utf8mb4 COLLATE=utf8mb4_0900_ai_ci", "utf8")
    expect("A3 utf8mb3 建表", *ticket_review("ddl", utf8), "error", ["使用 utf8"])
    expect("A4 ADD COLUMN → INSTANT", *ticket_review("ddl", alter + "ADD COLUMN c1 INT NOT NULL DEFAULT 0 COMMENT 'c1'"), "pass", ["執行方式：INSTANT"])
    expect("A5 INT→BIGINT → COPY", *ticket_review("ddl", alter + "MODIFY amount BIGINT NOT NULL DEFAULT 0 COMMENT 'amount'"), "warn",
           ["原生預計執行方式：COPY", "gh-ost"], ["可能遺失或改變現有資料", "安全放寬"])
    modify_name = alter + "MODIFY name VARCHAR(50) NOT NULL DEFAULT '' COMMENT 'name'"
    expect("A6 NULL→NOT NULL → INPLACE 重建（未超門檻）", *ticket_review("ddl", modify_name), "warn",
           ["INPLACE", "重建整張表", "欄位變更可能遺失或改變現有資料：name"], ["gh-ost", "無法判斷", "約", "安全放寬"])
    expect("A6b 不改欄位定義的 ALTER 不產生欄位變更判定", *ticket_review("ddl", alter + "ADD INDEX idx_amount (amount)"), None,
           ["不重建表"], ["欄位變更"])
    # 工單不接受 CREATE INDEX／DROP INDEX；拒絕時要告訴提交者怎麼改寫，而不是只說不支援。
    expect("A6c CREATE INDEX 被拒絕並提示改寫成 ALTER TABLE ... ADD INDEX", *ticket_review("ddl", "CREATE INDEX idx_amount ON t_order (amount)"), None,
           ["CREATE INDEX is not supported in tickets", "ALTER TABLE t_order ADD INDEX idx_amount"])
    expect("A6d DROP INDEX 被拒絕並提示改寫成 ALTER TABLE ... DROP INDEX", *ticket_review("ddl", "DROP INDEX idx_user ON t_order"), None,
           ["ALTER TABLE t_order DROP INDEX idx_user"])
    expect("A7 冗餘索引", *ticket_review("ddl", alter + "ADD INDEX idx_a (a)"), "warn", ["不重建表", "idx_a (a) 與 idx_ab (a, b) 重複或冗餘"])
    expect("A8 自帶 ALGORITHM/LOCK", *ticket_review("ddl", alter + "ADD COLUMN c2 INT NOT NULL DEFAULT 0 COMMENT 'c2', ALGORITHM=INPLACE, LOCK=NONE"), "error",
           ["ALGORITHM / LOCK", "執行方式：INSTANT"])
    expect("A9 NOT NULL 無 DEFAULT", *ticket_review("ddl", alter + "ADD COLUMN c3 INT NOT NULL COMMENT 'c3'"), "warn", ["NOT NULL 但沒有 DEFAULT"])
    expect("A10 TEXT 前綴 30", *ticket_review("ddl", alter + "ADD INDEX idx_body (body(30))"), "warn", ["長度 30 的前綴索引"])
    dep = COMPLIANT.replace("t_ok", "t_dep") + "; ALTER TABLE t_dep ADD INDEX idx_v2 (v)"
    expect("A11 同工單建表後改表（一般工單不支援依賴）", *ticket_review("ddl", dep), "error", ['table "t_dep" does not exist'])
    set_rule("ddl_table_rebuild", "warning", 10000)
    try:
        expect("A12 重建門檻 1 萬：INPLACE 建議 gh-ost", *ticket_review("ddl", modify_name), "warn", ["超過 10000 列門檻", "gh-ost"])
    finally:
        set_rule("ddl_table_rebuild", *RULE_BASELINE["ddl_table_rebuild"])


# ---------- B：一般 DML 工單審查 ----------

def group_b():
    now_space = "INSERT INTO t_small (v) VALUES (1);\nINSERT INTO t_order (user_id, db_created_at)\nVALUES (1, NOW ());"
    expect("B8 語法錯誤指出編輯器行號與原因（NOW 後多了空格）", *ticket_review("dml", now_space), "error",
           ["Line 3, column 16 (statement 2)", 'Remove the space between NOW and "("'])
    expect("B1 UPDATE 無 WHERE", *ticket_review("dml", "UPDATE t_order SET amount = 1"), "error", ["WHERE"])
    expect("B2 全表掃描 + 掃描列數超門檻", *ticket_review("dml", "UPDATE t_order SET amount = 1 WHERE amount > 0"), "error",
           ["full table scan", "exceeds threshold"])
    expect("B3 走索引但掃描列數超門檻（只 warn）", *ticket_review("dml", "UPDATE t_order SET amount = 1 WHERE user_id BETWEEN 1 AND 5"), "warn",
           ["exceeds threshold"], ["full table scan"])
    expect("B4 主鍵單筆", *ticket_review("dml", "UPDATE t_order SET amount = 1 WHERE id = 5"), "pass")
    expect("B5 INSERT", *ticket_review("dml", "INSERT INTO t_small (v) VALUES (9)"), "pass")
    expect("B6 小表全表掃描（type=index）", *ticket_review("dml", "UPDATE t_small SET v = 1 WHERE v > 0"), "error",
           ["full table scan"], ["exceeds threshold"])
    expect("B7 低選擇性範圍條件：optimizer 放棄索引改掃全表", *ticket_review("dml", "UPDATE t_order SET amount = 1 WHERE user_id > 10"), "error",
           ["full table scan (type=index"])


# ---------- C：Change Plan 預覽與一般工單一致 ----------

def group_c():
    copy_ddl = "ALTER TABLE t_order MODIFY amount BIGINT NOT NULL DEFAULT 0 COMMENT 'amount'"
    _, ticket_text = ticket_review("ddl", copy_ddl)
    st, tx, _, _ = plan_preview(copy_ddl)
    expect("C1 同一 DDL：訊息與一般工單一致", st, tx, "passed", lines(ticket_text))

    _, ticket_text = ticket_review("ddl", PARTNER)
    st, tx, _, _ = plan_preview(PARTNER)
    expect("C2 靜態規則：與一般工單一致", st, tx, "passed", lines(ticket_text))

    st, tx, sts, _ = plan_preview(copy_ddl + "; UPDATE t_order SET amount = 1 WHERE amount > 0")
    dml = next(s for s in sts if s["kind"] == "update")
    expect("C3 依賴本次 DDL 的 DML：掃描列數規則延到執行前", st, tx + f"\nconfidence={dml.get('scan_rows_confidence')}", "passed",
           ["原生預計執行方式：COPY", "confidence=untrusted"], ["full table scan", "exceeds threshold"])

    independent = "UPDATE t_order SET amount = 1 WHERE user_id BETWEEN 1 AND 5"
    st, tx, sts, _ = plan_preview("ALTER TABLE t_small ADD COLUMN w INT NOT NULL DEFAULT 0 COMMENT 'w'; " + independent)
    dml = next(s for s in sts if s["kind"] == "update")
    _, ticket_text = ticket_review("dml", independent)
    expect("C4 不依賴 DDL 的 DML：走一般審查並保留 warning", st,
           tx + f"\nconfidence={dml.get('scan_rows_confidence')}\nstatus={dml['status']}", "passed",
           lines(ticket_text) + ["confidence=trusted", "status=warn"])

    new_table = COMPLIANT.replace("t_ok", "t_new") + "; INSERT INTO t_new (v) VALUES (1); ALTER TABLE t_new ADD INDEX idx_v3 (v)"
    st, tx, _, _ = plan_preview(new_table)
    expect("C5 本次新建表：INSERT 延後、ALTER 視為 0 列（不建議 gh-ost）", st, tx, "passed", [], ["無法取得表列數", "does not exist", "gh-ost"])

    rebuild = "ALTER TABLE t_order MODIFY name VARCHAR(50) NOT NULL DEFAULT '' COMMENT 'name'"
    _, _, sts, _ = plan_preview(rebuild)
    check("C8 沒有快照：預覽仍顯示列數／大小", table_stats_problems(sts[0].get("tables"), sts[0].get("message")) if sts else ["preview failed"])

    st, tx, _, _ = plan_preview("INSERT INTO t_small (v) VALUES (1);\nINSERT INTO t_order (user_id, db_created_at)\nVALUES (1, NOW ());")
    expect("C9 Change Plan 語法錯誤指出區塊編輯器行號與原因", st, tx, "http_422", ["Line 3, column 16 (statement 2)", 'Remove the space between NOW and \\"(\\"'])

    st, tx, _, _ = plan_preview("UPDATE t_order SET amount = 1")
    expect("C6 DML 無 WHERE", st, tx, "failed", ["WHERE"])

    full_scan = "UPDATE t_order SET amount = 1 WHERE amount > 0"
    _, ticket_text = ticket_review("dml", full_scan)
    st, tx, _, _ = plan_preview(full_scan)
    expect("C7 不依賴 DDL 的 DML：error 與 warning 都保留", st, tx, "failed", lines(ticket_text))


# ---------- D：建單、審批、執行前 gate、執行 ----------

def ticket_detail(ticket_id):
    return must(*call("GET", f"/tickets/{ticket_id}/"), f"ticket {ticket_id}")


def ticket_status(ticket_id):
    d = ticket_detail(ticket_id)
    return d.get("ticket", d).get("status")


def wait_for(predicate, seconds=120):
    deadline = time.time() + seconds
    while time.time() < deadline:
        value = predicate()
        if value:
            return value
        time.sleep(2)
    return None


def approve_and_execute(ticket_id):
    must(*call("POST", f"/tickets/{ticket_id}/approve", {"comment": "sql-review-e2e"}), f"approve {ticket_id}")
    return call("POST", f"/tickets/{ticket_id}/execute", {"comment": "sql-review-e2e"})


def create_plan(sql, title):
    st, tx, sts, preview = plan_preview(sql, title)
    if st not in ("passed", "deferred"):
        raise RuntimeError(f"{title}: preview {st}: {tx}")
    created = must(*call("POST", "/change-plans/", {"title": f"{TITLE} {title}", "preview_hash": preview["preview_hash"], "stages": preview["stages"]}), f"{title}: create plan")
    plan_id = created["id"]
    plan = must(*call("GET", f"/change-plans/{plan_id}"), "get plan")
    must(*call("POST", f"/change-plans/{plan_id}/submit", {"preview_hash": plan["preview_hash"]}), f"{title}: submit plan")
    plan = must(*call("GET", f"/change-plans/{plan_id}"), "get plan")
    return plan_id, sts, str(plan["stages"][0]["items"][0]["ticket_id"]), str(plan["stages"][1]["items"][0]["ticket_id"])


def run_ddl_stage(plan_id, ddl_ticket):
    approve_and_execute(ddl_ticket)
    done = wait_for(lambda: ticket_status(ddl_ticket) in ("completed", "failed") and ticket_status(ddl_ticket))
    active = wait_for(lambda: must(*call("GET", f"/change-plans/{plan_id}"), "get plan")["stages"][1]["status"] == "active")
    return done, bool(active)


def create_ticket(title, ticket_type, sql):
    return call("POST", "/tickets/", {"title": f"{TITLE} {title}", "ticket_type": ticket_type, "db_connection_id": connection_id, "database_name": DB, "sql_content": sql})


def target_tables(pattern):
    """目標庫中名稱符合 LIKE pattern 的表（直接查 e2e 目標容器，不經過平台）。"""
    container = os.environ.get("E2E_TARGET_CONTAINER", "maestro-sql-review-e2e-target")
    password = os.environ.get("E2E_TARGET_PASSWORD", "e2e_root")
    sql = f"SELECT TABLE_NAME FROM information_schema.TABLES WHERE TABLE_SCHEMA = '{DB}' AND TABLE_NAME LIKE '{pattern}'"
    out = subprocess.run(["docker", "exec", container, "mysql", "-uroot", f"-p{password}", "-N", "-e", sql],
                         capture_output=True, text=True, timeout=30)
    return [line for line in out.stdout.split() if line]


def target_table_definition_reads():
    """目標 MySQL 啟動以來執行過幾次 SHOW CREATE TABLE（平台每複製一次表結構到影子庫就會讀）。"""
    container = os.environ.get("E2E_TARGET_CONTAINER", "maestro-sql-review-e2e-target")
    password = os.environ.get("E2E_TARGET_PASSWORD", "e2e_root")
    out = subprocess.run(["docker", "exec", container, "mysql", "-uroot", f"-p{password}", "-N", "-e", "SHOW GLOBAL STATUS LIKE 'Com_show_create_table'"],
                         capture_output=True, text=True, timeout=30)
    return int(out.stdout.split()[-1])


def persisted_review(ticket_id):
    return ticket_detail(ticket_id).get("review_results") or []


def group_d():
    s, b = create_ticket("D1 DDL warn", "ddl", "ALTER TABLE t_order MODIFY name VARCHAR(50) NOT NULL DEFAULT '' COMMENT 'name'")
    reviews = persisted_review(b["ticket_no"]) if s < 300 else []
    statuses = [r["status"] for r in reviews]
    check("D1 DDL 工單含 warning 可建立並保存審查結果", [] if s < 300 and "warn" in statuses else [f"HTTP {s} statuses={statuses}"], json.dumps(b, ensure_ascii=False)[:400])
    tables = next((r.get("tables") for r in reviews if r.get("tables")), None)
    message = "\n".join(r.get("message") or "" for r in reviews)
    check("D1b 沒有快照：工單仍顯示列數／大小", table_stats_problems(tables, message), message)
    if s < 300:
        # 工單一進入待執行就要有執行計畫：小表的 NULL→NOT NULL 屬於可能改變資料的欄位變更，
        # 建議 Native（嚴格模式下資料有問題會報錯），且要人確認，不可交給 gh-ost／pt-osc。
        _, detail = call("GET", f"/tickets/{b['ticket_no']}")
        status = (detail.get("ticket") or {}).get("status")
        if status == "pending_review":
            call("POST", f"/tickets/{b['ticket_no']}/approve", {"comment": "e2e"})
            _, detail = call("GET", f"/tickets/{b['ticket_no']}")
            status = (detail.get("ticket") or {}).get("status")
        ps, plan = call("GET", f"/tickets/{b['ticket_no']}/execution-plan")
        items = plan.get("items") if ps == 200 else None
        if status != "pending_execution":
            check("D1c 待執行工單產生執行計畫：欄位縮小的小表建議 Native 且需確認", [f"ticket status={status}; the e2e user must be able to approve its own ticket"])
        else:
            want = {"mode": "native", "status": "needs_confirm", "category": 4}
            got = {k: (items[0].get(k) if items else None) for k in want}
            reason = ((items[0].get("reasons") or {}).get("reason") if items else None)
            problems = [] if items and len(items) == 1 and got == want and reason == "narrowing_change" else [f"HTTP {ps} items={items}"]
            check("D1c 待執行工單產生執行計畫：欄位縮小的小表建議 Native 且需確認", problems)
            if not problems:
                item, base = items[0], f"/tickets/{b['ticket_no']}/execution-plan"
                # 逐句執行不能繞過計畫：等待確認的語句要先確認才能執行。
                rs, rb = call("POST", f"/tickets/{b['ticket_no']}/executions/{item['execution_id']}/execute")
                still = (call("GET", base)[1].get("items") or [{}])[0]
                check("D1c2 需確認的語句不能直接逐句執行，並說明要先確認計畫",
                      [] if rs == 422 and rb.get("code") == "plan_item_not_confirmed" and "Confirm plan" in rb.get("error", "") and ticket_status(b["ticket_no"]) == "pending_execution" and still.get("status") == "needs_confirm" else [f"HTTP {rs} {rb}"])
                es, eb = call("POST", f"/tickets/{b['ticket_no']}/execute", {"comment": "e2e"})
                check("D1j 計畫未確認時整單執行被擋下，並指出哪一句與下一步",
                      [] if es == 422 and eb.get("code") == "plan_not_confirmed" and "#1" in eb.get("error", "") and "Confirm plan" in eb.get("error", "") else [f"HTTP {es} {eb}"])
                # 過期的 version 不可覆蓋別人剛改的計畫。
                stale, stale_body = call("PUT", f"{base}/items/{item['execution_id']}", {"mode": "native", "version": item["version"] + 5})
                check("D1d 修改計畫帶過期 version 被拒絕，並說明原因與下一步",
                      [] if stale == 409 and stale_body.get("code") == "stale_version" and "Reload the plan" in stale_body.get("error", "") else [f"HTTP {stale} {stale_body}"])
                # 確認後才能整單執行；人工確認要記下確認人。
                cs, confirmed = call("POST", f"{base}/confirm", {})
                first = (confirmed.get("items") or [{}])[0] if cs == 200 else {}
                check("D1e 確認計畫：Native 項目立即確認並記錄確認人",
                      [] if first.get("status") == "confirmed" and first.get("confirmed_by") else [f"HTTP {cs} item={first}"])
                # 執行者自己選好方式並儲存，就是確認：原生立即可執行，不需要再按一次確認計畫。
                us, changed = call("PUT", f"{base}/items/{item['execution_id']}", {"mode": "native", "version": first.get("version")})
                again = (changed.get("items") or [{}])[0] if us == 200 else {}
                check("D1f 人工選擇原生並儲存後即為已確認，並標記為人工修改與確認人",
                      [] if again.get("status") == "confirmed" and again.get("source") == "manual" and again.get("confirmed_by") else [f"HTTP {us} item={again}"])
                bad, bad_body = call("PUT", f"{base}/items/{item['execution_id']}", {"mode": "inplace", "version": again.get("version")})
                check("D1g 不認得的執行方式被拒絕，並列出可用的方式",
                      [] if bad == 422 and bad_body.get("code") == "invalid_mode" and "native, gh-ost or pt-osc" in bad_body.get("error", "") else [f"HTTP {bad} {bad_body}"])
                # 選外部工具並儲存就是確認：不在這時跑 Dry-run，因為前面的語句可能還沒執行（例如在同一張單新加的欄位上建索引），
                # Dry-run 要等輪到這一句時才跑。平台也不會自己把 gh-ost 換成 pt-osc。
                for label, mode in (("D1h", "pt-osc"), ("D1i", "gh-ost")):
                    current = (call("GET", base)[1].get("items") or [{}])[0]
                    ss, saved = call("PUT", f"{base}/items/{item['execution_id']}", {"mode": mode, "version": current.get("version")})
                    if ss == 422:
                        check(f"{label} 選 {mode}（本機 Settings 未啟用，略過）", [])
                        continue
                    chosen = (saved.get("items") or [{}])[0] if ss == 200 else {}
                    check(f"{label} 選 {mode} 並儲存後立即為已確認，不在儲存時跑 Dry-run，也不換成其他工具",
                          [] if chosen.get("status") == "confirmed" and chosen.get("mode") == mode and chosen.get("confirmed_by") and not chosen.get("dry_run_at") else [f"HTTP {ss} item={json.dumps(chosen, ensure_ascii=False)[:600]}"])
                # 目標庫的 sql_mode 是空的（與 prod／testnet 相同）：原生 ALTER 要以嚴格模式執行，
                # name 欄有 NULL 時 NULL→NOT NULL 必須報錯失敗、資料不動，而不是默默把 NULL 改成空字串。
                current = (call("GET", base)[1].get("items") or [{}])[0]
                call("PUT", f"{base}/items/{item['execution_id']}", {"mode": "native", "version": current.get("version")})
                call("POST", f"/tickets/{b['ticket_no']}/execute", {"comment": "e2e"})
                ended = wait_for(lambda: (lambda st: st if st in ("completed", "failed", "stopped") else None)(ticket_status(b["ticket_no"])), 120)
                rows = ticket_detail(b["ticket_no"]).get("executions") or [{}]
                error_text = rows[0].get("error_msg") or ""
                check("D1k 原生 ALTER 以嚴格模式執行：資料無法轉換時報錯失敗，不默默改資料",
                      [] if ended == "failed" and ("NULL" in error_text or "truncated" in error_text.lower()) else [f"ticket={ended} error={error_text}"])

    s, b = create_ticket("D2 DML error", "dml", "UPDATE t_order SET amount = 1")
    check("D2 DML 工單含 error 被拒絕", [] if s >= 400 else [f"HTTP {s}, want rejection"], json.dumps(b, ensure_ascii=False)[:400])

    s, b = create_ticket("D3 DML warn", "dml", "UPDATE t_order SET amount = 1 WHERE user_id BETWEEN 1 AND 5")
    statuses = [r["status"] for r in persisted_review(b["ticket_no"])] if s < 300 else []
    check("D3 DML 工單含 warning 可建立並保存審查結果", [] if s < 300 and "warn" in statuses else [f"HTTP {s} statuses={statuses}"], json.dumps(b, ensure_ascii=False)[:400])

    # D4：依賴本次 DDL 的 DML 在執行前 gate 以真實表重審，warning 寫入子工單但不擋執行。
    plan_id, sts, ddl, dml = create_plan("ALTER TABLE t_order ADD INDEX idx_amount (amount); UPDATE t_order SET a = 1 WHERE user_id BETWEEN 1 AND 5", "D4 gate warning")
    problems = []
    if next(s for s in sts if s["kind"] == "update").get("scan_rows_confidence") != "untrusted":
        problems.append("DML should be untrusted in preview")
    ddl_done, active = run_ddl_stage(plan_id, ddl)
    if ddl_done != "completed" or not active:
        problems.append(f"DDL child={ddl_done} stage2 active={active}")
    s, b = approve_and_execute(dml)
    if s >= 300:
        problems.append(f"execute DML HTTP {s} {json.dumps(b, ensure_ascii=False)[:200]}")
    dml_done = wait_for(lambda: ticket_status(dml) in ("completed", "failed") and ticket_status(dml))
    if dml_done != "completed":
        problems.append(f"DML child={dml_done}")
    if not any(r["status"] == "warn" and "exceeds threshold" in (r.get("message") or "") for r in persisted_review(dml)):
        problems.append("gate warning (high_row_count) not persisted on DML child")
    plan_done = wait_for(lambda: must(*call("GET", f"/change-plans/{plan_id}"), "get plan")["status"] in ("completed", "failed") and
                         must(*call("GET", f"/change-plans/{plan_id}"), "get plan")["status"])
    if plan_done != "completed":
        problems.append(f"plan={plan_done}")
    # 單條語句的審查狀態在預覽、快照、子工單都只能是一般工單的 pass / warn / error。
    plan = must(*call("GET", f"/change-plans/{plan_id}"), "get plan")
    used = {snap["review_status"] for stage in plan["stages"] for item in stage["items"] for snap in item.get("review_snapshots") or []}
    used |= {st["status"] for st in sts} | {r["status"] for t in (ddl, dml) for r in persisted_review(t)}
    if not used or not used <= {"pass", "warn", "error"}:
        problems.append(f"review statuses={sorted(used)}, want only pass/warn/error")
    check(f"D4 Change Plan 全流程：gate 保留 warning 並完成（plan {plan_id}）", problems)

    # D5：gate 以真實表重審出 error 時擋下執行，計畫標為失敗。
    set_rule("high_row_count", "error", 100)
    try:
        plan_id, _, ddl, dml = create_plan("ALTER TABLE t_order ADD INDEX idx_b2 (b, a); UPDATE t_order SET b = 1 WHERE user_id BETWEEN 1 AND 5", "D5 gate block")
        problems = []
        ddl_done, active = run_ddl_stage(plan_id, ddl)
        if ddl_done != "completed" or not active:
            problems.append(f"DDL child={ddl_done} stage2 active={active}")
        s, b = approve_and_execute(dml)
        if s != 422 or "execution_precheck_failed" not in json.dumps(b):
            problems.append(f"execute DML HTTP {s} {json.dumps(b, ensure_ascii=False)[:200]}, want 422 execution_precheck_failed")
        time.sleep(2)
        executions = ticket_detail(dml).get("executions") or []
        if executions:
            problems.append(f"{len(executions)} executions, want 0")
        plan = must(*call("GET", f"/change-plans/{plan_id}"), "get plan")
        if plan["status"] != "failed":
            problems.append(f"plan={plan['status']}, want failed")
        check(f"D5 gate 出現 error 擋下執行（plan {plan_id}）", problems)
    finally:
        set_rule("high_row_count", *RULE_BASELINE["high_row_count"])
    table_comment_plan()
    partition_plan()
    partition_rebuild_plan()
    mixed_partition_plan()
    plan_driven_execution()
    auto_execution_by_plan()


def auto_execution_by_plan():
    """審批後自動執行依計畫：沒有人在場，平台自己確認計畫後執行；外部工具輪到該句時才跑 Dry-run，失敗就停在那一句並說明原因，
    之後由人換方式並重試。不能自動執行時要停在第一句之前並說明原因。"""
    original = must(*call("GET", "/settings/workflow-rules"), "list workflow rules")["workflow_rules"]
    # 自動執行的規則可以列出執行人（停下來時接手）；自動執行順利時不該通知他們「請執行此工單」。
    notify_rule = {"rule_name": "sql-review-e2e auto dml", "ticket_type": "dml", "db_connection_id": connection_id,
                   "approval_enabled": False, "execution_mode": "auto_after_approval", "approval_auth_groups": [],
                   "executor_auth_groups": ["admin", "dba"], "priority": min([r.get("priority", 0) for r in original] + [0]) - 2, "enabled": True}
    auto_rule = {"rule_name": "sql-review-e2e auto ddl", "ticket_type": "ddl", "db_connection_id": connection_id,
                 "approval_enabled": False, "execution_mode": "auto_after_approval", "approval_auth_groups": [],
                 "executor_auth_groups": [], "priority": min([r.get("priority", 0) for r in original] + [0]) - 1, "enabled": True}
    ps, pb = call("PUT", "/settings/workflow-rules", {"workflow_rules": original + [auto_rule, notify_rule]})
    if ps >= 300:
        check("D7 審批後自動執行依計畫（無法建立自動執行規則）", [f"HTTP {ps} {pb}"])
        return
    done = lambda no: wait_for(lambda: (lambda st: st if st in ("completed", "failed", "stopped") else None)(ticket_status(no)), 420)
    try:
        s, b = create_ticket("D9 auto execution notifications", "dml", "UPDATE t_order SET amount = amount WHERE user_id = 1")
        if s >= 300:
            check("D9 自動執行不通知執行人「待執行」", [f"create HTTP {s} {b}"])
        else:
            final = done(b["ticket_no"])
            time.sleep(3)  # 通知是非同步寫入稽核紀錄
            logs = ticket_detail(b["ticket_no"]).get("activity_logs") or []
            sent = [(a.get("details") or {}).get("type") for a in logs if a.get("action_type") == "notification_delivery"]
            problems = []
            if final != "completed":
                problems.append(f"ticket={final}")
            if "ticket_pending_execution" in sent:
                problems.append("executors were told to execute a ticket the platform runs by itself")
            if "ticket_executed" not in sent:
                problems.append(f"the submitter must still be told the result: {sent}")
            check("D9 自動執行順利時不通知規則上的執行人「待執行」，只通知提交者結果", problems, f"notifications={sent}")

        # 第 1 句 INSTANT（原生），第 2 句 INT→BIGINT 會整段擋寫入（平台建議 gh-ost）。
        # e2e 目標庫經 Docker 連接埠對應，gh-ost 的 Dry-run 會失敗：平台不可自己換成 pt-osc，要停在第 2 句；
        # 人在網頁把第 2 句改成 pt-osc 再按重試，剩下的部分要跑完。
        sql = ("ALTER TABLE t_small ADD COLUMN e2e_auto_col INT NOT NULL DEFAULT 0 COMMENT 'auto';\n"
               "ALTER TABLE t_small MODIFY v BIGINT NOT NULL DEFAULT 0 COMMENT 'v'")
        s, b = create_ticket("D7 auto execution", "ddl", sql)
        if s >= 300:
            check("D7 審批後自動執行依計畫", [f"create HTTP {s} {b}"])
        else:
            no = b["ticket_no"]
            final = done(no)
            detail = ticket_detail(no)
            items = detail.get("execution_plan") or []
            executions = detail.get("executions") or []
            runs = detail.get("online_ddl_runs") or []
            tool_item = items[1] if len(items) == 2 else {}
            if (tool_item.get("reasons") or {}).get("detail") == "tools_unavailable":
                check("D7 審批後自動執行依計畫（本機 Settings 未啟用 gh-ost／pt-osc，略過）", [])
            else:
                ticket_info = detail.get("ticket") or {}
                problems = []
                if ticket_info.get("execution_run_mode") != "plan_batch":
                    problems.append(f"run mode={ticket_info.get('execution_run_mode')}")
                # 自動執行沒有執行人：工單與外部工具的執行記錄都不可掛在任何使用者身上。
                if ticket_info.get("executor_id") or any(r.get("executor_id") for r in runs):
                    problems.append(f"automatic run must have no executor: ticket={ticket_info.get('executor_id')} runs={[r.get('executor_id') for r in runs]}")
                if tool_item.get("mode") != "gh-ost":
                    problems.append(f"statement 2 must keep the suggested gh-ost, never swapped by the platform: {tool_item.get('mode')}")
                stmt2 = executions[1] if len(executions) == 2 else {}
                if final == "completed":
                    # gh-ost 在這個環境可用時，整張單直接跑完。
                    if not any(r.get("mode") == "gh-ost" and r.get("status") == "completed" for r in runs):
                        problems.append(f"no completed gh-ost run: {[(r.get('mode'), r.get('status')) for r in runs]}")
                    check("D7 審批後自動執行依計畫：原生接外部工具，平台自行確認並跑完", problems, json.dumps(items, ensure_ascii=False)[:900])
                else:
                    error_text = stmt2.get("error_msg") or ""
                    if final != "failed" or executions[0].get("status") != "completed":
                        problems.append(f"ticket={final} statements={[(e.get('status'), (e.get('error_msg') or '')[:80]) for e in executions]}")
                    if stmt2.get("status") != "failed" or stmt2.get("interruption_reason") != "dry_run_failed" or "was not run" not in error_text or "retry" not in error_text:
                        problems.append(f"statement 2 must fail on its dry-run, as not sent, with the next step: {stmt2.get('status')} {stmt2.get('interruption_reason')} {error_text[:300]}")
                    if tool_item.get("status") != "needs_manual":
                        problems.append(f"plan item must wait for a person: {tool_item.get('status')}")
                    if any(r.get("execution_id") == stmt2.get("id") for r in runs):
                        problems.append("a statement whose dry-run failed must not start the tool")
                    leftovers = target_tables("\\_t\\_small\\_gh%")
                    if leftovers:
                        problems.append(f"the failed dry-run left tool tables behind: {leftovers}")
                    check("D7 審批後自動執行：Dry-run 在輪到第 2 句時才跑，失敗就停在那一句，不換工具、不留暫存表，並說明下一步", problems, json.dumps(items, ensure_ascii=False)[:900])

                    # 人接手：Dry-run 失敗的那一句即使是整單執行也可以改方式，改完按重試，剩下的部分接著跑完。
                    ps2, pb2 = call("PUT", f"/tickets/{no}/execution-plan/items/{stmt2.get('id')}", {"mode": "pt-osc", "version": tool_item.get("version")})
                    if ps2 == 422:
                        check("D7a 換方式後重試（本機 Settings 未啟用 pt-osc，略過）", [])
                    else:
                        rs, rb = call("POST", f"/tickets/{no}/executions/{stmt2.get('id')}/retry", {})
                        retried = done(no)
                        after = ticket_detail(no)
                        runs_after = after.get("online_ddl_runs") or []
                        problems = []
                        if ps2 != 200:
                            problems.append(f"change mode HTTP {ps2} {pb2}")
                        if rs != 200:
                            problems.append(f"retry HTTP {rs} {rb}")
                        if retried != "completed" or [e.get("status") for e in after.get("executions") or []] != ["completed", "completed"]:
                            problems.append(f"ticket={retried} statements={[(e.get('status'), (e.get('error_msg') or '')[:80]) for e in after.get('executions') or []]}")
                        if not any(r.get("mode") == "pt-osc" and r.get("execution_id") == stmt2.get("id") and r.get("status") == "completed" for r in runs_after):
                            problems.append(f"no completed pt-osc run for statement 2: {[(r.get('mode'), r.get('status')) for r in runs_after]}")
                        check("D7a Dry-run 失敗的那一句在網頁換成 pt-osc 後重試：重新跑 Dry-run 並接著完成整張單", problems)

        # 關掉探測規則後平台無法判斷執行方式：規則沒有執行人，工單要直接失敗、一句都不執行，並說明原因與下一步。
        set_rule("ddl_table_rebuild", RULE_BASELINE["ddl_table_rebuild"][0], RULE_BASELINE["ddl_table_rebuild"][1], enabled=False)
        try:
            s, b = create_ticket("D8 auto execution blocked", "ddl", "ALTER TABLE t_small ADD COLUMN e2e_blocked_col INT NOT NULL DEFAULT 0 COMMENT 'blocked'")
        finally:
            set_rule("ddl_table_rebuild", *RULE_BASELINE["ddl_table_rebuild"])
        if s >= 300:
            check("D8 需人工的工單不自動執行", [f"create HTTP {s} {b}"])
        else:
            no = b["ticket_no"]
            final = done(no)
            detail = ticket_detail(no)
            rows = detail.get("executions") or [{}]
            error_text = rows[0].get("error_msg") or ""
            problems = []
            if final != "failed":
                problems.append(f"ticket status={final}")
            if rows[0].get("status") != "failed" or rows[0].get("sent_to_db_at"):
                problems.append(f"statement must be marked failed without being sent to the database: {rows[0]}")
            for want in ("no statement was run", "#1", "has no executors", "submit a new ticket"):
                if want not in error_text:
                    problems.append(f"error message lacks {want!r}: {error_text}")
            check("D8 需人工且規則沒有執行人：一句都不執行，工單失敗並說明原因與下一步", problems)
    finally:
        must(*call("PUT", "/settings/workflow-rules", {"workflow_rules": original}), "restore workflow rules")


def table_comment_plan():
    """D6m：只改表註解的 ALTER 只動資料字典，計畫要自動確認為 Native，不可要求人選方式。
    testnet 的 TK-20261214-010324000-1EAB06 曾因 COMMENT = 被判為無法分類，自動執行沒有啟動。"""
    s, b = create_ticket("D6m table comment plan", "ddl", "ALTER TABLE t_small COMMENT = 'e2e table comment'")
    if s >= 300:
        check("D6m 只改表註解的 ALTER 自動確認為 Native", [f"create HTTP {s} {b}"])
        return
    no = b["ticket_no"]
    if ticket_status(no) == "pending_review":
        call("POST", f"/tickets/{no}/approve", {"comment": "e2e"})
    items = call("GET", f"/tickets/{no}/execution-plan")[1].get("items") or []
    reasons = [(i.get("reasons") or {}).get("reason") for i in items]
    check("D6m 只改表註解的 ALTER 自動確認為 Native",
          [] if len(items) == 1 and items[0].get("mode") == "native" and items[0].get("status") == "confirmed" and reasons == ["metadata_only"]
          else [f"items={[(i.get('mode'), i.get('status'), (i.get('reasons') or {}).get('reason')) for i in items]}"])
    call("POST", f"/tickets/{no}/reject", {"comment": "e2e cleanup"})


def partition_plan():
    """D6p：分區維護語句只能原生執行（gh-ost／pt-osc 不支援），計畫要自動確認為 Native，不可要求人選方式。
    testnet 的 TK-20261222-125821000-46BB01：兩句 DROP PARTITION 因沒有探測結果被判為需人工，自動執行沒有啟動。"""
    s, b = create_ticket("D6p partition plan", "ddl",
                         "ALTER TABLE t_part DROP PARTITION p1;\nALTER TABLE t_part ADD PARTITION (PARTITION p4 VALUES LESS THAN (40))")
    if s >= 300:
        check("D6p 分區維護語句自動確認為 Native", [f"create HTTP {s} {b}"])
        return
    no = b["ticket_no"]
    if ticket_status(no) == "pending_review":
        call("POST", f"/tickets/{no}/approve", {"comment": "e2e"})
    items = call("GET", f"/tickets/{no}/execution-plan")[1].get("items") or []
    got = [(i.get("mode"), i.get("status"), (i.get("reasons") or {}).get("reason")) for i in items]
    check("D6p 分區維護語句自動確認為 Native",
          [] if got == [("native", "confirmed", "partition")] * 2 else [f"items={got}"])
    # gh-ost／pt-osc 把 ALTER 套在空的新表上再搬資料：DROP／TRUNCATE PARTITION 會回報成功但資料一筆都沒刪
    # （本機以 gh-ost 1.1.6、pt-osc 3.7.1 實測），所以人也不能把這類語句改成外部工具。
    if items:
        ps, pb = call("PUT", f"/tickets/{no}/execution-plan/items/{items[0].get('execution_id')}",
                      {"mode": "gh-ost", "version": items[0].get("version")})
        after = call("GET", f"/tickets/{no}/execution-plan")[1].get("items") or []
        check("D6q 刪除分區的語句不可改選外部工具，並說明原因",
              [] if ps == 422 and (pb or {}).get("code") == "partition_native_only" and after and after[0].get("mode") == "native"
              else [f"PUT HTTP {ps} {pb}; mode={after[0].get('mode') if after else None}"])
    if ticket_status(no) in ("pending_review", "pending_execution"):
        call("POST", f"/tickets/{no}/reject", {"comment": "e2e cleanup"})


def partition_rebuild_plan():
    """D6r：重新切分分區（REORGANIZE 等）會搬動整張表、原生執行期間擋住寫入，不論表大小都自動選外部工具
    （與其他會擋寫入的 ALTER 相同）；小表想用原生時，執行人可以自己改。這裡的 t_part 只有 3 列。"""
    s, b = create_ticket("D6r partition rebuild plan", "ddl",
                         "ALTER TABLE t_part REORGANIZE PARTITION p3 INTO (PARTITION p3a VALUES LESS THAN (25), PARTITION p3 VALUES LESS THAN (30))")
    if s >= 300:
        check("D6r 重新切分分區自動選外部工具，可人工改為 Native", [f"create HTTP {s} {b}"])
        return
    no = b["ticket_no"]
    if ticket_status(no) == "pending_review":
        call("POST", f"/tickets/{no}/approve", {"comment": "e2e"})
    items = call("GET", f"/tickets/{no}/execution-plan")[1].get("items") or []
    got = [(i.get("mode"), i.get("status"), (i.get("reasons") or {}).get("reason")) for i in items]
    problems = [] if len(got) == 1 and got[0][0] in ("gh-ost", "pt-osc") and got[0][1:] == ("confirmed", "partition_rebuild") else [f"items={got}"]
    if items and not problems:
        ps, pb = call("PUT", f"/tickets/{no}/execution-plan/items/{items[0].get('execution_id')}",
                      {"mode": "native", "version": items[0].get("version")})
        after = call("GET", f"/tickets/{no}/execution-plan")[1].get("items") or []
        if ps >= 300 or not after or after[0].get("mode") != "native":
            problems.append(f"switch to native: HTTP {ps} {pb}; mode={after[0].get('mode') if after else None}")
    check("D6r 重新切分分區自動選外部工具，可人工改為 Native", problems)
    if ticket_status(no) in ("pending_review", "pending_execution"):
        call("POST", f"/tickets/{no}/reject", {"comment": "e2e cleanup"})


def mixed_partition_plan():
    """D6u：其他變更與 REMOVE PARTITIONING／PARTITION BY 寫在同一句時，審查的演算法探測要拿得到結果
    （探測的 ALGORITHM 子句放在語句最前面；放在分區子句後面 MySQL 會回報語法錯誤），計畫依探測結果自動選方式，
    不可因為沒有探測結果而要求人選。MySQL 對這類語句只支援 COPY，所以審查提示擋寫入、計畫選外部工具。"""
    sql = "ALTER TABLE t_part ADD COLUMN c INT NOT NULL DEFAULT 0 COMMENT 'c' REMOVE PARTITIONING"
    _, review = call("POST", "/tickets/review", {"sql_content": sql, "ticket_type": "ddl", "db_connection_id": connection_id, "database_name": DB})
    codes = [i.get("code") for r in (review or {}).get("results") or [] for i in (r.get("issues") or [])]
    s, b = create_ticket("D6u mixed partition plan", "ddl", sql)
    if s >= 300:
        check("D6u 混合分區語句依影子表探測結果自動選執行方式", [f"create HTTP {s} {b}"])
        return
    no = b["ticket_no"]
    if ticket_status(no) == "pending_review":
        call("POST", f"/tickets/{no}/approve", {"comment": "e2e"})
    items = call("GET", f"/tickets/{no}/execution-plan")[1].get("items") or []
    got = [(i.get("mode"), i.get("status"), (i.get("reasons") or {}).get("reason")) for i in items]
    ok = "ddl_table_rebuild.copy" in codes and len(got) == 1 and got[0][0] in ("gh-ost", "pt-osc") and got[0][1:] == ("confirmed", "blocks_writes")
    check("D6u 混合分區語句依影子表探測結果自動選執行方式", [] if ok else [f"review codes={codes} items={got}"])
    if ticket_status(no) in ("pending_review", "pending_execution"):
        call("POST", f"/tickets/{no}/reject", {"comment": "e2e cleanup"})


def plan_driven_execution():
    """整單執行依計畫：第 1 句 Native 加欄位、第 2 句用 pt-osc 在這個新欄位上建索引。
    第 2 句依賴第 1 句，所以 Dry-run 必須等第 1 句跑完、輪到第 2 句時才跑（與審查在影子表上的順序相同）；
    提前跑一定會因為欄位不存在而失敗。"""
    sql = ("ALTER TABLE t_small ADD COLUMN e2e_plan_col INT NOT NULL DEFAULT 0 COMMENT 'plan';\n"
           "ALTER TABLE t_small ADD INDEX idx_e2e_plan_col (e2e_plan_col)")
    s, b = create_ticket("D6 plan execution", "ddl", sql)
    if s >= 300:
        check("D6 依計畫整單執行", [f"create HTTP {s} {b}"])
        return
    no = b["ticket_no"]
    if ticket_status(no) == "pending_review":
        call("POST", f"/tickets/{no}/approve", {"comment": "e2e"})
    base = f"/tickets/{no}/execution-plan"
    items = call("GET", base)[1].get("items") or []
    if len(items) != 2 or any(i.get("mode") != "native" or i.get("status") != "confirmed" for i in items):
        check("D6 依計畫整單執行（小表的加欄位與加索引應自動確認為 Native）", [f"items={items}"])
        return
    # 計畫產生時記下目標表的大小與估計列數，卡片詳情據此顯示，不必再查目標庫。
    sized = [(i.get("reasons") or {}) for i in items]
    check("D6t 計畫記錄每一句目標表的名稱、大小與估計列數",
          [] if all(r.get("table") == "t_small" and (r.get("table_bytes") or 0) > 0 and r.get("table_rows") is not None for r in sized) else [f"reasons={sized}"])
    us, _ = call("PUT", f"{base}/items/{items[1]['execution_id']}", {"mode": "pt-osc", "version": items[1]["version"]})
    if us == 422:
        check("D6 依計畫整單執行（本機 Settings 未啟用 pt-osc，略過）", [])
        return
    confirmed = call("GET", base)[1].get("items") or []
    if len(confirmed) != 2 or confirmed[1].get("status") != "confirmed" or confirmed[1].get("dry_run_at"):
        check("D6 依計畫整單執行（儲存 pt-osc 後應立即確認，Dry-run 留到執行時）", [f"items={confirmed}"])
        return
    # 定時執行沒有人在場，計畫含外部工具時不可排定，並要說明原因與替代做法。
    ss, sb = call("POST", f"/tickets/{no}/execute", {"scheduled_at": "2099-01-01T00:00:00Z"})
    check("D6a 計畫含 pt-osc 時不能設定定時，並說明原因與下一步",
          [] if ss == 422 and sb.get("code") == "schedule_requires_native_plan" and "Execute it now" in sb.get("error", "") else [f"HTTP {ss} {sb}"])
    es, eb = call("POST", f"/tickets/{no}/execute", {"comment": "e2e"})
    final = wait_for(lambda: (lambda st: st if st in ("completed", "failed", "stopped") else None)(ticket_status(no)), 300)
    detail = ticket_detail(no)
    executions = detail.get("executions") or []
    runs = detail.get("online_ddl_runs") or []
    run_mode = (detail.get("ticket") or {}).get("execution_run_mode")
    problems = []
    if es >= 300:
        problems.append(f"execute HTTP {es} {eb}")
    if final != "completed":
        problems.append(f"ticket status={final}")
    if run_mode != "plan_batch":
        problems.append(f"run mode={run_mode}")
    if [e.get("status") for e in executions] != ["completed", "completed"]:
        problems.append(f"statements={[e.get('status') for e in executions]}")
    if not any(r.get("mode") == "pt-osc" and r.get("execution_id") == items[1]["execution_id"] and r.get("status") == "completed" for r in runs):
        problems.append(f"no completed pt-osc run for statement 2: {[(r.get('mode'), r.get('status')) for r in runs]}")
    tool_item = (detail.get("execution_plan") or [{}, {}])[1]
    attempts = (tool_item.get("dry_run_result") or {}).get("attempts") or []
    if not (tool_item.get("dry_run_at") and attempts and attempts[-1].get("mode") == "pt-osc" and attempts[-1].get("success")):
        problems.append(f"statement 2 must be dry-run with pt-osc when its turn came: {json.dumps(tool_item, ensure_ascii=False)[:400]}")
    check("D6 依計畫整單執行：第 2 句在第 1 句新加的欄位上建索引，輪到它時才跑 Dry-run，依序完成", problems, json.dumps(executions, ensure_ascii=False)[:600])
    statement_by_statement_plan()
    stop_during_dry_run()


def stop_during_dry_run():
    """整單執行時，外部工具的語句在輪到它時先跑 Dry-run；這段期間按「停止」，工具不可以啟動，
    後面的語句也不可以繼續跑。曾經的行為是：畫面顯示失敗，但 Dry-run 一通過工具照樣在正式表上啟動。"""
    sql = ("ALTER TABLE t_small ADD COLUMN e2e_stop_col INT NOT NULL DEFAULT 0 COMMENT 'stop';\n"
           "ALTER TABLE t_small ADD INDEX idx_e2e_stop_col (e2e_stop_col);\n"
           "ALTER TABLE t_small ADD COLUMN e2e_stop_after INT NOT NULL DEFAULT 0 COMMENT 'must not run'")
    s, b = create_ticket("D6s stop during dry-run", "ddl", sql)
    if s >= 300:
        check("D6s Dry-run 期間停止", [f"create HTTP {s} {b}"])
        return
    no = b["ticket_no"]
    if ticket_status(no) == "pending_review":
        call("POST", f"/tickets/{no}/approve", {"comment": "e2e"})
    base = f"/tickets/{no}/execution-plan"
    items = call("GET", base)[1].get("items") or []
    if len(items) != 3:
        check("D6s Dry-run 期間停止", [f"items={items}"])
        return
    second = items[1]
    us, _ = call("PUT", f"{base}/items/{second['execution_id']}", {"mode": "pt-osc", "version": second["version"]})
    if us == 422:
        check("D6s Dry-run 期間停止（本機 Settings 未啟用 pt-osc，略過）", [])
        return
    call("POST", f"/tickets/{no}/execute", {"comment": "e2e"})
    # Press Stop as soon as statement 2 is in its dry-run.
    caught = None
    deadline = time.time() + 60
    while time.time() < deadline and caught is None:
        current = {i["execution_id"]: i for i in call("GET", base)[1].get("items") or []}
        if (current.get(second["execution_id"]) or {}).get("status") == "confirming":
            caught = call("POST", f"/tickets/{no}/stop", {})
            break
        if ticket_status(no) in ("completed", "failed", "stopped"):
            break
        time.sleep(0.05)
    if caught is None:
        check("D6s Dry-run 期間停止（Dry-run 太快，沒有抓到停止的時機，略過）", [])
        return
    time.sleep(8)  # long enough for the dry-run to finish and, before the fix, for the tool to start
    detail = ticket_detail(no)
    executions = {e["id"]: e for e in detail.get("executions") or []}
    runs = [r for r in detail.get("online_ddl_runs") or [] if r.get("execution_id") == second["execution_id"]]
    third = executions.get(items[2]["execution_id"]) or {}
    stopped = executions.get(second["execution_id"]) or {}
    problems = []
    if caught[0] >= 300:
        problems.append(f"stop HTTP {caught[0]} {caught[1]}")
    if runs:
        problems.append(f"the tool started after Stop: {[(r.get('mode'), r.get('status')) for r in runs]}")
    if stopped.get("status") != "stopped" or "Nothing was sent to the database" not in (stopped.get("error_msg") or ""):
        problems.append(f"statement 2 = {stopped.get('status')} {(stopped.get('error_msg') or '')[:160]}")
    if third.get("status") != "pending":
        problems.append(f"statement 3 must not run after Stop: {third.get('status')}")
    if ticket_status(no) == "executing":
        problems.append("the ticket is still executing")
    check("D6s 整單執行在 Dry-run 期間停止：工具不啟動、該句標為已停止且未送到資料庫、後面的語句不執行", problems)


def statement_by_statement_plan():
    """逐句執行：第 1 句跑完後，還沒執行的第 2 句仍可改方式；已執行的語句不能改也不能用「重試」重跑。
    第 2 句改成 pt-osc 後逐句執行，按下執行時才跑 Dry-run（此時第 1 句新加的欄位已存在）。"""
    sql = ("ALTER TABLE t_small ADD COLUMN e2e_step_col INT NOT NULL DEFAULT 0 COMMENT 'step';\n"
           "ALTER TABLE t_small ADD INDEX idx_e2e_step_col (e2e_step_col)")
    s, b = create_ticket("D6b statement by statement", "ddl", sql)
    if s >= 300:
        check("D6b 逐句執行時改計畫", [f"create HTTP {s} {b}"])
        return
    no = b["ticket_no"]
    if ticket_status(no) == "pending_review":
        call("POST", f"/tickets/{no}/approve", {"comment": "e2e"})
    base = f"/tickets/{no}/execution-plan"
    items = call("GET", base)[1].get("items") or []
    if len(items) != 2:
        check("D6b 逐句執行時改計畫", [f"items={items}"])
        return
    first, second = items[0]["execution_id"], items[1]["execution_id"]
    statement = lambda execution_id: next((e for e in ticket_detail(no).get("executions") or [] if e.get("id") == execution_id), {})
    es, eb = call("POST", f"/tickets/{no}/executions/{first}/execute", {"mode": "native"})
    wait_for(lambda: statement(first).get("status") in ("completed", "failed") or None, 120)
    problems = []
    if es >= 300 or statement(first).get("status") != "completed":
        problems.append(f"statement 1: HTTP {es} {eb} status={statement(first).get('status')}")
    current = {i["execution_id"]: i for i in call("GET", base)[1].get("items") or []}
    us, ub = call("PUT", f"{base}/items/{second}", {"mode": "pt-osc", "version": current[second]["version"]})
    if us == 422:
        check("D6b 逐句執行時改計畫（本機 Settings 未啟用 pt-osc，略過）", [])
        return
    if us != 200:
        problems.append(f"a statement that has not run must stay editable after the first one ran: HTTP {us} {ub}")
    ls, lb = call("PUT", f"{base}/items/{first}", {"mode": "pt-osc", "version": current[first]["version"]})
    if ls != 409 or lb.get("code") != "plan_locked" or "already run" not in lb.get("error", ""):
        problems.append(f"a statement that already ran must be locked with the reason: HTTP {ls} {lb}")
    rs, rb = call("POST", f"/tickets/{no}/executions/{first}/retry", {})
    if rs != 409 or rb.get("code") != "statement_not_retryable":
        problems.append(f"only a statement whose dry-run failed can be retried: HTTP {rs} {rb}")
    check("D6b 逐句執行：未執行的語句仍可改方式，已執行的語句不能改也不能重試，並說明原因", problems)

    xs, xb = call("POST", f"/tickets/{no}/executions/{second}/execute", {"mode": "pt-osc"})
    final = wait_for(lambda: (lambda st: st if st in ("completed", "failed", "stopped") else None)(ticket_status(no)), 300)
    detail = ticket_detail(no)
    tool_item = (detail.get("execution_plan") or [{}, {}])[1]
    attempts = (tool_item.get("dry_run_result") or {}).get("attempts") or []
    problems = []
    if xs >= 300 or final != "completed":
        problems.append(f"execute HTTP {xs} {xb} ticket={final} statements={[(e.get('status'), (e.get('error_msg') or '')[:120]) for e in detail.get('executions') or []]}")
    if not (attempts and attempts[-1].get("mode") == "pt-osc" and attempts[-1].get("success")):
        problems.append(f"statement 2 must be dry-run when it is executed: {json.dumps(tool_item, ensure_ascii=False)[:300]}")
    if not any(r.get("mode") == "pt-osc" and r.get("execution_id") == second and r.get("status") == "completed" for r in detail.get("online_ddl_runs") or []):
        problems.append("no completed pt-osc run for statement 2")
    check("D6c 逐句執行外部工具：按下執行時才跑 Dry-run，通過後由工具完成", problems)


def check_issue_codes():
    """規則結果（有 level）都要有代碼，且三個語系的前端翻譯都有對應 key；只有系統／MySQL 錯誤可以沒有代碼。"""
    resources = os.path.join(os.path.dirname(os.path.abspath(__file__)), "../../../../frontend/src/shared/i18n/resources")
    catalogs = {}
    for locale in ("en", "zh-TW", "zh-CN"):
        with open(os.path.join(resources, f"{locale}.ts"), encoding="utf-8") as f:
            catalogs[locale] = f.read().split("reviewIssues:", 1)[-1]
    problems, codes = [], set()
    for issue in seen_issues:
        code = issue.get("code")
        if issue.get("level") and not code:
            problems.append(f"no code: {issue.get('text')}")
        if code:
            codes.add(code)
    for code in sorted(codes):
        for locale, catalog in catalogs.items():
            if not all(f"{segment}:" in catalog for segment in code.split(".")):
                problems.append(f"no {locale} translation: {code}")
    check(f"E1 規則結果都有代碼且 en／zh-TW／zh-CN 都有翻譯（{len(codes)} 種代碼）", problems if codes else ["no coded issues seen"])


def target_running(fragment):
    """目標庫上正在執行、內容包含 fragment 的語句數。"""
    container = os.environ.get("E2E_TARGET_CONTAINER", "maestro-sql-review-e2e-target")
    password = os.environ.get("E2E_TARGET_PASSWORD", "e2e_root")
    sql = f"SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE INFO LIKE '{fragment}%'"
    out = subprocess.run(["docker", "exec", container, "mysql", "-uroot", f"-p{password}", "-N", "-e", sql], capture_output=True, text=True, timeout=30)
    return int((out.stdout.strip() or "0").split()[0])


def group_f():
    """SQL 審查以外、曾在 Testnet 出過問題而需要鎖住的平台行為。"""
    # F1：DBA 群組不可刪除（工單執行與工作流程規則依賴它），並說明原因與替代做法。
    ds, db_ = call("DELETE", "/auth-groups/dba")
    gs, _ = call("GET", "/auth-groups/dba")
    check("F1 DBA 群組不可刪除，並說明原因與替代做法",
          [] if ds == 409 and "cannot be deleted" in (db_ or {}).get("error", "") and "Remove members or permissions" in db_.get("error", "") and gs == 200 else [f"DELETE HTTP {ds} {db_}; GET HTTP {gs}"])

    # F4：連線帳密可引用 AWS Secrets Manager 的 secret。儲存前會實際讀一次，讀不到（不存在、沒有權限、格式不符）
    # 就拒絕並說明原因，不能存下一個之後每次連線都會失敗的設定。本機沒有可讀的 secret，正好驗證拒絕路徑。
    missing = "dbre-maestro-e2e/does-not-exist"
    name = f"{TITLE} secret ref"
    cs, cb = call("POST", "/db-connections", {
        "name": name, "db_type": "mysql",
        "host": os.environ.get("E2E_TARGET_HOST", "host.docker.internal"), "port": int(os.environ.get("E2E_TARGET_PORT", "13330")),
        "ssl_mode": "disable", "database_name": DB,
        "credentials": [{"credential_role": "readonly", "secret_ref": missing}],
    })
    saved = [c for c in (call("GET", "/db-connections")[1] or {}).get("connections", []) if c.get("name") == name]
    for conn in saved:  # 萬一被存下來，清掉以免影響下一輪
        call("DELETE", f"/db-connections/{conn['id']}")
    check("F4 用讀不到的 secret 建立連線：拒絕並說明原因，連線沒有存下來",
          [] if cs == 422 and missing in (cb or {}).get("error", "") and "readonly credential" in cb.get("error", "") and not saved
          else [f"create HTTP {cs} {cb}; saved={[c.get('id') for c in saved]}"])

    # F6：新建的 MySQL／PostgreSQL 連線自動納入物件掃描與帳號掃描（掃描只涵蓋設定頁勾選的連線，沒人記得去勾
    # 的新連線就永遠不會被掃到）；刪除後從兩份清單移除，否則設定頁會因為清單裡有不存在的連線而無法儲存。
    scan_name = f"{TITLE} scan default"
    for conn in [c for c in (call("GET", "/db-connections")[1] or {}).get("connections", []) if c.get("name") == scan_name]:
        call("DELETE", f"/db-connections/{conn['id']}")
    ss, sb = call("POST", "/db-connections", {
        "name": scan_name, "db_type": "mysql",
        "host": os.environ.get("E2E_TARGET_HOST", "host.docker.internal"), "port": int(os.environ.get("E2E_TARGET_PORT", "13330")),
        "username": "root", "password": os.environ.get("E2E_TARGET_PASSWORD", "e2e_root"),
        "ssl_mode": "disable", "database_name": DB,
    })
    scan_id = (sb or {}).get("id")
    after_create = call("GET", "/settings")[1] or {}
    listed = [scan_id in (after_create.get(key) or []) for key in ("db_metadata_object_enabled_connection_ids", "db_metadata_account_enabled_connection_ids")]
    ds = call("DELETE", f"/db-connections/{scan_id}")[0] if scan_id else None
    after_delete = call("GET", "/settings")[1] or {}
    left = [scan_id in (after_delete.get(key) or []) for key in ("db_metadata_object_enabled_connection_ids", "db_metadata_account_enabled_connection_ids")]
    check("F6 新連線自動納入物件與帳號掃描，刪除後從兩份清單移除",
          [] if ss in (200, 201) and scan_id and listed == [True, True] and ds in (200, 204) and left == [False, False]
          else [f"create HTTP {ss} id={scan_id} listed={listed}; delete HTTP {ds} left={left}"])

    # 修改既有連線改成引用讀不到的 secret，同樣要拒絕，原本的帳密不變，連線照常可用。
    def credentials_of(conn_id):
        conn = next((c for c in (call("GET", "/db-connections")[1] or {}).get("connections", []) if c.get("id") == conn_id), {})
        return conn.get("credentials") or []

    before = credentials_of(connection_id)
    ps, pb = call("PATCH", f"/db-connections/{connection_id}", {"credentials": [{"credential_role": "readonly", "secret_ref": missing}]})
    after = credentials_of(connection_id)
    unchanged = [(c.get("credential_role"), c.get("username"), c.get("secret_ref")) for c in before] == [(c.get("credential_role"), c.get("username"), c.get("secret_ref")) for c in after]
    if not unchanged:  # 被改掉的話還原成原本的 root 帳密，讓後續案例能繼續
        call("PATCH", f"/db-connections/{connection_id}", {"credentials": [{"credential_role": "readonly", "username": "root", "password": os.environ.get("E2E_TARGET_PASSWORD", "e2e_root")}]})
    ts, tb = call("POST", f"/db-connections/{connection_id}/test")
    check("F4b 既有連線改引用讀不到的 secret：拒絕，原本的帳密不變、連線仍可用",
          [] if ps == 422 and missing in (pb or {}).get("error", "") and unchanged and ts == 200 else [f"patch HTTP {ps} {pb}; unchanged={unchanged}; test HTTP {ts} {str(tb)[:200]}"])

    # F5：只屬於內建審批群組（data_owner、security）的人要能打開工單。這兩個群組原本只有審批權限，工單頁面與
    # API 都要 tickets.read，結果審批人開不了要審的工單（前端把他導回空白的登入頁）。
    listed = {u["username"]: u["id"] for u in (call("GET", "/users")[1] or {}).get("users", [])}
    reviewer_password = os.environ.get("MAESTRO_E2E_PASSWORD")
    for group in ("data_owner", "security"):
        name = f"e2e_{group}"
        user_id = listed.get(name)
        if user_id is None:
            user_id = (call("POST", "/users", {"username": name, "email": f"{name}@example.com", "password": reviewer_password})[1] or {}).get("id")
        call("PATCH", f"/users/{user_id}", {"auth_groups": [group], "direct_permissions": [], "password": reviewer_password})
        ls_, lb_ = call_as(None, "POST", "/auth/login", {"username": name, "password": reviewer_password})
        reviewer_token = (lb_ or {}).get("access_token") if ls_ == 200 else None
        ts_, tb_ = call_as(reviewer_token, "GET", "/tickets?limit=1") if reviewer_token else (0, "login failed")
        check(f"F5 只屬於 {group} 群組的審批人可以打開工單列表", [] if ts_ == 200 else [f"login HTTP {ls_}; GET /tickets HTTP {ts_} {str(tb_)[:160]}"])

    # G1：帳號可以標成 agent，並設定「提問者沒有權限時」只標記（observe）或拒絕（enforce）。agent 是替提問的人
    # 回答問題的帳號，平台要先認得哪些帳號是 agent，後續才能依提問者的權限檢查它的查詢。
    agent_name = "e2e_agent"
    agent_id = listed.get(agent_name) or (call("POST", "/users", {"username": agent_name, "email": f"{agent_name}@example.com", "password": reviewer_password})[1] or {}).get("id")
    bs, bb = call("PATCH", f"/users/{agent_id}", {"account_type": "robot"})
    ps, pb = call("PATCH", f"/users/{agent_id}", {"account_type": "agent", "agent_requester_mode": "enforce"})
    in_list = next((u for u in (call("GET", "/users")[1] or {}).get("users", []) if u.get("id") == agent_id), {})
    detail = call("GET", f"/users/{agent_id}")[1] or {}
    rs, _ = call("PATCH", f"/users/{agent_id}", {"account_type": "agent", "agent_requester_mode": "observe"})
    back = call("GET", f"/users/{agent_id}")[1] or {}
    ok = (bs == 422 and ps == 200 and in_list.get("account_type") == "agent" and in_list.get("agent_requester_mode") == "enforce"
          and detail.get("account_type") == "agent" and detail.get("agent_requester_mode") == "enforce"
          and rs == 200 and back.get("agent_requester_mode") == "observe")
    check("G1 帳號可標成 agent 並設定檢查模式，不認得的值會被拒絕",
          [] if ok else [f"bad value HTTP {bs} {bb}; set HTTP {ps} {pb}; list={in_list.get('account_type')}/{in_list.get('agent_requester_mode')}; detail={detail.get('account_type')}/{detail.get('agent_requester_mode')}; back HTTP {rs} {back.get('agent_requester_mode')}"])

    # G2–G7：agent 替提問者查詢。agent 是替別人回答問題的帳號，原本平台只認 agent 自己的權限，任何能和它對話
    # 的人都拿得到它名下的資料。現在 agent 每次查詢要帶上是誰問的：
    #   能不能用這條連線：agent 自己要有；能不能查這張表：agent 自己有（公共範圍）或提問者有。
    # 兩個帳號都放在 developer 群組（才能使用查詢 API），都沒有任何查詢權限規則；只有提問者另外拿到一張表。
    asker_name, asker_union = "e2e_asker", "on_e2e_asker"
    asker_id = listed.get(asker_name) or (call("POST", "/users", {"username": asker_name, "email": f"{asker_name}@example.com", "password": reviewer_password})[1] or {}).get("id")
    call("PATCH", f"/users/{asker_id}", {"auth_groups": ["developer"], "direct_permissions": [], "direct_db_connection_ids": [connection_id], "lark_union_id": asker_union, "password": reviewer_password})
    call("PATCH", f"/users/{agent_id}", {"auth_groups": ["developer"], "direct_permissions": [], "direct_db_connection_ids": [connection_id], "password": reviewer_password,
                                          "account_type": "agent", "agent_requester_mode": "enforce"})
    for rule in (call("GET", "/users/query-access-rules")[1] or {}).get("rules", []):
        if rule.get("subject_type") == "user" and rule.get("subject_id") in (asker_id, agent_id) and not rule.get("revoked_at"):
            call("POST", f"/users/query-access-rules/{rule['id']}/revoke")
    grant = lambda subject, table: call("POST", "/users/query-access-rules", {"subject_type": "user", "subject_id": subject, "effect": "allow", "connection_id": connection_id,
                                                                              "database_pattern": DB, "table_pattern": table, "duration_minutes": 60})
    # 這一段會用 agent 帳號連續查很多次；先把 agent 的每分鐘上限調高，最後還原，避免案例之間互相限流。
    agent_limits_before = call("GET", "/settings")[1] or {}
    call("PATCH", "/settings", dict(agent_limits_before, sql_editor_queries_per_minute_per_agent=500, sql_editor_max_concurrent_queries_per_agent=20))
    gs, gb = grant(asker_id, "t_small")
    ls_, lb_ = call_as(None, "POST", "/auth/login", {"username": agent_name, "password": reviewer_password})
    agent_token = (lb_ or {}).get("access_token") if ls_ == 200 else None
    def ask(sql, headers=None):
        return call_as(agent_token, "POST", "/query", {"db_connection_id": connection_id, "database": DB, "sql": sql}, headers=headers)
    as_asker = {"X-Maestro-Requester-Union-Id": asker_union, "X-Maestro-Chat-Type": "group", "X-Maestro-Chat-Id": "oc_e2e", "X-Maestro-Message-Id": "om_e2e"}
    agent_part = lambda body: (body or {}).get("agent_request") or {} if isinstance(body, dict) else {}
    codes = lambda body: [n.get("code") for n in agent_part(body).get("notices", [])]

    s1, b1 = ask("SELECT id FROM t_small LIMIT 1", as_asker)
    check("G2 agent 自己沒有權限、提問者有：以提問者的權限查到資料",
          [] if gs in (200, 201) and agent_token and s1 == 200 and agent_part(b1).get("requester_has_access") is True and agent_part(b1).get("requester", {}).get("username") == asker_name
          else [f"grant HTTP {gs} {gb}; login HTTP {ls_}; query HTTP {s1} {str(b1)[:260]}"])

    s2, b2 = ask("SELECT id FROM t_order LIMIT 1", as_asker)
    check("G3 提問者沒有這張表的權限：拒絕，說明是誰缺什麼並附申請連結",
          [] if s2 == 403 and isinstance(b2, dict) and b2.get("code") == "agent_query_access_missing" and f"{asker_name} does not have query access to {DB}.t_order" in b2.get("error", "")
          and "/tickets/new?" in b2.get("error", "") and "table_name=t_order" in b2.get("error", "") and "requester_lacks_query_access" in codes(b2)
          else [f"HTTP {s2} {str(b2)[:320]}"])

    s3, b3 = ask("SELECT id FROM t_small LIMIT 1")
    check("G4 沒有說是誰問的：只能用 agent 自己的公共範圍，沒有就拒絕並說明要帶上提問者",
          [] if s3 == 403 and isinstance(b3, dict) and "does not say who is asking" in b3.get("error", "") and "requester_not_given" in codes(b3) else [f"HTTP {s3} {str(b3)[:300]}"])

    s4, b4 = ask("SELECT id FROM t_small LIMIT 1", {"X-Maestro-Requester-Union-Id": "on_e2e_nobody"})
    check("G5 提問者對應不到平台使用者：拒絕，說明要先用 Lark 登入平台一次",
          [] if s4 == 403 and isinstance(b4, dict) and "could not be matched" in b4.get("error", "") and "requester_not_found" in codes(b4) else [f"HTTP {s4} {str(b4)[:300]}"])

    # 直接授予 agent 帳號的規則就是它的公共範圍：不需要提問者也能查。
    ps_, pb_ = grant(agent_id, "t_part")
    s5, b5 = ask("SELECT id FROM t_part LIMIT 1")
    check("G6 直接授予 agent 的表是公共範圍：沒有提問者也能查，回應註明沒有提問者",
          [] if ps_ in (200, 201) and s5 == 200 and "requester_not_given" in codes(b5) else [f"grant HTTP {ps_} {pb_}; query HTTP {s5} {str(b5)[:300]}"])

    # 一般使用者帶同樣的標頭不會被採用：既不能借別人的權限，也不會因此被限制。
    s6, b6 = call("POST", "/query", {"db_connection_id": connection_id, "database": DB, "sql": "SELECT id FROM t_order LIMIT 1"}, headers=as_asker)
    check("G7 一般使用者帶提問者標頭：不採用，照自己的權限查", [] if s6 == 200 and isinstance(b6, dict) and "agent_request" not in b6 else [f"HTTP {s6} {str(b6)[:200]}"])

    # G9：透過 agent 看到的敏感欄位，就是提問者自己看得到的，而且只在私聊。群聊一律遮罩（群裡所有人都看得到）；
    # 經由公共範圍查到的也一律遮罩（那是給任何人問的）。規則用一個只出現在查詢別名的欄位名稱，不影響其他資料。
    secret = "zz_e2e_agent_secret"
    for rule in (call("GET", "/masking-rules")[1] or {}).get("rules", []):
        if rule.get("column_name") == secret:
            call("DELETE", f"/masking-rules/{rule['id']}")
    ms, mb = call("POST", "/masking-rules", {"column_name": secret, "match_type": "exact", "mask_mode": "full", "mask_config": {}})
    call("PATCH", f"/users/{asker_id}", {"direct_permissions": ["global.sensitive"]})
    as_ls, as_lb = call_as(None, "POST", "/auth/login", {"username": asker_name, "password": reviewer_password})
    asker_token = (as_lb or {}).get("access_token") if as_ls == 200 else None
    masked_sql = f"SELECT id, v AS {secret} FROM t_small ORDER BY id LIMIT 1"
    private = dict(as_asker, **{"X-Maestro-Chat-Type": "p2p"})
    ds_, db_ = call_as(asker_token, "POST", "/query", {"db_connection_id": connection_id, "database": DB, "sql": masked_sql})
    p_s, p_b = ask(masked_sql, private)                     # 私聊、提問者自己的權限、他看得到原值
    g_s, g_b = ask(masked_sql, as_asker)                    # 群聊
    pub_s, pub_b = ask(f"SELECT id AS {secret} FROM t_part LIMIT 1", private)   # t_part 只在公共範圍
    call("PATCH", f"/users/{asker_id}", {"direct_permissions": []})
    n_s, n_b = ask(masked_sql, private)                     # 私聊，但提問者自己看不到原值
    if isinstance(mb, dict) and mb.get("id"):
        call("DELETE", f"/masking-rules/{mb['id']}")
    value = lambda body: (body.get("rows") or [[None, None]])[0][1] if isinstance(body, dict) else None
    sensitive = lambda body: [c for c in codes(body) if c.startswith("sensitive_")]
    # 私聊拿到原值的那一筆有收回期限（G22 會完整驗證）；這裡直接回報已收回，不留下逾期紀錄。
    g9_disclosure = (agent_part(p_b).get("disclosure") or {}).get("id")
    if g9_disclosure:
        call_as(agent_token, "POST", f"/query/agent/disclosures/{g9_disclosure}/recalled", {})
    ok = (ms in (200, 201) and ds_ == 200 and value(db_) == "1"
          and p_s == 200 and value(p_b) == "1" and sensitive(p_b) == ["sensitive_unmasked_recall_required"]
          and g_s == 200 and value(g_b) == "****" and sensitive(g_b) == ["sensitive_masked_not_private"]
          and pub_s == 200 and sensitive(pub_b) == ["sensitive_masked_public_scope"]
          and n_s == 200 and value(n_b) == "****" and sensitive(n_b) == ["sensitive_masked_requester_no_access"])
    check("G9 敏感欄位：私聊且提問者自己看得到才給原值；群聊、公共範圍、提問者自己看不到時都遮罩並說明原因",
          [] if ok else [f"rule HTTP {ms}; direct HTTP {ds_} {value(db_)}; private HTTP {p_s} {value(p_b)} {sensitive(p_b)}; group HTTP {g_s} {value(g_b)} {sensitive(g_b)}; "
                         f"public HTTP {pub_s} {sensitive(pub_b)} {str(pub_b)[:120]}; no-access HTTP {n_s} {value(n_b)} {sensitive(n_b)}"])

    # 稽核要能回答「哪個 agent、替誰、在哪個對話、提問者自己有沒有權限」。
    # 用提問者的名字搜尋操作人，要找得到 agent 替他做的查詢：紀錄是記在 agent 名下的。
    logs = (call("GET", f"/audit-logs?action_type=query_execute&actor_name={asker_name}&limit=50")[1] or {})
    entries = logs.get("logs") or []
    def audit_agent(entry):
        details = entry.get("details")
        if isinstance(details, str):
            try: details = json.loads(details)
            except ValueError: details = {}
        return (details or {}).get("agent") or {}
    # 這個提問者在群聊問過 t_small（G2），之後還有幾筆私聊的查詢；取群聊那一筆來核對。
    found = next((e for e in entries if e.get("actor_name") == agent_name and "t_small" in json.dumps(e.get("details", "")) and audit_agent(e).get("chat_type") == "group"), None)
    agent_audit = audit_agent(found) if found else {}
    check("G8 稽核記下替誰查、對話類型、訊息編號與提問者是否有權限，並可用提問者的名字找到",
          [] if agent_audit.get("requester_name") == asker_name and agent_audit.get("chat_type") == "group" and agent_audit.get("message_id") == "om_e2e" and agent_audit.get("requester_access") is True
          else [f"entries={len(entries)} found={bool(found)} agent={agent_audit}"])

    # G10：管理員模式和排程報表不在白名單，agent 不能用。申請敏感資料存取和匯出是替某個人做的事：
    # 沒有說是誰，就沒有人可以當申請人，要拒絕並說明要帶上提問者。
    blocked = {
        "管理員模式": call_as(agent_token, "POST", "/query/admin/activate", {"db_connection_id": connection_id}),
        "建立排程報表": call_as(agent_token, "POST", "/scheduled-sql-reports", {"name": "e2e agent report"}),
    }
    wrong = [f"{name}: HTTP {st} {str(body)[:120]}" for name, (st, body) in blocked.items()
             if not (st == 403 and isinstance(body, dict) and body.get("code") == "agent_not_allowed" and "Agent accounts cannot" in body.get("error", ""))]
    for name, (st, body) in {
        "匯出（沒有提問者）": call_as(agent_token, "POST", "/exports", {"db_connection_id": connection_id, "sql_content": "SELECT 1"}),
        "敏感資料存取（沒有提問者）": call_as(agent_token, "POST", "/query/sensitive-access", {"db_connection_id": connection_id, "sql_content": "SELECT 1"}),
        "提交工單（強制模式、沒有提問者）": call_as(agent_token, "POST", "/tickets", {"ticket_type": "query_access", "db_connection_id": connection_id, "approved_duration_minutes": 60,
                                                                               "scope_mode": "table", "items": [{"database_name": DB, "table_name": "t_order"}]}),
    }.items():
        if not (st == 403 and isinstance(body, dict) and body.get("code") == "agent_requester_required" and "does not say who that is" in body.get("error", "")):
            wrong.append(f"{name}: HTTP {st} {str(body)[:140]}")
    check("G10 agent 不能用管理員模式與排程報表；沒有提問者時不能申請匯出、敏感資料存取或提交工單，並說明原因", wrong)

    # G11：agent 在回答前可以先問「替這個人能查什麼」，才能事先告訴對方哪些查得到、哪些要先申請，而不是查了才被拒。
    # 這時 agent 帳號直接被授予 t_part（公共範圍），提問者被授予 t_small。
    def access_of(headers=None, as_token=None):
        st, body = call_as(as_token or agent_token, "GET", f"/query/agent/access?db_connection_id={connection_id}", headers=headers)
        entry = ((body or {}).get("connections") or [{}])[0] if isinstance(body, dict) else {}
        tables = lambda key: sorted(rule.get("table") for rule in entry.get(key, []) if rule.get("effect") == "allow")
        return st, body, entry, tables
    a_s, a_b, a_e, a_t = access_of(as_asker)
    n_s, n_b, n_e, n_t = access_of()
    u_s, u_b = call("GET", f"/query/agent/access?db_connection_id={connection_id}", headers=as_asker)
    ok = (a_s == 200 and a_e.get("id") == connection_id and a_t("public") == ["t_part"] and a_t("requester") == ["t_small"] and a_e.get("requester_in_scope") is True
          and agent_part(a_b).get("requester", {}).get("username") == asker_name
          and n_s == 200 and n_t("public") == ["t_part"] and n_t("requester") == [] and "requester_not_given" in codes(n_b)
          and u_s == 403 and isinstance(u_b, dict) and u_b.get("code") == "agent_only")
    check("G11 agent 可查詢替提問者能查什麼：列出公共範圍與提問者的權限；沒帶提問者只有公共範圍；一般使用者不能用",
          [] if ok else [f"asker HTTP {a_s} {str(a_b)[:260]}; none HTTP {n_s} public={n_t('public')} requester={n_t('requester')} codes={codes(n_b)}; user HTTP {u_s} {str(u_b)[:120]}"])

    # G12：agent 帳號有自己的查詢上限，和每人的上限分開設定。一個 agent 替很多人查，上限算在 agent 帳號上、大家共用，
    # 所以要能單獨調整；調低 agent 的上限不能影響一般使用者。測完把設定還原。
    original = call("GET", "/settings")[1] or {}
    agent_keys = ("sql_editor_max_concurrent_queries_per_agent", "sql_editor_queries_per_minute_per_agent")
    has_fields = all(isinstance(original.get(k), int) and original[k] > 0 for k in agent_keys)
    lowered = dict(original, sql_editor_queries_per_minute_per_agent=1)
    ps1, pb1 = call("PATCH", "/settings", lowered)
    try:
        # 還不認得這兩個欄位的舊版前端存檔時不會帶上它們：要保留原值，不能讓存檔失敗。
        without = {k: v for k, v in lowered.items() if k not in agent_keys}
        ps2, pb2 = call("PATCH", "/settings", without)
        kept = (call("GET", "/settings")[1] or {}).get("sql_editor_queries_per_minute_per_agent")
        rs, rb = ask("SELECT id FROM t_part LIMIT 1")
        us, ub = call_as(asker_token, "POST", "/query", {"db_connection_id": connection_id, "database": DB, "sql": "SELECT id FROM t_small LIMIT 1"})
    finally:
        rs2, rb2 = call("PATCH", "/settings", original)
    restored = call("GET", "/settings")[1] or {}
    ok = (has_fields and ps1 == 200 and ps2 == 200 and kept == 1
          and rs == 429 and isinstance(rb, dict) and "this agent account" in rb.get("error", "") and "1 queries per minute" in rb.get("error", "")
          and us == 200 and rs2 == 200 and all(restored.get(k) == original.get(k) for k in agent_keys))
    check("G12 agent 的查詢上限可單獨設定：調低後 agent 被限流並說明是共用的上限，一般使用者不受影響，舊版存檔保留原值",
          [] if ok else [f"fields={has_fields} patch HTTP {ps1} {str(pb1)[:120]}; without HTTP {ps2} {str(pb2)[:120]} kept={kept}; agent HTTP {rs} {str(rb)[:160]}; user HTTP {us} {str(ub)[:100]}; restore HTTP {rs2} {str(rb2)[:120]}"])

    # G13：連線可以經由 agent 的公共範圍，也可以經由提問者自己的範圍。agent 帳號不需要掛著所有人會用到的連線：
    # 把 agent 的連線範圍拿掉後，提問者自己有的表照樣查得到；公共範圍的表（t_part）則因為 agent 碰不到這條連線而失效。
    call("PATCH", f"/users/{agent_id}", {"direct_db_connection_ids": []})
    own_s, own_b = ask("SELECT id FROM t_small LIMIT 1", as_asker)
    lost_s, lost_b = ask("SELECT id FROM t_part LIMIT 1", as_asker)
    none_s, none_b = ask("SELECT id FROM t_small LIMIT 1")
    listed_for = lambda headers: [c.get("id") for c in ((call_as(agent_token, "GET", "/query/connections", headers=headers)[1] or {}).get("connections") or [])]
    with_asker, without_asker = listed_for(as_asker), listed_for(None)
    meta_s, _ = call_as(agent_token, "GET", f"/db-connections/{connection_id}/metadata?database={DB}", headers=as_asker)
    meta_none_s, _ = call_as(agent_token, "GET", f"/db-connections/{connection_id}/metadata?database={DB}")
    call("PATCH", f"/users/{agent_id}", {"direct_db_connection_ids": [connection_id]})
    ok = (own_s == 200 and agent_part(own_b).get("requester_has_access") is True
          and lost_s == 403 and isinstance(lost_b, dict) and lost_b.get("code") == "agent_query_access_missing"
          and none_s == 403 and isinstance(none_b, dict) and none_b.get("code") == "agent_connection_not_in_scope" and "does not say who is asking" in none_b.get("error", "")
          and connection_id in with_asker and connection_id not in without_asker
          and meta_s == 200 and meta_none_s == 403)
    check("G13 agent 帳號沒有連線範圍時：提問者自己有的連線照樣能查、能列出、能看表；沒有提問者或只靠公共範圍則不行",
          [] if ok else [f"own HTTP {own_s} {str(own_b)[:140]}; public HTTP {lost_s} {str(lost_b)[:120]}; none HTTP {none_s} {str(none_b)[:160]}; "
                         f"listed with={connection_id in with_asker} without={connection_id in without_asker}; metadata HTTP {meta_s}/{meta_none_s}"])

    # G14：agent 帳號只能做白名單裡的事（查詢、列出連線與資料表、提交並追蹤工單），其餘一律拒絕並說明。
    # 白名單放在所有需要登入的 API 都會經過的檢查點，之後新增的 API 預設也是拒絕；一般使用者不受影響。
    refused = {
        "使用者管理": call_as(agent_token, "GET", "/users"),
        "設定": call_as(agent_token, "GET", "/settings"),
        "稽核日誌": call_as(agent_token, "GET", "/audit-logs"),
        "審批工單": call_as(agent_token, "POST", "/tickets/999999/approve", {}),
        "執行工單": call_as(agent_token, "POST", "/tickets/999999/execute", {}),
        "Redis 指令工單": call_as(agent_token, "POST", "/tickets", {"ticket_type": "redis_command", "title": "e2e", "sql_content": "PING", "db_connection_id": connection_id}, headers=as_asker),
    }
    wrong = [f"{name}: HTTP {st} {str(body)[:100]}" for name, (st, body) in refused.items()
             if not (st == 403 and isinstance(body, dict) and body.get("code") == "agent_not_allowed")]
    # 白名單內的呼叫不會被白名單擋下（各功能自己的權限檢查照舊，所以這裡只確認不是 agent_not_allowed）。
    for name, (st, body) in {
        "查詢歷史": call_as(agent_token, "GET", "/query/history?limit=1"),
        "常用查詢": call_as(agent_token, "GET", "/query/saved-queries"),
        "連線管理清單": call_as(agent_token, "GET", "/db-connections"),
        "變更計畫清單": call_as(agent_token, "GET", "/change-plans"),
        "變更計畫清單（以提問者的名義）": call_as(agent_token, "GET", "/change-plans", headers=as_asker),
        "撤回工單": call_as(agent_token, "POST", "/tickets/999999/withdraw", {}, headers=as_asker),
        "撤回變更計畫": call_as(agent_token, "POST", "/change-plans/999999/withdraw", {}, headers=as_asker),
    }.items():
        if isinstance(body, dict) and body.get("code") == "agent_not_allowed":
            wrong.append(f"{name} 應該在白名單內: HTTP {st} {str(body)[:100]}")
    for name, (st, body) in {
        "重試變更計畫": call_as(agent_token, "POST", "/change-plans/999999/retry", {}),
        "取消變更計畫": call_as(agent_token, "POST", "/change-plans/999999/cancel", {}),
    }.items():
        if not (st == 403 and isinstance(body, dict) and body.get("code") == "agent_not_allowed"):
            wrong.append(f"{name}: HTTP {st} {str(body)[:100]}")
    tl_s, _ = call_as(agent_token, "GET", "/tickets?limit=1", headers=as_asker)
    person_s, _ = call("GET", "/users")
    if tl_s != 200:
        wrong.append(f"agent 查看工單清單應該可以: HTTP {tl_s}")
    if person_s != 200:
        wrong.append(f"一般使用者不該受白名單影響: HTTP {person_s}")
    check("G14 agent 帳號只能做白名單內的事，其餘回 403 agent_not_allowed；一般使用者不受影響", wrong)

    # G15：提問者的權限和他自己登入平台時相同。管理員靠「全部權限」查資料，沒有逐張表的規則；透過 agent 問時
    # 也一樣查得到，稽核記為提問者自己有權限。用信箱對應提問者（union_id 對不到時的備援）。
    admin = next((u for u in ((call("GET", "/users")[1] or {}).get("users") or []) if u.get("username") == os.environ.get("MAESTRO_E2E_USER")), {})
    adm_s, adm_b = ask("SELECT id FROM t_order LIMIT 1", {"X-Maestro-Requester-Email": admin.get("email", ""), "X-Maestro-Chat-Type": "p2p"})
    check("G15 提問者是管理員：沒有公開的表也查得到，紀錄為提問者自己有權限",
          [] if adm_s == 200 and agent_part(adm_b).get("requester_has_access") is True and agent_part(adm_b).get("requester", {}).get("username") == admin.get("username")
          else [f"admin email={bool(admin.get('email'))}; HTTP {adm_s} {str(adm_b)[:260]}"])

    # G17：agent 以提問者的名義提交工單。提交者是提問者本人（之後的審批通知、撤回、權限都算在他身上），
    # 工單另外記下是哪個 agent 代為提交；用的是提問者自己的權限，所以他要有提交工單的權限。
    qa_body = {"ticket_type": "query_access", "db_connection_id": connection_id, "approved_duration_minutes": 60, "title": "e2e agent on behalf",
               "scope_mode": "table", "items": [{"database_name": DB, "table_name": "t_order"}]}
    ts_, tb_ = call_as(agent_token, "POST", "/tickets", qa_body, headers=private)
    made = (tb_ or {}).get("ticket") or tb_ or {}
    made_id = made.get("id")
    seen = (call("GET", f"/tickets/{made_id}")[1] or {}) if made_id else {}
    seen_ticket = seen.get("ticket") or seen
    viewed_s, _ = call_as(agent_token, "GET", f"/tickets/{made_id}", headers=private) if made_id else (0, None)
    trail = (call("GET", f"/audit-logs?actor_name={asker_name}&limit=30")[1] or {}).get("logs") or []
    def via_agent(entry):
        details = entry.get("details")
        if isinstance(details, str):
            try: details = json.loads(details)
            except ValueError: details = {}
        return (details or {}).get("via_agent") or {}
    logged = next((e for e in trail if e.get("resource_id") == made_id and via_agent(e).get("agent_name") == agent_name), None)
    wd_s, wd_b = call_as(agent_token, "POST", f"/tickets/{made_id}/withdraw", {}, headers=private) if made_id else (0, None)
    # 用 agent 的名字搜尋稽核，要找得到它以別人的名義做的事（紀錄的操作人是提問者）。
    by_agent = (call("GET", f"/audit-logs?actor_name={agent_name}&limit=50")[1] or {}).get("logs") or []
    found_by_agent = any(e.get("resource_id") == made_id and e.get("actor_name") == asker_name for e in by_agent)
    ok = (ts_ in (200, 201) and seen_ticket.get("submitter_id") == asker_id and seen_ticket.get("submitted_via_agent_id") == agent_id
          and seen_ticket.get("submitted_via_agent_name") == agent_name and found_by_agent
          and viewed_s == 200 and logged is not None and logged.get("actor_name") == asker_name and via_agent(logged).get("message_id") == "om_e2e" and wd_s == 200)
    check("G17 agent 以提問者的名義提交工單：提交者是提問者，工單與稽核記下代為提交的 agent，可以代為查看與撤回",
          [] if ok else [f"create HTTP {ts_} {str(tb_)[:160]}; submitter={seen_ticket.get('submitter_id')} via={seen_ticket.get('submitted_via_agent_id')} (asker {asker_id}, agent {agent_id}); "
                         f"via name={seen_ticket.get('submitted_via_agent_name')} found_by_agent={found_by_agent}; view HTTP {viewed_s}; audit={bool(logged)}; withdraw HTTP {wd_s} {str(wd_b)[:100]}"])

    # G18：agent 替提問者申請敏感資料存取與匯出。先以提問者的權限查一次，拿到的查詢憑證屬於提問者，
    # 再以他的名義提出申請；兩張工單的提交者都是提問者。測完撤回。
    q_s, q_b = ask("SELECT id, v FROM t_small ORDER BY id LIMIT 1", private)
    token_ = (q_b or {}).get("query_context_token") if isinstance(q_b, dict) else None
    base = {"db_connection_id": connection_id, "sql_content": "SELECT id, v FROM t_small ORDER BY id LIMIT 1", "database_name": DB, "query_context_token": token_, "reason": "e2e agent on behalf"}
    sa_s, sa_b = call_as(agent_token, "POST", "/query/sensitive-access", dict(base, approved_duration_minutes=60), headers=private)
    ex_s, ex_b = call_as(agent_token, "POST", "/exports", base, headers=private)
    filed = []
    for body in (sa_b, ex_b):
        t = (body or {}).get("ticket") or {} if isinstance(body, dict) else {}
        tid = t.get("id") or (body or {}).get("ticket_id") if isinstance(body, dict) else None
        if tid:
            full = (call("GET", f"/tickets/{tid}")[1] or {})
            filed.append((full.get("ticket") or full))
            call_as(agent_token, "POST", f"/tickets/{tid}/withdraw", {}, headers=private)
    # 本機的非敏感匯出會自動核准：核准後 agent 以提問者的名義下載檔案（之後由 agent 傳給提問者）。
    export_id = None
    if isinstance(ex_b, dict) and ex_b.get("ticket_id"):
        # agent 以提問者的名義查看工單，從工單詳情拿到匯出檔的編號與狀態。
        export_request = (call_as(agent_token, "GET", f"/tickets/{ex_b['ticket_id']}", headers=private)[1] or {}).get("export_request") or {}
        if export_request.get("status") == "ready":
            export_id = export_request.get("id")
    dl_status, dl_head = 0, ""
    if export_id:
        dl_req = urllib.request.Request(f"{BASE}/exports/{export_id}/download", headers={"Authorization": "Bearer " + agent_token, **private})
        try:
            with urllib.request.urlopen(dl_req, timeout=60) as resp:
                dl_status, dl_head = resp.status, resp.read(200).decode(errors="replace")
        except urllib.error.HTTPError as e:
            dl_status, dl_head = e.code, e.read(200).decode(errors="replace")
    # 同一個檔案，沒有帶提問者時不能下載（沒有人可以當下載者）。
    nobody_s, _ = call_as(agent_token, "GET", f"/exports/{export_id}/download") if export_id else (403, None)
    downloaded = export_id is None or (dl_status == 200 and "id" in (dl_head.splitlines() or [""])[0].lower() and nobody_s == 403)
    # 敏感存取是否成立取決於查詢有沒有敏感欄位：這句沒有，平台會以 4xx 說明不需要申請；重點是不再被白名單擋下。
    sa_ok = sa_s in (200, 201) or (isinstance(sa_b, dict) and sa_b.get("code") not in ("agent_not_allowed", "agent_requester_required") and sa_s in (400, 409, 422))
    ok = (q_s == 200 and bool(token_) and sa_ok and ex_s in (200, 201) and downloaded
          and all(t.get("submitter_id") == asker_id and t.get("submitted_via_agent_id") == agent_id for t in filed) and len(filed) >= 1)
    check("G18 agent 替提問者申請匯出與敏感資料存取：以提問者的名義提出，工單的提交者是提問者",
          [] if ok else [f"query HTTP {q_s} token={bool(token_)}; sensitive HTTP {sa_s} {str(sa_b)[:160]}; export HTTP {ex_s} {str(ex_b)[:200]}; filed={[(t.get('submitter_id'), t.get('submitted_via_agent_id')) for t in filed]}; download id={export_id} HTTP {dl_status} {dl_head[:80]!r}"])
    print(f"      (G18 匯出下載: export_id={export_id} HTTP {dl_status} 開頭={dl_head[:40]!r})")

    # G19：觀察模式下沒有帶提問者時，agent 仍以自己的名義提交工單，和標成 agent 之前一樣，不會因為發版而中斷。
    call("PATCH", f"/users/{agent_id}", {"agent_requester_mode": "observe"})
    ob_s, ob_b = call_as(agent_token, "POST", "/tickets", dict(qa_body, items=[{"database_name": DB, "table_name": "t_part"}]))
    ob_ticket = (ob_b or {}).get("ticket") or ob_b or {}
    if ob_ticket.get("id"):
        call_as(agent_token, "POST", f"/tickets/{ob_ticket['id']}/withdraw", {})
    call("PATCH", f"/users/{agent_id}", {"agent_requester_mode": "enforce"})
    check("G19 觀察模式、沒有提問者：agent 仍以自己的名義提交工單，行為與原本相同",
          [] if ob_s in (200, 201) and ob_ticket.get("submitter_id") == agent_id and not ob_ticket.get("submitted_via_agent_id") else [f"HTTP {ob_s} {str(ob_b)[:220]}"])

    # G20：查詢歷史與常用查詢是提問者的。agent 替他查的查詢記在他的歷史裡（他自己登入平台也看得到）；
    # agent 以他的名義存的常用查詢是他的。沒有帶提問者時（強制模式）不能讀，因為沒有「誰的歷史」。
    marker = f"e2e_hist_{int(time.time())}"
    ask(f"SELECT id AS {marker} FROM t_small LIMIT 1", private)
    hist_via = (call_as(agent_token, "GET", "/query/history?limit=20", headers=private)[1] or {})
    hist_own = (call_as(asker_token, "GET", "/query/history?limit=20")[1] or {})
    in_history = lambda body: any(marker in (e.get("sql_content") or "") for e in (body.get("items") or body.get("history") or []))
    sv_s, sv_b = call_as(agent_token, "POST", "/query/saved-queries", {"label": marker, "sql_content": "SELECT 1", "db_connection_id": connection_id}, headers=private)
    saved_own = (call_as(asker_token, "GET", "/query/saved-queries")[1] or {})
    saved_items = saved_own.get("items") or saved_own.get("saved_queries") or []
    mine = next((q for q in saved_items if q.get("label") == marker), None)
    if mine:
        call_as(agent_token, "DELETE", f"/query/saved-queries/{mine['id']}", headers=private)
    nobody_hist_s, nobody_hist_b = call_as(agent_token, "GET", "/query/history?limit=1")
    conn_list_s, conn_list_b = call_as(agent_token, "GET", "/db-connections", headers=private)
    ok = (in_history(hist_via) and in_history(hist_own) and sv_s in (200, 201) and mine is not None
          and nobody_hist_s == 403 and isinstance(nobody_hist_b, dict) and nobody_hist_b.get("code") == "agent_requester_required"
          and not (isinstance(conn_list_b, dict) and conn_list_b.get("code") in ("agent_not_allowed", "agent_requester_required")))
    check("G20 查詢歷史與常用查詢屬於提問者：agent 代查的查詢進到他的歷史，代存的常用查詢是他的；沒有提問者時不能讀",
          [] if ok else [f"history via agent={in_history(hist_via)} own={in_history(hist_own)} keys={list(hist_via.keys())[:4]}; save HTTP {sv_s} {str(sv_b)[:120]} listed={mine is not None} keys={list(saved_own.keys())[:4]}; "
                         f"no asker HTTP {nobody_hist_s} {str(nobody_hist_b)[:100]}; connections HTTP {conn_list_s} {str(conn_list_b)[:80]}"])

    # G21：agent 以提問者的名義建立變更計畫。提交者是提問者，計畫記下是哪個 agent 代為提交（只建立草稿，不送審）。
    pv_s, pv_b = call_as(agent_token, "POST", "/change-plans/preview", {"title": f"{TITLE} agent plan", "default_db_connection_id": connection_id, "default_database_name": DB,
                                                                       "sql_content": "ALTER TABLE t_small COMMENT = 'e2e agent plan';"}, headers=private)
    cp_s, cp_b, plan_seen = 0, None, {}
    if pv_s == 200 and isinstance(pv_b, dict) and pv_b.get("preview_hash"):
        cp_s, cp_b = call_as(agent_token, "POST", "/change-plans/", {"title": f"{TITLE} agent plan", "preview_hash": pv_b["preview_hash"], "stages": pv_b["stages"]}, headers=private)
        if cp_s in (200, 201) and isinstance(cp_b, dict) and cp_b.get("id"):
            plan_seen = call("GET", f"/change-plans/{cp_b['id']}")[1] or {}
            call_as(agent_token, "POST", f"/change-plans/{cp_b['id']}/withdraw", {}, headers=private)
    check("G21 agent 以提問者的名義建立變更計畫：提交者是提問者，計畫記下代為提交的 agent",
          [] if cp_s in (200, 201) and plan_seen.get("submitter_id") == asker_id and plan_seen.get("submitted_via_agent_id") == agent_id and plan_seen.get("submitted_via_agent_name") == agent_name
          else [f"preview HTTP {pv_s} {str(pv_b)[:160]}; create HTTP {cp_s} {str(cp_b)[:160]}; plan submitter={plan_seen.get('submitter_id')} via={plan_seen.get('submitted_via_agent_id')}/{plan_seen.get('submitted_via_agent_name')}"])

    # G22：未遮罩的敏感資料交給 agent 之後會留在聊天裡。平台收不回那則訊息，能做的是：告訴 agent 最晚何時撤回、
    # 記下這次交付、看它有沒有回報已撤回；沒有在期限內回報就寫入稽核，讓 DBA 看得到。
    for rule in (call("GET", "/masking-rules")[1] or {}).get("rules", []):
        if rule.get("column_name") == secret:
            call("DELETE", f"/masking-rules/{rule['id']}")
    rs_, rb_ = call("POST", "/masking-rules", {"column_name": secret, "match_type": "exact", "mask_mode": "full", "mask_config": {}})
    call("PATCH", f"/users/{asker_id}", {"direct_permissions": ["global.sensitive"]})
    settings_now = call("GET", "/settings")[1] or {}
    call("PATCH", "/settings", dict(settings_now, agent_unmasked_retention_minutes=1))
    disclosure_of = lambda body: agent_part(body).get("disclosure") or {}
    u1_s, u1_b = ask(masked_sql, private)       # 這一筆會回報已撤回
    u2_s, u2_b = ask(masked_sql, private)       # 這一筆故意不回報，等它逾期
    grp_s, grp_b = ask(masked_sql, as_asker)    # 群聊：遮罩，沒有交付紀錄
    call("PATCH", "/settings", settings_now)
    call("PATCH", f"/users/{asker_id}", {"direct_permissions": []})
    if isinstance(rb_, dict) and rb_.get("id"):
        call("DELETE", f"/masking-rules/{rb_['id']}")
    d1, d2 = disclosure_of(u1_b), disclosure_of(u2_b)
    pending_ids = lambda: [d.get("id") for d in ((call_as(agent_token, "GET", "/query/agent/disclosures")[1] or {}).get("disclosures") or [])]
    before = pending_ids()
    rc_s, rc_b = call_as(agent_token, "POST", f"/query/agent/disclosures/{d1.get('id')}/recalled", {"message_ids": ["om_reply_1"]})
    again_s, again_b = call_as(agent_token, "POST", f"/query/agent/disclosures/{d1.get('id')}/recalled", {})
    after = pending_ids()
    other_s, _ = call("POST", f"/query/agent/disclosures/{d2.get('id')}/recalled", {})   # 一般使用者不能替 agent 回報
    def overdue_logged():
        logs = (call("GET", "/audit-logs?action_type=agent_sensitive_recall_overdue&limit=20")[1] or {}).get("logs") or []
        return any(e.get("resource_id") == d2.get("id") for e in logs)
    overdue = bool(d2.get("id")) and bool(wait_for(overdue_logged, seconds=170))
    recalled_logged = any(e.get("resource_id") == d1.get("id") for e in ((call("GET", "/audit-logs?action_type=agent_sensitive_recalled&limit=20")[1] or {}).get("logs") or []))
    if d2.get("id"):
        call_as(agent_token, "POST", f"/query/agent/disclosures/{d2['id']}/recalled", {})
    ok = (rs_ in (200, 201) and u1_s == 200 and value(u1_b) == "1" and d1.get("id") and d1.get("recall_due_at") and 0 < d1.get("recall_after_seconds", 0) <= 60
          and "sensitive_unmasked_recall_required" in codes(u1_b) and d2.get("id") and d2.get("id") != d1.get("id")
          and grp_s == 200 and value(grp_b) == "****" and not disclosure_of(grp_b)
          and d1.get("id") in before and d2.get("id") in before
          and rc_s == 200 and rc_b.get("already_reported") is False and again_s == 200 and again_b.get("already_reported") is True
          and d1.get("id") not in after and d2.get("id") in after and other_s == 403 and recalled_logged and overdue)
    check("G22 未遮罩資料的收回：回應給收回期限並記錄交付，agent 回報後從待收回清單移除；逾期未回報會寫入稽核",
          [] if ok else [f"rule HTTP {rs_}; first HTTP {u1_s} {value(u1_b)} {d1} codes={codes(u1_b)}; second {d2}; group HTTP {grp_s} {value(grp_b)} {disclosure_of(grp_b)}; "
                         f"pending before={before} after={after}; recalled HTTP {rc_s} {rc_b} again HTTP {again_s} {again_b}; other HTTP {other_s}; recalled_logged={recalled_logged} overdue={overdue}"])

    restore_s, _ = call("PATCH", "/settings", agent_limits_before)
    check("G16 測試調高的 agent 查詢上限已還原", [] if restore_s == 200 else [f"restore HTTP {restore_s}"])

    # F2／F3：SQL Editor 管理模式。請求比語句先結束時，資料庫端的語句必須被終止；
    # 否則語句會在沒有人看著的情況下繼續執行（Testnet 曾在回報失敗後仍把 ALTER 跑完）。
    settings = call("GET", "/settings")[1] or {}
    timeout_seconds = int(settings.get("sql_editor_admin_app_timeout_seconds") or 0)
    acts, actb = call("POST", "/query/admin/activate", {"db_connection_id": connection_id, "password": os.environ.get("MAESTRO_E2E_PASSWORD")})
    if acts != 200:
        check("F2 管理模式（無法啟用，略過）", [] if acts in (403, 404) else [f"activate HTTP {acts} {actb}"])
        return
    if timeout_seconds >= 5:
        # 用戶端在平台逾時之前放棄，等同負載平衡器的閒置逾時或關掉瀏覽器分頁。
        cs, _ = call("POST", "/query/admin/execute", {"db_connection_id": connection_id, "sql": "DO SLEEP(61)", "query_execution_id": f"e2e-cut-{int(time.time())}"}, timeout=max(2, min(3, timeout_seconds - 2)))
        gone = wait_for(lambda: target_running("DO SLEEP(61)") == 0 or None, 4)
        check("F2 管理模式：請求被切斷時終止資料庫端的語句", [] if cs == 0 and gone else [f"client status={cs}, statements still running={target_running('DO SLEEP(61)')}"])
    else:
        check("F2 管理模式：請求被切斷（本機管理模式逾時小於 5 秒，略過）", [])
    if 0 < timeout_seconds <= 30:
        ts, tb = call("POST", "/query/admin/execute", {"db_connection_id": connection_id, "sql": "DO SLEEP(62)", "query_execution_id": f"e2e-timeout-{int(time.time())}"}, timeout=timeout_seconds + 30)
        gone = wait_for(lambda: target_running("DO SLEEP(62)") == 0 or None, 4)
        ok = ts == 408 and isinstance(tb, dict) and tb.get("code") == "admin_statement_timeout" and tb.get("timeout_seconds") == timeout_seconds and "may still have completed" in tb.get("error", "") and gone
        check("F3 管理模式逾時：終止語句，並以代碼與秒數說明結果不確定和下一步", [] if ok else [f"HTTP {ts} {tb}; still running={target_running('DO SLEEP(62)')}"])
    else:
        check(f"F3 管理模式逾時（本機逾時設定為 {timeout_seconds} 秒，超過 30 秒不等待，略過）", [])


PG_ACCEPTED = [
    # (ticket type, statements separated by ";", verification query on the target, expected output)
    ("ddl", "CREATE INDEX idx_orders_user ON orders (user_id)", "SELECT indisvalid FROM pg_index WHERE indexrelid = 'idx_orders_user'::regclass", "t"),
    # CONCURRENTLY cannot run inside a transaction block: each statement of a DDL ticket must run on its own.
    ("ddl", "CREATE INDEX CONCURRENTLY idx_o_status ON orders (status); CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uk_users_email ON users (email)",
     "SELECT count(*) FROM pg_index WHERE indexrelid IN ('idx_o_status'::regclass, 'uk_users_email'::regclass) AND indisvalid", "2"),
    ("ddl", "REINDEX INDEX CONCURRENTLY idx_orders_user; ALTER INDEX idx_orders_user RENAME TO idx_orders_user_id; DROP INDEX CONCURRENTLY IF EXISTS idx_o_status",
     "SELECT coalesce(to_regclass('idx_orders_user_id')::text, '-') || ' ' || coalesce(to_regclass('idx_o_status')::text, 'gone')", "idx_orders_user_id gone"),
    ("ddl", "ALTER TABLE orders ADD COLUMN note text; ALTER TABLE users RENAME COLUMN name TO full_name; COMMENT ON COLUMN orders.note IS 'free text'",
     "SELECT count(*) FROM information_schema.columns WHERE (table_name, column_name) IN (('orders', 'note'), ('users', 'full_name'))", "2"),
    ("ddl", "CREATE SEQUENCE seq_order_no START 1000; ALTER SEQUENCE seq_order_no RESTART WITH 5000", "SELECT nextval('seq_order_no')", "5000"),
    ("ddl", "CREATE VIEW v_orders AS SELECT id, user_id FROM orders; CREATE OR REPLACE VIEW v_orders AS SELECT id, user_id, amount FROM orders",
     "SELECT count(*) FROM information_schema.columns WHERE table_name = 'v_orders'", "3"),
    ("ddl", "CREATE MATERIALIZED VIEW mv_user_total AS SELECT user_id, sum(amount) AS total FROM orders GROUP BY user_id; CREATE UNIQUE INDEX uk_mv_user ON mv_user_total (user_id); REFRESH MATERIALIZED VIEW CONCURRENTLY mv_user_total",
     "SELECT count(*) > 0 FROM mv_user_total", "t"),
    ("ddl", "CREATE TYPE order_status AS ENUM ('new', 'paid'); ALTER TYPE order_status ADD VALUE 'cancelled'; CREATE SCHEMA reporting; CREATE TABLE reporting.daily (d date PRIMARY KEY, n bigint)",
     "SELECT (SELECT count(*) FROM pg_enum WHERE enumtypid = 'order_status'::regtype) || ' ' || to_regclass('reporting.daily')", "3 reporting.daily"),
    ("ddl", "CREATE FUNCTION f_touch() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN NEW.created_at := now(); RETURN NEW; END $$; CREATE TRIGGER trg_touch BEFORE UPDATE ON orders FOR EACH ROW EXECUTE FUNCTION f_touch()",
     "SELECT count(*) FROM pg_trigger WHERE tgname = 'trg_touch'", "1"),
    ("ddl", "CREATE TABLE orders_copy AS SELECT * FROM orders WHERE id <= 10", "SELECT count(*) FROM orders_copy", "10"),
    ("dml", "INSERT INTO users (id, email) VALUES (1, 'c@x.io') ON CONFLICT (id) DO UPDATE SET email = EXCLUDED.email", "SELECT email FROM users WHERE id = 1", "c@x.io"),
    ("dml", "UPDATE orders o SET status = 'vip' FROM users u WHERE u.id = o.user_id AND u.id = 5", "SELECT count(*) > 0 FROM orders WHERE status = 'vip'", "t"),
    # Reads as a SELECT but deletes a row: it is a data change and belongs in a DML ticket.
    ("dml", "WITH gone AS (DELETE FROM orders WHERE id = 7 RETURNING *) SELECT count(*) FROM gone", "SELECT count(*) FROM orders WHERE id = 7", "0"),
    ("dml", "MERGE INTO users u USING (SELECT 2001 AS id, 'm@x.io' AS email) s ON u.id = s.id WHEN MATCHED THEN UPDATE SET email = s.email WHEN NOT MATCHED THEN INSERT (id, email) VALUES (s.id, s.email)",
     "SELECT email FROM users WHERE id = 2001", "m@x.io"),
    # 建庫、刪庫與 MySQL 一樣走 DDL 工單；刪庫不能在交易裡執行，DDL 工單逐句執行。
    ("ddl", "CREATE DATABASE e2e_tmp_db", "SELECT count(*) FROM pg_database WHERE datname = 'e2e_tmp_db'", "1"),
    ("ddl", "DROP DATABASE IF EXISTS e2e_tmp_db", "SELECT count(*) FROM pg_database WHERE datname = 'e2e_tmp_db'", "0"),
]

# 審查要擋下的危險寫法（rule, ticket type, sql）：CTE 裡沒有 WHERE 的 DELETE 看起來像 SELECT，但會刪掉整張表。
PG_RULE_HITS = [
    ("dml_no_where", "dml", "WITH gone AS (DELETE FROM orders RETURNING 1) SELECT count(*) FROM gone"),
    ("dml_no_where", "dml", "WITH changed AS (UPDATE users SET name = 'x' RETURNING id) SELECT * FROM changed"),
]

PG_REFUSED = [
    # (ticket type, sql, what the refusal must say)
    ("ddl", "GRANT SELECT ON orders TO PUBLIC", "Ask a DBA to apply them"),
    ("ddl", "VACUUM (ANALYZE) orders", "SQL Editor admin mode"),
    ("ddl", "ALTER SYSTEM SET work_mem = '1GB'", "managed by DBAs outside tickets"),
    ("ddl", "UPDATE orders SET status = 'x' WHERE id = 1", "submit it in a DML ticket"),
    ("dml", "TRUNCATE orders", "submit it in a DDL ticket"),
    ("dml", "DO $$ BEGIN UPDATE orders SET status = 'done' WHERE id = 9; END $$", "plain SQL statements"),
    ("dml", "BEGIN; UPDATE orders SET status = 'paid' WHERE id = 11; COMMIT", "Remove BEGIN / COMMIT / ROLLBACK"),
    ("dml", "SELECT setval('seq_order_no', 9000)", "ALTER SEQUENCE ... RESTART WITH n in a DDL ticket"),
    ("dml", "COPY users (id, email) FROM STDIN", "Use INSERT statements"),
    # 改名與改 owner 只接受表層級的物件；改角色名稱會清掉它的 MD5 密碼，讓應用程式登不進去。
    ("ddl", "ALTER ROLE postgres RENAME TO app2", "not roles, databases, schemas, tablespaces"),
    ("ddl", "ALTER DATABASE e2e_app OWNER TO postgres", "Ask a DBA to apply this"),
    ("ddl", "CREATE SCHEMA s2 GRANT ALL ON TABLE public.users TO PUBLIC", "Create the schema without the GRANT"),
]


def pg_rule_engines(pg_id):
    """PG1–PG3: PostgreSQL 審查規則與 MySQL 分開設定。關掉其中一邊的 dml_no_where，另一邊仍要照常擋下。"""
    names = {r["rule_name"] for r in must(*call("GET", "/sql-review-rules?engine=postgresql"), "list PostgreSQL rules")["rules"]}
    want, unwanted = {"dml_no_where", "pg_blocking_ddl"}, {"ddl_no_comment", "require_utf8mb4", "require_innodb"}
    check("PG1 PostgreSQL 分頁只列 PostgreSQL 有作用的規則",
          [] if want <= names and not names & unwanted else [f"rules={sorted(names)}"])
    mysql_names = {r["rule_name"] for r in must(*call("GET", "/sql-review-rules?engine=mysql"), "list MySQL rules")["rules"]}
    check("PG1b pg_blocking_ddl 不再出現在 MySQL 的規則", [] if "pg_blocking_ddl" not in mysql_names else ["pg_blocking_ddl listed for mysql"])

    def pg_codes():
        _, b = call("POST", "/tickets/review", {"sql_content": "DELETE FROM orders", "ticket_type": "dml", "db_connection_id": pg_id, "database_name": "e2e_app"})
        return [i.get("code") for r in (b.get("results", []) if isinstance(b, dict) else []) for i in r.get("issues") or []]

    def mysql_codes():
        _, b = call("POST", "/tickets/review", {"sql_content": "DELETE FROM t_small", "ticket_type": "dml", "db_connection_id": connection_id, "database_name": DB})
        return [i.get("code") for r in (b.get("results", []) if isinstance(b, dict) else []) for i in r.get("issues") or []]

    try:
        must(*call("PATCH", "/sql-review-rules/dml_no_where?engine=postgresql", {"enabled": False}), "turn PostgreSQL dml_no_where off")
        pg, my = pg_codes(), mysql_codes()
        check("PG2 關掉 PostgreSQL 的 dml_no_where：PostgreSQL 不再檢查，MySQL 仍擋下",
              [] if "dml_no_where" not in pg and "dml_no_where" in my else [f"pg={pg} mysql={my}"])
        must(*call("PATCH", "/sql-review-rules/dml_no_where?engine=postgresql", {"enabled": True}), "turn PostgreSQL dml_no_where on")
        set_rule("dml_no_where", RULE_BASELINE["dml_no_where"][0], enabled=False)
        pg, my = pg_codes(), mysql_codes()
        check("PG3 關掉 MySQL 的 dml_no_where：MySQL 不再檢查，PostgreSQL 仍擋下",
              [] if "dml_no_where" in pg and "dml_no_where" not in my else [f"pg={pg} mysql={my}"])
    finally:
        set_rule("dml_no_where", RULE_BASELINE["dml_no_where"][0])
        set_rule("dml_no_where", PG_RULE_BASELINE["dml_no_where"][0], engine="postgresql")


def pg_query(sql):
    container = os.environ.get("E2E_PG_CONTAINER", "maestro-sql-review-e2e-pg")
    out = subprocess.run(["docker", "exec", container, "psql", "-U", "postgres", "-d", "e2e_app", "-At", "-c", sql], capture_output=True, text=True, timeout=30)
    return out.stdout.strip()


def pg_hold(statements, seconds):
    """在目標庫另開一條連線執行 statements 後睡 seconds 秒才提交，模擬佔住鎖或未提交的交易。"""
    container = os.environ.get("E2E_PG_CONTAINER", "maestro-sql-review-e2e-pg")
    args = ["docker", "exec", container, "psql", "-U", "postgres", "-d", "e2e_app", "-q", "-c", "BEGIN"]
    for statement in statements:
        args += ["-c", statement]
    args += ["-c", f"SELECT pg_sleep({seconds})", "-c", "COMMIT"]
    holder = subprocess.Popen(args, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    time.sleep(1.0)  # 等它真的拿到鎖
    return holder


def pg_safety(pg_id):
    """PostgreSQL DDL 的保護：審查提醒會擋住讀寫的寫法、執行時等鎖有上限且可重試、
    CONCURRENTLY 不受等鎖上限影響、CREATE INDEX CONCURRENTLY 失敗後提示殘留的 INVALID 索引。"""
    def review(sql):
        s, b = call("POST", "/tickets/review", {"sql_content": sql, "ticket_type": "ddl", "db_connection_id": pg_id, "database_name": "e2e_app"})
        results = b.get("results", []) if isinstance(b, dict) else []
        seen_issues.extend(i for r in results for i in r.get("issues") or [])
        return s, [(r.get("seq"), i.get("code"), i.get("level")) for r in results for i in r.get("issues") or [] if (i.get("code") or "").startswith("pg_blocking_ddl")]

    advice = [
        ("CREATE INDEX idx_w1 ON orders (amount)", "pg_blocking_ddl.create_index"),
        ("REINDEX INDEX orders_pkey", "pg_blocking_ddl.reindex"),
        ("REFRESH MATERIALIZED VIEW mv_user_total", "pg_blocking_ddl.refresh_matview"),
        ("ALTER TABLE orders ALTER COLUMN status TYPE varchar(64)", "pg_blocking_ddl.alter_column_type"),
        ("ALTER TABLE users ALTER COLUMN full_name SET NOT NULL", "pg_blocking_ddl.set_not_null"),
        ("ALTER TABLE orders ADD CONSTRAINT ck_w CHECK (amount >= 0)", "pg_blocking_ddl.add_constraint"),
    ]
    problems = []
    for sql, code in advice:
        s, found = review(sql)
        if s != 200 or [(c, level) for _, c, level in found] != [(code, "warn")]:
            problems.append(f"{sql}: HTTP {s} {found}, want a warning {code}")
    quiet = ["CREATE INDEX CONCURRENTLY idx_w2 ON orders (amount)", "ALTER TABLE orders ADD CONSTRAINT ck_w2 CHECK (amount >= 0) NOT VALID",
             "ALTER TABLE orders ADD COLUMN w3 text", "REINDEX INDEX CONCURRENTLY orders_pkey",
             # 同一張單新建的表還沒有人在用，在它上面建索引不必加 CONCURRENTLY。
             "CREATE TABLE fresh (id bigint PRIMARY KEY, v text); CREATE INDEX idx_fresh_v ON fresh (v)"]
    for sql in quiet:
        s, found = review(sql)
        if s != 200 or found:
            problems.append(f"{sql}: HTTP {s} must not be reported, got {found}")
    check("PS1 審查提醒會擋住讀寫的 DDL 寫法並給出替代做法；不擋的寫法與本單新建的表不提醒", problems)

    # PS5：對索引操作的語句（REINDEX INDEX、DROP INDEX、ALTER INDEX）SQL 裡沒有表名，
    # 審查要到目標庫查出索引所屬的表並顯示；不能把索引名稱當成表名。
    def review_tables(sql):
        s, b = call("POST", "/tickets/review", {"sql_content": sql, "ticket_type": "ddl", "db_connection_id": pg_id, "database_name": "e2e_app"})
        results = b.get("results", []) if isinstance(b, dict) else []
        return sorted({t.get("table_name") for r in results for t in r.get("tables") or []})
    problems = []
    for sql, want in (("REINDEX INDEX CONCURRENTLY orders_pkey", ["orders"]), ("DROP INDEX CONCURRENTLY uk_users_email", ["users"]),
                      ("ALTER INDEX orders_pkey RENAME TO orders_pk", ["orders"]), ("DROP VIEW v_orders", []), ("DROP INDEX no_such_index", [])):
        got = review_tables(sql)
        if got != want:
            problems.append(f"{sql}: tables={got}, want {want}")
    check("PS5 對索引操作的語句顯示索引所屬的表，不把索引或 view 名稱當成表名", problems)

    settings = call("GET", "/settings")[1] or {}
    wait_seconds = int(settings.get("ddl_native_lock_wait_timeout_seconds") or 0)
    if not 0 < wait_seconds <= 10:
        check(f"PS2 等鎖上限（本機 DDL 等鎖秒數為 {wait_seconds}，超過 10 秒不等待，略過）", [])
        return

    def file_and_run(title, sql):
        s, b = call("POST", "/tickets/", {"title": f"{TITLE} pg {title}", "ticket_type": "ddl", "db_connection_id": pg_id, "database_name": "e2e_app", "sql_content": sql})
        if s >= 300:
            return None, f"create HTTP {s} {b}"
        no = b["ticket_no"]
        if ticket_status(no) == "pending_review":
            call("POST", f"/tickets/{no}/approve", {"comment": "e2e"})
        if ticket_status(no) == "pending_execution":
            call("POST", f"/tickets/{no}/execute", {"comment": "e2e"})
        return no, ""
    done = lambda no, seconds=60: wait_for(lambda: (lambda st: st if st in ("completed", "failed", "stopped") else None)(ticket_status(no)), seconds)

    # PS2：表被別的連線鎖住時，ALTER 在等鎖上限後放棄（沒有改到任何東西），鎖放開後可以重試成功。
    holder = pg_hold(["LOCK TABLE users IN ACCESS EXCLUSIVE MODE"], wait_seconds + 6)
    started = time.time()
    no, err = file_and_run("lock timeout", "ALTER TABLE users ADD COLUMN lock_probe int")
    problems = [err] if err else []
    if no:
        final = done(no)
        waited = time.time() - started
        row = (ticket_detail(no).get("executions") or [{}])[0]
        if final != "failed" or row.get("interruption_reason") != "lock_wait_timeout":
            problems.append(f"ticket={final} reason={row.get('interruption_reason')} error={(row.get('error_msg') or '')[:160]}")
        if waited > wait_seconds + 5:
            problems.append(f"gave up after {waited:.1f}s, want about {wait_seconds}s")
        if pg_query("SELECT count(*) FROM information_schema.columns WHERE table_name = 'users' AND column_name = 'lock_probe'") != "0":
            problems.append("the timed-out statement must not have changed the table")
        holder.wait(timeout=wait_seconds + 20)
        rs, rb = call("POST", f"/tickets/{no}/executions/{row.get('id')}/retry-lock-wait")
        retried = done(no)
        if rs != 200 or retried != "completed" or pg_query("SELECT count(*) FROM information_schema.columns WHERE table_name = 'users' AND column_name = 'lock_probe'") != "1":
            problems.append(f"retry HTTP {rs} {str(rb)[:160]} ticket={retried}")
    else:
        holder.wait(timeout=wait_seconds + 20)
    check("PS2 PostgreSQL DDL 等鎖有上限：逾時後標為等鎖逾時、表未被改動，鎖放開後重試成功", problems)

    # PS3：CONCURRENTLY 的語句本來就是慢慢等、不擋別人，不能套用等鎖上限；
    # 否則一有未提交的交易就會逾時，而且留下 INVALID 的索引。
    holder = pg_hold(["UPDATE orders SET status = status WHERE id = 1"], wait_seconds + 3)
    started = time.time()
    no, err = file_and_run("concurrently waits", "CREATE INDEX CONCURRENTLY idx_orders_wait ON orders (created_at)")
    problems = [err] if err else []
    if no:
        final = done(no, wait_seconds + 60)
        waited = time.time() - started
        valid = pg_query("SELECT indisvalid FROM pg_index WHERE indexrelid = 'idx_orders_wait'::regclass")
        if final != "completed" or valid != "t":
            problems.append(f"ticket={final} index valid={valid!r} {[(e.get('error_msg') or '')[:200] for e in ticket_detail(no).get('executions') or []]}")
        if waited < wait_seconds:
            problems.append(f"finished in {waited:.1f}s: the open transaction did not make it wait, so the case proves nothing")
    holder.wait(timeout=wait_seconds + 30)
    check("PS3 CREATE INDEX CONCURRENTLY 不套用等鎖上限：等未提交的交易結束後照常完成", problems)

    # PS4：CREATE INDEX CONCURRENTLY 失敗會留下 INVALID 的索引；工單要指出索引名稱與處理方式。
    no, err = file_and_run("invalid index", "CREATE UNIQUE INDEX CONCURRENTLY uk_orders_status ON orders (status)")
    problems = [err] if err else []
    if no:
        final = done(no)
        message = (ticket_detail(no).get("executions") or [{}])[0].get("error_msg") or ""
        invalid = pg_query("SELECT count(*) FROM pg_index WHERE indexrelid = 'uk_orders_status'::regclass AND NOT indisvalid")
        if final != "failed" or invalid != "1":
            problems.append(f"ticket={final} invalid indexes={invalid} (the case needs duplicate values in orders.status)")
        for want in ("INVALID index", "uk_orders_status", "DROP INDEX CONCURRENTLY", "REINDEX INDEX CONCURRENTLY"):
            if want not in message:
                problems.append(f"error message lacks {want!r}: {message[:300]}")
    check("PS4 CREATE INDEX CONCURRENTLY 失敗後指出殘留的 INVALID 索引與處理方式", problems)


def mixed_engine_plan(pg_id):
    """變更計畫跨 MySQL 與 PostgreSQL：MySQL 的 DDL 階段執行完後，計畫要能繼續走到 PostgreSQL 階段。

    含 PostgreSQL 項目的計畫每一輪都會重新預審；已執行的 MySQL DDL 不能再對真實表套一次
    （Duplicate column），否則計畫會被自己卡成 needs_admin_attention。
    """
    plan = {"title": f"{TITLE} PC1 mixed engines", "description": "", "stages": [
        {"position": 1, "name": "mysql", "items": [{"position": 1, "ticket_type": "ddl", "db_connection_id": connection_id, "database_name": DB, "title": f"{TITLE} PC1 mysql", "description": "",
                                                    "sql_content": "ALTER TABLE t_order ADD COLUMN pc1_flag TINYINT UNSIGNED NOT NULL DEFAULT 0 COMMENT 'mixed engine plan'"}]},
        {"position": 2, "name": "postgres", "items": [{"position": 1, "ticket_type": "ddl", "db_connection_id": pg_id, "database_name": "e2e_app", "title": f"{TITLE} PC1 pg", "description": "",
                                                       "sql_content": "ALTER TABLE users ADD COLUMN pc1_flag boolean NOT NULL DEFAULT false"}]},
    ]}
    label = "PC1 跨 MySQL／PostgreSQL 的變更計畫：等待期間不碰目標庫，MySQL 階段後能走到完成"
    reads_before_preview = target_table_definition_reads()
    s, preview = call("POST", "/change-plans/preview", plan)
    if s != 200:
        check(label, [f"preview HTTP {s} {json.dumps(preview, ensure_ascii=False)[:300]}"])
        return
    plan_id = must(*call("POST", "/change-plans/", {**plan, "preview_hash": preview["preview_hash"]}), "PC1 create plan")["id"]
    must(*call("POST", f"/change-plans/{plan_id}/submit", {"preview_hash": preview["preview_hash"]}), "PC1 submit plan")

    def read():
        return must(*call("GET", f"/change-plans/{plan_id}"), "PC1 get plan")
    problems = []
    mysql_ticket = str(read()["stages"][0]["items"][0]["ticket_id"])
    # 計畫等待審批期間，協調程式每 2 秒重新檢查一次；這個檢查不能再到目標 MySQL 讀表結構重驗。
    before = target_table_definition_reads()
    if before == reads_before_preview:
        problems.append("the counter did not see the preview read the target; the check below proves nothing")
    time.sleep(7)
    reads = target_table_definition_reads() - before
    if reads:
        problems.append(f"the waiting plan read table definitions from the target {reads} times in 7s")
    approve_and_execute(mysql_ticket)
    done = wait_for(lambda: ticket_status(mysql_ticket) in ("completed", "failed") and ticket_status(mysql_ticket))
    if done != "completed":
        problems.append(f"MySQL stage ticket={done}")
    wait_for(lambda: read()["stages"][1]["items"][0].get("ticket_id"), 30)
    time.sleep(7)  # 讓協調程式再跑幾輪（每 2 秒一輪），重審就是在這裡把計畫卡住的
    plan_now = read()
    if plan_now["status"] != "active" or plan_now["stages"][1]["status"] != "active":
        problems.append(f"after the MySQL stage: plan={plan_now['status']} stage2={plan_now['stages'][1]['status']} {plan_now.get('blocked_reason_code') or plan_now.get('failure_code') or ''} {str(plan_now.get('failure_summary') or plan_now.get('blocked_reason') or '')[:200]}")
    pg_ticket = plan_now["stages"][1]["items"][0].get("ticket_id")
    if pg_ticket:
        approve_and_execute(str(pg_ticket))
        wait_for(lambda: read()["status"] in ("completed", "failed", "needs_admin_attention"), 60)
    final = read()["status"]
    if final != "completed":
        problems.append(f"plan ended as {final}")
    if pg_query("SELECT count(*) FROM information_schema.columns WHERE table_name = 'users' AND column_name = 'pc1_flag'") != "1":
        problems.append("PostgreSQL column was not added")
    check(label, problems, json.dumps(read(), ensure_ascii=False)[:600])


def group_p():
    """PostgreSQL 工單：常用的 DDL／DML 都要能審查並實際執行；不接受的語句要說明原因與下一步。"""
    name = os.environ.get("E2E_PG_CONNECTION_NAME", "sql-review-e2e pg")
    connections = must(*call("GET", "/db-connections"), "list connections").get("connections", [])
    pg_id = next((c["id"] for c in connections if c["name"] == name), None)
    if pg_id is None:
        s, b = call("POST", "/db-connections", {
            "name": name, "db_type": "postgres", "host": os.environ.get("E2E_TARGET_HOST", "host.docker.internal"),
            "port": int(os.environ.get("E2E_PG_PORT", "15440")), "username": "postgres",
            "password": os.environ.get("E2E_PG_PASSWORD", "e2e_pg"), "ssl_mode": "disable", "database_name": "e2e_app",
        })
        if s >= 300:
            check("P0 建立 PostgreSQL 連線", [f"HTTP {s} {b}"])
            return
        pg_id = b["id"]
    if pg_query("SELECT 1") != "1":
        check("P0 PostgreSQL 目標庫（未啟動，略過 P 組；請用 run.sh 執行）", [])
        return

    for index, (ticket_type, sql, verify, want) in enumerate(PG_ACCEPTED, 1):
        label = f"P{index} {ticket_type.upper()} {sql[:58]}"
        s, b = call("POST", "/tickets/", {"title": f"{TITLE} pg {index}", "ticket_type": ticket_type, "db_connection_id": pg_id, "database_name": "e2e_app", "sql_content": sql})
        if s >= 300:
            check(label, [f"not accepted: HTTP {s} {json.dumps(b, ensure_ascii=False)[:300]}"])
            continue
        no = b["ticket_no"]
        if ticket_status(no) == "pending_review":
            call("POST", f"/tickets/{no}/approve", {"comment": "e2e"})
        if ticket_status(no) == "pending_execution":
            call("POST", f"/tickets/{no}/execute", {"comment": "e2e"})
        final = wait_for(lambda: (lambda st: st if st in ("completed", "failed", "stopped") else None)(ticket_status(no)), 120)
        got = pg_query(verify)
        problems = []
        if final != "completed":
            problems.append(f"ticket={final} {[(e.get('seq'), e.get('status'), (e.get('error_msg') or '')[:160]) for e in ticket_detail(no).get('executions') or [] if e.get('status') != 'completed']}")
        if got != want:
            problems.append(f"target shows {got!r}, want {want!r}")
        check(label, problems)

    pg_safety(pg_id)
    mixed_engine_plan(pg_id)

    for index, (rule, ticket_type, sql) in enumerate(PG_RULE_HITS, 1):
        s, b = call("POST", "/tickets/review", {"sql_content": sql, "ticket_type": ticket_type, "db_connection_id": pg_id, "database_name": "e2e_app"})
        codes = [i.get("code") for r in (b.get("results", []) if isinstance(b, dict) else []) for i in r.get("issues") or []]
        check(f"PW{index} 審查擋下 CTE 裡沒有 WHERE 的修改：{sql[:44]}", [] if rule in codes else [f"HTTP {s} codes={codes}"])

    pg_rule_engines(pg_id)

    # PostgreSQL 不能刪除目前連著的資料庫：審查就擋下並說明要改選其他資料庫，不等到執行才失敗。
    _, b = call("POST", "/tickets/review", {"sql_content": "DROP DATABASE e2e_app", "ticket_type": "ddl", "db_connection_id": pg_id, "database_name": "e2e_app"})
    issues = [(r.get("status"), i.get("code")) for r in (b.get("results", []) if isinstance(b, dict) else []) for i in r.get("issues") or []]
    check("PD1 刪除工單連著的資料庫：審查擋下並說明要改選資料庫",
          [] if ("error", "pg_drop_database.connected_database") in issues else [f"issues={issues}"])
    seen_issues.extend(i for r in (b.get("results", []) if isinstance(b, dict) else []) for i in r.get("issues") or [])
    # pg_blocking_ddl 的兩個漏報（Andy MR !166 第 7 項）：ADD UNIQUE 不帶 USING INDEX 會在 ACCESS EXCLUSIVE 下建索引；
    # CREATE TABLE IF NOT EXISTS 的表可能早已存在，在它上面建索引仍要提醒加 CONCURRENTLY。
    for label, sql, seq, code in (
        ("PB1 ADD UNIQUE 未帶 USING INDEX 要提醒", "ALTER TABLE users ADD CONSTRAINT uk_pb1 UNIQUE (email)", 1, "pg_blocking_ddl.add_unique_index"),
        ("PB2 CREATE TABLE IF NOT EXISTS 後在既有表上建索引仍要提醒", "CREATE TABLE IF NOT EXISTS orders (id bigint);\nCREATE INDEX idx_pb2 ON orders (user_id)", 2, "pg_blocking_ddl.create_index"),
    ):
        _, b = call("POST", "/tickets/review", {"sql_content": sql, "ticket_type": "ddl", "db_connection_id": pg_id, "database_name": "e2e_app"})
        results = b.get("results", []) if isinstance(b, dict) else []
        seen_issues.extend(i for r in results for i in r.get("issues") or [])
        found = [(r.get("seq"), i.get("code")) for r in results for i in r.get("issues") or []]
        check(label, [] if (seq, code) in found else [f"issues={found}"])

    # 不接受的語句要逐句標示：以前只標第一句，後面同樣會被擋的語句卻顯示「通過」。
    _, b = call("POST", "/tickets/review", {"sql_content": "VACUUM orders;\nCREATE TABLE pd2_ok (id int);\nVACUUM users", "ticket_type": "ddl", "db_connection_id": pg_id, "database_name": "e2e_app"})
    by_seq = {}
    for r in (b.get("results", []) if isinstance(b, dict) else []):
        by_seq.setdefault(r.get("seq"), set()).add(r.get("status"))
    messages = " ".join(r.get("message") or "" for r in (b.get("results", []) if isinstance(b, dict) else []))
    check("PD2 每一句不接受的語句都標為錯誤，訊息寫出語句而非內部分類",
          [] if "error" in by_seq.get(1, set()) and "error" in by_seq.get(3, set()) and "error" not in by_seq.get(2, set())
          and "Statement 3 (VACUUM)" in messages and "unknown" not in messages else [f"statuses={by_seq} message={messages[:300]}"])

    for index, (ticket_type, sql, want) in enumerate(PG_REFUSED, 1):
        s, b = call("POST", "/tickets/review", {"sql_content": sql, "ticket_type": ticket_type, "db_connection_id": pg_id, "database_name": "e2e_app"})
        text = json.dumps(b, ensure_ascii=False)
        s2, _ = call("POST", "/tickets/", {"title": f"{TITLE} pg refused {index}", "ticket_type": ticket_type, "db_connection_id": pg_id, "database_name": "e2e_app", "sql_content": sql})
        check(f"PR{index} {ticket_type.upper()} 不接受並說明原因與下一步：{sql[:44]}",
              [] if want in text and s2 >= 400 else [f"review HTTP {s} {text[:300]}; create HTTP {s2}"])


GROUPS = {"A": group_a, "B": group_b, "C": group_c, "D": group_d, "F": group_f, "P": group_p}


def group_u():
    """平台用不了的連線：連不上（424 target_unreachable）與帳號被拒（422 target_account_rejected）要分得出來。

    兩者都不是平台故障，所以不能回 5xx（502／503／504 還會讓前端跳出「服務暫時無法使用」）；也不是使用者的
    SQL 有問題，所以不能只回一句 query failed。訊息要寫出連線名稱與下一步，不能帶出撥接的位址。
    """
    host = os.environ.get("E2E_TARGET_HOST", "host.docker.internal")
    port = int(os.environ.get("E2E_TARGET_PORT", "13330"))
    closed = int(os.environ.get("E2E_CLOSED_PORT", "13999"))
    password = os.environ.get("E2E_TARGET_PASSWORD", "e2e_root")
    stamp = int(time.time())

    def mysql_connection(port, password):
        return {"db_type": "mysql", "host": host, "port": port, "username": "root", "password": password, "readwrite_username": "root", "readwrite_password": password,
                "ops_username": "root", "ops_password": password, "rollback_username": "root", "rollback_password": password}
    cases = [
        ("U1 MySQL 連不上", mysql_connection(closed, password), 424, "target_unreachable", "Cannot reach the database", "cannot reach the database", "full"),
        ("U2 MySQL 密碼錯", mysql_connection(port, "not-the-password"), 422, "target_account_rejected", "rejected the platform's", "the database rejected this account", "full"),
        ("U3 PostgreSQL 連不上", {"db_type": "postgres", "host": host, "port": closed, "username": "postgres", "password": "x", "ssl_mode": "disable", "database_name": "e2e_app"},
         424, "target_unreachable", "Cannot reach the database", "cannot reach the database", "sql"),
        ("U4 PostgreSQL 密碼錯", {"db_type": "postgres", "host": host, "port": int(os.environ.get("E2E_PG_PORT", "15440")), "username": "postgres", "password": "not-the-password", "ssl_mode": "disable", "database_name": "e2e_app"},
         422, "target_account_rejected", "rejected the platform's", "the database rejected this account", "sql"),
        ("U5 Redis 連不上", {"db_type": "redis", "host": host, "port": closed, "password": "x"}, 424, "target_unreachable", "Cannot reach the database", "cannot reach the database", "redis"),
    ]
    for label, payload, want_status, want_code, want_text, want_test_text, scope in cases:
        s, b = call("POST", "/db-connections", {"name": f"{TITLE} {label} {stamp}", **payload})
        if s >= 300:
            check(f"{label}：各入口的回應", [f"create connection HTTP {s} {json.dumps(b, ensure_ascii=False)[:200]}"])
            continue
        cid = b["id"]
        problems = []
        try:
            probes = [("SQL editor query", "POST", "/query/", {"db_connection_id": cid, "sql": "PING" if scope == "redis" else "SELECT 1"})]
            if scope != "redis":
                probes += [("asset tree", "GET", f"/db-connections/{cid}/metadata", None), ("search index", "GET", f"/db-connections/{cid}/metadata/search-index", None)]
            if scope == "full":
                probes += [
                    ("admin mode", "POST", "/query/admin/execute", {"db_connection_id": cid, "sql": "SELECT 1"}),
                    ("sessions", "POST", "/dba-tools/session-management/sessions", {"connection_id": cid, "mode": "manual", "host": host, "port": payload["port"]}),
                    ("table schemas", "GET", f"/dba-tools/table-schemas/connections/{cid}/databases", None),
                    ("data archive", "GET", f"/dba-tools/data-archive/connections/{cid}/databases", None),
                    ("binlog export", "GET", f"/binlog-exports/connections/{cid}/binlogs", None),
                ]
            for name, method, path, body in probes:
                s, b = call(method, path, body)
                text = json.dumps(b, ensure_ascii=False)
                if s != want_status or b.get("code") != want_code or want_text not in text:
                    problems.append(f"{name}: HTTP {s} code={b.get('code')} {text[:160]}")
                if "dial tcp" in text or re.search(r"\b\d+\.\d+\.\d+\.\d+:\d+", text):
                    problems.append(f"{name}: message carries the dialled address: {text[:160]}")
            if scope == "full":
                # 送審時的審查結果與送單被拒的訊息，也要說是連線的問題，不是 SQL 的問題。
                s, b = call("POST", "/tickets/review", {"sql_content": "UPDATE t_order SET a = 1 WHERE id = 1", "ticket_type": "dml", "db_connection_id": cid, "database_name": DB})
                messages = " | ".join(r.get("message") or "" for r in b.get("results", []))
                if s != 200 or want_text not in messages or "dial tcp" in messages:
                    problems.append(f"review: HTTP {s} {messages[:200]}")
            # 連線測試本來就是回報結果（200），但每個帳號要寫出失敗原因。
            s, b = call("POST", f"/db-connections/{cid}/test", {})
            reasons = " | ".join(str(r.get("error") or "") for r in b.get("results", []))
            if s != 200 or b.get("ok") is not False or want_test_text not in reasons or "dial tcp" in reasons:
                problems.append(f"connection test: HTTP {s} ok={b.get('ok')} {reasons[:200]}")
        finally:
            call("DELETE", f"/db-connections/{cid}")
        check(f"{label}：各入口回 {want_status} {want_code}，訊息說明原因與下一步", problems)


GROUPS["U"] = group_u


def target_sql(sql):
    """直接在 e2e 目標庫執行 SQL（不經過平台），回傳輸出文字。"""
    container = os.environ.get("E2E_TARGET_CONTAINER", "maestro-sql-review-e2e-target")
    password = os.environ.get("E2E_TARGET_PASSWORD", "e2e_root")
    out = subprocess.run(["docker", "exec", container, "mysql", "-uroot", f"-p{password}", "-N", "-e", sql], capture_output=True, text=True, timeout=60)
    return out.stdout.strip()


def target_partitions(table):
    return target_sql(f"SELECT GROUP_CONCAT(PARTITION_NAME ORDER BY PARTITION_ORDINAL_POSITION SEPARATOR ' ') FROM information_schema.PARTITIONS WHERE TABLE_SCHEMA = '{DB}' AND TABLE_NAME = '{table}'")


def group_m():
    """分區策略：平台讀取資料表目前的分區，需要時自己執行 ALTER TABLE 建立接下來的分區（不經過工單）。

    建表用的日期都相對於今天，所以每一張表在跑測試時都剛好「快用完」。
    """
    today = datetime.date.today()

    def month_start(offset):
        index = today.year * 12 + today.month - 1 + offset
        return datetime.date(index // 12, index % 12 + 1, 1)

    def day(offset):
        return today + datetime.timedelta(days=offset)
    monthly = ", ".join(f"PARTITION p{month_start(o - 1):%Y%m} VALUES LESS THAN ('{month_start(o)}')" for o in (-1, 0, 1))
    daily = ", ".join(f"PARTITION p{day(o - 1):%Y%m%d} VALUES LESS THAN (TO_DAYS('{day(o)}'))" for o in (-1, 0, 1))
    target_sql(f"""USE {DB};
        DROP TABLE IF EXISTS pp_monthly, pp_max, pp_maxrows, pp_id, pp_list;
        CREATE TABLE pp_monthly (id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT COMMENT 'id', d DATE NOT NULL COMMENT 'd', PRIMARY KEY (id, d)) COMMENT 'm' PARTITION BY RANGE COLUMNS (d) ({monthly});
        INSERT INTO pp_monthly (d) VALUES ('{month_start(-1)}'), ('{month_start(0)}');
        CREATE TABLE pp_max (id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT COMMENT 'id', d DATE NOT NULL COMMENT 'd', PRIMARY KEY (id, d)) COMMENT 'x' PARTITION BY RANGE (TO_DAYS(d)) ({daily}, PARTITION pmax VALUES LESS THAN MAXVALUE);
        INSERT INTO pp_max (d) VALUES ('{day(-1)}'), ('{day(0)}');
        CREATE TABLE pp_maxrows LIKE pp_max;
        INSERT INTO pp_maxrows (d) VALUES ('{day(0)}'), ('{day(200)}');
        CREATE TABLE pp_id (id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT COMMENT 'id', v INT NOT NULL DEFAULT 0 COMMENT 'v', PRIMARY KEY (id)) COMMENT 'i' AUTO_INCREMENT = 2600
            PARTITION BY RANGE (id) (PARTITION p1000 VALUES LESS THAN (1000), PARTITION p2000 VALUES LESS THAN (2000), PARTITION p3000 VALUES LESS THAN (3000));
        CREATE TABLE pp_list (id INT NOT NULL COMMENT 'id', r INT NOT NULL COMMENT 'r', PRIMARY KEY (id, r)) COMMENT 'l' PARTITION BY LIST (r) (PARTITION a VALUES IN (1), PARTITION b VALUES IN (2));""")
    base = "/dba-tools/partition-policies"
    for item in must(*call("GET", f"{base}/"), "list partition policies").get("items", []):
        if item["db_connection_id"] == connection_id and item["table_name"].startswith("pp_"):
            call("DELETE", f"{base}/{item['id']}")
    target = {"db_connection_id": connection_id, "database_name": DB}

    def policy(table, lead, count):
        return {**target, "table_name": table, "lead_value": lead, "create_count": count, "run_hour": 3, "enabled": True}

    def run_case(label, table, lead, count, want_names, want_statement, rows):
        problems = []
        s, preview = call("POST", f"{base}/preview", policy(table, lead, count))
        decision = (preview or {}).get("decision") or {}
        names = [p["name"] for p in decision.get("partitions") or []]
        if s != 200 or decision.get("action") != "create" or names != want_names or decision.get("statement") != want_statement or not decision.get("name_inferred"):
            problems.append(f"preview HTTP {s} action={decision.get('action')} statement={decision.get('statement')} names={names} inferred={decision.get('name_inferred')}")
        s, created = call("POST", f"{base}/", policy(table, lead, count))
        if s != 201:
            check(label, problems + [f"create HTTP {s} {json.dumps(created, ensure_ascii=False)[:200]}"])
            return None
        before = target_partitions(table)
        s, run = call("POST", f"{base}/{created['id']}/run")
        after = target_partitions(table)
        if s != 200 or run.get("outcome") != "executed" or run.get("sql_text") != decision.get("sql"):
            problems.append(f"run HTTP {s} outcome={run.get('outcome')} reason={run.get('reason_code')} message={run.get('message')}")
        expected = before.split()
        expected = expected[:-1] + want_names + expected[-1:] if want_statement == "reorganize" else expected + want_names
        if after.split() != expected:
            problems.append(f"target partitions {after!r}, want {' '.join(expected)!r}")
        if target_sql(f"SELECT COUNT(*) FROM {DB}.{table}") != str(rows):
            problems.append("row count changed")
        check(label, problems)
        return created["id"]

    monthly_names = [f"p{month_start(o):%Y%m}" for o in (1, 2, 3)]
    monthly_id = run_case("M1 月分區表：預覽與實際執行一致，以 ADD PARTITION 延續既有的寬度與命名", "pp_monthly", 45, 3, monthly_names, "add", 2)
    if monthly_id:
        # 剛建完三個月的分區，最後上界遠在提前量之外：再檢查一次什麼都不該做。
        s, run = call("POST", f"{base}/{monthly_id}/run")
        runs = call("GET", f"{base}/{monthly_id}/runs")[1].get("items") or []
        check("M2 分區足夠時不執行任何語句，兩次檢查都留下紀錄",
              [] if s == 200 and run.get("outcome") == "no_action" and not run.get("sql_text") and [r["outcome"] for r in runs] == ["no_action", "executed"] else [f"HTTP {s} run={run} runs={[r['outcome'] for r in runs]}"])
    run_case("M3 有空的 MAXVALUE 分區：切開它新增分區，MAXVALUE 仍在最後", "pp_max", 30, 2, [f"p{day(o):%Y%m%d}" for o in (1, 2)], "reorganize", 2)
    run_case("M4 自增主鍵分區表：ID 快用完時新增分區", "pp_id", 1, 2, ["p4000", "p5000"], "add", 0)

    # MAXVALUE 已經有資料：切開會搬動資料，平台不可以自己執行。
    s, created = call("POST", f"{base}/", policy("pp_maxrows", 30, 2))
    before = target_partitions("pp_maxrows")
    rs, run = call("POST", f"{base}/{created.get('id')}/run") if s == 201 else (0, {})
    check("M5 MAXVALUE 分區已有資料：停下並說明原因，不執行任何語句",
          [] if s == 201 and rs == 200 and run.get("outcome") == "blocked" and run.get("reason_code") == "maxvalue_has_rows" and not run.get("sql_text") and target_partitions("pp_maxrows") == before
          else [f"create HTTP {s}; run HTTP {rs} {run}; partitions {target_partitions('pp_maxrows')!r}"])

    # 存檔不會觸發檢查：檢查時間（00:00 起）已經過了的新策略，第一次檢查是隔天，不是一分鐘後。
    target_sql(f"USE {DB}; DROP TABLE IF EXISTS pp_wait; CREATE TABLE pp_wait LIKE pp_id; ALTER TABLE pp_wait AUTO_INCREMENT = 2600")
    waiting = policy("pp_wait", 1, 2)
    waiting["run_hour"] = 0
    s, created = call("POST", f"{base}/", waiting)
    before = target_partitions("pp_wait")
    time.sleep(75)  # 排程每分鐘檢查一次到期的策略
    listed = next((item for item in call("GET", f"{base}/")[1].get("items", []) if item["id"] == created.get("id")), {})
    local_today = (datetime.datetime.utcnow() + datetime.timedelta(hours=8)).strftime("%Y-%m-%d")
    check("M8 存檔不觸發檢查：檢查時間已過的新策略等到隔天，要馬上執行用「立刻檢查」",
          [] if s == 201 and listed.get("last_checked_on") == local_today and not listed.get("last_run") and target_partitions("pp_wait") == before
          else [f"create HTTP {s}; last_checked_on={listed.get('last_checked_on')} want {local_today}; last_run={listed.get('last_run')}; partitions {target_partitions('pp_wait')!r}"])

    s1, b1 = call("POST", f"{base}/", policy("pp_list", 30, 2))
    s2, b2 = call("POST", f"{base}/", policy("pp_monthly", 30, 2))
    s3, b3 = call("POST", f"{base}/", policy("t_order", 30, 2))
    check("M6 平台無法維護的表不能建立策略，並說明原因；同一張表不能有兩條策略",
          [] if (s1, b1.get("code")) == (422, "not_range") and "RANGE" in b1.get("error", "") and (s2, b2.get("code")) == (409, "policy_exists") and (s3, b3.get("code")) == (422, "table_missing")
          else [f"LIST: {s1} {b1}; duplicate: {s2} {b2}; not partitioned: {s3} {b3}"])

    # ---- 保留：刪除超過保留期限的分區。刪除就是刪資料，預設要 DBA 確認，而且只能刪 DBA 看到的那一份清單。
    offsets = list(range(-5, 3))  # 每月一個分區：五個月前到兩個月後
    keep_parts = ", ".join(f"PARTITION p{month_start(o - 1):%Y%m} VALUES LESS THAN ('{month_start(o)}')" for o in offsets)
    all_names = [f"p{month_start(o - 1):%Y%m}" for o in offsets]
    cutoff = datetime.datetime.utcnow() - datetime.timedelta(days=90)
    by_age = [f"p{month_start(o - 1):%Y%m}" for o in offsets if datetime.datetime.combine(month_start(o), datetime.time()) <= cutoff]
    closed = [f"p{month_start(o - 1):%Y%m}" for o in offsets if o <= 0]
    target_sql(f"""USE {DB}; DROP TABLE IF EXISTS pp_keep, pp_keepauto;
        CREATE TABLE pp_keep (id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT COMMENT 'id', d DATE NOT NULL COMMENT 'd', PRIMARY KEY (id, d)) COMMENT 'k' PARTITION BY RANGE COLUMNS (d) ({keep_parts});
        INSERT INTO pp_keep (d) VALUES ('{month_start(-6)}'), ('{month_start(-5)}'), ('{today}');
        CREATE TABLE pp_keepauto LIKE pp_keep;
        INSERT INTO pp_keepauto (d) VALUES ('{month_start(-6)}'), ('{today}');""")

    def keeping(table, value, unit, auto):
        return {**policy(table, 30, 1), "retention_mode": "drop", "retention_value": value, "retention_unit": unit, "retention_auto": auto}

    problems = []
    s, preview = call("POST", f"{base}/preview", keeping("pp_keep", 90, "days", False))
    shown = [p["name"] for p in ((preview or {}).get("retention") or {}).get("partitions") or []]
    if s != 200 or shown != by_age or len(by_age) < 2:
        problems.append(f"preview HTTP {s} retention={shown}, want {by_age}")
    s, created = call("POST", f"{base}/", keeping("pp_keep", 90, "days", False))
    keep_id = created.get("id")
    s, run = call("POST", f"{base}/{keep_id}/run")
    drop_run = (run or {}).get("drop_run") or {}
    if drop_run.get("outcome") != "awaiting_confirmation" or target_partitions("pp_keep").split() != all_names:
        problems.append(f"daily check without retention_auto must only report: drop_run={drop_run} partitions={target_partitions('pp_keep')!r}")
    listed = next((item for item in call("GET", f"{base}/")[1].get("items", []) if item["id"] == keep_id), {})
    if (listed.get("last_drop_run") or {}).get("outcome") != "awaiting_confirmation":
        problems.append(f"list last_drop_run={listed.get('last_drop_run')}")
    check("M9 保留預設需要確認：每日檢查只列出過期的分區，不刪除", problems)

    # 確認的清單和資料表目前會被刪的不一樣（少一個）：拒絕，什麼都不刪。
    s, b = call("POST", f"{base}/{keep_id}/drop-expired", {"partitions": by_age[:-1]})
    refused = (s, b.get("code")) == (409, "expired_set_changed") and target_partitions("pp_keep").split() == all_names
    s2, run = call("POST", f"{base}/{keep_id}/drop-expired", {"partitions": by_age})
    left = target_partitions("pp_keep").split()
    rows = target_sql(f"SELECT COUNT(*) FROM {DB}.pp_keep")
    check("M10 確認刪除：清單不符時拒絕；相符時只刪那幾個分區，其餘資料不動",
          [] if refused and s2 == 200 and run.get("outcome") == "executed" and left == all_names[len(by_age):] and rows == "1"
          else [f"mismatch: HTTP {s} {b} | confirm: HTTP {s2} {run} | left={left} want {all_names[len(by_age):]} rows={rows}"])

    # 開了自動刪除的策略：檢查時直接刪；正在寫入的分區與之後的分區一定留著。
    s, created = call("POST", f"{base}/", keeping("pp_keepauto", 2, "partitions", True))
    s2, run = call("POST", f"{base}/{created.get('id')}/run")
    drop_run = (run or {}).get("drop_run") or {}
    left = target_partitions("pp_keepauto").split()
    check("M11 自動刪除：只留最近 2 個已結束的分區，正在寫入與之後的分區不受影響",
          [] if s == 201 and s2 == 200 and drop_run.get("outcome") == "executed" and left == all_names[len(closed) - 2:] and target_sql(f"SELECT COUNT(*) FROM {DB}.pp_keepauto") == "1"
          else [f"create HTTP {s} {created}; run HTTP {s2} drop_run={drop_run}; left={left} want {all_names[len(closed) - 2:]}"])

    # 依自增主鍵分區的表，ID 沒有時間含義：不能用天數設定保留。
    s, b = call("POST", f"{base}/preview", keeping("pp_id", 30, "days", False))
    pid = next((item["id"] for item in call("GET", f"{base}/")[1].get("items", []) if item["table_name"] == "pp_id" and item["db_connection_id"] == connection_id), 0)
    s2, b2 = call("PUT", f"{base}/{pid}", {"enabled": True, "lead_value": 1, "create_count": 2, "run_hour": 3, "retention_mode": "drop", "retention_value": 30, "retention_unit": "days", "retention_auto": False})
    check("M12 自增主鍵分區表不能以天數設定保留，並說明改用分區數",
          [] if s == 200 and (b.get("retention") or {}).get("reason_code") == "retention_days_needs_time_key" and (s2, b2.get("code")) == (422, "retention_days_needs_time_key")
          else [f"preview HTTP {s} retention={b.get('retention')}; update HTTP {s2} {b2}"])

    # ---- 換出：過期的分區換成獨立的資料表（資料保留），再移除分區。
    target_sql(f"""DROP DATABASE IF EXISTS e2e_arch; CREATE DATABASE e2e_arch; USE {DB}; DROP TABLE IF EXISTS pp_ex, pp_exauto, pp_exbusy, pp_exbusy_{all_names[0]};
        CREATE TABLE pp_ex LIKE pp_keepauto; INSERT INTO pp_ex (d) VALUES ('{month_start(-6)}'), ('{month_start(-6)}'), ('{month_start(-5)}'), ('{today}');
        ALTER TABLE pp_ex REMOVE PARTITIONING; ALTER TABLE pp_ex PARTITION BY RANGE COLUMNS (d) ({keep_parts});
        CREATE TABLE pp_exauto LIKE pp_ex; INSERT INTO pp_exauto (d) VALUES ('{month_start(-6)}'), ('{today}');
        CREATE TABLE pp_exbusy LIKE pp_ex; INSERT INTO pp_exbusy (d) VALUES ('{month_start(-6)}');
        CREATE TABLE pp_exbusy_{all_names[0]} (id INT PRIMARY KEY COMMENT 'someone else');""")

    def exchanging(table, archive, auto):
        return {**keeping(table, 90, "days", auto), "retention_mode": "exchange", "archive_database": archive}

    problems = []
    s, preview = call("POST", f"{base}/preview", exchanging("pp_ex", "", False))
    retention = (preview or {}).get("retention") or {}
    if s != 200 or [p.get("archive_table") for p in retention.get("partitions") or []] != [f"pp_ex_{name}" for name in by_age] or "EXCHANGE PARTITION" not in (retention.get("sql") or ""):
        problems.append(f"preview HTTP {s} retention={retention}")
    s, created = call("POST", f"{base}/", exchanging("pp_ex", "", False))
    s2, run = call("POST", f"{base}/{created.get('id')}/drop-expired", {"partitions": by_age})
    archived = target_sql(f"SELECT (SELECT COUNT(*) FROM {DB}.pp_ex_{by_age[0]}), (SELECT COUNT(*) FROM {DB}.pp_ex_{by_age[1]}), (SELECT COUNT(*) FROM {DB}.pp_ex)")
    plain = target_sql(f"SELECT COUNT(*) FROM information_schema.PARTITIONS WHERE TABLE_SCHEMA = '{DB}' AND TABLE_NAME = 'pp_ex_{by_age[0]}' AND PARTITION_NAME IS NOT NULL")
    if s != 201 or s2 != 200 or run.get("outcome") != "executed" or run.get("reason_code") != "exchange" or target_partitions("pp_ex").split() != all_names[len(by_age):] or archived.split() != ["2", "1", "1"] or plain != "0":
        problems.append(f"create HTTP {s}; confirm HTTP {s2} {run}; left={target_partitions('pp_ex')!r}; rows(archive1, archive2, source)={archived}; archive still partitioned={plain}")
    check("M13 換出：確認後每個過期的分區變成一張獨立的資料表，資料一筆不少，分區從原表移除", problems)

    problems = []
    s, b = call("POST", f"{base}/preview", exchanging("pp_exauto", "e2e_no_such_db", False))
    if s != 200 or (b.get("retention") or {}).get("reason_code") != "archive_database_missing":
        problems.append(f"missing archive database: HTTP {s} {b.get('retention')}")
    s, created = call("POST", f"{base}/", exchanging("pp_exauto", "e2e_arch", True))
    s2, run = call("POST", f"{base}/{created.get('id')}/run")
    drop_run = (run or {}).get("drop_run") or {}
    moved = target_sql(f"SELECT (SELECT COUNT(*) FROM e2e_arch.pp_exauto_{by_age[0]}), (SELECT COUNT(*) FROM {DB}.pp_exauto)")
    if s != 201 or s2 != 200 or drop_run.get("outcome") != "executed" or target_partitions("pp_exauto").split() != all_names[len(by_age):] or moved.split() != ["1", "1"]:
        problems.append(f"create HTTP {s} {created}; run HTTP {s2} drop_run={drop_run}; left={target_partitions('pp_exauto')!r}; rows(archive, source)={moved}")
    check("M14 自動換出到指定的歸檔資料庫；歸檔資料庫不存在時說明原因", problems)

    # 歸檔用的名稱已經有一張別人的表，而分區裡還有資料：平台不能覆蓋也不能沿用，什麼都不做。
    s, created = call("POST", f"{base}/", exchanging("pp_exbusy", "", True))
    before = target_partitions("pp_exbusy")
    s2, run = call("POST", f"{base}/{created.get('id')}/run")
    drop_run = (run or {}).get("drop_run") or {}
    check("M15 歸檔資料表名稱已被使用：停下並說明，原表與那張表都不動",
          [] if s == 201 and drop_run.get("outcome") == "blocked" and drop_run.get("reason_code") == "archive_table_exists" and target_partitions("pp_exbusy") == before
          and target_sql(f"SELECT COUNT(*) FROM {DB}.pp_exbusy") == "1" and target_sql(f"SELECT COLUMN_COMMENT FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = '{DB}' AND TABLE_NAME = 'pp_exbusy_{all_names[0]}'") == "someone else"
          else [f"create HTTP {s}; run HTTP {s2} drop_run={drop_run}; partitions {target_partitions('pp_exbusy')!r}"])
    # MySQL 8.0：做過 INSTANT 欄位變更的表在整張表重建之前不能 EXCHANGE（錯誤 1731）。平台要事先說明，
    # 不可以建了歸檔表才失敗；重建（OPTIMIZE）之後同一條策略要能直接換出。
    target_sql(f"""USE {DB}; DROP TABLE IF EXISTS pp_exinstant; CREATE TABLE pp_exinstant LIKE pp_ex; INSERT INTO pp_exinstant (d) VALUES ('{month_start(-6)}'), ('{today}');
        ALTER TABLE pp_exinstant REMOVE PARTITIONING; ALTER TABLE pp_exinstant PARTITION BY RANGE COLUMNS (d) ({keep_parts});
        ALTER TABLE pp_exinstant ADD COLUMN note VARCHAR(20) NULL COMMENT 'n', ALGORITHM=INSTANT;""")
    s, created = call("POST", f"{base}/", exchanging("pp_exinstant", "", True))
    s2, run = call("POST", f"{base}/{created.get('id')}/run")
    blocked = (run or {}).get("drop_run") or {}
    leftovers = target_sql(f"SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = '{DB}' AND TABLE_NAME LIKE 'pp\\_exinstant\\_%'")
    untouched = target_partitions("pp_exinstant").split() == all_names
    target_sql(f"OPTIMIZE TABLE {DB}.pp_exinstant")
    s3, run = call("POST", f"{base}/{created.get('id')}/run")
    after = (run or {}).get("drop_run") or {}
    check("M16 做過 INSTANT 欄位變更的表：換出前先說明要重建整張表，不留下歸檔表；重建後可以換出",
          [] if s == 201 and blocked.get("outcome") == "blocked" and blocked.get("reason_code") == "instant_ddl_blocks_exchange" and leftovers == "0" and untouched
          and after.get("outcome") == "executed" and target_partitions("pp_exinstant").split() == all_names[len(by_age):] and target_sql(f"SELECT COUNT(*) FROM {DB}.pp_exinstant_{by_age[0]}") == "1"
          else [f"create HTTP {s}; first run HTTP {s2} drop_run={blocked}; leftover tables={leftovers}; untouched={untouched}; after OPTIMIZE HTTP {s3} drop_run={after}; left={target_partitions('pp_exinstant')!r}"])
    target_sql("DROP DATABASE IF EXISTS e2e_arch")

    # 人工提工單做同一件事時，執行計畫也要選原生：只切開空的 MAXVALUE 分區不搬動資料，交給 gh-ost 會白抄整張表。
    sql = f"ALTER TABLE pp_max REORGANIZE PARTITION pmax INTO (PARTITION p{day(3):%Y%m%d} VALUES LESS THAN (TO_DAYS('{day(4)}')), PARTITION pmax VALUES LESS THAN MAXVALUE)"
    s, b = create_ticket("M7 empty maxvalue split", "ddl", sql)
    if s >= 300:
        check("M7 工單：只切開空的 MAXVALUE 分區時，執行計畫選原生", [f"create HTTP {s} {b}"])
    else:
        no = b["ticket_no"]
        if ticket_status(no) == "pending_review":
            call("POST", f"/tickets/{no}/approve", {"comment": "e2e"})
        items = call("GET", f"/tickets/{no}/execution-plan")[1].get("items") or []
        got = [(i.get("mode"), i.get("status"), (i.get("reasons") or {}).get("reason")) for i in items]
        check("M7 工單：只切開空的 MAXVALUE 分區時，執行計畫選原生", [] if got == [("native", "confirmed", "partition_split_empty_maxvalue")] else [f"items={got}"])
        if ticket_status(no) in ("pending_review", "pending_execution"):
            call("POST", f"/tickets/{no}/reject", {"comment": "e2e cleanup"})
    for item in call("GET", f"{base}/")[1].get("items", []):
        if item["db_connection_id"] == connection_id and item["table_name"].startswith("pp_"):
            call("DELETE", f"{base}/{item['id']}")


GROUPS["M"] = group_m


def group_t():
    """工單詳情與執行進度。生產曾因為讀取工單詳情時把每一句的整份回滾語句都讀進記憶體而兩度當機：
    詳情頁只需要回滾的狀態與大小；執行中的頁面只需要「進度」，不需要每次重抓所有 SQL。"""
    # 每一句都要真的改到資料：沒有變動的語句不會進 binlog，也就沒有回滾語句可以產生。
    stamp = int(time.time()) % 100000
    sql = ";\n".join(f"UPDATE t_small SET v = {stamp + n} WHERE id = {n}" for n in (1, 2, 3))
    s, b = create_ticket("T1 progress", "dml", sql)
    if s >= 300:
        check("T1 執行進度只回傳會變動的部分", [f"create HTTP {s} {b}"])
        return
    no = b["ticket_no"]
    if ticket_status(no) == "pending_review":
        call("POST", f"/tickets/{no}/approve", {"comment": "e2e"})
    if ticket_status(no) == "pending_execution":
        call("POST", f"/tickets/{no}/execute", {"comment": "e2e"})
    wait_for(lambda: ticket_status(no) in ("completed", "failed"), 60)
    ds, detail = call("GET", f"/tickets/{no}")
    ps, progress = call("GET", f"/tickets/{no}/progress")
    problems = []
    executions = progress.get("executions") or []
    if ps != 200 or progress.get("status") != detail["ticket"]["status"] or [e["id"] for e in executions] != [e["id"] for e in detail["executions"]]:
        problems.append(f"progress HTTP {ps} status={progress.get('status')} executions={len(executions)}")
    if any(e.get("sql_stmt") for e in executions) or [e["status"] for e in executions] != [e["status"] for e in detail["executions"]]:
        problems.append("progress must carry each statement's status and no SQL text")
    extra = set(progress) - {"status", "updated_at", "executions", "execution_rollbacks"}
    if extra or len(json.dumps(progress)) >= len(json.dumps(detail)) / 2:
        problems.append(f"progress is not the small answer it should be: extra keys {sorted(extra)}, {len(json.dumps(progress))} vs detail {len(json.dumps(detail))} bytes")
    check("T1 執行進度只回傳會變動的部分（狀態、每句結果、回滾狀態），不含 SQL 本文", problems)

    # 儀表板的工單清單各由好幾種狀態組成，「View all」要讓工單列表查到同一批工單，所以列表的 status
    # 可以一次給多種（以逗號分隔）。單一狀態照舊。
    problems = []
    ls, one = call("GET", "/tickets?status=completed&limit=50")
    ms, many = call("GET", "/tickets?status=completed,pending_execution,%20pending_review&limit=50")
    ns, none = call("GET", "/tickets?status=not_a_status&limit=5")
    one_statuses = {t["status"] for t in (one.get("tickets") or [])} if ls == 200 else None
    many_statuses = {t["status"] for t in (many.get("tickets") or [])} if ms == 200 else None
    if ls != 200 or one_statuses != {"completed"}:
        problems.append(f"single status HTTP {ls} statuses={one_statuses}")
    if ms != 200 or not many_statuses or not many_statuses <= {"completed", "pending_execution", "pending_review"} or len(many_statuses) < 2:
        problems.append(f"several statuses HTTP {ms} statuses={many_statuses}")
    if ms == 200 and ls == 200 and many.get("total", 0) <= one.get("total", 0):
        problems.append(f"several statuses must find more tickets than one of them: {many.get('total')} vs {one.get('total')}")
    if ns != 200 or none.get("total") != 0:
        problems.append(f"an unknown status must match nothing: HTTP {ns} total={none.get('total')}")
    check("T1b 工單列表可一次以多種狀態篩選（逗號分隔）；單一狀態與不存在的狀態行為不變", problems)

    # 回滾語句仍然照常產生，也仍然拿得到：只是不再隨著詳情整批讀出。
    wait_for(lambda: all(r.get("status") not in ("pending", "generating") for r in call("GET", f"/tickets/{no}/progress")[1].get("execution_rollbacks") or [{}]), 60)
    rollbacks = call("GET", f"/tickets/{no}")[1].get("execution_rollbacks") or []
    generated = [r for r in rollbacks if r.get("status") == "generated"]
    ps, preview = call("GET", f"/tickets/{no}/rollbacks/preview")
    items = (preview or {}).get("items") or []
    first = items[0]["rollback"]["id"] if items else 0
    ss, one = call("GET", f"/tickets/{no}/rollbacks/{first}/sql")
    check("T2 回滾語句照常產生：清單只帶狀態與大小，逐句讀取時才拿到內容",
          [] if len(generated) == 3 and all(r.get("rollback_sql_bytes") for r in generated) and ps == 200 and len(items) == 3 and not any("rollback_sql" in i for i in items)
          and preview.get("max_ticket_sql_bytes", 0) > 0 and ss == 200 and "t_small" in (one.get("rollback_sql") or "") and one.get("truncated") is False and one.get("total_bytes") == items[0]["rollback"]["rollback_sql_bytes"]
          else [f"rollbacks={[(r.get('status'), r.get('rollback_sql_bytes'), r.get('failure_message')) for r in rollbacks]}; preview HTTP {ps} items={len(items)} keys={sorted(items[0]) if items else None}; one HTTP {ss} {str(one)[:200]}"])
    # 選取的語句仍然可以建立回滾工單（只讀選到的那一句）。
    cs, created = call("POST", f"/tickets/{no}/rollbacks/create-ticket", {"rollback_ids": [first]})
    new_no = (created.get("ticket") or created).get("ticket_no") if isinstance(created, dict) else None
    new_sql = call("GET", f"/tickets/{new_no}")[1].get("ticket", {}).get("sql_content", "") if new_no else ""
    check("T3 以選取的語句建立回滾工單：內容就是那一句的回滾語句", [] if cs in (200, 201) and "t_small" in new_sql else [f"HTTP {cs} {str(created)[:300]}"])
    if new_no and ticket_status(new_no) in ("pending_review", "pending_execution"):
        call("POST", f"/tickets/{new_no}/withdraw", {"reason": "e2e cleanup"})

    # 沒有改到任何資料的語句：不是「回滾產生失敗」，而是沒有東西需要回滾。
    current = target_sql(f"SELECT v FROM {DB}.t_small WHERE id = 1")
    s, b = create_ticket("T4 no change", "dml", f"UPDATE t_small SET v = {current} WHERE id = 1")
    no2 = b.get("ticket_no")
    if s < 300:
        if ticket_status(no2) == "pending_review":
            call("POST", f"/tickets/{no2}/approve", {"comment": "e2e"})
        if ticket_status(no2) == "pending_execution":
            call("POST", f"/tickets/{no2}/execute", {"comment": "e2e"})
        wait_for(lambda: ticket_status(no2) in ("completed", "failed"), 60)
        wait_for(lambda: all(r.get("status") != "generating" for r in call("GET", f"/tickets/{no2}/progress")[1].get("execution_rollbacks") or [{"status": "generating"}]), 30)
    states = [(r.get("status"), r.get("failure_message")) for r in (call("GET", f"/tickets/{no2}")[1].get("execution_rollbacks") or [])] if s < 300 else []
    check("T4 沒有資料變動的語句：回滾狀態是「沒有資料變動」，不是原因空白的失敗", [] if states == [("no_changes", None)] else [f"create HTTP {s}; rollback states={states}"])


GROUPS["T"] = group_t


def group_q():
    """後台手動授予查詢權限：一次替多個對象、多個範圍建立規則。全部成功或全部不建立；
    對象已經有的規則跳過並回報，不重複授予。"""
    base = "/users/query-access-rules"
    me = next((u["id"] for u in call("GET", "/users")[1].get("users", []) if u["username"] == os.environ.get("MAESTRO_E2E_USER", "")), 0)
    tag = f"e2e_q_{int(time.time())}"
    tables = [f"{tag}_a", f"{tag}_b", f"{tag}_c"]

    def batch(subjects, names):
        return call("POST", f"{base}/batch", {"subject_type": "user", "subject_ids": subjects, "effect": "allow", "duration_minutes": 1440,
                                              "scopes": [{"connection_id": connection_id, "database_pattern": DB, "table_patterns": names}]})

    def mine():
        return [r for r in call("GET", base)[1].get("rules", []) if r["table_pattern"].startswith(tag) and not r.get("revoked_at")]

    s, b = batch([me], tables[:2])
    check("Q1 一次建立多條規則：一個對象、兩張表建立兩條", [] if s == 201 and len(b.get("created") or []) == 2 and not b.get("skipped") and len(mine()) == 2
          else [f"HTTP {s} {str(b)[:300]} listed={len(mine())}"])
    s, b = batch([me], tables)
    check("Q2 對象已經有的規則跳過並回報，只建立新的那一條",
          [] if s == 201 and [r["table_pattern"] for r in b.get("created") or []] == tables[2:] and sorted(r["table_pattern"] for r in b.get("skipped") or []) == tables[:2] and len(mine()) == 3
          else [f"HTTP {s} created={[r['table_pattern'] for r in b.get('created') or []]} skipped={[r['table_pattern'] for r in b.get('skipped') or []]} listed={len(mine())}"])
    # 其中一個對象不存在：整批都不建立，並指出是哪一個。
    s, b = batch([me, 99999999], [f"{tag}_x"])
    s2, b2 = batch([me], [f"{tag}_n{i}" for i in range(201)])
    check("Q3 任何一條不合法就整批不建立並說明原因；超過 200 條時說明上限",
          [] if (s, b.get("code")) == (422, "invalid_rule") and "Nothing was created" in b.get("error", "") and (s2, b2.get("code")) == (422, "too_many_rules") and "200" in b2.get("error", "") and len(mine()) == 3
          else [f"invalid: {s} {b}; too many: {s2} {str(b2)[:200]}; listed={len(mine())}"])
    for rule in mine():
        call("POST", f"{base}/{rule['id']}/revoke")


GROUPS["Q"] = group_q


def group_l():
    """Cloudflare 登入改在平台設定頁設定（與 Authentik 相同）：開啟時欄位不齊要擋下並說明；
    設定好之後登入頁出現 Cloudflare；關閉後消失。結束時把設定還原。"""
    s, original = call("GET", "/settings/")
    if s != 200:
        check("L1 Cloudflare 登入可在設定頁開啟與關閉", [f"GET /settings HTTP {s}"])
        return

    def providers():
        return [p.get("key") for p in call("GET", "/auth/sso/providers")[1].get("providers") or []]

    def put(**fields):
        body = {k: v for k, v in original.items() if not k.endswith("_secret")}
        body.update(fields)
        return call("PATCH", "/settings/", body)

    problems = []
    try:
        s, b = put(sso_cloudflare_enabled=True, sso_cloudflare_issuer_url="", sso_cloudflare_client_id="e2e", sso_cloudflare_redirect_url="https://dbre.example.com/api/auth/sso/callback")
        if s != 422 or "sso_cloudflare_issuer_url" not in (b.get("error") or ""):
            problems.append(f"enabling without an issuer: HTTP {s} {b}")
        s, b = put(sso_cloudflare_enabled=True, sso_cloudflare_display_name="E2E Cloudflare", sso_cloudflare_issuer_url="https://e2e.cloudflareaccess.com/cdn-cgi/access/sso/oidc/e2e",
                   sso_cloudflare_client_id="e2e-client", sso_cloudflare_client_secret="e2e-secret", sso_cloudflare_redirect_url="https://dbre.example.com/api/auth/sso/callback")
        listed = call("GET", "/auth/sso/providers")[1].get("providers") or []
        cloudflare = next((p for p in listed if p.get("key") == "cloudflare"), {})
        if s != 200 or b.get("sso_cloudflare_client_secret") or not b.get("sso_cloudflare_client_secret_configured") or cloudflare.get("display_name") != "E2E Cloudflare":
            problems.append(f"enable: HTTP {s} secret_returned={bool(b.get('sso_cloudflare_client_secret'))} configured={b.get('sso_cloudflare_client_secret_configured')} providers={listed}")
        s, b = put(sso_cloudflare_enabled=False)
        if s != 200 or "cloudflare" in providers():
            problems.append(f"disable: HTTP {s} providers={providers()}")
    finally:
        put(**{k: original.get(k) for k in original if k.startswith("sso_cloudflare_") and not k.endswith("_secret")})
    check("L1 Cloudflare 登入在設定頁開啟與關閉；欄位不齊時擋下並說明；密鑰不會回傳", problems)


GROUPS["L"] = group_l


def main():
    login()
    ensure_connection()
    original = pin_rules()
    try:
        for group in os.environ.get("E2E_GROUPS", "A,B,C,D,F,P,U,M,T,Q,L").split(","):
            GROUPS[group.strip()]()
        check_issue_codes()
    finally:
        restore_rules(original)
    for case, ok, note in results:
        print(f"{'PASS' if ok else 'FAIL'}  {case}" + (f"  ({note})" if note else ""))
    failed = sum(1 for _, ok, _ in results if not ok)
    print(f"\n{len(results) - failed}/{len(results)} passed")
    sys.exit(1 if failed else 0)


if __name__ == "__main__":
    main()
