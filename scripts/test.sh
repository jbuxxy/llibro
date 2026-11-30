#!/usr/bin/env bash
# Full test run: builds the web app, then runs `go test` against in-memory
# SQLite AND a throwaway postgres:18 container, removed afterwards.
set -euo pipefail
cd "$(dirname "$0")/.."

(cd web && bun install --frozen-lockfile >/dev/null && bun run build >/dev/null)

net=llibro-test-$$
pg=llibro-test-pg-$$
# -v: the database's data volume goes too (each run otherwise leaks ~670 MB).
cleanup() { docker rm -f -v "$pg" >/dev/null 2>&1 || true; docker network rm "$net" >/dev/null 2>&1 || true; }
trap cleanup EXIT

docker network create "$net" >/dev/null
docker run -d --name "$pg" --network "$net" -e POSTGRES_PASSWORD=test -e POSTGRES_DB=llibro_test postgres:18-alpine >/dev/null
for _ in $(seq 60); do
  docker exec "$pg" pg_isready -U postgres -d llibro_test >/dev/null 2>&1 && break
  sleep 0.5
done

DOCKER_NETWORK=$net LLIBRO_TEST_PG_HOST=$pg scripts/go.sh test ./... "$@"
