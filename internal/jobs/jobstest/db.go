// Package jobstest provisions a disposable, Unix-socket-only test database.
package jobstest

import (
	"context"
	"os"
	"os/exec"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"nitold/internal/storage/pg"
)

// Pool migrates a private cluster, then switches to the unprivileged qi_app.
// No environment credentials, externally managed clusters or containers used.
func Pool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("initdb requires a non-root user")
	}
	for _, bin := range []string{"initdb", "pg_ctl", "psql"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s unavailable", bin)
		}
	}
	dir, err := os.MkdirTemp("", "nitold-pg-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	run := func(name string, args ...string) {
		t.Helper()
		if b, err := exec.Command(name, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", name, err, b)
		}
	}
	run("initdb", "-D", dir, "-U", "postgres", "--auth=trust", "--no-locale", "-E", "UTF8")
	run("pg_ctl", "-D", dir, "-l", dir+"/log", "-o", "-c listen_addresses='' -k .", "-w", "start")
	t.Cleanup(func() { run("pg_ctl", "-D", dir, "-m", "immediate", "-w", "stop") })
	ctx := context.Background()
	dsn := "dbname=postgres sslmode=disable host='" + dir + "' user="
	if err = pg.RunMigrations(ctx, dsn+"postgres"); err != nil {
		t.Fatal(err)
	}
	run("psql", "-X", "-v", "ON_ERROR_STOP=1", "-h", dir, "-U", "postgres", "-d", "postgres", "-c", "ALTER ROLE qi_app LOGIN")
	pool, err := pg.NewPool(ctx, dsn+"qi_app")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}
