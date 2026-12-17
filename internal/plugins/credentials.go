package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func loginSecretAllowed(consumerManifest Manifest, consumerGrants Capabilities, loginManifest Manifest, loginGrants Capabilities, secretName, targetOrigin, targetPath, injectType string) bool {
	u, e := url.Parse(targetOrigin)
	if e != nil || u.Scheme != "https" || u.Hostname() == "" {
		return false
	}
	for _, g := range []*HTTPGrant{consumerManifest.Capabilities.HTTP, consumerGrants.HTTP, loginManifest.Capabilities.HTTP, loginGrants.HTTP} {
		if g == nil || !slices.Contains(g.Domains, u.Hostname()) {
			return false
		}
	}
	for _, m := range []Manifest{consumerManifest, loginManifest} {
		if !slices.ContainsFunc(m.SecretBindings, func(b SecretBinding) bool {
			return b.Secret == secretName && b.Origin == targetOrigin && strings.HasPrefix(targetPath, b.PathPrefix) && b.Inject.Type == injectType
		}) {
			return false
		}
	}
	return true
}

type secretRef struct {
	owner   uuid.UUID
	version int64
}
type invocationBroker struct {
	HTTPBroker
	refs         map[string]secretRef
	logs         []Document
	secretValues map[string]struct{}
	httpFailure  executionFailure
}

type secretReader func(context.Context, pgx.Tx, uuid.UUID, string) ([]byte, int64, error)
type authorizedTx func(context.Context, func(pgx.Tx) error) error

func (s *Service) invocationBroker(v *snapshot, id uuid.UUID, authorized authorizedTx) *invocationBroker {
	return newInvocationBroker(v, id, authorized, s.vault.decryptSecret)
}
func newInvocationBroker(v *snapshot, id uuid.UUID, authorized authorizedTx, read secretReader) *invocationBroker {
	b := &invocationBroker{HTTPBroker: HTTPBroker{Manifest: v.manifest, Grants: v.grants}, refs: map[string]secretRef{}, logs: []Document{}}
	b.observeSecret = func(value string) {
		// If the bound upstream reflects injected credentials, do not retain
		// them in ordinary log messages or fields. All observed values are
		// invocation-local and bounded by the broker request/header limits.
		if value != "" {
			if b.secretValues == nil {
				b.secretValues = make(map[string]struct{})
			}
			b.secretValues[value] = struct{}{}
		}
	}
	b.Secret = func(ctx context.Context, binding SecretBinding, path, method string) ([]byte, error) {
		var value []byte
		e := authorized(ctx, func(tx pgx.Tx) error {
			owner := id
			var ver int64
			var e error
			value, ver, e = read(ctx, tx, owner, binding.Secret)
			if errors.Is(e, pgx.ErrNoRows) && v.loginConfigID != nil {
				if !loginSecretAllowed(v.manifest, v.grants, v.loginManifest, v.loginGrants, binding.Secret, binding.Origin, path, binding.Inject.Type) || !slices.Contains(v.loginGrants.HTTP.Methods, method) || !slices.Contains(v.loginManifest.Capabilities.HTTP.Methods, method) {
					return errDenied
				}
				// In particular, a header binding cannot change the header name or its prefix.
				if !slices.ContainsFunc(v.loginManifest.SecretBindings, func(l SecretBinding) bool {
					return l.Secret == binding.Secret && l.Origin == binding.Origin && strings.HasPrefix(path, l.PathPrefix) && reflect.DeepEqual(l.Inject, binding.Inject)
				}) {
					return errDenied
				}
				owner = *v.loginConfigID
				value, ver, e = read(ctx, tx, owner, binding.Secret)
			}
			if e != nil {
				return e
			}
			ref := secretRef{owner, ver}
			if old, ok := b.refs[binding.Secret]; ok && old != ref {
				return ErrConflict
			}
			b.refs[binding.Secret] = ref
			return nil
		})
		if e != nil {
			clear(value)
			return nil, e
		}
		return value, nil
	}
	return b
}
func (b *invocationBroker) refresh(ctx context.Context, tx pgx.Tx, save func(context.Context, pgx.Tx, uuid.UUID, string, int64, *cookieState) error) error {
	for _, name := range slices.Sorted(maps.Keys(b.jars)) {
		if jar := b.jars[name]; jar.dirty {
			ref := b.refs[name]
			if e := save(ctx, tx, ref.owner, name, ref.version, jar); e != nil {
				return e
			}
		}
	}
	return nil
}
func (b *invocationBroker) handle(ctx context.Context, method string, raw Document) (any, error) {
	switch method {
	case "http.fetch":
		var req struct {
			URL     string
			Options FetchOptions
		}
		if json.Unmarshal(raw, &req) != nil {
			return nil, ErrInvalid
		}
		res, err := b.Fetch(ctx, req.URL, req.Options)
		// Used for uncaught exceptions and for old plugins which swallow an
		// HTTP failure and return {}. A successful retry may recover it.
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			b.httpFailure = "timeout"
		case errors.Is(err, errTransport):
			b.httpFailure = "network_error"
		case errors.Is(err, errCredential), res.Status == 401, res.Status == 403:
			b.httpFailure = "auth_failed"
		case errors.Is(err, errDenied):
			b.httpFailure = "permission_denied"
		case res.Status == 429 || res.Status >= 500:
			b.httpFailure = "upstream_error"
		case err == nil && res.Status >= 200 && res.Status < 300:
			b.httpFailure = ""
		}
		return res, err
	case "log":
		if len(b.logs) >= 64 || !validLog(raw) {
			return nil, ErrInvalid
		}
		b.logs = append(b.logs, raw)
		return nil, nil
	default:
		return nil, errDenied
	}
}
