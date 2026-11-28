package session

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const secret = "0123456789abcdef0123456789abcdef"

func TestSignerRoundTrip(t *testing.T) {
	if _, err := NewSigner("corto", true); err != ErrShortSecret {
		t.Fatalf("atteso ErrShortSecret, ottenuto %v", err)
	}
	s, _ := NewSigner(secret, true)
	now := time.Unix(1_700_000_000, 0)
	s.now = func() time.Time { return now }

	rw := httptest.NewRecorder()
	s.Set(rw, "sid", "utente|42", time.Hour)
	c := rw.Result().Cookies()[0]
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.MaxAge != 3600 || c.Path != "/" {
		t.Fatalf("attributi cookie errati: %+v", c)
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(c)
	if v, ok := s.Get(req, "sid"); !ok || v != "utente|42" {
		t.Fatalf("Get = %q %v", v, ok)
	}
	// Firma valida per "sid" non vale per un altro nome.
	if _, ok := s.Verify("altro", c.Value); ok {
		t.Fatal("la firma deve essere legata al nome del cookie")
	}
	// Valore manomesso.
	parts := strings.Split(c.Value, ".")
	if _, ok := s.Verify("sid", "YWRtaW4."+parts[1]+"."+parts[2]); ok {
		t.Fatal("valore manomesso accettato")
	}
	// Scaduto.
	now = now.Add(2 * time.Hour)
	if _, ok := s.Get(req, "sid"); ok {
		t.Fatal("cookie scaduto accettato")
	}
	// Altro segreto.
	s2, _ := NewSigner(strings.Repeat("x", 32), true)
	if _, ok := s2.Verify("sid", c.Value); ok {
		t.Fatal("firma con altro segreto accettata")
	}
	for _, bad := range []string{"", "a.b", "a.b.c.d", "!!.1.x"} {
		if _, ok := s.Verify("sid", bad); ok {
			t.Fatalf("valore %q accettato", bad)
		}
	}
}

func TestSignerSessionAndClear(t *testing.T) {
	s, _ := NewSigner(secret, false)
	rw := httptest.NewRecorder()
	s.SetSession(rw, "sid", "x", time.Minute)
	s.Clear(rw, "sid")
	cs := rw.Result().Cookies()
	if cs[0].MaxAge != 0 || cs[0].Secure {
		t.Fatalf("cookie di sessione errato: %+v", cs[0])
	}
	if cs[1].MaxAge != -1 || cs[1].Value != "" {
		t.Fatalf("Clear errato: %+v", cs[1])
	}
}

func TestRefreshCookie(t *testing.T) {
	rc := RefreshCookie{Secure: true, Path: "/api/auth"}
	rw := httptest.NewRecorder()
	rc.Set(rw, "tok", 7*24*time.Hour)
	c := rw.Result().Cookies()[0]
	if c.Name != "refresh_token" || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.Path != "/api/auth" || c.MaxAge != 604800 {
		t.Fatalf("cookie errato: %+v", c)
	}
	req := httptest.NewRequest("POST", "/api/auth/refresh", nil)
	if rc.Get(req) != "" {
		t.Fatal("senza cookie deve tornare vuoto")
	}
	req.AddCookie(c)
	if rc.Get(req) != "tok" {
		t.Fatal("Get errato")
	}
	rw = httptest.NewRecorder()
	rc.Clear(rw)
	if c := rw.Result().Cookies()[0]; c.MaxAge != -1 || c.Path != "/api/auth" {
		t.Fatalf("Clear errato: %+v", c)
	}
}

func csrfHandler(o CSRFOptions) http.Handler {
	return CSRF(o)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(CSRFToken(r)))
	}))
}

func TestCSRF(t *testing.T) {
	h := csrfHandler(CSRFOptions{AllowedOrigins: []string{"https://front.example.com/"}, Exempt: func(r *http.Request) bool { return r.URL.Path == "/webhooks/x" }})

	// GET: imposta il cookie e il token è disponibile nel contesto.
	rw := httptest.NewRecorder()
	h.ServeHTTP(rw, httptest.NewRequest("GET", "https://app.example.com/", nil))
	ck := rw.Result().Cookies()[0]
	if ck.Name != "csrf_token" || ck.HttpOnly || len(ck.Value) < 32 || rw.Body.String() != ck.Value {
		t.Fatalf("cookie CSRF errato: %+v body=%q", ck, rw.Body.String())
	}
	tok := ck.Value

	post := func(origin, header string, withCookie bool, mod func(*http.Request)) int {
		req := httptest.NewRequest("POST", "https://app.example.com/api/x", nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if header != "" {
			req.Header.Set("X-CSRF-Token", header)
		}
		if withCookie {
			req.AddCookie(&http.Cookie{Name: "csrf_token", Value: tok})
		}
		if mod != nil {
			mod(req)
		}
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, req)
		return rw.Code
	}
	cases := []struct {
		name   string
		origin string
		header string
		cookie bool
		mod    func(*http.Request)
		want   int
	}{
		{"stesso host e token", "https://app.example.com", tok, true, nil, 200},
		{"origine ammessa", "https://front.example.com", tok, true, nil, 200},
		{"senza Origin (client non browser) ma token", "", tok, true, nil, 200},
		{"altra origine", "https://evil.example", tok, true, nil, 403},
		{"Origin null", "null", tok, true, nil, 403},
		{"token mancante", "https://app.example.com", "", true, nil, 403},
		{"token diverso", "https://app.example.com", strings.Repeat("a", 43), true, nil, 403},
		{"cookie mancante", "https://app.example.com", tok, false, nil, 403},
		{"Referer di altro sito", "", tok, true, func(r *http.Request) { r.Header.Set("Referer", "https://evil.example/p") }, 403},
		{"Referer stesso sito", "", tok, true, func(r *http.Request) { r.Header.Set("Referer", "https://app.example.com/p") }, 200},
	}
	for _, c := range cases {
		if got := post(c.origin, c.header, c.cookie, c.mod); got != c.want {
			t.Errorf("%s: %d, atteso %d", c.name, got, c.want)
		}
	}

	// Form HTML classico con campo csrf_token.
	form := url.Values{"csrf_token": {tok}, "nome": {"x"}}
	req := httptest.NewRequest("POST", "https://app.example.com/form", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://app.example.com")
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: tok})
	rw = httptest.NewRecorder()
	h.ServeHTTP(rw, req)
	if rw.Code != 200 {
		t.Fatalf("form con campo csrf_token: %d", rw.Code)
	}

	// Esenzione webhook.
	req = httptest.NewRequest("POST", "https://app.example.com/webhooks/x", nil)
	req.Header.Set("Origin", "https://github.com")
	rw = httptest.NewRecorder()
	h.ServeHTTP(rw, req)
	if rw.Code != 200 {
		t.Fatalf("webhook esente: %d", rw.Code)
	}
}
