package httpapi

import (
	"context"
	"net/http"
	"net/netip"

	"nitold/internal/auth"
	"nitold/internal/cache"
)

type principalKey struct{}

func actor(r *http.Request) auth.Principal {
	p, _ := r.Context().Value(principalKey{}).(auth.Principal)
	return p
}

func (a *API) cookieName() string {
	if a.Config.CookieSecure {
		return "__Host-nitold_session"
	}
	return "nitold_session"
}

func readMethod(r *http.Request) bool { return r.Method == "GET" || r.Method == "HEAD" }

func (a *API) authenticate(cacheReads bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cookies := r.CookiesNamed(a.cookieName())
			if len(cookies) != 1 {
				failure(w, auth.ErrSessionInvalid)
				return
			}
			token := cookies[0].Value
			h := auth.TokenHash(token)
			useCache := cacheReads && readMethod(r)
			gen := a.Cache.Generation()
			var p auth.Principal
			var hit bool
			if useCache {
				var s cache.SessionEntry
				s, hit = a.Cache.GetSession(h)
				if hit {
					p.User = auth.User{ID: s.UserID, LoginKey: s.LoginKey, DisplayName: s.DisplayName, Role: s.Role, Status: s.Status, SessionEpoch: s.SessionEpoch}
					p.Session = auth.Session{ID: s.SessionID, UserID: s.UserID, TokenHash: h, SessionEpoch: s.SessionEpoch, ExpiresAt: s.ExpiresAt, IdleExpiresAt: s.IdleExpiresAt}
				}
			}
			if !hit {
				var err error
				p, err = a.Auth.AuthenticateSession(r.Context(), token)
				if err != nil {
					failure(w, err)
					return
				}
				if useCache {
					a.Cache.PutSession(h, cache.SessionEntry{SessionID: p.Session.ID, UserID: p.User.ID, LoginKey: p.User.LoginKey, DisplayName: p.User.DisplayName, Role: p.User.Role, Status: p.User.Status, SessionEpoch: p.User.SessionEpoch, ExpiresAt: p.Session.ExpiresAt, IdleExpiresAt: p.Session.IdleExpiresAt}, gen)
				}
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, p)))
		})
	}
}

func (a *API) origin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.Header.Values("Origin")) != 1 || auth.CheckAllowedOrigins(r.Header.Get("Origin"), a.Config.PublicBaseURL, a.Config.AllowedOrigins) != nil {
			failure(w, auth.ErrCSRFInvalid)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *API) csrf(next http.Handler) http.Handler {
	check := a.origin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.Header.Values("X-CSRF-Token")) != 1 || auth.VerifyCSRF(actor(r).Session, r.Header.Get("X-CSRF-Token")) != nil {
			failure(w, auth.ErrCSRFInvalid)
			return
		}
		next.ServeHTTP(w, r)
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if readMethod(r) {
			next.ServeHTTP(w, r)
			return
		}
		check.ServeHTTP(w, r)
	})
}

func roles(manager bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		role := actor(r).User.Role
		if role != "admin" && !(manager && role == "manager") {
			failure(w, auth.ErrForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func RequireAdmin(next http.Handler) http.Handler { return roles(false, next) }

func RequireManagerOrAdmin(next http.Handler) http.Handler { return roles(true, next) }

func peer(r *http.Request) netip.Addr {
	p, _ := netip.ParseAddrPort(r.RemoteAddr)
	return p.Addr().Unmap()
}

func (a *API) limit(class string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := actor(r).User.ID.String()
			if class == "login-ip" {
				key = peer(r).String()
			}
			if !a.Limiter.Allow(r.Context(), key, class) {
				problem(w, 429, "rate_limited")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
