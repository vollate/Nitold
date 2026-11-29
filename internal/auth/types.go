// Package auth manages local identities and opaque, revocable sessions. Raw
// passwords, session tokens, CSRF tokens and invitation tokens must not be logged.
package auth

import (
	"context"
	"net/netip"
	"time"

	"github.com/google/uuid"
)

type Error string

func (e Error) Error() string { return string(e) }

const (
	ErrInvalidInput         Error = "invalid input"
	ErrInvalidCredentials   Error = "invalid credentials"
	ErrAccountDisabled      Error = "account disabled"
	ErrLoginBackoff         Error = "login temporarily blocked"
	ErrSessionInvalid       Error = "invalid session"
	ErrCSRFInvalid          Error = "invalid CSRF token or origin"
	ErrBootstrapAlreadyDone Error = "an active administrator already exists"
	ErrLastAdmin            Error = "cannot remove the last active administrator"
	ErrForbidden            Error = "active administrator required"
	ErrInvitationInvalid    Error = "invalid invitation"
)

type User struct {
	ID                                  uuid.UUID
	LoginKey, DisplayName, Role, Status string
	SessionEpoch                        int64
}

type Session struct {
	ID, UserID                                      uuid.UUID
	TokenHash, CSRFHash                             [32]byte `json:"-"`
	SessionEpoch                                    int64
	CreatedAt, LastSeenAt, ExpiresAt, IdleExpiresAt time.Time
}

type Principal struct {
	User    User
	Session Session
}

type LoginMeta struct {
	DeviceLabel, UserAgent string
	IPAddress              netip.Addr
}

type LoginResult struct {
	Principal Principal
	Token     string `json:"-"` // deliver only via HttpOnly cookie
	CSRFToken string
}

type Invitation struct {
	ID, CreatedBy        uuid.UUID
	EmailKey, Role       string
	GroupID              *uuid.UUID
	CreatedAt, ExpiresAt time.Time
}

// Invalidator synchronously evicts local entries before best-effort, time-
// bounded publication. InvalidateUser evicts both session and policy entries.
// Called only after a successful commit, even if the client disconnects.
type Invalidator interface {
	InvalidateSession(context.Context, [32]byte)
	InvalidateUser(context.Context, uuid.UUID)
}
