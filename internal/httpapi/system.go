package httpapi

import "net/http"

func (a *API) system(w http.ResponseWriter, _ *http.Request) {
	var status any = map[string]bool{"enabled": false}
	if a.TLS != nil {
		status = a.TLS.Status()
	}
	// Explicit allowlist: Config also contains credentials and signing keys.
	respond(w, http.StatusOK, map[string]any{
		"http_addr":       a.Config.HTTPAddr,
		"public_base_url": a.Config.PublicBaseURL,
		"allowed_origins": append([]string{}, a.Config.AllowedOrigins...),
		"cookie_secure":   a.Config.CookieSecure,
		"tls":             status,
	})
}

func (a *API) reloadTLS(w http.ResponseWriter, _ *http.Request) {
	if a.TLS == nil {
		problem(w, 400, "invalid_request")
		return
	}
	status, err := a.TLS.Reload()
	if err != nil {
		problem(w, 503, "tls_reload_failed")
		return
	}
	respond(w, 200, map[string]any{"tls": status})
}
