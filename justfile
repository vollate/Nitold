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

# Update flake.lock without invoking Nix's libgit2 fetcher (which rejects SHA-256 Git repos)
flake-lock:
    #!/usr/bin/env bash
    set -euo pipefail
    flake_dir="$(mktemp -d)"
    trap 'rm -rf "$flake_dir"' EXIT
    cp flake.nix "$flake_dir/flake.nix"
    if [[ -f flake.lock ]]; then
        cp flake.lock "$flake_dir/flake.lock"
    fi
    nix --extra-experimental-features 'nix-command flakes' flake lock "path:$flake_dir"
    cp "$flake_dir/flake.lock" flake.lock

# Build frontend and start local HTTP development server (loopback by default)
dev-serve:
    #!/usr/bin/env bash
    set -euo pipefail
    if [[ ${NITOLD_FLAKE_SHELL:-} != 1 ]] && command -v nix >/dev/null; then
        # Stage only flake.nix (and optional flake.lock) into a temporary directory
        # so Nix uses path: instead of libgit2 (unsupported on SHA-256 Git repos)
        # without copying library/, cache/, or node_modules/ into the Nix store.
        flake_dir="$(mktemp -d)"
        trap 'rm -rf "$flake_dir"' EXIT
        cp flake.nix "$flake_dir/flake.nix"
        if [[ -f flake.lock ]]; then
            cp flake.lock "$flake_dir/flake.lock"
        fi
        nix develop --extra-experimental-features 'nix-command flakes' --no-write-lock-file "path:$flake_dir" --command just dev-serve
        exit $?
    fi

    just web-build
    mkdir -p library cache scratch
    # config.Load accepts either NAME or NAME_FILE, never both.
    default_setting() {
        local file_key="${1}_FILE"
        if [[ -z ${!1+x} && -z ${!file_key+x} ]]; then
            export "$1=$2"
        fi
    }
    default_setting DATABASE_URL {{ quote(dev_database_url) }}
    default_setting REDIS_URL {{ quote(dev_redis_url) }}
    default_setting HTTP_ADDR '127.0.0.1:8080'
    default_setting PUBLIC_BASE_URL 'http://127.0.0.1:8080'
    default_setting ALLOWED_ORIGINS 'http://127.0.0.1:8080,http://localhost:8080'
    default_setting COOKIE_SECURE false
    default_setting NITOLD_LIBRARY_ROOT "$PWD/library"
    default_setting NITOLD_CACHE_DIR "$PWD/cache"
    default_setting NITOLD_SCRATCH_DIR "$PWD/scratch"
    exec go run ./cmd/nitold serve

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
