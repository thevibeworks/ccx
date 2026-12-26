package web

import (
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
)

// Every route answers with private transcripts, and nobody logs in. What
// keeps other web sites out is the browser's same-origin rule, and that
// rule goes by name: a site that points its own name at this machine
// becomes the same origin. So the guard asks one thing first: is the
// name in the request one that a stranger could not have pointed here?

// hostNames are the names this server was told to answer to.
type hostNames map[string]bool

var hostName = regexp.MustCompile(`^[a-z0-9_]([a-z0-9_-]*[a-z0-9_])?(\.[a-z0-9_]([a-z0-9_-]*[a-z0-9_])?)*$`)

// newHostNames reads --host and the --allow-host list. A pattern is an
// error, not a name that never matches: "*.example.com" would look as if
// it worked until somebody opened the page.
func newHostNames(host string, allow []string) (hostNames, error) {
	names := hostNames{}
	if h := bareHost(host); h != "" {
		names[h] = true
	}
	for _, raw := range allow {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		name := raw
		if _, rest, ok := strings.Cut(name, "://"); ok { // a pasted URL
			name = rest
		}
		name, _, _ = strings.Cut(name, "/")
		name = bareHost(name)
		if _, err := netip.ParseAddr(name); err != nil && !hostName.MatchString(name) {
			return nil, fmt.Errorf("--allow-host %q is not a host name (one name each, no patterns)", raw)
		}
		names[name] = true
	}
	return names, nil
}

// bareHost is a Host header or a --host value without port, brackets,
// case or trailing dot.
func bareHost(s string) string {
	s = strings.TrimSpace(s)
	if h, _, err := net.SplitHostPort(s); err == nil {
		s = h
	}
	s = strings.TrimSuffix(strings.TrimPrefix(s, "["), "]")
	return strings.ToLower(strings.TrimSuffix(s, "."))
}

// answers reports whether a request for this name may be served: an IP
// literal, a name without a dot, a name under a suffix that public DNS
// does not serve, or one the owner listed. A missing Host is refused:
// browsers always send one, so there is nothing to be kind to.
func (n hostNames) answers(hostHeader string) bool {
	h := bareHost(hostHeader)
	if h == "" {
		return false
	}
	if n[h] || !strings.ContainsAny(h, ".:") {
		return true
	}
	if _, err := netip.ParseAddr(h); err == nil {
		return true
	}
	for _, suffix := range []string{".localhost", ".local", ".internal"} {
		if strings.HasSuffix(h, suffix) {
			return true
		}
	}
	return false
}

// guard stands in front of every route.
func guard(names hostNames, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Content-Security-Policy", "frame-ancestors 'none'")

		if !names.answers(r.Host) {
			refuse(w, r, refusedHost(r.Host))
			return
		}
		writes := r.Method != http.MethodGet && r.Method != http.MethodHead
		if (writes || r.Header.Get("Upgrade") != "") && !sameOrigin(r) {
			refuse(w, r, "ccx refused this request: it came from another site.\n")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func refuse(w http.ResponseWriter, r *http.Request, why string) {
	log.Printf("refused %s %q for host %q, origin %q", r.Method, r.URL.Path, r.Host, r.Header.Get("Origin"))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write([]byte(why))
}

// sameOrigin holds for a request a page of ours made, and for one that
// says nothing about where it came from (curl, a script).
func sameOrigin(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
	default:
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" { // "null" has no host
		return false
	}
	// A browser leaves out the scheme's own port; a proxy may not.
	port := map[string]string{"http": ":80", "https": ":443"}[u.Scheme]
	trim := func(host string) string { return strings.TrimSuffix(strings.ToLower(host), port) }
	return trim(u.Host) == trim(r.Host)
}

// refusedHost is the page somebody meets who put ccx behind a tunnel or
// a proxy. It is also what they see if another site led them here, so it
// says when not to follow it, and repeats a name only if it is one: the
// text is a command to paste, and the name comes from the request.
func refusedHost(hostHeader string) string {
	name := bareHost(hostHeader)
	if name == "" {
		return "ccx refused this request: it has no Host header.\n"
	}
	if len(name) > 253 || !hostName.MatchString(name) {
		name = "NAME"
	}
	return `ccx refused this request: it does not know the name "` + name + `".

Any web site can point a name of its own at this machine and read your
sessions through it, so ccx answers only to names it was told about.

If you set this name up yourself (a tunnel, a reverse proxy), allow it and
restart ccx, in one of these ways:

    ccx web --allow-host ` + name + `
    CCX_ALLOW_HOSTS=` + name + `
    allow_hosts: [` + name + `]        # in config.yaml

If you did not, close this page.
`
}
