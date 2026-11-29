package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"quic-image/internal/catalog"
)

const userColumns = `id,login_key,display_name,role,status,session_epoch`

func (u *User) dest() []any {
	return []any{&u.ID, &u.LoginKey, &u.DisplayName, &u.Role, &u.Status, &u.SessionEpoch}
}

func validText(s string, limit int) bool {
	return s != "" && utf8.ValidString(s) && strings.IndexByte(s, 0) < 0 && utf8.RuneCountInString(s) <= limit
}

func normalizeLogin(raw string) (string, error) {
	if len(raw) > 4096 || !utf8.ValidString(raw) {
		return "", fmt.Errorf("%w: invalid login key", ErrInvalidInput)
	}
	s := catalog.NormalizeKey(raw)
	if !validText(s, 254) {
		return "", fmt.Errorf("%w: invalid login key", ErrInvalidInput)
	}
	return s, nil
}

func validRole(role string) bool { return role == "user" || role == "manager" || role == "admin" }
func insertUser(ctx context.Context, tx pgx.Tx, key, name, hash, role string) (User, error) {
	var u User
	err := tx.QueryRow(ctx, `INSERT INTO qi.users(login_key,display_name,password_hash,role) VALUES($1,$2,$3,$4) RETURNING `+userColumns, key, name, hash, role).Scan(u.dest()...)
	return u, err
}

// All operations that can reduce the active admin set take the same lock as
// bootstrap: the last-admin trigger alone cannot prevent concurrent write skew.
func lockAdmins(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(19017,1)`)
	return err
}

func requireAdmin(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT true FROM qi.users WHERE id=$1 AND role='admin' AND status='active' FOR SHARE`, id).Scan(&ok)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrForbidden
	}
	return err
}

func translateGuard(err error) error {
	var e *pgconn.PgError
	if errors.As(err, &e) && e.Code == "P0001" && e.Message == "cannot disable or demote the last active admin" {
		return ErrLastAdmin
	}
	return err
}

func audit(ctx context.Context, tx pgx.Tx, actor, session *uuid.UUID, action, kind, id, outcome string, ip any) error {
	_, err := tx.Exec(ctx, `INSERT INTO qi.audit_events(actor_user_id, session_id, action, object_type, object_id, outcome, ip_address)
        VALUES ($1, $2, $3, $4, nullif($5,''), $6, $7)`, actor, session, action, kind, id, outcome, ip)
	return err
}

func backoff(failures int) time.Duration {
	if failures < 1 {
		return 0
	}
	if failures >= 11 {
		return 15 * time.Minute
	}
	return time.Second << (failures - 1)
}

func (s *Service) issue(ctx context.Context, tx pgx.Tx, u User, meta LoginMeta) (LoginResult, error) {
	var out LoginResult
	session := Session{UserID: u.ID, SessionEpoch: u.SessionEpoch}
	var err error
	if session.ID, err = uuid.NewRandom(); err != nil {
		return out, err
	}
	if out.Token, session.TokenHash, err = GenerateToken(); err != nil {
		return out, err
	}
	if out.CSRFToken, session.CSRFHash, err = GenerateCSRF(session.ID); err != nil {
		return out, err
	}
	err = tx.QueryRow(ctx, `INSERT INTO qi.sessions(id, user_id, token_hash, csrf_hash, session_epoch,
            created_at, last_seen_at, expires_at, idle_expires_at, device_label, user_agent, ip_address)
        VALUES ($1, $2, $3, $4, $5, statement_timestamp(), statement_timestamp(),
            statement_timestamp() + $6::bigint * interval '1 microsecond',
            statement_timestamp() + $7::bigint * interval '1 microsecond', nullif($8,''), nullif($9,''), $10)
        RETURNING created_at, last_seen_at, expires_at, idle_expires_at`, session.ID, u.ID,
		session.TokenHash[:], session.CSRFHash[:], u.SessionEpoch, s.absolute.Microseconds(), s.idle.Microseconds(),
		meta.DeviceLabel, meta.UserAgent, meta.ip()).Scan(&session.CreatedAt, &session.LastSeenAt, &session.ExpiresAt, &session.IdleExpiresAt)
	out.Principal = Principal{u, session}
	return out, err
}

func (m LoginMeta) ip() any {
	if m.IPAddress.IsValid() {
		return m.IPAddress.Unmap()
	}
	return nil
}
