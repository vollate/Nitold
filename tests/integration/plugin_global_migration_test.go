package integration

import (
	"errors"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"nitold/internal/storage/pg"
	"nitold/migrations"
)

func TestPluginGlobalMigration(t *testing.T) {
	owner := os.Getenv("NITOLD_TEST_DATABASE_URL")
	if owner == "" {
		t.Skip("requires integration PostgreSQL")
	}
	ctx := t.Context()
	cfg, admin := database(t, owner, "")
	conn, err := pgx.ParseConfig(admin)
	check(t, err)
	db := stdlib.OpenDB(*conn)
	defer db.Close()
	m, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS)
	check(t, err)
	_, err = m.DownTo(ctx, 17)
	check(t, err)
	pool, err := pg.NewPool(ctx, cfg.DatabaseURL)
	check(t, err)
	defer pool.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		_, err := pool.Exec(ctx, sql, args...)
		check(t, err)
	}
	assert := func(msg, sql string, args ...any) {
		t.Helper()
		var ok bool
		check(t, pool.QueryRow(ctx, sql, args...).Scan(&ok))
		if !ok {
			t.Fatal(msg)
		}
	}

	// The login plugin only has a scoped account. The consumer has both a
	// global and a scoped automation, each with different settings.
	actor, lib, provider, plugin := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	login, local, global := uuid.New(), uuid.New(), uuid.New()
	exec(`insert into qi.users(id,login_key,display_name,role) values($1,'admin','Admin','admin')`, actor)
	exec(`insert into qi.libraries(id,name) values($1,'Main')`, lib)
	exec(`insert into qi.js_plugins(id,plugin_key,version,display_name,entry_source,manifest,package_sha256)
 values ($1,'test.login','1.0.0','Login','mock','{"types":["login"]}',digest('login','sha256')),
        ($2,'test.consumer','1.0.0','Consumer','mock','{"types":["metadata"]}',digest('consumer','sha256'))`, provider, plugin)
	exec(`insert into qi.plugin_configs(id,plugin_id,library_id,name,enabled) values($1,$2,$3,'Login',true)`, login, provider, lib)
	exec(`insert into qi.plugin_configs(id,plugin_id,library_id,name,enabled,login_config_id,config,hook_events,run_as_user_id)
 values ($1,$3,$4,'Local',true,$5,'{"local":true}',array['archive.imported'],$6),
        ($2,$3,null,'Global',true,null,'{"local":false}',array['archive.imported'],$6)`, local, global, plugin, lib, login, actor)
	exec(`insert into qi.plugin_secrets(config_id,secret_name,key_id,wrapped_dek,wrap_nonce,nonce,ciphertext)
 values ($1,'mock','mock',repeat('x',48)::bytea,repeat('y',12)::bytea,repeat('z',12)::bytea,repeat('a',16)::bytea)`, login)
	archive, rev, finished := uuid.New(), uuid.New(), uuid.New()
	exec(`insert into qi.archives(id,library_id,title,title_sort) values ($1,$2,'Archive','archive')`, archive, lib)
	exec(`insert into qi.archive_revisions(id,archive_id,revision_no,format,status,source_bytes,page_count,manifest_sha256,published_at,budget_checked)
 values ($1,$2,1,'zip','ready',1,1,digest('revision','sha256'),now(),true)`, rev, archive)
	exec(`insert into qi.jobs(kind,payload,status,lease_owner,lease_until,finished_at,id)
 values ('plugin.batch',jsonb_build_object('config_id',$1::uuid),'queued',null,null,null,default),
        ('plugin.batch',jsonb_build_object('config_id',$1::uuid),'running',gen_random_uuid(),now()+interval '1 minute',null,default),
        ('plugin.batch',jsonb_build_object('config_id',$1::uuid),'failed',null,null,now(),$3),
        ('plugin.batch',jsonb_build_object('config_id',$2::uuid),'queued',null,null,null,default)`, local, global, finished)
	exec(`insert into qi.plugin_runs(config_id,plugin_id,job_id,archive_id,revision_id,requested_by,idempotency_key,config_version,grant_version,credential_version,metadata_version,labels_version,status,finished_at)
 values ($1,$2,$3,$4,$5,$6,digest('run','sha256'),1,1,1,1,1,'failed',now())`, local, plugin, finished, archive, rev, actor)

	_, err = m.UpTo(ctx, 18)
	check(t, err)
	assert("scoped login or automation was lost or promoted", `select count(*)=3 and
 count(*) filter (where library_id=$1 and not enabled and id in ($2,$3))=2 and
 bool_or(id=$2 and login_config_id=$3 and config='{"local":true}') and
 bool_or(id=$4 and library_id is null and enabled and row_version=1 and login_config_id is null
   and config='{"local":false}' and hook_events=array['archive.imported'] and run_as_user_id=$5)
 from qi.plugin_configs`, lib, local, login, global, actor)
	assert("scoped secret or run history was lost", `select
 exists(select from qi.plugin_secrets where config_id=$1 and ciphertext=repeat('a',16)::bytea) and
 exists(select from qi.plugin_runs where config_id=$2 and job_id=$3 and status='failed')`, login, local, finished)
	assert("incorrect cancellation of plugin jobs", `select
 count(*) filter (where payload->>'config_id'=$1 and cancel_requested and status='cancelled')=1 and
 count(*) filter (where payload->>'config_id'=$1 and cancel_requested and status='running')=1 and
 count(*) filter (where payload->>'config_id'=$1 and not cancel_requested and status='failed')=1 and
 count(*) filter (where payload->>'config_id'=$2 and not cancel_requested and status='queued')=1 from qi.jobs`, local.String(), global.String())
	_, err = pool.Exec(ctx, `update qi.plugin_configs set enabled=true where id=$1`, local)
	var constraint *pgconn.PgError
	if !errors.As(err, &constraint) || constraint.Code != "23514" {
		t.Fatalf("expected retired config to stay disabled, got %v", err)
	}
	_, err = m.DownTo(ctx, 17)
	check(t, err)
	assert("rollback resumed a retired configuration", `select bool_and(not enabled) from qi.plugin_configs where library_id=$1`, lib)
	exec(`update qi.plugin_configs set enabled=true where id=$1`, local)
}
