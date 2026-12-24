#!/usr/bin/env python3
"""Fill the screenshot stack (compose.yml) with made-up demo data through the platform's own API.

Everything here is invented for documentation: users, connection names, tables, tickets. Run it once
against a freshly started stack; `make screenshots` does that.
"""
import json
import os
import subprocess
import sys
import time
import urllib.error
import urllib.request

BASE = os.environ.get("DEMO_API", "http://localhost:18080/api")
PASSWORD = "Demo-Screenshots-1!"
HERE = os.path.dirname(os.path.abspath(__file__))


def call(method, path, body=None, token=None):
    request = urllib.request.Request(
        BASE + path,
        data=json.dumps(body).encode() if body is not None else None,
        method=method,
        headers={"Content-Type": "application/json", **({"Authorization": "Bearer " + token} if token else {})},
    )
    try:
        with urllib.request.urlopen(request, timeout=120) as response:
            raw = response.read().decode()
            return response.status, (json.loads(raw) if raw else {})
    except urllib.error.HTTPError as error:
        raw = error.read().decode()
        try:
            return error.code, json.loads(raw)
        except ValueError:
            return error.code, {"error": raw[:300]}


def must(result, what):
    status, body = result
    if status >= 300:
        sys.exit(f"{what} failed: HTTP {status} {body}")
    return body


def login(username):
    return must(call("POST", "/auth/login", {"username": username, "password": PASSWORD}), f"login {username}")["access_token"]


def wait_for(check, seconds, what):
    deadline = time.time() + seconds
    while time.time() < deadline:
        value = check()
        if value:
            return value
        time.sleep(1)
    sys.exit(f"timed out waiting for {what}")


def meta_sql(sql):
    """Runs SQL on the stack's metadata database (only for the demo snapshot fixtures)."""
    subprocess.run(["docker", "compose", "-f", os.path.join(HERE, "compose.yml"), "exec", "-T", "meta-mysql", "mysql", "-uroot", "-pdemo_root", "maestro"],
                   input=sql.encode(), check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


def fixture(name, **replacements):
    sql = open(os.path.join(HERE, "fixtures", name), encoding="utf-8").read()
    for key, value in replacements.items():
        sql = sql.replace("@" + key, str(value))
    return sql


def utc(timestamp):
    return time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(timestamp))


def main():
    started_at = time.time()
    wait_for(lambda: call("GET", "/setup/status")[0] == 200, 120, "the API")
    if not must(call("GET", "/setup/status"), "setup status").get("setup_completed"):
        must(call("POST", "/setup", {"username": "demo.admin", "email": "demo.admin@example.com", "password": PASSWORD}), "create admin")
    admin = login("demo.admin")

    # --- Connections: three invented clusters served by the compose targets ---------------------------
    connections = {}
    existing = {c["name"]: c["id"] for c in must(call("GET", "/db-connections", token=admin), "list connections").get("connections", [])}
    for name, payload in {
        "demo-shop-mysql": {"db_type": "mysql", "host": "shop-mysql", "port": 3306, "database_name": "shop", "username": "root", "password": "demo_root"},
        "demo-analytics-pg": {"db_type": "postgres", "host": "analytics-pg", "port": 5432, "database_name": "analytics", "username": "postgres", "password": "demo_root"},
        "demo-cache-redis": {"db_type": "redis", "host": "cache-redis", "port": 6379, "username": "", "password": "demo_root"},
    }.items():
        if name in existing:
            connections[name] = existing[name]
            continue
        body = must(call("POST", "/db-connections", {"name": name, "ssl_mode": "disable", **payload}, admin), f"create connection {name}")
        connections[name] = body["id"]
    all_connections = sorted(connections.values())

    # --- People: a developer who submits, a data owner who approves, a DBA who executes, and a security
    # reviewer (every workflow rule needs at least one approver before settings can be saved) ---------
    users = {u["username"]: u["id"] for u in must(call("GET", "/users", token=admin), "list users").get("users", [])}
    for username, groups in {"ben.lin": ["developer"], "olivia.wang": ["data_owner", "developer"], "alice.chen": ["dba"], "sam.wu": ["security"]}.items():
        if username not in users:
            users[username] = must(call("POST", "/users", {"username": username, "email": f"{username}@example.com", "password": PASSWORD}, admin), f"create {username}")["id"]
        must(call("PATCH", f"/users/{users[username]}", {"auth_groups": groups, "direct_db_connection_ids": all_connections}, admin), f"grant {username}")
    # SQL Editor queries need an explicit query access rule; give the developer 90 days on the shop schema.
    must(call("POST", "/users/query-access-rules", {"subject_type": "user", "subject_id": users["ben.lin"], "effect": "allow",
                                                    "connection_id": connections["demo-shop-mysql"], "database_pattern": "shop", "table_pattern": "*",
                                                    "duration_minutes": 90 * 24 * 60}, admin), "grant query access")
    # Asking for temporary access to masked columns is a permission of its own; the developer gets it directly.
    must(call("PATCH", f"/users/{users['ben.lin']}", {"direct_permissions": ["sql_editor.sensitive_apply"]}, admin), "grant sensitive access requests")
    ben, olivia, alice, sam = login("ben.lin"), login("olivia.wang"), login("alice.chen"), login("sam.wu")

    def ticket(title, ticket_type, connection, database, sql, description):
        body = must(call("POST", "/tickets/", {"title": title, "description": description, "ticket_type": ticket_type,
                                               "db_connection_id": connections[connection], "database_name": database, "sql_content": sql}, ben), f"create ticket {title}")
        return body["ticket_no"]

    def status(no):
        return must(call("GET", f"/tickets/{no}", token=admin), "get ticket")["ticket"]["status"]

    def approve(no):
        must(call("POST", f"/tickets/{no}/approve", {"comment": "Reviewed the plan and the rollback; looks good."}, olivia), f"approve {no}")

    def execute(no):
        must(call("POST", f"/tickets/{no}/execute", {"comment": "Running in the maintenance window."}, alice), f"execute {no}")
        return wait_for(lambda: status(no) if status(no) in ("completed", "failed", "stopped") else None, 180, f"ticket {no}")

    created = {}
    # 1. A finished DDL ticket: the ticket detail screenshot.
    no = ticket("Add shipping_note to orders and index the order status", "ddl", "demo-shop-mysql", "shop",
                "ALTER TABLE orders ADD COLUMN shipping_note VARCHAR(255) NOT NULL DEFAULT '' COMMENT 'note printed on the shipping label';\n"
                "ALTER TABLE orders ADD INDEX idx_orders_status_placed (status, placed_at);",
                "The shipping team needs a free-text note per order, and the order list filters by status and date.")
    approve(no); created["ddl_completed"] = (no, execute(no))
    # 2. A finished DML ticket.
    no = ticket("Cancel test orders created by the load test", "dml", "demo-shop-mysql", "shop",
                "UPDATE orders SET status = 'cancelled' WHERE id BETWEEN 19001 AND 19050 AND status = 'pending';",
                "50 orders were created by the load test on Monday and must not be shipped.")
    approve(no); created["dml_completed"] = (no, execute(no))
    # 3. Approved, waiting for the DBA: PostgreSQL DDL.
    no = ticket("Index page_views by visitor", "ddl", "demo-analytics-pg", "analytics",
                "CREATE INDEX CONCURRENTLY idx_page_views_visitor ON page_views (visitor_id);",
                "Visitor timelines scan the whole table today.")
    approve(no); created["ddl_pending_execution"] = (no, status(no))
    # 4. Waiting for review: the review screenshot.
    no = ticket("Raise the price of the notebook range and restock", "dml", "demo-shop-mysql", "shop",
                "UPDATE products SET price_cents = price_cents + 200 WHERE sku IN ('SKU-00006', 'SKU-00011', 'SKU-00016', 'SKU-00021');\n"
                "UPDATE products SET stock = stock + 100 WHERE sku IN ('SKU-00012', 'SKU-00017', 'SKU-00022');",
                "Price change agreed with the category manager, effective next Monday.")
    created["dml_pending_review"] = (no, status(no))
    # 5. Rejected.
    no = ticket("Drop the legacy coupons table", "ddl", "demo-shop-mysql", "shop",
                "DROP TABLE IF EXISTS coupons_legacy;", "Cleanup after the coupon service migration.")
    must(call("POST", f"/tickets/{no}/reject", {"reason": "The finance export still reads this table; wait for the January close."}, olivia), "reject")
    created["ddl_rejected"] = (no, status(no))
    # 6. Another one waiting for review, so the dashboard queue is not a single row.
    no = ticket("Add loyalty_points to customers", "ddl", "demo-shop-mysql", "shop",
                "ALTER TABLE customers ADD COLUMN loyalty_points INT UNSIGNED NOT NULL DEFAULT 0 COMMENT 'points balance';",
                "First step of the loyalty programme.")
    created["ddl_pending_review"] = (no, status(no))

    # The Objects page only lists connections that are in the scan scope. The scan itself is scheduled far
    # away so it does not replace the demo snapshot below with the tiny demo tables.
    settings = must(call("GET", "/settings", token=admin), "read settings")
    settings.update({"db_metadata_object_enabled": True, "db_metadata_object_enabled_connection_ids": [connections["demo-shop-mysql"], connections["demo-analytics-pg"]],
                     "db_metadata_object_cron": "0 0 1 1 *",
                     # Features that are off by default and that the tour shows.
                     "ddl_ghost_enabled": True, "ddl_ptosc_enabled": True, "change_plan_creation_enabled": True, "data_archive_enabled": True})
    must(call("PATCH", "/settings", settings, admin), "set metadata scan scope and enable features")

    # --- DB Metadata: production-sized figures written straight into the snapshot table ---------------
    # The scan would report the tiny demo tables; the page is easier to read with realistic sizes.
    meta_sql(fixture("metadata-demo.sql", shop_id=connections["demo-shop-mysql"], analytics_id=connections["demo-analytics-pg"]))
    # --- Partitions page: same idea, the scan is not run, the snapshot rows are written directly ------
    meta_sql(fixture("partition-demo.sql", shop_id=connections["demo-shop-mysql"]))

    ctx = {"admin": admin, "ben": ben, "olivia": olivia, "alice": alice, "sam": sam, "users": users, "connections": connections,
           "shop": connections["demo-shop-mysql"], "analytics": connections["demo-analytics-pg"], "started_at": started_at}
    created["ddl_plan"] = seed_execution_plan(ctx, ticket, approve, status)
    seed_masking(ctx)
    created["sensitive_access"] = seed_sensitive_access(ctx, status)
    created["export"] = seed_export(ctx, status)
    change_plan = seed_change_plan(ctx, approve, execute)
    seed_scheduled_reports(ctx)
    seed_dba_tools(ctx)
    seed_workflow_rule(ctx)

    json.dump({"tickets": {key: no for key, (no, _) in created.items()}, "connections": connections, "change_plan": change_plan},
              open(os.path.join(HERE, ".seed-state.json"), "w"), indent=2)
    for key, (no, state) in created.items():
        print(f"{key:24} {no}  {state}")

def seed_execution_plan(ctx, ticket, approve, status):
    """An approved MySQL DDL ticket whose statements run in three different ways.

    It is created after the metadata snapshot, so the review sees production-sized tables: the platform
    suggests native for the INSTANT column and gh-ost for the two changes on large tables. The DBA then
    moves the rebuild to pt-osc, which the platform never suggests while gh-ost is usable.
    """
    no = ticket("Barcode on products, index order totals, rebuild order_items", "ddl", "demo-shop-mysql", "shop",
                "ALTER TABLE products ADD COLUMN barcode VARCHAR(32) NOT NULL DEFAULT '' COMMENT 'EAN-13 barcode';\n"
                "ALTER TABLE orders ADD INDEX idx_orders_total (total_cents);\n"
                "ALTER TABLE order_items ENGINE=InnoDB;",
                "Warehouse scanners need the barcode, the finance report filters orders by total, and order_items "
                "should give back the space freed by last month's cleanup.")
    approve(no)
    plan = must(call("GET", f"/tickets/{no}/execution-plan", token=ctx["alice"]), "read execution plan")["items"]
    modes = [item["mode"] for item in plan]
    if modes != ["native", "gh-ost", "gh-ost"]:
        sys.exit(f"unexpected suggested execution plan: {modes}")
    rebuild = plan[2]
    must(call("PUT", f"/tickets/{no}/execution-plan/items/{rebuild['execution_id']}", {"mode": "pt-osc", "version": rebuild["version"]}, ctx["alice"]), "choose pt-osc")
    return no, status(no)


def seed_masking(ctx):
    """Global masking rules by column name, one column that is exempt from them, and sensitive Redis key prefixes."""
    for column, match, mode, config in [
        ("email", "exact", "email", {"keep_local_prefix": 2}),
        ("phone", "exact", "partial", {"keep_prefix": 3, "keep_suffix": 2}),
        ("card_number", "exact", "partial", {"keep_prefix": 0, "keep_suffix": 4}),
        ("date_of_birth", "exact", "datetime", {"granularity": "day"}),
        ("password_hash", "exact", "full", {}),
        (".*_token$", "regex", "hash", {}),
    ]:
        must(call("POST", "/masking-rules", {"column_name": column, "match_type": match, "mask_mode": mode, "mask_config": config}, ctx["admin"]), f"masking rule {column}")
    # A store's front desk phone is public information.
    must(call("POST", "/masking-whitelist", {"db_connection_id": ctx["shop"], "database_name": "shop", "table_name": "stores", "column_name": "phone"}, ctx["admin"]), "masking whitelist")
    # Redis has no columns to mask; values under these key prefixes cannot be read in the SQL Editor.
    for prefix, reason in [("session:", "Login sessions hold access tokens."), ("otp:", "One-time passwords.")]:
        must(call("POST", "/masking-rules/redis-prefixes", {"db_connection_id": ctx["connections"]["demo-cache-redis"], "redis_db_index": 0, "key_prefix": prefix,
                                                            "reason": reason, "is_active": True}, ctx["admin"]), f"redis prefix {prefix}")


def run_query(ctx, sql):
    """Runs a SQL Editor query as the developer; export and sensitive access requests refer to it."""
    return must(call("POST", "/query", {"db_connection_id": ctx["shop"], "sql": sql, "database": "shop"}, ctx["ben"]), "run query")["query_context_token"]


def seed_sensitive_access(ctx, status):
    """The developer asks to see masked columns for a while; the request waits for the security reviewer."""
    sql = "SELECT id, email, phone, display_name, tier\nFROM customers\nWHERE tier = 'gold'\nORDER BY id\nLIMIT 20;"  # the query of the SQL Editor screens
    body = must(call("POST", "/query/sensitive-access", {
        "db_connection_id": ctx["shop"], "sql_content": sql, "database_name": "shop", "approved_duration_minutes": 120,
        "query_context_token": run_query(ctx, sql),
        "reason": "Support case: three gold customers did not get their order confirmation; I need their contact details to check the delivery log."}, ctx["ben"]), "request sensitive access")
    return body["ticket_no"], status(body["ticket_no"])


def seed_export(ctx, status):
    """An approved export: the developer can download the CSV from the ticket."""
    sql = "SELECT id, customer_id, status, total_cents, placed_at FROM orders WHERE status = 'paid' AND placed_at >= NOW() - INTERVAL 7 DAY ORDER BY placed_at;"
    body = must(call("POST", "/exports", {"db_connection_id": ctx["shop"], "sql_content": sql, "database_name": "shop", "query_context_token": run_query(ctx, sql),
                                          "reason": "Weekly reconciliation of paid orders against the payment provider's settlement file."}, ctx["ben"]), "request export")
    no = body["ticket_no"]
    must(call("POST", f"/tickets/{no}/approve", {"comment": "No personal data in the selected columns."}, ctx["sam"]), "approve export")
    return no, status(no)


def seed_change_plan(ctx, approve, execute):
    """A change in three stages across two databases: the first stage is done, the second is approved.

    The PostgreSQL stage comes first on purpose: a plan that mixes engines is reviewed again on every
    coordinator pass, and that review replays the MySQL DDL against the real table, so a MySQL DDL stage
    that has already run ("duplicate column") would park the plan in needs_admin_attention.
    """
    plan = {"title": "Marketing opt-in rollout",
            "description": "Analytics gets its column first, then the shop gets the opt-in flag and gold customers are opted in. Each stage waits for the one before.",
            "stages": [
                {"position": 1, "name": "Prepare analytics", "items": [{
                    "position": 1, "ticket_type": "ddl", "db_connection_id": ctx["analytics"], "database_name": "analytics", "title": "Add opted_in to page_views", "description": "",
                    "sql_content": "ALTER TABLE page_views ADD COLUMN opted_in boolean NOT NULL DEFAULT false;"}]},
                {"position": 2, "name": "Add the opt-in column", "items": [{
                    "position": 1, "ticket_type": "ddl", "db_connection_id": ctx["shop"], "database_name": "shop", "title": "Add marketing_opt_in to customers", "description": "",
                    "sql_content": "ALTER TABLE customers ADD COLUMN marketing_opt_in TINYINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '1 when the customer accepts marketing messages';"}]},
                {"position": 3, "name": "Backfill gold customers", "items": [{
                    "position": 1, "ticket_type": "dml", "db_connection_id": ctx["shop"], "database_name": "shop", "title": "Opt in gold customers", "description": "",
                    "sql_content": "UPDATE customers SET marketing_opt_in = 1 WHERE tier = 'gold';"}]},
            ]}
    preview = must(call("POST", "/change-plans/preview", plan, ctx["ben"]), "preview change plan")
    body = must(call("POST", "/change-plans/", {**plan, "preview_hash": preview["preview_hash"]}, ctx["ben"]), "create change plan")
    plan_id = body["id"]
    must(call("POST", f"/change-plans/{plan_id}/submit", {"preview_hash": preview["preview_hash"]}, ctx["ben"]), "submit change plan")

    def read():
        return must(call("GET", f"/change-plans/{plan_id}", token=ctx["ben"]), "read change plan")
    tickets = [stage["items"][0]["child_ticket_no"] for stage in read()["stages"]]
    approve(tickets[0]); execute(tickets[0])
    wait_for(lambda: read().get("current_stage_position") == 2, 60, "the change plan to reach stage 2")
    approve(tickets[1])
    return plan_id


def seed_scheduled_reports(ctx):
    """Two reports the platform runs on a schedule and sends as CSV. Neither is due while screenshots are taken."""
    # Recipients are picked from users that have a chat recipient; these addresses are invented.
    for username in ("olivia.wang", "alice.chen"):
        must(call("PATCH", f"/users/{ctx['users'][username]}", {"lark_recipient": f"{username}@example.com", "lark_recipient_type": "email"}, ctx["admin"]), f"recipient {username}")
    for name, description, cron, recipients, sql in [
        ("Weekly revenue by order status", "Order count and revenue of the last 7 days, for the Monday business review.", "0 9 * * 1", ["olivia.wang"],
         "SELECT status, COUNT(*) AS orders, ROUND(SUM(total_cents) / 100, 2) AS revenue_usd\nFROM orders\nWHERE placed_at >= NOW() - INTERVAL 7 DAY\nGROUP BY status\nORDER BY orders DESC"),
        ("Low stock products", "Products with fewer than 20 units left, for the purchasing team.", "30 7 * * *", ["olivia.wang", "alice.chen"],
         "SELECT sku, title, stock\nFROM products\nWHERE stock < 20\nORDER BY stock, sku"),
    ]:
        must(call("POST", "/scheduled-sql-reports/", {"name": name, "description": description, "db_connection_id": ctx["shop"], "database_name": "shop", "sql_content": sql,
                                                      "cron_expression": cron, "timezone": "Asia/Taipei", "recipient_user_ids": [ctx["users"][u] for u in recipients], "is_active": True},
                  ctx["admin"]), f"scheduled report {name}")


def seed_dba_tools(ctx):
    """Real runs of the DBA tools against the demo shop: a schema sync, an archive task and a binlog export."""
    admin, alice, shop = ctx["admin"], ctx["alice"], ctx["shop"]
    # Session Management reads the process list with the connection's operations credential.
    must(call("PATCH", f"/db-connections/{shop}", {"credentials": [{"credential_role": role, "username": "root", "password": "demo_root"}
                                                                   for role in ("readonly", "readwrite", "rollback", "operations")]}, admin), "operations credential")

    # Table Schemas: copy the table definitions of two tables into the empty staging database.
    request = {"source": {"connection_id": shop, "database": "shop", "tables": ["products", "stores"]}, "target": {"connection_id": shop, "database": "shop_staging"},
               "transformation": {"reset_auto_increment": True, "engine": "", "charset": "", "collation": "", "row_format": ""}}
    token = must(call("POST", "/dba-tools/table-schemas/sync/preview", request, alice), "preview schema sync")["preview_token"]
    job = must(call("POST", "/dba-tools/table-schemas/sync/jobs", {**request, "preview_token": token}, alice), "queue schema sync")
    wait_for(lambda: any(item["id"] == job["id"] and item["status"] == "completed"
                         for item in must(call("GET", "/dba-tools/table-schemas/sync/jobs", token=alice), "list schema syncs")["items"]), 60, "the schema sync")

    # Data Archive: a purge that has run once, and a nightly one that has not run yet.
    def archive_task(name, table, where, schedule):
        request = {"mode": "purge", "source": {"connection_id": shop, "database": "shop", "table": table, "index": "PRIMARY"}, "where": where,
                   "options": {"limit": 1000, "sleep_coef": 0.1, "progress_every": 5000, "run_time_minutes": 0}}
        token = must(call("POST", "/dba-tools/data-archive/preview", request, alice), f"preview archive {name}")["preview_token"]
        return must(call("POST", "/dba-tools/data-archive/tasks", {**request, "name": name, "preview_token": token, **schedule}, alice), f"create archive {name}")["id"]

    task = archive_task("Purge notification log older than 90 days", "notification_log", "sent_at < NOW() - INTERVAL 90 DAY", {"schedule_type": "once"})
    must(call("POST", f"/dba-tools/data-archive/tasks/{task}/runs", None, alice), "start archive run")
    wait_for(lambda: must(call("GET", f"/dba-tools/data-archive/tasks/{task}", token=alice), "read archive task")["runs"][0]["status"] == "succeeded", 120, "the archive run")
    archive_task("Purge cancelled orders after one year", "orders", "status = 'cancelled' AND placed_at < NOW() - INTERVAL 365 DAY",
                 {"schedule_type": "cron", "cron_expression": "30 3 * * *", "timezone": "Asia/Taipei"})

    # Binlog Export: everything this script changed in shop.orders so far, as forward and rollback SQL.
    time.sleep(1)
    job = must(call("POST", "/binlog-exports/", {"source_connection_id": shop, "range_mode": "time", "timezone": "UTC", "start_time": utc(ctx["started_at"] - 60), "end_time": utc(time.time() - 1),
                                                 "database": "shop", "tables": ["orders"], "dml_types": ["update", "delete"], "acknowledge_unfiltered": False}, alice), "queue binlog export")
    wait_for(lambda: must(call("GET", f"/binlog-exports/{job['id']}", token=alice), "read binlog export").get("status") == "succeeded", 120, "the binlog export")


def seed_workflow_rule(ctx):
    """One connection-specific rule next to the global ones: analytics DDL can also be approved by a DBA."""
    rules = must(call("GET", "/settings/workflow-rules", token=ctx["admin"]), "read workflow rules")["workflow_rules"]
    rules.insert(1, {"rule_name": "Analytics DDL", "ticket_type": "ddl", "db_connection_id": ctx["analytics"], "approval_enabled": True, "execution_mode": "manual",
                  "approval_auth_groups": ["data_owner", "dba"], "executor_auth_groups": ["dba"], "priority": 100, "enabled": True})
    must(call("PUT", "/settings/workflow-rules", {"workflow_rules": rules}, ctx["admin"]), "add workflow rule")


if __name__ == "__main__":
    main()
