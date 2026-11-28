package session

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
)

// CSRFOptions configura CSRF.
type CSRFOptions struct {
	// AllowedOrigins sono origini extra ammesse oltre all'host della richiesta,
	// es. "https://app.example.com" quando il frontend sta su un altro dominio.
	AllowedOrigins []string
	// CookieName del token; predefinito "csrf_token". Non è HttpOnly: il
	// frontend lo legge e lo rimanda nell'intestazione.
	CookieName string
	// HeaderName dove il frontend rimanda il token; predefinito "X-CSRF-Token".
	// Per i form HTML classici vale anche il campo "csrf_token".
	HeaderName string
	// Secure imposta il flag Secure sul cookie.
	Secure bool
	// Exempt salta il controllo per alcune richieste (es. webhook firmati).
	Exempt func(*http.Request) bool
}

type csrfKey struct{}

// CSRF protegge POST/PUT/PATCH/DELETE con due controlli:
//  1. Origin (o Referer) deve essere lo stesso host della richiesta o un'origine ammessa;
//  2. il token nell'intestazione (o nel campo del form) deve coincidere con il cookie.
//
// Alla prima visita imposta il cookie; CSRFToken(r) lo restituisce per i template.
// Con htmx basta: hx-headers='{"X-CSRF-Token": "{{ token }}"}' sul <body>.
func CSRF(o CSRFOptions) func(http.Handler) http.Handler {
	cookieName := o.CookieName
	if cookieName == "" {
		cookieName = "csrf_token"
	}
	header := o.HeaderName
	if header == "" {
		header = "X-CSRF-Token"
	}
	allowed := make(map[string]bool, len(o.AllowedOrigins))
	for _, a := range o.AllowedOrigins {
		allowed[strings.TrimRight(strings.ToLower(a), "/")] = true
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token := ""
			if c, err := r.Cookie(cookieName); err == nil && len(c.Value) >= 32 {
				token = c.Value
			} else {
				token = randomToken()
				http.SetCookie(w, &http.Cookie{Name: cookieName, Value: token, Path: "/", Secure: o.Secure, SameSite: http.SameSiteStrictMode})
			}
			r = r.WithContext(context.WithValue(r.Context(), csrfKey{}, token))

			if safeMethod(r.Method) || (o.Exempt != nil && o.Exempt(r)) {
				next.ServeHTTP(w, r)
				return
			}
			if !originOK(r, allowed) {
				http.Error(w, "richiesta bloccata: origine non ammessa", http.StatusForbidden)
				return
			}
			sent := r.Header.Get(header)
			if sent == "" && isForm(r) {
				sent = r.PostFormValue("csrf_token")
			}
			c, err := r.Cookie(cookieName)
			if err != nil || sent == "" || subtle.ConstantTimeCompare([]byte(sent), []byte(c.Value)) != 1 {
				http.Error(w, "richiesta bloccata: token CSRF mancante o non valido", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// CSRFToken restituisce il token da inserire nei form o nelle intestazioni.
func CSRFToken(r *http.Request) string {
	t, _ := r.Context().Value(csrfKey{}).(string)
	return t
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions || m == http.MethodTrace
}

func isForm(r *http.Request) bool {
	ct := r.Header.Get("Content-Type")
	return strings.HasPrefix(ct, "application/x-www-form-urlencoded") || strings.HasPrefix(ct, "multipart/form-data")
}

// originOK accetta: Origin uguale all'host della richiesta o ammesso; senza
// Origin, lo stesso controllo sul Referer; senza nessuno dei due (client non
// browser) decide il solo token.
func originOK(r *http.Request, allowed map[string]bool) bool {
	src := r.Header.Get("Origin")
	if src == "" || src == "null" {
		if src == "null" {
			return false
		}
		src = r.Header.Get("Referer")
		if src == "" {
			return true
		}
	}
	u, err := url.Parse(src)
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	return allowed[strings.ToLower(u.Scheme+"://"+u.Host)]
}

func randomToken() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}
