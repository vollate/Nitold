// Package origin compares serialized browser origins against explicit configuration.
package origin

import (
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

func parse(raw string, serialized bool) *url.URL {
	if serialized && (strings.ContainsAny(raw, "?#,\\ \t\r\n%") || strings.IndexFunc(raw, func(r rune) bool { return r > 127 }) >= 0) {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || (serialized && u.Path != "") || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || strings.HasSuffix(u.Host, ":") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil
	}
	return u
}

func authority(u *url.URL) string {
	if u.Scheme == "https" {
		return strings.TrimSuffix(u.Host, ":443")
	}
	return strings.TrimSuffix(u.Host, ":80")
}

// Matches permits a path on the configured public URL, never on the request origin.
func Matches(raw, publicBaseURL string) bool {
	o, base := parse(raw, true), parse(publicBaseURL, false)
	return o != nil && base != nil && o.Scheme == base.Scheme && strings.EqualFold(authority(o), authority(base))
}

// AllowedKey validates a configured list entry and returns its deduplication key.
func AllowedKey(raw string) (string, bool) {
	u := parse(raw, true)
	if u == nil || strings.Contains(raw, "*") {
		return "", false
	}
	if strings.HasPrefix(u.Host, "[") {
		if ip, err := netip.ParseAddr(u.Hostname()); err != nil || !ip.Is6() {
			return "", false
		}
	} else if strings.ContainsAny(u.Hostname(), "[]:") {
		return "", false
	}
	if port := u.Port(); port != "" {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return "", false
		}
	}
	return u.Scheme + "://" + strings.ToLower(authority(u)), true
}
