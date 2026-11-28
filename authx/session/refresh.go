package session

import (
	"net/http"
	"time"
)

// RefreshCookie tiene il refresh token in un cookie HttpOnly: JavaScript non
// può leggerlo, quindi un XSS non può rubare la sessione a lungo termine.
// L'access token (breve) resta solo in memoria nella SPA e si rinnova
// chiamando l'endpoint di refresh, che legge questo cookie.
//
//	rc := session.RefreshCookie{Secure: prod, Path: "/api/auth"}
//	rc.Set(w, refresh, 7*24*time.Hour)       // al login
//	token := rc.Get(r)                       // in /api/auth/refresh
//	rc.Clear(w)                              // al logout
type RefreshCookie struct {
	// Name del cookie; predefinito "refresh_token".
	Name string
	// Path limita l'invio del cookie (es. "/api/auth"); predefinito "/".
	Path string
	// Secure imposta il flag Secure (in produzione deve essere true).
	Secure bool
	// SameSite predefinito Strict: il cookie non parte da altri siti.
	SameSite http.SameSite
}

func (c RefreshCookie) name() string {
	if c.Name == "" {
		return "refresh_token"
	}
	return c.Name
}

func (c RefreshCookie) cookie(value string, maxAge int) *http.Cookie {
	path := c.Path
	if path == "" {
		path = "/"
	}
	ss := c.SameSite
	if ss == 0 {
		ss = http.SameSiteStrictMode
	}
	return &http.Cookie{Name: c.name(), Value: value, Path: path, MaxAge: maxAge, HttpOnly: true, Secure: c.Secure, SameSite: ss}
}

// Set scrive il refresh token con durata ttl.
func (c RefreshCookie) Set(w http.ResponseWriter, token string, ttl time.Duration) {
	http.SetCookie(w, c.cookie(token, int(ttl/time.Second)))
}

// Get restituisce il refresh token, o "" se manca.
func (c RefreshCookie) Get(r *http.Request) string {
	ck, err := r.Cookie(c.name())
	if err != nil {
		return ""
	}
	return ck.Value
}

// Clear cancella il cookie (logout).
func (c RefreshCookie) Clear(w http.ResponseWriter) {
	http.SetCookie(w, c.cookie("", -1))
}
