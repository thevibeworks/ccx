package web

import (
	"net/http"

	"github.com/thevibeworks/ccx/internal/accounts"
	"github.com/thevibeworks/ccx/internal/config"
	"github.com/thevibeworks/ccx/internal/i18n"
)

// loc is the request-scoped translator used by HTML renderers.
// A zero value speaks English so tests that call render functions
// directly keep their existing assertions.
type loc struct {
	tr   *i18n.Translator
	book *accounts.Book // who the accounts are; nil knows none
}

func defaultLoc() loc {
	return loc{tr: i18n.Default()}
}

func locFrom(r *http.Request) loc {
	// Detect from the request itself so handler-level tests (no
	// middleware) still honor ?lang=, the cookie, and Accept-Language.
	tr, _ := i18n.Detect(r, config.Locale())
	return loc{tr: tr, book: accounts.Load()}
}

func (l loc) T(key string, args ...any) string {
	if l.tr == nil {
		return i18n.Default().T(key, args...)
	}
	return l.tr.T(key, args...)
}

func (l loc) Code() string {
	if l.tr == nil {
		return i18n.En
	}
	return l.tr.Code()
}

// localeMiddleware persists an explicit ?lang= choice as a cookie.
// Pages resolve their language with locFrom, so detection has one path.
// A link or an image on another site may not make the choice.
func localeMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if code := i18n.Normalize(r.URL.Query().Get(i18n.QueryParam)); code != "" && sameOrigin(r) {
			http.SetCookie(w, i18n.Cookie(code))
		}
		next.ServeHTTP(w, r)
	})
}
