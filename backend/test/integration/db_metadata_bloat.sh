#!/usr/bin/env bash
# Checks the PostgreSQL fragmentation (bloat) estimate of the DB Metadata object snapshot against a real
# PostgreSQL where the true answer is known (a table with 60% of its rows deleted).
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
container="maestro-bloat-it-$$"
port="${BLOAT_IT_POSTGRES_PORT:-15442}"

cleanup() {
  docker rm -f "$container" >/dev/null 2>&1 || true
}
trap cleanup EXIT

docker run -d --name "$container" -p "${port}:5432" -e POSTGRES_PASSWORD=bloat_it postgres:16 >/dev/null
for _ in $(seq 1 60); do
  if docker exec "$container" psql -U postgres -c "SELECT 1" >/dev/null 2>&1; then break; fi
  sleep 1
done
sleep 1

export MAESTRO_TEST_PG_DSN="postgres://postgres:bloat_it@127.0.0.1:${port}/postgres?sslmode=disable"
cd "$repo_root/backend"
go test -tags=integration -count=1 ./internal/job -run '^TestPostgresBloatEstimateAgainstRealDatabase$'
