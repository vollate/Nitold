package plugins

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/netip"
	"net/textproto"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/net/http/httpproxy"
)

const maxRequest = 1 << 20
const maxResponse = 4 << 20

var errDenied = fmt.Errorf("%w: broker permission denied", ErrInvalid)
var errCredential = fmt.Errorf("%w: broker credential unavailable", errDenied)
var errTransport = errors.New("broker transport failed")

// Preserve the timeout classification without exposing resolver or upstream details.
func transportError(ctx context.Context, err error) error {
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || ctx.Err() == context.DeadlineExceeded ||
		(errors.As(err, &netErr) && netErr.Timeout()) {
		return fmt.Errorf("%w: %w", errTransport, context.DeadlineExceeded)
	}
	return errTransport
}

func brokerProxyFromEnvironment(req *http.Request) (*url.URL, error) {
	cfg := httpproxy.FromEnvironment()
	// Apply the fallback before NO_PROXY matching so exclusions still dial directly.
	cfg.HTTPSProxy = cmp.Or(cfg.HTTPSProxy, os.Getenv("ALL_PROXY"), os.Getenv("all_proxy"))
	return cfg.ProxyFunc()(req.URL)
}

// IsGlobalUnicast also includes reserved addresses and transition mechanisms
// that can route to an embedded IPv4 destination. They are not broker targets.
var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("64:ff9b:1::/48"), netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("2001::/32"), netip.MustParsePrefix("::/96"), netip.MustParsePrefix("fec0::/10"),
}

func publicIP(ip netip.Addr) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.Is4In6() || ip.Zone() != "" {
		return false
	}
	for _, p := range reserved {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

type MultipartPart struct {
	Name        string `json:"name"`
	Value       string `json:"value"`
	Binary      bool   `json:"binary"`
	Filename    string `json:"filename"`
	ContentType string `json:"contentType"`
}
type FetchOptions struct {
	Method      string            `json:"method"`
	Headers     map[string]string `json:"headers"`
	Body        string            `json:"body"`
	Binary      bool              `json:"binary"`
	Multipart   []MultipartPart   `json:"multipart"`
	Credentials string            `json:"credentials"`
	TimeoutMs   int               `json:"timeoutMs"`
	MaxBytes    *int              `json:"maxBytes"`
}
type HttpResult struct {
	Status  int               `json:"status"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
	Body    []byte            `json:"body"`
}
type HTTPBroker struct {
	Manifest Manifest
	Grants   Capabilities
	Secret   func(ctx context.Context, binding SecretBinding, targetPath, method string) ([]byte, error)
	requests atomic.Int32
	// Invocation-scoped; broker RPCs are serialized by converse.
	jars              map[string]*cookieState
	allowLoopbackHTTP bool
	proxyFunc         func(*http.Request) (*url.URL, error)
	lookupIP          func(context.Context, string, string) ([]netip.Addr, error)
	tlsConfig         *tls.Config
	observeSecret     func(string) // only used to redact invocation logs
}

func decodeValue(s string, binary bool) ([]byte, error) {
	if binary {
		return base64.StdEncoding.DecodeString(s)
	}
	return []byte(s), nil
}
func body(o FetchOptions) ([]byte, string, error) {
	if o.Multipart == nil {
		b, e := decodeValue(o.Body, o.Binary)
		if len(b) > maxRequest {
			return nil, "", ErrInvalid
		}
		return b, "", e
	}
	if o.Body != "" || len(o.Multipart) > 128 {
		return nil, "", ErrInvalid
	}
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for _, p := range o.Multipart {
		if strings.ContainsAny(p.Name+p.Filename+p.ContentType, "\r\n\x00") || p.Name == "" {
			return nil, "", ErrInvalid
		}
		h := textproto.MIMEHeader{}
		esc := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
		disposition := `form-data; name="` + esc.Replace(p.Name) + `"`
		if p.Filename != "" {
			disposition += `; filename="` + esc.Replace(p.Filename) + `"`
		}
		h.Set("Content-Disposition", disposition)
		if p.ContentType != "" {
			h.Set("Content-Type", p.ContentType)
		}
		val, e := decodeValue(p.Value, p.Binary)
		if e != nil || buf.Len()+len(val) > maxRequest {
			return nil, "", ErrInvalid
		}
		part, e := w.CreatePart(h)
		if e != nil {
			return nil, "", e
		}
		if _, e = part.Write(val); e != nil {
			return nil, "", e
		}
	}
	w.Close()
	if buf.Len() > maxRequest {
		return nil, "", ErrInvalid
	}
	return buf.Bytes(), w.FormDataContentType(), nil
}
func (b *HTTPBroker) transport(ctx context.Context, u *url.URL, method string) (*http.Transport, error) {
	host := u.Hostname()
	for _, h := range []*HTTPGrant{b.Manifest.Capabilities.HTTP, b.Grants.HTTP} {
		if h == nil || !slices.Contains(h.Domains, host) || !slices.Contains(h.Methods, method) {
			return nil, errDenied
		}
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	if u.Scheme != "https" || u.User != nil || strings.HasSuffix(u.Host, ":") || (!b.allowLoopbackHTTP && port != "443") || strings.Contains(u.Host, "%") {
		return nil, errDenied
	}
	proxyFn := b.proxyFunc
	if proxyFn == nil {
		proxyFn = brokerProxyFromEnvironment
	}
	proxyURL, err := proxyFn(&http.Request{URL: u})
	if err != nil {
		return nil, transportError(ctx, err)
	}
	tr := &http.Transport{TLSClientConfig: b.tlsConfig, DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10}
	if proxyURL != nil {
		// The configured proxy resolves the target; only direct dials use local DNS.
		switch proxyURL.Scheme {
		case "http", "https", "socks5", "socks5h":
			tr.Proxy = http.ProxyURL(proxyURL)
			return tr, nil
		default:
			return nil, errTransport
		}
	}
	var ips []netip.Addr
	if ip, e := netip.ParseAddr(host); e == nil {
		ips = []netip.Addr{ip}
	} else {
		r := net.Resolver{PreferGo: true, StrictErrors: true}
		var e error
		lookup := b.lookupIP
		if lookup == nil {
			lookup = r.LookupNetIP
		}
		ips, e = lookup(ctx, "ip", host)
		if e != nil {
			return nil, transportError(ctx, e)
		}
	}
	if len(ips) == 0 {
		return nil, errDenied
	}
	for _, ip := range ips {
		if !publicIP(ip) && !(b.allowLoopbackHTTP && ip.IsLoopback()) {
			return nil, errDenied
		}
	}
	addr := net.JoinHostPort(ips[0].String(), port)
	tr.DialContext = func(c context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(c, network, addr)
	}
	return tr, nil
}
func sameOrigin(a, b *url.URL) bool {
	port := func(u *url.URL) string {
		if u.Port() == "" {
			return "443"
		}
		return u.Port()
	}
	return a.Scheme == b.Scheme && a.Hostname() == b.Hostname() && port(a) == port(b)
}

// A preference cookie can outlive the login. If a supplied account field
// expired or was cleared, don't mistake the remaining cookies for a session.
func missingEHLogin(seed, header string) bool {
	if header == "" {
		return true
	}
	original, _ := http.ParseCookie(seed)
	current, _ := http.ParseCookie(header)
	for _, c := range original {
		if c.Name != "ipb_member_id" && c.Name != "ipb_pass_hash" {
			continue
		}
		if !slices.ContainsFunc(current, func(v *http.Cookie) bool {
			return v.Name == c.Name && v.Value != "" && v.Value != "0"
		}) {
			return true
		}
	}
	return false
}

func (b *HTTPBroker) Fetch(ctx context.Context, raw string, o FetchOptions) (result HttpResult, err error) {
	method := o.Method
	if method == "" {
		method = "GET"
	}
	if o.Credentials != "" && o.Credentials != "omit" && o.Credentials != "plugin-bound" || o.TimeoutMs < 0 || len(raw) > 8192 {
		return result, ErrInvalid
	}
	payload, ctype, e := body(o)
	if e != nil {
		return result, e
	}
	timeout := 30000
	if o.TimeoutMs > 0 {
		timeout = min(120000, o.TimeoutMs)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Millisecond)
	defer cancel()
	u, e := url.Parse(raw)
	if e != nil {
		return result, ErrInvalid
	}
	bound := o.Credentials == "plugin-bound"
	limit := maxResponse
	if o.MaxBytes != nil {
		if *o.MaxBytes < 0 {
			return result, ErrInvalid
		}
		limit = min(limit, *o.MaxBytes)
	}
	for hop := 0; hop <= 3; hop++ {
		if int(b.requests.Add(1)) > min(30, b.Manifest.Execution.MaxHttpRequests) {
			return result, errDenied
		}
		tr, e := b.transport(ctx, u, method)
		if e != nil {
			return result, e
		}
		req, e := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(payload))
		if e != nil {
			return result, ErrInvalid
		}
		size := 0
		for k, v := range o.Headers {
			size += len(k) + len(v)
			if size > 16<<10 {
				return result, ErrInvalid
			}
			// Never let JS supply transport/framing or credential headers. With
			// bound credentials, also exclude server-specific rewrite headers.
			key := http.CanonicalHeaderKey(k)
			switch key {
			case "Host", "Connection", "Content-Length", "Transfer-Encoding", "Trailer", "Upgrade", "Te", "Expect", "Cookie", "Cookie2", "Authorization", "X-Api-Key", "Forwarded":
				return result, errDenied
			}
			if strings.HasPrefix(key, "Proxy-") || strings.HasPrefix(key, "X-Forwarded-") {
				return result, errDenied
			}
			if bound && !slices.Contains([]string{"Accept", "Accept-Language", "Content-Type", "User-Agent"}, key) {
				return result, errDenied
			}
			req.Header.Set(key, v)
		}
		if ctype != "" {
			req.Header.Set("Content-Type", ctype)
		}
		var jar *cookieState
		var rejectEHLogin bool
		if bound {
			for _, s := range b.Manifest.SecretBindings {
				origin, e := url.Parse(s.Origin)
				if e != nil || !sameOrigin(origin, u) || !strings.HasPrefix(u.EscapedPath(), s.PathPrefix) && !(u.Path == "" && s.PathPrefix == "/") {
					continue
				}
				clean := path.Clean(u.Path)
				if strings.ContainsAny(u.Path, "\\%") || strings.TrimSuffix(u.Path, "/") != strings.TrimSuffix(clean, "/") && u.Path != "" {
					return result, errDenied
				}
				if b.Secret == nil {
					return result, errDenied
				}
				targetPath := u.EscapedPath()
				if targetPath == "" {
					targetPath = "/"
				}
				value, e := b.Secret(ctx, s, targetPath, method)
				if e != nil {
					return result, errCredential
				}
				if s.Inject.Type == "cookie" {
					if jar != nil {
						clear(value)
						return result, errDenied
					} // ambiguous cookie owner
					if b.jars == nil {
						b.jars = map[string]*cookieState{}
					}
					jar = b.jars[s.Secret]
					if jar == nil {
						jar, e = loadCookies(value)
						if e != nil {
							clear(value)
							return result, errCredential
						}
						b.jars[s.Secret] = jar
					}
					rejectEHLogin = s.Secret == "eh_cookie" && (b.Manifest.ID == "org.nitold.neo-ehentai" || b.Manifest.ID == "org.nitold.eh-login")
					cookie := jar.header(u)
					if rejectEHLogin && missingEHLogin(jar.Seed, cookie) {
						// Don't silently turn an expired bound session into an anonymous search.
						clear(value)
						return result, errCredential
					}
					if cookie != "" {
						req.Header.Set("Cookie", cookie)
						if b.observeSecret != nil {
							for _, c := range req.Cookies() {
								b.observeSecret(c.Value)
							}
						}
					}
				} else {
					req.Header.Set(*s.Inject.Name, *s.Inject.Prefix+string(value))
					if b.observeSecret != nil {
						b.observeSecret(string(value))
					}
				}
				clear(value)
			}
		}
		// Leave Accept-Encoding unset for bound requests. Transport negotiates
		// gzip and transparently decompresses it before the response size cap.
		resp, e := tr.RoundTrip(req)
		if e != nil {
			return result, transportError(ctx, e)
		}
		if jar != nil {
			cookies := resp.Cookies()
			// ExHentai can return HTTP 200 or a redirect while rejecting the
			// login. Do not cache that cookie or forward raw headers to JS.
			if rejectEHLogin && slices.ContainsFunc(cookies, func(c *http.Cookie) bool {
				return c.Name == "igneous" && c.Value == "mystery"
			}) {
				resp.Body.Close()
				return result, errCredential
			}
			if b.observeSecret != nil {
				for _, c := range cookies {
					b.observeSecret(c.Value)
				}
			}
			if e := jar.update(u, cookies); e != nil {
				resp.Body.Close()
				return result, e
			}
			if rejectEHLogin && len(cookies) > 0 && missingEHLogin(jar.Seed, jar.header(u)) {
				resp.Body.Close()
				return result, errCredential
			}
		}
		switch resp.StatusCode {
		case 301, 302, 303, 307, 308:
			if loc := resp.Header.Get("Location"); loc != "" {
				resp.Body.Close()
				next, e := u.Parse(loc)
				if e != nil {
					return result, errDenied
				}
				if rejectEHLogin && (strings.EqualFold(next.Hostname(), "forums.e-hentai.org") ||
					strings.EqualFold(next.Path, "/login.php") || strings.EqualFold(next.Path, "/signin.php")) {
					return result, errCredential
				}
				if !sameOrigin(next, u) {
					bound = false
					o.Headers = nil
				}
				u = next
				if resp.StatusCode <= 303 && method == "POST" {
					method = "GET"
					payload = nil
					ctype = ""
				}
				continue
			}
		}
		data, e := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
		resp.Body.Close()
		if e != nil {
			return result, transportError(ctx, e)
		}
		if len(data) > limit {
			return result, ErrInvalid
		}
		headers := map[string]string{}
		for k, v := range resp.Header {
			if !strings.EqualFold(k, "Set-Cookie") {
				headers[strings.ToLower(k)] = strings.Join(v, ", ")
			}
		}
		return HttpResult{resp.StatusCode, u.String(), headers, data}, nil
	}
	return result, errDenied
}
