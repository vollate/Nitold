#!/usr/bin/env bash
# Disposable M0 + M1 + M2 acceptance run. Requires Docker/Podman, the two cached images,
# Go, host PostgreSQL binaries, and free loopback ports (override NITOLD_PG_PORT/NITOLD_REDIS_PORT).
set -euo pipefail
cd "$(dirname "$0")/../.."
pgport=${NITOLD_PG_PORT:-54349}
redisport=${NITOLD_REDIS_PORT:-63809}
work=$(mktemp -d)
pg=''; redis=''
cleanup() {
    if [[ -n $redis ]]; then docker rm -f -v "$redis"; fi
    if [[ -n $pg ]]; then docker rm -f -v "$pg"; fi
    rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

if [[ ! -f web/dist/index.html ]]; then
    (cd web && pnpm install --frozen-lockfile && pnpm run build)
fi
go mod tidy
go vet ./...
go build ./...
# Track created IDs (not names); even a failed port bind is cleaned up.
cp build/dev/init-roles.sql build/dev/redis.conf "$work/"
pg=$(docker create --pull=never -p "127.0.0.1:$pgport:5432" \
    -e POSTGRES_PASSWORD=nitold_dev_admin -e POSTGRES_DB=nitold \
    -v "$work/init-roles.sql:/docker-entrypoint-initdb.d/10-roles.sql:ro,Z" \
    docker.io/library/postgres:latest)
redis=$(docker create --pull=never -p "127.0.0.1:$redisport:6379" \
    -v "$work/redis.conf:/etc/redis/redis.conf:ro,Z" \
    docker.io/library/redis:latest redis-server /etc/redis/redis.conf)
docker start "$pg" "$redis"
for ((i=0; i<60; ++i)); do
    if docker exec "$pg" pg_isready -q -h 127.0.0.1 -U postgres; then break; fi
    sleep 1
done
docker exec "$pg" pg_isready -h 127.0.0.1 -U postgres
docker exec "$redis" redis-cli ping | grep -x PONG
export DATABASE_URL="postgres://nitold_app_login:nitold_dev_app@127.0.0.1:$pgport/nitold?sslmode=disable"
export MIGRATOR_DATABASE_URL="postgres://postgres:nitold_dev_admin@127.0.0.1:$pgport/nitold?sslmode=disable"
export REDIS_URL="redis://127.0.0.1:$redisport/0"
export NITOLD_TEST_DATABASE_URL="$MIGRATOR_DATABASE_URL" NITOLD_TEST_APP_DATABASE_URL="$DATABASE_URL" NITOLD_TEST_REDIS_URL="$REDIS_URL"
go build -o "$work/nitold" ./cmd/nitold
"$work/nitold" migrate
"$work/nitold" admin bootstrap --login smoke --name Smoke --password nitold_dev_smoke
docker exec "$pg" createdb -U postgres nitold_baseline
MIGRATOR_DATABASE_URL="${MIGRATOR_DATABASE_URL/nitold/nitold_baseline}" "$work/nitold" migrate
docker exec -i "$pg" psql -X -v ON_ERROR_STOP=1 -U postgres -d nitold_baseline < tests/sql/verify_baseline.sql
export NITOLD_TEST_APP_BIN="$work/nitold" NITOLD_TEST_MEDIA_WORKER="$work/nitold-media-worker" NITOLD_M1_TEST_PG=1 NITOLD_M2_TEST_PG=1 NITOLD_LRR_TEST_REDIS=1
go build -race -o "$NITOLD_TEST_MEDIA_WORKER" ./cmd/nitold-media-worker
# Exercise the real embedded UI when the local web toolchain is available.
# NITOLD_TEST_BROWSER=1 forces it (missing dependencies then fail the run).
if [[ -z ${NITOLD_TEST_BROWSER+x} && -d web/node_modules/playwright-core ]] && command -v "${CHROME_BIN:-google-chrome}" >/dev/null; then
    export NITOLD_TEST_BROWSER=1
fi
go test -race -v -count=1 ./...
