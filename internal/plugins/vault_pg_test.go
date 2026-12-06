package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"nitold/internal/config"
	"nitold/internal/jobs/jobstest"
	"nitold/internal/storage/pg"
)

func TestVaultRefreshCAS(t *testing.T) {
	ctx := t.Context()
	pool := jobstest.Pool(t)
	actor := uuid.New()
	tx := func(fn func(pgx.Tx) error) error { return pg.WithUserTx(ctx, pool, actor, fn) }
	if e := tx(func(q pgx.Tx) error {
		_, e := q.Exec(ctx, `insert into qi.users(id,login_key,display_name,role) values($1,'admin','Admin','admin')`, actor)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	s := NewService(pool, nil, nil, config.Config{VaultKEK: random(32)}, nil)
	raw, src, _ := example(t)
	pkg, e := s.Install(ctx, actor, raw, src)
	if e != nil {
		t.Fatal(e)
	}
	idOf := func(doc Document) uuid.UUID {
		var dto struct{ ID uuid.UUID }
		if json.Unmarshal(doc, &dto) != nil || dto.ID == uuid.Nil {
			t.Fatal("missing id")
		}
		return dto.ID
	}
	cfg, e := s.CreateConfig(ctx, actor, ConfigInput{PluginID: idOf(pkg), Name: "test"})
	if e != nil {
		t.Fatal(e)
	}
	id := idOf(cfg)
	if e = s.PutSecret(ctx, actor, id, "cookie", "s=initial"); e != nil {
		t.Fatal(e)
	}
	var ver int64
	var plain []byte
	load := func(context.Context) error {
		return tx(func(q pgx.Tx) error {
			var e error
			plain, ver, e = s.vault.decryptSecret(ctx, q, id, "cookie")
			return e
		})
	}
	if e = load(ctx); e != nil || string(plain) != "s=initial" {
		t.Fatal("decrypt", e)
	}
	jar, e := loadCookies(plain)
	if e != nil {
		t.Fatal(e)
	}
	jar.Seed = "s=next"
	refresh := func() error {
		return tx(func(q pgx.Tx) error { return s.vault.refreshCookie(ctx, q, id, "cookie", ver, jar) })
	}
	if e = refresh(); e != nil {
		t.Fatal(e)
	}
	if e = refresh(); !errors.Is(e, ErrConflict) {
		t.Fatal("accepted stale cookie update", e)
	}
	if e = load(ctx); e != nil || ver != 2 || !bytes.Contains(plain, []byte("s=next")) {
		t.Fatal("reload", e)
	}
	if e = s.RevokeSecret(ctx, actor, id, "cookie"); e != nil {
		t.Fatal(e)
	}
	if e = refresh(); !errors.Is(e, ErrConflict) {
		t.Fatal("resurrected revoked secret", e)
	}
	if e = load(ctx); !errors.Is(e, pgx.ErrNoRows) {
		t.Fatal("decrypted revoked secret", e)
	}
}
