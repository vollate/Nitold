package authz

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"quic-image/internal/storage/pg"
)

// Loader uses a runtime (qi_app) pool connected to the primary. After any
// successful mutation the service must invalidate policy caches and broadcast.
type Loader struct{ pool *pgxpool.Pool }

func NewLoader(pool *pgxpool.Pool) *Loader { return &Loader{pool: pool} }

// Both direct grants and every current group grant contribute, with no priority
// by source. All statements below use the same repeatable-read snapshot.
const subjectMatch = `(user_id = $1 OR group_id IN (SELECT group_id FROM qi.group_members WHERE user_id = $1))`

// Load returns pgx.ErrNoRows for unknown and inactive users, never a partial policy.
func (l *Loader) Load(ctx context.Context, userID uuid.UUID) (*UserPolicy, error) {
	p := &UserPolicy{UserID: userID, Libraries: make(map[uuid.UUID]LibraryScope)}
	err := pgx.BeginTxFunc(ctx, l.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT role::text,status::text FROM qi.users WHERE id=$1 AND status='active'`, userID).Scan(&p.Role, &p.Status)
		if err != nil || p.admin() {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT b.id,bool_or(g.can_manage),b.default_label_visible FROM qi.library_grants g JOIN qi.libraries b ON b.id=g.library_id WHERE `+subjectMatch+` GROUP BY b.id`, userID)
		if err != nil {
			return err
		}
		var s LibraryScope
		_, err = pgx.ForEachRow(rows, []any{&s.LibraryID, &s.CanManage, &s.DefaultLabelVisible}, func() error { p.Libraries[s.LibraryID] = s; return nil })
		if err != nil || len(p.Libraries) == 0 {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT library_id,label_id,namespace_id FROM qi.label_gates`)
		if err != nil {
			return err
		}
		p.Gates, err = pgx.CollectRows(rows, pgx.RowToStructByPos[LabelGate])
		if err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT library_id,label_id,namespace_id,effect::text FROM qi.label_rules WHERE `+subjectMatch, userID)
		if err != nil {
			return err
		}
		p.Rules, err = pgx.CollectRows(rows, pgx.RowToStructByPos[LabelRule])
		return err
	})
	if err != nil {
		return nil, err
	}
	p.index = make(map[uuid.UUID]visibility, len(p.Libraries))
	for id := range p.Libraries {
		p.index[id] = p.visibility(id)
	}
	return p, nil
}

// Principal identifies exactly one subject of a grant or rule, as enforced by the schema.
type Principal struct{ UserID, GroupID *uuid.UUID }

var ErrNotAdmin = errors.New("active admin required")

// Check and lock the actor on the primary until commit, so a concurrent
// demotion/disable cannot race the edit. Never use the caller's cached role.
func (l *Loader) adminExec(ctx context.Context, actor uuid.UUID, stmt string, args ...any) error {
	if actor == uuid.Nil {
		return ErrNotAdmin
	}
	return pg.WithUserTx(ctx, l.pool, actor, func(tx pgx.Tx) error {
		var ok bool
		err := tx.QueryRow(ctx, `SELECT true FROM qi.users WHERE id=$1 AND role='admin' AND status='active' FOR SHARE`, actor).Scan(&ok)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotAdmin
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, stmt, args...)
		return err
	})
}

func (l *Loader) GrantLibrary(ctx context.Context, actor, libID uuid.UUID, subject Principal, canManage bool) error {
	return l.adminExec(ctx, actor, `INSERT INTO qi.library_grants(library_id,user_id,group_id,can_manage,created_by) VALUES($1,$2,$3,$4,$5)
 ON CONFLICT(library_id,user_id,group_id) DO UPDATE SET can_manage=excluded.can_manage`, libID, subject.UserID, subject.GroupID, canManage, actor)
}
func (l *Loader) RevokeLibrary(ctx context.Context, actor, libID uuid.UUID, subject Principal) error {
	return l.adminExec(ctx, actor, `DELETE FROM qi.library_grants WHERE library_id=$1 AND user_id IS NOT DISTINCT FROM $2 AND group_id IS NOT DISTINCT FROM $3`, libID, subject.UserID, subject.GroupID)
}
func (l *Loader) AddLabelGate(ctx context.Context, actor uuid.UUID, g LabelGate) error {
	return l.adminExec(ctx, actor, `INSERT INTO qi.label_gates(library_id,label_id,namespace_id,created_by) VALUES($1,$2,$3,$4) ON CONFLICT(library_id,label_id,namespace_id) DO NOTHING`, g.LibraryID, g.LabelID, g.NamespaceID, actor)
}

const matchTarget = `library_id IS NOT DISTINCT FROM $1 AND label_id IS NOT DISTINCT FROM $2 AND namespace_id IS NOT DISTINCT FROM $3`

func (l *Loader) RemoveLabelGate(ctx context.Context, actor uuid.UUID, g LabelGate) error {
	return l.adminExec(ctx, actor, `DELETE FROM qi.label_gates WHERE `+matchTarget, g.LibraryID, g.LabelID, g.NamespaceID)
}
func (l *Loader) AddLabelRule(ctx context.Context, actor uuid.UUID, subject Principal, r LabelRule) error {
	return l.adminExec(ctx, actor, `INSERT INTO qi.label_rules(library_id,label_id,namespace_id,user_id,group_id,effect,created_by) VALUES($1,$2,$3,$4,$5,$6,$7)
 ON CONFLICT(user_id,group_id,library_id,label_id,namespace_id,effect) DO NOTHING`, r.LibraryID, r.LabelID, r.NamespaceID, subject.UserID, subject.GroupID, r.Effect, actor)
}
func (l *Loader) RemoveLabelRule(ctx context.Context, actor uuid.UUID, subject Principal, r LabelRule) error {
	return l.adminExec(ctx, actor, `DELETE FROM qi.label_rules WHERE `+matchTarget+` AND user_id IS NOT DISTINCT FROM $4 AND group_id IS NOT DISTINCT FROM $5 AND effect=$6`, r.LibraryID, r.LabelID, r.NamespaceID, subject.UserID, subject.GroupID, r.Effect)
}
