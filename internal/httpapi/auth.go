package httpapi

import (
	"net/http"
	"time"

	"github.com/google/uuid"

	"quic-image/internal/auth"
	"quic-image/internal/catalog"
)

type credentials struct {
	Login    string `json:"login"`
	Password string `json:"password"`
}

type identity struct {
	credentials
	Name string `json:"name"`
}

func userDTO(u auth.User) map[string]any {
	return map[string]any{"id": u.ID, "login": u.LoginKey, "name": u.DisplayName, "role": u.Role, "status": u.Status}
}

func (a *API) cookie(value string) *http.Cookie {
	return &http.Cookie{Name: a.cookieName(), Value: value, Path: "/", Secure: a.Config.CookieSecure, HttpOnly: true, SameSite: http.SameSiteLaxMode}
}

func (a *API) login(w http.ResponseWriter, r *http.Request) error {
	var in credentials
	if err := decode(w, r, &in); err != nil {
		return err
	}
	if !a.Limiter.Allow(r.Context(), catalog.NormalizeKey(in.Login), "login-account") {
		return auth.ErrLoginBackoff
	}
	out, err := a.Auth.Login(r.Context(), in.Login, in.Password, auth.LoginMeta{IPAddress: peer(r), UserAgent: r.UserAgent()})
	if err != nil {
		return err
	}
	c := a.cookie(out.Token)
	c.Expires = out.Principal.Session.ExpiresAt
	http.SetCookie(w, c)
	respond(w, 200, map[string]any{"csrf_token": out.CSRFToken, "user": userDTO(out.Principal.User)})
	return nil
}

func (a *API) register(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		identity
		Token string `json:"token"`
	}
	if err := decode(w, r, &in); err != nil {
		return err
	}
	u, err := a.Auth.AcceptInvitation(r.Context(), in.Token, in.Login, in.Name, in.Password)
	if err != nil {
		return err
	}
	respond(w, 201, userDTO(u))
	return nil
}

func (a *API) logout(all bool) endpoint {
	return func(w http.ResponseWriter, r *http.Request) error {
		p := actor(r)
		var err error
		if all {
			err = a.Auth.LogoutAll(r.Context(), p.User.ID)
		} else {
			err = a.Auth.Logout(r.Context(), p.Session.ID, p.Session.TokenHash)
		}
		if err != nil {
			return err
		}
		c := a.cookie("")
		c.MaxAge = -1
		http.SetCookie(w, c)
		w.WriteHeader(204)
		return nil
	}
}

func (a *API) createUser(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		identity
		Role string `json:"role"`
	}
	if err := decode(w, r, &in); err != nil {
		return err
	}
	u, err := a.Auth.CreateUser(r.Context(), actor(r).User.ID, in.Login, in.Name, in.Password, in.Role)
	if err != nil {
		return err
	}
	respond(w, 201, userDTO(u))
	return nil
}

func (a *API) disable(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r)
	if err != nil {
		return err
	}
	if err = a.Auth.DisableUser(r.Context(), actor(r).User.ID, id); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

func (a *API) invite(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Role    string     `json:"role"`
		Email   string     `json:"email_key"`
		Group   *uuid.UUID `json:"group_id"`
		Expires time.Time  `json:"expires_at"`
	}
	if err := decode(w, r, &in); err != nil {
		return err
	}
	i, token, err := a.Auth.CreateInvitation(r.Context(), actor(r).User.ID, in.Email, in.Role, in.Group, in.Expires)
	if err != nil {
		return err
	}
	respond(w, 201, map[string]any{"id": i.ID, "token": token})
	return nil
}

func (a *API) rotateCSRF(w http.ResponseWriter, r *http.Request) error {
	token, err := a.Auth.RotateCSRF(r.Context(), actor(r).Session.ID)
	if err != nil {
		return err
	}
	respond(w, 200, map[string]string{"csrf_token": token})
	return nil
}
