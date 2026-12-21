package plugins

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
)

// Cookie state lives only in the Go broker and the encrypted payload. Credentials
// originally supplied as a Cookie header seed host-only cookies. Never broaden a
// manifest binding based on a server-supplied Domain attribute.
const jarPrefix = "nitold-cookie-jar/v1\n"

type storedCookie struct {
	Name, Value, Path string
	Expires           time.Time
}
type cookieState struct {
	Seed  string
	Hosts map[string][]storedCookie
	dirty bool
}

func loadCookies(b []byte) (*cookieState, error) {
	j := &cookieState{Hosts: map[string][]storedCookie{}}
	if bytes.HasPrefix(b, []byte(jarPrefix)) {
		if json.Unmarshal(b[len(jarPrefix):], j) != nil || j.Hosts == nil {
			return nil, ErrInvalid
		}
	} else {
		// Browsers and manual imports sometimes include a trailing separator.
		j.Seed = strings.TrimRight(string(b), "; \t")
		if j.Seed != "" {
			if _, e := http.ParseCookie(j.Seed); e != nil {
				return nil, ErrInvalid
			}
		}
	}
	return j, nil
}
func (j *cookieState) encoded() ([]byte, error) {
	b, e := json.Marshal(j)
	if e != nil || len(b)+len(jarPrefix) > 65536-16 {
		return nil, ErrInvalid
	}
	return append([]byte(jarPrefix), b...), nil
}
func (j *cookieState) header(u *url.URL) string {
	host := u.Hostname()
	a, ok := j.Hosts[host]
	if !ok {
		seed, _ := http.ParseCookie(j.Seed)
		a = []storedCookie{}
		for _, c := range seed {
			a = append(a, storedCookie{Name: c.Name, Value: c.Value, Path: "/"})
		}
		j.Hosts[host] = a
	}
	p := u.Path
	if p == "" {
		p = "/"
	}
	req := http.Request{Header: http.Header{}}
	for _, c := range a {
		if !c.Expires.IsZero() && !c.Expires.After(time.Now()) {
			continue
		}
		if p == c.Path || strings.HasPrefix(p, strings.TrimSuffix(c.Path, "/")+"/") {
			req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
		}
	}
	return req.Header.Get("Cookie")
}
func (j *cookieState) update(u *url.URL, cookies []*http.Cookie) error {
	host := u.Hostname()
	a := j.Hosts[host]
	now := time.Now()
	for _, c := range cookies {
		if c.Domain != "" && !strings.EqualFold(strings.TrimPrefix(c.Domain, "."), host) {
			continue
		}
		p := c.Path
		if !strings.HasPrefix(p, "/") {
			p, _, _ = strings.Cut(u.Path, "?")
			if i := strings.LastIndexByte(p, '/'); i > 0 {
				p = p[:i]
			} else {
				p = "/"
			}
		}
		expires := c.Expires
		if c.MaxAge > 0 {
			expires = now.Add(time.Duration(min(c.MaxAge, 400*24*3600)) * time.Second)
		}
		// Repeated Set-Cookie on a redirect must not force a vault CAS
		// (or invalidate a concurrent run) if the stored state didn't change.
		matches := func(old storedCookie) bool { return old.Name == c.Name && old.Path == p }
		keep := c.MaxAge >= 0 && (expires.IsZero() || expires.After(now))
		if i := slices.IndexFunc(a, matches); i < 0 && !keep || i >= 0 && keep && a[i].Value == c.Value && a[i].Expires.Equal(expires) {
			continue
		}
		a = slices.DeleteFunc(a, func(old storedCookie) bool {
			return matches(old) || !old.Expires.IsZero() && !old.Expires.After(now)
		})
		if keep {
			a = append(a, storedCookie{c.Name, c.Value, p, expires})
		}
		j.dirty = true
	}
	if len(a) > 128 {
		return ErrInvalid
	}
	sort.SliceStable(a, func(i, k int) bool { return len(a[i].Path) > len(a[k].Path) })
	j.Hosts[host] = a
	return nil
}
