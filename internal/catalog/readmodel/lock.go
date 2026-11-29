package readmodel

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"quic-image/internal/authz"
)

// LockVisible locks only an archive in the caller's scope. Under READ COMMITTED
// a locking SELECT may wait on a catalog edit while its label subqueries retain
// their original snapshot. After this lock callers must use a *second* scoped
// statement to check the now-stable archive, labels and active revision.
func LockVisible(ctx context.Context, tx pgx.Tx, p *authz.UserPolicy, id uuid.UUID, exclusive bool) error {
	lock := " FOR SHARE OF a"
	if exclusive {
		lock = " FOR UPDATE OF a"
	}
	f := authz.BuildArchiveSQL(*p, nil, false, 2)
	var ok bool
	return tx.QueryRow(ctx, `SELECT true FROM qi.archives a WHERE a.id=$1 AND `+f.SQL+lock, append([]any{id}, f.Args...)...).Scan(&ok)
}
