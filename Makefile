COMPOSE ?= docker compose
DEV = $(COMPOSE) -f docker-compose.dev.yml
DEV_DATABASE_URL ?= postgres://qi_app_login:qi_dev_app@127.0.0.1:54329/quic_image?sslmode=disable
DEV_MIGRATOR_URL ?= postgres://postgres:qi_dev_admin@127.0.0.1:54329/quic_image?sslmode=disable
DEV_REDIS_URL ?= redis://127.0.0.1:63799/0
DEV_ENV = DATABASE_URL='$(DEV_DATABASE_URL)' REDIS_URL='$(DEV_REDIS_URL)'

.PHONY: dev-up dev-down dev-bootstrap dev-recover dev-serve migrate test test-sql test-integration build

dev-up:
	$(DEV) up -d
	@pg_isready -q -h 127.0.0.1 -p 54329 || { \
	  for i in $$(seq 1 60); do sleep 1; pg_isready -q -h 127.0.0.1 -p 54329 && exit 0; done; \
	  echo 'development PostgreSQL did not become ready' >&2; exit 1; }

# Local HTTP only. Production uses TLS, a Secure cookie, and unique secrets.
dev-serve:
	@mkdir -p library
	$(DEV_ENV) HTTP_ADDR=127.0.0.1:8080 PUBLIC_BASE_URL=http://127.0.0.1:8080 COOKIE_SECURE=false \
	  QI_LIBRARY_ROOT="$${QI_LIBRARY_ROOT:-$$PWD/library}" QI_CACHE_DIR="$${QI_CACHE_DIR:-$$PWD/cache}" \
	  go run ./cmd/quic-image serve

dev-bootstrap:
	$(DEV_ENV) go run ./cmd/quic-image admin bootstrap --login admin --name Admin

dev-recover:
	$(DEV_ENV) go run ./cmd/quic-image admin recover --login admin

dev-down:
	$(DEV) down

migrate:
	$(DEV_ENV) MIGRATOR_DATABASE_URL='$(DEV_MIGRATOR_URL)' go run ./cmd/quic-image migrate

test:
	go test ./...

# The canonical verifier writes fixtures. Never load them into the app DB.
# Run after dev-up; use container psql so no host PostgreSQL tools are needed.
test-sql:
	@set -eu; db=qi_baseline_$$$$; \
	pg() { $(DEV) exec -T postgres "$$@"; }; \
	pg createdb -U postgres "$$db"; \
	trap 'pg dropdb -U postgres "$$db"' EXIT; \
	pg psql -X -v ON_ERROR_STOP=1 -U postgres -d "$$db" < docs/architecture/schema.postgres.sql; \
	pg psql -X -v ON_ERROR_STOP=1 -U postgres -d "$$db" < tests/sql/verify_baseline.sql

# Requires dev-up and host psql. Tests provision their own disposable databases.
test-integration:
	QI_TEST_DATABASE_URL='$(DEV_MIGRATOR_URL)' QI_TEST_APP_DATABASE_URL='$(DEV_DATABASE_URL)' QI_TEST_REDIS_URL='$(DEV_REDIS_URL)' go test -race -count=1 ./tests/integration

build:
	CGO_ENABLED=0 go build -mod=readonly ./...
