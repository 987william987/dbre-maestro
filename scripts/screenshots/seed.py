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


def main():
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
    ben, olivia, alice = login("ben.lin"), login("olivia.wang"), login("alice.chen")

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
                     "db_metadata_object_cron": "0 0 1 1 *"})
    must(call("PATCH", "/settings", settings, admin), "set metadata scan scope")

    # --- DB Metadata: production-sized figures written straight into the snapshot table ---------------
    # The scan would report the tiny demo tables; the page is easier to read with realistic sizes.
    metadata_sql = open(os.path.join(HERE, "fixtures", "metadata-demo.sql"), encoding="utf-8").read()
    metadata_sql = metadata_sql.replace("@shop_id", str(connections["demo-shop-mysql"])).replace("@analytics_id", str(connections["demo-analytics-pg"]))
    subprocess.run(["docker", "compose", "-f", os.path.join(HERE, "compose.yml"), "exec", "-T", "meta-mysql", "mysql", "-uroot", "-pdemo_root", "maestro"],
                   input=metadata_sql.encode(), check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)

    json.dump({"tickets": {key: no for key, (no, _) in created.items()}, "connections": connections},
              open(os.path.join(HERE, ".seed-state.json"), "w"), indent=2)
    for key, (no, state) in created.items():
        print(f"{key:24} {no}  {state}")


if __name__ == "__main__":
    main()
