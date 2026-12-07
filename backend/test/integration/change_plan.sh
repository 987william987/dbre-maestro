#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
compose_file="$repo_root/backend/test/integration/change_plan.compose.yml"
project="maestro-change-plan-it-$$"

cleanup() {
  docker compose -p "$project" -f "$compose_file" down --volumes --remove-orphans >/dev/null 2>&1 || true
}
trap cleanup EXIT

docker compose -p "$project" -f "$compose_file" up -d --wait
export CHANGE_PLAN_INTEGRATION=1
export CHANGE_PLAN_IT_DSN="root:change_plan_it@tcp(127.0.0.1:${CHANGE_PLAN_IT_MYSQL_PORT:-13320})/maestro_change_plan_it?parseTime=true&multiStatements=true"
export CHANGE_PLAN_IT_TARGET_DSN="root:change_plan_target@tcp(127.0.0.1:${CHANGE_PLAN_IT_TARGET_MYSQL_PORT:-13321})/?parseTime=true&multiStatements=true"
export CHANGE_PLAN_IT_SHADOW_DSN="maestro_shadow:change_plan_shadow@tcp(127.0.0.1:${CHANGE_PLAN_IT_TARGET_MYSQL_PORT:-13321})/?parseTime=true&multiStatements=true"

cd "$repo_root/backend"
go test -tags=integration -count=1 ./internal/handler -run '^(TestChangePlanIntegration|TestLarkCardActionPermissionsIntegration)$'
