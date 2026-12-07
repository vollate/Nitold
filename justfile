set shell := ["bash", "-euo", "pipefail", "-c"]

compose := env_var_or_default("COMPOSE", "docker compose")
dev_compose := compose + " -f docker-compose.dev.yml"
dev_database_url := env_var_or_default("DEV_DATABASE_URL", "postgres://nitold_app_login:nitold_dev_app@127.0.0.1:54329/nitold?sslmode=disable")
dev_migrator_url := env_var_or_default("DEV_MIGRATOR_URL", "postgres://postgres:nitold_dev_admin@127.0.0.1:54329/nitold?sslmode=disable")
dev_redis_url := env_var_or_default("DEV_REDIS_URL", "redis://127.0.0.1:63799/0")

# List available recipes
default:
    @just --list

# Start full-access agy inside the development container
[positional-arguments]
agy *args:
    @./scripts/agy "$@"

# Install frontend dependencies
web-install:
    pnpm --dir web install --frozen-lockfile

# Build frontend production assets into web/dist/ for Go embed.FS
web-build:
    @test -d web/node_modules || pnpm --dir web install --frozen-lockfile
    pnpm --dir web run build

# Start Vite frontend dev server (proxies /api and /media to 127.0.0.1:8080)
web-dev:
    pnpm --dir web dev

# Run frontend unit tests
web-test:
    pnpm --dir web test

# Build frontend and run Playwright headless browser tests
web-test-browser: web-build
    pnpm --dir web test:browser

# Start development PostgreSQL & Redis containers and wait until PostgreSQL is ready
dev-up:
    {{ dev_compose }} up -d
    @pg_isready -q -h 127.0.0.1 -p 54329 || { \
      for i in $(seq 1 60); do sleep 1; pg_isready -q -h 127.0.0.1 -p 54329 && exit 0; done; \
      echo 'development PostgreSQL did not become ready' >&2; exit 1; }

# Stop development PostgreSQL & Redis containers (preserves volumes)
dev-down:
    {{ dev_compose }} down

# Apply Goose database migrations to the development database
migrate:
    DATABASE_URL='{{ dev_database_url }}' \
    REDIS_URL='{{ dev_redis_url }}' \
    MIGRATOR_DATABASE_URL='{{ dev_migrator_url }}' \
    go run ./cmd/nitold migrate

# Bootstrap initial admin user (first-time setup)
dev-bootstrap:
    DATABASE_URL='{{ dev_database_url }}' \
    REDIS_URL='{{ dev_redis_url }}' \
    go run ./cmd/nitold admin bootstrap --login admin --name Admin

# Recover admin user password
dev-recover:
    DATABASE_URL='{{ dev_database_url }}' \
    REDIS_URL='{{ dev_redis_url }}' \
    go run ./cmd/nitold admin recover --login admin

# Build frontend and start local HTTP development server (loopback only)
dev-serve: web-build
    @mkdir -p library cache scratch
    DATABASE_URL='{{ dev_database_url }}' \
    REDIS_URL='{{ dev_redis_url }}' \
    HTTP_ADDR="${HTTP_ADDR:-127.0.0.1:8080}" \
    PUBLIC_BASE_URL="${PUBLIC_BASE_URL:-http://127.0.0.1:8080}" \
    ALLOWED_ORIGINS="${ALLOWED_ORIGINS:-http://127.0.0.1:8080,http://localhost:8080}" \
    COOKIE_SECURE="${COOKIE_SECURE:-false}" \
    TLS_CERT_FILE="${TLS_CERT_FILE:-}" \
    TLS_KEY_FILE="${TLS_KEY_FILE:-}" \
    PLUGINS_ENABLED="${PLUGINS_ENABLED:-false}" \
    NITOLD_PLUGINS_DEV_DIR="${NITOLD_PLUGINS_DEV_DIR:-}" \
    NITOLD_LIBRARY_ROOT="${NITOLD_LIBRARY_ROOT:-$PWD/library}" \
    NITOLD_CACHE_DIR="${NITOLD_CACHE_DIR:-$PWD/cache}" \
    NITOLD_SCRATCH_DIR="${NITOLD_SCRATCH_DIR:-$PWD/scratch}" \
    go run ./cmd/nitold serve

# Build frontend and run Go unit tests
test: web-build
    go test ./...

# Run canonical PostgreSQL baseline schema verifier in a disposable DB (requires dev-up)
test-sql:
    @db="nitold_baseline_$$"; \
    pg() { {{ dev_compose }} exec -T postgres "$@"; }; \
    pg createdb -U postgres "$db"; \
    trap 'pg dropdb -U postgres "$db"' EXIT; \
    pg psql -X -v ON_ERROR_STOP=1 -U postgres -d "$db" < docs/architecture/schema.postgres.sql; \
    pg psql -X -v ON_ERROR_STOP=1 -U postgres -d "$db" < tests/sql/verify_baseline.sql

# Run Go integration tests with -race (requires dev-up and host psql)
test-integration: web-build
    NITOLD_TEST_DATABASE_URL='{{ dev_migrator_url }}' \
    NITOLD_TEST_APP_DATABASE_URL='{{ dev_database_url }}' \
    NITOLD_TEST_REDIS_URL='{{ dev_redis_url }}' \
    go test -race -count=1 ./tests/integration

# Build frontend and run all Go & frontend tests
test-all: web-test web-test-browser test test-integration

# Build frontend and compile all Go packages
build: web-build
    CGO_ENABLED=0 go build -mod=readonly ./...

# Format Go and frontend TypeScript/CSS files
fmt:
    go fmt ./...
    @test -d web/node_modules || pnpm --dir web install --frozen-lockfile
    pnpm --dir web run fmt
