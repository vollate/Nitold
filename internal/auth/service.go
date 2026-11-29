package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"quic-image/internal/config"
	"quic-image/internal/storage/pg"
)

type Service struct {
	pool           *pgxpool.Pool
	hasher         *PasswordHasher
	dummy          string
	key            []byte
	absolute, idle time.Duration
	invalidator    Invalidator
	touchMu        sync.Mutex
	touching       map[uuid.UUID]bool
}

// NewService uses the runtime PG primary and an optional post-commit invalidator.
// The caller owns the pool. Construct one Service at startup to share the hash budget.
func NewService(pool *pgxpool.Pool, cfg config.Config, inv Invalidator) (*Service, error) {
	if pool == nil || len(cfg.RateLimitKey) == 0 || cfg.SessionIdleTTL < time.Microsecond || cfg.SessionAbsoluteTTL < cfg.SessionIdleTTL {
		return nil, errors.New("invalid auth service configuration")
	}
	h, err := NewPasswordHasher(cfg.Argon2)
	if err != nil {
		return nil, err
	}
	dummy, err := h.Hash(context.Background(), "dummy; never accepted")
	if err != nil {
		return nil, err
	}
	return &Service{
		pool: pool, hasher: h, dummy: dummy, key: append([]byte(nil), cfg.RateLimitKey...),
		absolute: cfg.SessionAbsoluteTTL, idle: cfg.SessionIdleTTL,
		invalidator: inv, touching: make(map[uuid.UUID]bool),
	}, nil
}

func (s *Service) invalidateUser(ctx context.Context, id uuid.UUID) {
	if s.invalidator != nil {
		s.invalidator.InvalidateUser(context.WithoutCancel(ctx), id)
	}
}

func (s *Service) BootstrapAdmin(ctx context.Context, loginKey, displayName, password string) (User, error) {
	key, err := normalizeLogin(loginKey)
	if err != nil {
		return User{}, err
	}
	if !validText(displayName, 200) {
		return User{}, fmt.Errorf("%w: invalid display name", ErrInvalidInput)
	}
	hash, err := s.hasher.Hash(ctx, password)
	if err != nil {
		return User{}, err
	}
	var u User
	err = pg.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockAdmins(ctx, tx); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM qi.users WHERE role='admin' AND status='active')`).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return ErrBootstrapAlreadyDone
		}
		var err error
		u, err = insertUser(ctx, tx, key, displayName, hash, "admin")
		if err != nil {
			return err
		}
		return audit(ctx, tx, &u.ID, nil, "admin.bootstrap", "user", u.ID.String(), "allowed", nil)
	})
	if err != nil {
		return User{}, err
	}
	s.invalidateUser(ctx, u.ID)
	return u, nil
}

// RecoverAdmin is an offline CLI recovery flow that resets an existing admin's
// password, ensures the account is active, clears login backoff, and revokes old sessions.
func (s *Service) RecoverAdmin(ctx context.Context, loginKey, password string) (User, error) {
	key, err := normalizeLogin(loginKey)
	if err != nil {
		return User{}, err
	}
	hash, err := s.hasher.Hash(ctx, password)
	if err != nil {
		return User{}, err
	}
	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte(key))
	principalHash := mac.Sum(nil)

	var u User
	err = pg.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockAdmins(ctx, tx); err != nil {
			return err
		}
		err := tx.QueryRow(ctx,
			`UPDATE qi.users SET password_hash=$1, status='active' WHERE login_key=$2 AND role='admin' RETURNING `+userColumns,
			hash, key,
		).Scan(u.dest()...)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: admin user not found", ErrInvalidInput)
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE qi.sessions SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL`, u.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM qi.login_backoffs WHERE principal_hash=$1`, principalHash); err != nil {
			return err
		}
		return audit(ctx, tx, &u.ID, nil, "admin.recover", "user", u.ID.String(), "allowed", nil)
	})
	if err != nil {
		return User{}, err
	}
	s.invalidateUser(ctx, u.ID)
	return u, nil
}

func (s *Service) Login(ctx context.Context, loginKey, password string, meta LoginMeta) (LoginResult, error) {
	key, err := normalizeLogin(loginKey)
	if err != nil || !validPassword(password) {
		return LoginResult{}, ErrInvalidCredentials
	}
	if (meta.UserAgent != "" && !validText(meta.UserAgent, 4096)) || (meta.DeviceLabel != "" && !validText(meta.DeviceLabel, 256)) {
		return LoginResult{}, fmt.Errorf("%w: invalid login metadata", ErrInvalidInput)
	}
	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte(key))
	principalHash := mac.Sum(nil)
	// Bound password work before taking a PG connection; same-account attempts
	// serialize across processes, including the very first (absent backoff row).
	if err = s.hasher.acquire(ctx); err != nil {
		return LoginResult{}, err
	}
	defer s.hasher.release()
	// An authentication denial must commit its audit and backoff writes.
	// Returning the denial from the transaction callback would roll them back.
	var denied error
	var out LoginResult
	err = pg.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1::bigint)`, int64(binary.BigEndian.Uint64(principalHash))); err != nil {
			return err
		}
		var failures int
		var blocked bool
		err := tx.QueryRow(ctx, `SELECT failures, coalesce(blocked_until > clock_timestamp(), false)
            FROM qi.login_backoffs WHERE principal_hash = $1`, principalHash).Scan(&failures, &blocked)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if blocked {
			denied = ErrLoginBackoff
			return audit(ctx, tx, nil, nil, "login.backoff", "session", "", "denied", meta.ip())
		}
		var u User
		var stored *string
		err = tx.QueryRow(ctx, `SELECT `+userColumns+`,password_hash FROM qi.users WHERE login_key=$1 FOR SHARE`, key).Scan(append(u.dest(), &stored)...)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		encoded := s.dummy
		if stored != nil {
			encoded = *stored
		}
		v, err := s.hasher.parse(encoded)
		if err != nil {
			return err
		}
		match := v.matches(password)
		if !match || stored == nil || u.Status != "active" {
			denied = ErrInvalidCredentials
			if match && stored != nil && u.Status == "disabled" {
				denied = ErrAccountDisabled
			}
			failures = min(failures, 10) + 1
			_, err = tx.Exec(ctx, `INSERT INTO qi.login_backoffs(principal_hash, failures, blocked_until, updated_at)
                VALUES ($1, $2, clock_timestamp() + $3::int * interval '1 second', clock_timestamp())
                ON CONFLICT (principal_hash) DO UPDATE SET failures = excluded.failures,
                    blocked_until = excluded.blocked_until, updated_at = excluded.updated_at`, principalHash, failures, int(backoff(failures)/time.Second))
			if err != nil {
				return err
			}
			return audit(ctx, tx, nil, nil, "login", "session", "", "denied", meta.ip())
		}
		out, err = s.issue(ctx, tx, u, meta)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `DELETE FROM qi.login_backoffs WHERE principal_hash=$1`, principalHash); err != nil {
			return err
		}
		return audit(ctx, tx, &u.ID, &out.Principal.Session.ID, "login", "session", out.Principal.Session.ID.String(), "allowed", meta.ip())
	})
	if err != nil {
		return LoginResult{}, err
	}
	return out, denied
}

// AuthenticateSession always checks the PG primary. The result does not
// authorize a mutation by itself; also check Origin, CSRF, and action scope.
func (s *Service) AuthenticateSession(ctx context.Context, rawToken string) (Principal, error) {
	if !validToken(rawToken) {
		return Principal{}, ErrSessionInvalid
	}
	var p Principal
	t := &p.Session
	t.TokenHash = TokenHash(rawToken)
	var csrf []byte
	var due bool
	err := s.pool.QueryRow(ctx, `SELECT u.id, u.login_key, u.display_name, u.role, u.status, u.session_epoch,
            s.id, s.csrf_hash, s.session_epoch, s.created_at, s.last_seen_at, s.expires_at, s.idle_expires_at,
            s.last_seen_at <= statement_timestamp() - interval '5 minutes'
        FROM qi.sessions s JOIN qi.users u ON u.id = s.user_id
        WHERE s.token_hash = $1 AND s.revoked_at IS NULL AND s.expires_at > statement_timestamp()
            AND s.idle_expires_at > statement_timestamp() AND u.status = 'active' AND u.session_epoch = s.session_epoch`, t.TokenHash[:]).Scan(append(p.User.dest(), &t.ID, &csrf, &t.SessionEpoch, &t.CreatedAt, &t.LastSeenAt, &t.ExpiresAt, &t.IdleExpiresAt, &due)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return Principal{}, ErrSessionInvalid
	}
	if err != nil {
		return Principal{}, err
	}
	if len(csrf) != 32 {
		return Principal{}, ErrSessionInvalid
	}
	copy(t.CSRFHash[:], csrf)
	t.UserID = p.User.ID
	if due {
		s.scheduleTouch(t.ID)
	}
	return p, nil
}

// Best effort and bounded. The caller sees only the expiry confirmed by PG;
// a delayed touch may not revive an already expired or revoked session.
func (s *Service) scheduleTouch(id uuid.UUID) {
	s.touchMu.Lock()
	if s.touching[id] || len(s.touching) >= 4 {
		s.touchMu.Unlock()
		return
	}
	s.touching[id] = true
	s.touchMu.Unlock()
	go func() {
		defer func() { s.touchMu.Lock(); delete(s.touching, id); s.touchMu.Unlock() }()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = s.pool.Exec(ctx, `UPDATE qi.sessions SET last_seen_at = clock_timestamp(),
                idle_expires_at = least(expires_at, clock_timestamp() + $2::bigint * interval '1 microsecond')
            WHERE id = $1 AND revoked_at IS NULL AND last_seen_at <= clock_timestamp() - interval '5 minutes'
                AND expires_at > clock_timestamp() AND idle_expires_at > clock_timestamp()`, id, s.idle.Microseconds())
	}()
}

func (s *Service) Logout(ctx context.Context, sessionID uuid.UUID, tokenHash [32]byte) error {
	err := pg.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		var actor uuid.UUID
		err := tx.QueryRow(ctx, `UPDATE qi.sessions SET revoked_at = coalesce(revoked_at, clock_timestamp())
            WHERE id = $1 AND token_hash = $2 RETURNING user_id`, sessionID, tokenHash[:]).Scan(&actor)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSessionInvalid
		}
		if err != nil {
			return err
		}
		return audit(ctx, tx, &actor, &sessionID, "logout", "session", sessionID.String(), "allowed", nil)
	})
	if err == nil && s.invalidator != nil {
		s.invalidator.InvalidateSession(context.WithoutCancel(ctx), tokenHash)
	}
	return err
}

// LogoutAll is a self-service operation: userID must come from the principal.
func (s *Service) LogoutAll(ctx context.Context, userID uuid.UUID) error {
	err := pg.WithUserTx(ctx, s.pool, userID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE qi.users SET session_epoch=session_epoch+1 WHERE id=$1`, userID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrSessionInvalid
		}
		if _, err = tx.Exec(ctx, `UPDATE qi.sessions SET revoked_at=clock_timestamp() WHERE user_id=$1 AND revoked_at IS NULL`, userID); err != nil {
			return err
		}
		return audit(ctx, tx, &userID, nil, "logout.all", "user", userID.String(), "allowed", nil)
	})
	if err == nil {
		s.invalidateUser(ctx, userID)
	}
	return err
}

func (s *Service) CreateUser(ctx context.Context, actorID uuid.UUID, loginKey, displayName, password, role string) (User, error) {
	key, err := normalizeLogin(loginKey)
	if err != nil {
		return User{}, err
	}
	if !validText(displayName, 200) || !validRole(role) {
		return User{}, fmt.Errorf("%w: invalid user details", ErrInvalidInput)
	}
	hash, err := s.hasher.Hash(ctx, password)
	if err != nil {
		return User{}, err
	}
	var u User
	err = pg.WithUserTx(ctx, s.pool, actorID, func(tx pgx.Tx) error {
		if err := requireAdmin(ctx, tx, actorID); err != nil {
			return err
		}
		var err error
		u, err = insertUser(ctx, tx, key, displayName, hash, role)
		if err != nil {
			return err
		}
		return audit(ctx, tx, &actorID, nil, "user.create", "user", u.ID.String(), "allowed", nil)
	})
	if err != nil {
		return User{}, err
	}
	s.invalidateUser(ctx, u.ID)
	return u, nil
}

func (s *Service) DisableUser(ctx context.Context, actorID, targetUserID uuid.UUID) error {
	return s.changeUser(ctx, actorID, targetUserID, "")
}

func (s *Service) UpdateUserRole(ctx context.Context, actorID, targetUserID uuid.UUID, role string) error {
	if !validRole(role) {
		return fmt.Errorf("%w: invalid role", ErrInvalidInput)
	}
	return s.changeUser(ctx, actorID, targetUserID, role)
}

func (s *Service) changeUser(ctx context.Context, actor, target uuid.UUID, role string) error {
	err := pg.WithUserTx(ctx, s.pool, actor, func(tx pgx.Tx) error {
		if err := lockAdmins(ctx, tx); err != nil {
			return err
		}
		if err := requireAdmin(ctx, tx, actor); err != nil {
			return err
		}
		args := []any{target}
		action, stmt := "user.disable", `UPDATE qi.users SET status='disabled' WHERE id=$1`
		if role != "" {
			action, stmt = "user.role", `UPDATE qi.users SET role=$2 WHERE id=$1`
			args = append(args, role)
		}
		tag, err := tx.Exec(ctx, stmt, args...)
		if err != nil {
			return translateGuard(err)
		}
		if tag.RowsAffected() != 1 {
			return pgx.ErrNoRows
		}
		return audit(ctx, tx, &actor, nil, action, "user", target.String(), "allowed", nil)
	})
	if err == nil {
		s.invalidateUser(ctx, target)
	}
	return err
}

// CreateInvitation binds a nonempty emailKey to the normalized login key used
// at redemption. The returned raw token is shown only to the inviter.
func (s *Service) CreateInvitation(ctx context.Context, actorID uuid.UUID, emailKey, role string, groupID *uuid.UUID, expiresAt time.Time) (Invitation, string, error) {
	if role != "user" && role != "manager" {
		return Invitation{}, "", fmt.Errorf("%w: invalid invitation role", ErrInvalidInput)
	}
	if emailKey != "" {
		var err error
		emailKey, err = normalizeLogin(emailKey)
		if err != nil {
			return Invitation{}, "", err
		}
	}
	raw, digest, err := GenerateToken()
	if err != nil {
		return Invitation{}, "", err
	}
	i := Invitation{CreatedBy: actorID, EmailKey: emailKey, Role: role, GroupID: groupID}
	err = pg.WithUserTx(ctx, s.pool, actorID, func(tx pgx.Tx) error {
		if err := requireAdmin(ctx, tx, actorID); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `INSERT INTO qi.invitations(created_by, email_key, role, group_id, expires_at, token_hash)
            VALUES ($1, nullif($2,''), $3, $4, $5, $6) RETURNING id, created_at, expires_at`, actorID, emailKey, role, groupID, expiresAt, digest[:]).Scan(&i.ID, &i.CreatedAt, &i.ExpiresAt)
		if err != nil {
			return err
		}
		return audit(ctx, tx, &actorID, nil, "invitation.create", "invitation", i.ID.String(), "allowed", nil)
	})
	if err != nil {
		return Invitation{}, "", err
	}
	return i, raw, nil
}

func (s *Service) AcceptInvitation(ctx context.Context, rawToken, loginKey, displayName, password string) (User, error) {
	if !validToken(rawToken) {
		return User{}, ErrInvitationInvalid
	}
	key, err := normalizeLogin(loginKey)
	if err != nil {
		return User{}, err
	}
	if !validText(displayName, 200) {
		return User{}, fmt.Errorf("%w: invalid display name", ErrInvalidInput)
	}
	digest := TokenHash(rawToken)
	const eligible = ` FROM qi.invitations WHERE token_hash = $1 AND (email_key IS NULL OR email_key = $2)
        AND revoked_at IS NULL AND accepted_at IS NULL AND expires_at > clock_timestamp()`
	// Reject unknown/spent tokens before spending a password hash. Recheck under
	// lock so only one transaction can redeem, including group enrollment.
	var exists bool
	if err = s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1`+eligible+`)`, digest[:], key).Scan(&exists); err != nil {
		return User{}, err
	}
	if !exists {
		return User{}, ErrInvitationInvalid
	}
	hash, err := s.hasher.Hash(ctx, password)
	if err != nil {
		return User{}, err
	}
	var u User
	err = pg.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		var id uuid.UUID
		var group *uuid.UUID
		var role string
		err := tx.QueryRow(ctx, `SELECT id,group_id,role`+eligible+` FOR UPDATE`, digest[:], key).Scan(&id, &group, &role)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInvitationInvalid
		}
		if err != nil {
			return err
		}
		u, err = insertUser(ctx, tx, key, displayName, hash, role)
		if err != nil {
			return err
		}
		if group != nil {
			if _, err = tx.Exec(ctx, `INSERT INTO qi.group_members(group_id,user_id) VALUES ($1,$2)`, group, u.ID); err != nil {
				return err
			}
		}
		tag, err := tx.Exec(ctx, `UPDATE qi.invitations SET accepted_by=$1,accepted_at=clock_timestamp() WHERE id=$2 AND expires_at>clock_timestamp()`, u.ID, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrInvitationInvalid
		}
		return audit(ctx, tx, &u.ID, nil, "invitation.accept", "invitation", id.String(), "allowed", nil)
	})
	if err != nil {
		return User{}, err
	}
	s.invalidateUser(ctx, u.ID)
	return u, nil
}

// RotateCSRF replaces the digest, never the login cookie, on the primary.
func (s *Service) RotateCSRF(ctx context.Context, sessionID uuid.UUID) (string, error) {
	raw, hash, err := GenerateCSRF(sessionID)
	if err != nil {
		return "", err
	}
	tag, err := s.pool.Exec(ctx, `UPDATE qi.sessions s SET csrf_hash=$2 FROM qi.users u WHERE s.id=$1 AND u.id=s.user_id AND u.status='active' AND u.session_epoch=s.session_epoch AND s.revoked_at IS NULL AND least(s.expires_at,s.idle_expires_at)>statement_timestamp()`, sessionID, hash[:])
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() != 1 {
		return "", ErrSessionInvalid
	}
	return raw, nil
}
