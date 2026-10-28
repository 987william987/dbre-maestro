#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
compose_file="$repo_root/backend/test/integration/data_archive.compose.yml"
project="maestro-data-archive-it-$$"

cleanup() {
  docker compose -p "$project" -f "$compose_file" down --volumes --remove-orphans >/dev/null 2>&1 || true
}
trap cleanup EXIT

docker compose -p "$project" -f "$compose_file" up -d --wait mysql80-archive-source mysql80-archive-dest
docker compose -p "$project" -f "$compose_file" run --build --rm data-archive-test \
  -test.v -test.count=1 -test.timeout=10m -test.run '^TestDataArchiveIntegration'
