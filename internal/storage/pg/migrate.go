package pg

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"quic-image/migrations"
)

// RunMigrations applies pending embedded migrations with an offline admin DSN.
// In Docker, use the bootstrap postgres superuser for this call. The baseline
// creates two unprivileged NOLOGIN roles and assigns schema ownership to migrator.
// After the first migration, connect with psql as the bootstrap superuser, run
// `ALTER ROLE qi_app LOGIN;` and then `\password qi_app` (interactive; no password
// in SQL history). Set DATABASE_URL to that login for the app and RLS tests.
// Never grant qi_app membership in migrator or use the bootstrap DSN for HTTP.
func RunMigrations(ctx context.Context, dsn string) error {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return err
	}
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS)
	if err != nil {
		return err
	}
	_, err = provider.Up(ctx)
	return err
}
