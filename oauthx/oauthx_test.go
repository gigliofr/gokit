package oauthx

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/gigliofr/gokit/authx/session"
)

// fakeIdP simula un provider OIDC/OAuth2 e verifica PKCE come farebbe quello vero.
type fakeIdP struct {
	*httptest.Server
	mu        sync.Mutex
	challenge string
	userinfo  map[string]any
	tokenErr  bool
	lastForm  url.Values
}

func newFakeIdP(t *testing.T) *fakeIdP {
	f := &fakeIdP{userinfo: map[string]any{"sub": "u-1", "email": "a@b.it", "email_verified": "true", "name": "Ada"}}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer": f.URL, "authorization_endpoint": f.URL + "/auth", "token_endpoint": f.URL + "/token", "userinfo_endpoint": f.URL + "/userinfo",
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		f.lastForm = r.PostForm
		ch := f.challenge
		f.mu.Unlock()
		if f.tokenErr || r.PostForm.Get("code") != "codice-ok" || S256(r.PostForm.Get("code_verifier")) != ch {
			w.WriteHeader(400)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at-1", "token_type": "Bearer", "expires_in": 3600})
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer at-1" {
			w.WriteHeader(401)
			return
		}
		_ = json.NewEncoder(w).Encode(f.userinfo)
	})
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}

func signer(t *testing.T) *session.Signer {
	s, err := session.NewSigner(strings.Repeat("k", 32), false)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// login esegue Start e Finish come farebbe il browser; mod può alterare il callback.
func login(t *testing.T, f *Flow, idp *fakeIdP, name string, mod func(q url.Values)) (*User, error) {
	t.Helper()
	rw := httptest.NewRecorder()
	if err := f.Start(rw, httptest.NewRequest("GET", "/auth/login/"+name, nil), name); err != nil {
		t.Fatal(err)
	}
	if rw.Code != http.StatusFound {
		t.Fatalf("Start: %d", rw.Code)
	}
	loc, _ := url.Parse(rw.Header().Get("Location"))
	q := loc.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("client_id") != "cid" || q.Get("redirect_uri") != "https://app/cb/"+name || q.Get("response_type") != "code" {
		t.Fatalf("URL di autorizzazione incompleto: %s", loc)
	}
	idp.mu.Lock()
	idp.challenge = q.Get("code_challenge")
	idp.mu.Unlock()

	cb := url.Values{"state": {q.Get("state")}, "code": {"codice-ok"}}
	if mod != nil {
		mod(cb)
	}
	req := httptest.NewRequest("GET", "/auth/callback/"+name+"?"+cb.Encode(), nil)
	for _, c := range rw.Result().Cookies() {
		req.AddCookie(c)
	}
	rw2 := httptest.NewRecorder()
	u, err := f.Finish(rw2, req, name)
	if c := rw2.Result().Cookies(); len(c) == 0 || c[0].MaxAge != -1 {
		t.Error("il cookie temporaneo deve essere cancellato")
	}
	return u, err
}

func cfg(name string) Config {
	return Config{ClientID: "cid", ClientSecret: "sec", RedirectURL: "https://app/cb/" + name}
}

func TestOIDCDiscoveryFlow(t *testing.T) {
	idp := newFakeIdP(t)
	p, err := DiscoverOIDC(context.Background(), "azienda", idp.URL+"/", cfg("azienda"))
	if err != nil {
		t.Fatal(err)
	}
	f := NewFlow(signer(t), p)
	u, err := login(t, f, idp, "azienda", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := User{Provider: "azienda", Subject: "u-1", Email: "a@b.it", EmailVerified: true, Name: "Ada"}
	if *u != want {
		t.Fatalf("utente = %+v", *u)
	}
	if idp.lastForm.Get("client_secret") != "sec" || idp.lastForm.Get("grant_type") != "authorization_code" {
		t.Fatalf("form token errato: %v", idp.lastForm)
	}
}

func TestFlowErrors(t *testing.T) {
	idp := newFakeIdP(t)
	p, _ := DiscoverOIDC(context.Background(), "x", idp.URL, cfg("x"))
	f := NewFlow(signer(t), p)

	if _, err := login(t, f, idp, "x", func(q url.Values) { q.Set("state", "altro") }); !errors.Is(err, ErrState) {
		t.Errorf("state diverso: %v", err)
	}
	if _, err := login(t, f, idp, "x", func(q url.Values) { q.Del("state") }); !errors.Is(err, ErrState) {
		t.Errorf("state mancante: %v", err)
	}
	if _, err := login(t, f, idp, "x", func(q url.Values) { q.Set("error", "access_denied") }); !errors.Is(err, ErrDenied) {
		t.Errorf("rifiuto: %v", err)
	}
	if _, err := login(t, f, idp, "x", func(q url.Values) { q.Set("code", "codice-falso") }); err == nil || !strings.Contains(err.Error(), "invalid_grant") {
		t.Errorf("codice non valido: %v", err)
	}
	// Callback senza il cookie (es. login avviato da un altro browser).
	req := httptest.NewRequest("GET", "/cb?state=s&code=codice-ok", nil)
	if _, err := f.Finish(httptest.NewRecorder(), req, "x"); !errors.Is(err, ErrState) {
		t.Errorf("senza cookie: %v", err)
	}
	if err := f.Start(httptest.NewRecorder(), req, "nessuno"); !errors.Is(err, ErrUnknownProvider) {
		t.Errorf("provider sconosciuto: %v", err)
	}
	if _, err := f.Finish(httptest.NewRecorder(), req, "nessuno"); !errors.Is(err, ErrUnknownProvider) {
		t.Errorf("provider sconosciuto in Finish: %v", err)
	}
	// Userinfo senza sub.
	idp.userinfo = map[string]any{"email": "a@b.it"}
	if _, err := login(t, f, idp, "x", nil); err == nil {
		t.Error("utente senza sub accettato")
	}
	// email_verified assente: l'email non va considerata verificata.
	idp.userinfo = map[string]any{"sub": "u-2", "email": "c@d.it"}
	u, err := login(t, f, idp, "x", nil)
	if err != nil || u.EmailVerified {
		t.Errorf("email non verificata: %+v %v", u, err)
	}
}

func TestDiscoveryIssuerMismatch(t *testing.T) {
	idp := newFakeIdP(t)
	if _, err := DiscoverOIDC(context.Background(), "x", "http://altro.example", Config{HTTPClient: &http.Client{Transport: rewrite(idp.URL)}}); err == nil {
		t.Fatal("issuer diverso accettato")
	}
}

// rewrite manda ogni richiesta al server di test mantenendo il percorso.
func rewrite(target string) http.RoundTripper {
	u, _ := url.Parse(target)
	return roundTrip(func(r *http.Request) (*http.Response, error) {
		r2 := r.Clone(r.Context())
		r2.URL.Scheme, r2.URL.Host, r2.Host = u.Scheme, u.Host, u.Host
		return http.DefaultTransport.RoundTrip(r2)
	})
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDiscordAndGitHub(t *testing.T) {
	mux := http.NewServeMux()
	var challenge string
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if S256(r.PostForm.Get("code_verifier")) != challenge {
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at-1"})
	})
	mux.HandleFunc("/discord/me", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "99", "username": "ada", "global_name": "Ada L", "email": "ada@x.it", "verified": true, "avatar": "abc"})
	})
	mux.HandleFunc("/gh/user", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 7, "login": "octo", "avatar_url": "https://a/7"})
	})
	mux.HandleFunc("/gh/emails", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{{"email": "old@x.it", "primary": false, "verified": true}, {"email": "octo@x.it", "primary": true, "verified": true}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	oldD, oldG := DiscordEndpoints, GitHubEndpoints
	defer func() { DiscordEndpoints, GitHubEndpoints = oldD, oldG }()
	DiscordEndpoints.TokenURL, DiscordEndpoints.UserURL = srv.URL+"/token", srv.URL+"/discord/me"
	GitHubEndpoints.TokenURL, GitHubEndpoints.UserURL, GitHubEndpoints.EmailsURL = srv.URL+"/token", srv.URL+"/gh/user", srv.URL+"/gh/emails"

	for _, tc := range []struct {
		p    Provider
		want User
	}{
		{Discord(cfg("discord")), User{Provider: "discord", Subject: "99", Email: "ada@x.it", EmailVerified: true, Name: "Ada L", AvatarURL: "https://cdn.discordapp.com/avatars/99/abc.png"}},
		{GitHub(cfg("github")), User{Provider: "github", Subject: "7", Email: "octo@x.it", EmailVerified: true, Name: "octo", AvatarURL: "https://a/7"}},
	} {
		auth, _ := url.Parse(tc.p.AuthURL("st", "ch"))
		if auth.Query().Get("scope") == "" {
			t.Errorf("%s: scope mancanti", tc.p.Name())
		}
		challenge = S256("ver")
		tok, err := tc.p.Exchange(context.Background(), "c", "ver")
		if err != nil {
			t.Fatalf("%s: %v", tc.p.Name(), err)
		}
		u, err := tc.p.User(context.Background(), tok)
		if err != nil || *u != tc.want {
			t.Errorf("%s: %+v %v", tc.p.Name(), u, err)
		}
	}
}

func TestGoogleAuthURL(t *testing.T) {
	u, _ := url.Parse(Google(cfg("google")).AuthURL("s", "c"))
	q := u.Query()
	if u.Host != "accounts.google.com" || q.Get("prompt") != "select_account" || q.Get("scope") != "openid email profile" {
		t.Fatalf("URL Google errato: %s", u)
	}
	u, _ = url.Parse(Google(Config{Scopes: []string{"openid", "email"}}).AuthURL("s", "c"))
	if u.Query().Get("scope") != "openid email" {
		t.Fatal("Scopes personalizzati ignorati")
	}
}

func TestProvidersFromEnv(t *testing.T) {
	idp := newFakeIdP(t)
	t.Setenv("GOOGLE_CLIENT_ID", "g")
	t.Setenv("GOOGLE_CLIENT_SECRET", "gs")
	t.Setenv("DISCORD_CLIENT_ID", "d") // senza segreto: ignorato
	t.Setenv("OIDC_NAME", "Azienda")
	t.Setenv("OIDC_ISSUER", idp.URL)
	t.Setenv("OIDC_CLIENT_ID", "o")
	t.Setenv("OIDC_CLIENT_SECRET", "os")
	ps, err := ProvidersFromEnv(context.Background(), "https://app/auth/callback/")
	if err != nil {
		t.Fatal(err)
	}
	f := NewFlow(signer(t), ps...)
	if got := strings.Join(f.Names(), ","); got != "azienda,google" {
		t.Fatalf("provider = %s", got)
	}
	p, _ := f.Provider("google")
	u, _ := url.Parse(p.AuthURL("s", "c"))
	if u.Query().Get("redirect_uri") != "https://app/auth/callback/google" {
		t.Fatalf("redirect errato: %s", u.Query().Get("redirect_uri"))
	}
	t.Setenv("OIDC_CLIENT_SECRET", "")
	if _, err := ProvidersFromEnv(context.Background(), "https://app"); err == nil {
		t.Fatal("OIDC incompleto deve dare errore")
	}
}

func TestS256(t *testing.T) {
	// Esempio della RFC 7636, appendice B.
	if S256("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk") != "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" {
		t.Fatal("S256 non conforme alla RFC 7636")
	}
}
