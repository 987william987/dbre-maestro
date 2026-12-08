#!/usr/bin/env bash
# SQL 審查真實提交測試：建立全新目標 MySQL、灌入 fixture，再對本機執行中的 Maestro 跑 sql_review_e2e.py。
# 前置：docker compose 已啟動 Maestro（含最新程式碼），並設定 MAESTRO_E2E_USER／MAESTRO_E2E_PASSWORD。
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
export E2E_TARGET_CONTAINER="${E2E_TARGET_CONTAINER:-maestro-sql-review-e2e-target}"
container="$E2E_TARGET_CONTAINER"
export E2E_TARGET_PORT="${E2E_TARGET_PORT:-13330}"
export E2E_TARGET_PASSWORD="${E2E_TARGET_PASSWORD:-e2e_root}"

cleanup() {
  if [ "${E2E_KEEP_TARGET:-0}" != "1" ]; then
    docker rm -f "$container" >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

docker rm -f "$container" >/dev/null 2>&1 || true
docker run -d --name "$container" -p "${E2E_TARGET_PORT}:3306" -e MYSQL_ROOT_PASSWORD="$E2E_TARGET_PASSWORD" \
  mysql:8.0 --character-set-server=utf8mb4 --collation-server=utf8mb4_0900_ai_ci --sql-mode="" >/dev/null
for _ in $(seq 1 90); do
  if docker exec "$container" mysql -uroot -p"$E2E_TARGET_PASSWORD" -e "SELECT 1" >/dev/null 2>&1; then
    break
  fi
  sleep 2
done
docker exec -i "$container" mysql -uroot -p"$E2E_TARGET_PASSWORD" 2>/dev/null < "$here/fixture.sql"

python3 -I "$here/sql_review_e2e.py"
