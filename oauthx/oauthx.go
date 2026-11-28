// Package oauthx gestisce l'accesso con provider esterni (Google, Discord,
// GitHub o qualunque provider OpenID Connect) con il flusso "authorization
// code" protetto da PKCE e da uno state firmato in un cookie.
//
// I provider sono un'interfaccia: Google e ogni provider OIDC (Microsoft,
// Zitadel, Keycloak, l'IdP di un cliente...) usano lo stesso codice; per i
// provider solo OAuth2 basta NewOAuth2 con una funzione che legge l'utente.
//
//	signer, _ := session.NewSigner(os.Getenv("SESSION_SECRET"), prod)
//	ps, _ := oauthx.ProvidersFromEnv(ctx, "https://app.example.com/auth/callback")
//	flow := oauthx.NewFlow(signer, ps...)
//	r.Get("/auth/login/{p}", func(w, r) { _ = flow.Start(w, r, chi.URLParam(r, "p")) })
//	r.Get("/auth/callback/{p}", func(w, r) {
//		u, err := flow.Finish(w, r, chi.URLParam(r, "p"))
//		// cerca o crea l'utente dell'app con u.Provider+u.Subject (o u.Email se EmailVerified)
//	})
package oauthx

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var (
	// ErrUnknownProvider indica un provider non configurato.
	ErrUnknownProvider = errors.New("oauthx: provider sconosciuto")
	// ErrState indica state mancante, scaduto o diverso (possibile CSRF o login riaperto).
	ErrState = errors.New("oauthx: state non valido o scaduto")
	// ErrDenied indica che l'utente o il provider hanno rifiutato l'accesso.
	ErrDenied = errors.New("oauthx: accesso negato dal provider")
)

// Token è la risposta dell'endpoint token.
type Token struct {
	AccessToken string
	IDToken     string
	TokenType   string
	Expiry      time.Time
}

// User è l'identità restituita dal provider. L'app la collega al proprio
// utente con Provider+Subject (stabile); Email va usata per collegare
// account esistenti solo se EmailVerified è true.
type User struct {
	Provider      string `json:"provider"`
	Subject       string `json:"subject"`
	Email         string `json:"email,omitempty"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name,omitempty"`
	AvatarURL     string `json:"avatar_url,omitempty"`
}

// Provider è un provider di identità.
type Provider interface {
	// Name è l'identificativo usato negli URL (es. "google").
	Name() string
	// AuthURL è l'indirizzo a cui mandare l'utente.
	AuthURL(state, codeChallenge string) string
	// Exchange scambia il codice ricevuto nel callback con un token.
	Exchange(ctx context.Context, code, codeVerifier string) (*Token, error)
	// User legge l'identità con il token.
	User(ctx context.Context, t *Token) (*User, error)
}

// Config sono le credenziali dell'app registrata presso il provider.
type Config struct {
	ClientID     string
	ClientSecret string
	// RedirectURL è l'URL di callback registrato presso il provider.
	RedirectURL string
	// Scopes sostituisce gli scope predefiniti del provider.
	Scopes []string
	// HTTPClient per le chiamate al provider; nil usa un client con timeout di 10s.
	HTTPClient *http.Client
}

func (c Config) client() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 10 * time.Second}
}

// Endpoints sono gli indirizzi OAuth2 di un provider.
type Endpoints struct {
	AuthURL  string
	TokenURL string
	// AuthParams aggiunge parametri all'URL di autorizzazione (es. prompt=select_account).
	AuthParams url.Values
}

// UserFunc legge l'identità per un provider OAuth2; client è già configurato.
type UserFunc func(ctx context.Context, client *http.Client, t *Token) (*User, error)

// NewOAuth2 crea un provider OAuth2 generico: è il punto di estensione per i
// provider che non parlano OpenID Connect.
func NewOAuth2(name string, ep Endpoints, cfg Config, defaultScopes []string, user UserFunc) Provider {
	scopes := cfg.Scopes
	if len(scopes) == 0 {
		scopes = defaultScopes
	}
	return &oauth2Provider{name: name, cfg: cfg, ep: ep, scopes: scopes, user: user}
}

type oauth2Provider struct {
	name   string
	cfg    Config
	ep     Endpoints
	scopes []string
	user   UserFunc
}

func (p *oauth2Provider) Name() string { return p.name }

func (p *oauth2Provider) AuthURL(state, challenge string) string {
	q := url.Values{}
	for k, v := range p.ep.AuthParams {
		q[k] = v
	}
	q.Set("response_type", "code")
	q.Set("client_id", p.cfg.ClientID)
	q.Set("redirect_uri", p.cfg.RedirectURL)
	if len(p.scopes) > 0 {
		q.Set("scope", strings.Join(p.scopes, " "))
	}
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	sep := "?"
	if strings.Contains(p.ep.AuthURL, "?") {
		sep = "&"
	}
	return p.ep.AuthURL + sep + q.Encode()
}

func (p *oauth2Provider) Exchange(ctx context.Context, code, verifier string) (*Token, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {p.cfg.RedirectURL},
		"client_id":     {p.cfg.ClientID},
		"client_secret": {p.cfg.ClientSecret},
		"code_verifier": {verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.ep.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	var out struct {
		AccessToken string `json:"access_token"`
		IDToken     string `json:"id_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int64  `json:"expires_in"`
		Error       string `json:"error"`
		ErrorDesc   string `json:"error_description"`
	}
	status, err := doJSON(p.cfg.client(), req, &out)
	if err != nil {
		return nil, fmt.Errorf("oauthx %s: scambio del codice: %w", p.name, err)
	}
	if out.Error != "" || status != http.StatusOK || out.AccessToken == "" {
		return nil, fmt.Errorf("oauthx %s: scambio del codice rifiutato (HTTP %d): %s %s", p.name, status, out.Error, out.ErrorDesc)
	}
	t := &Token{AccessToken: out.AccessToken, IDToken: out.IDToken, TokenType: out.TokenType}
	if out.ExpiresIn > 0 {
		t.Expiry = time.Now().Add(time.Duration(out.ExpiresIn) * time.Second)
	}
	return t, nil
}

func (p *oauth2Provider) User(ctx context.Context, t *Token) (*User, error) {
	u, err := p.user(ctx, p.cfg.client(), t)
	if err != nil {
		return nil, fmt.Errorf("oauthx %s: lettura utente: %w", p.name, err)
	}
	if u.Subject == "" {
		return nil, fmt.Errorf("oauthx %s: il provider non ha restituito un identificativo", p.name)
	}
	u.Provider = p.name
	u.Email = strings.TrimSpace(u.Email)
	if u.Email == "" {
		u.EmailVerified = false
	}
	return u, nil
}

// GetJSON fa una GET autenticata con il token e decodifica la risposta: utile
// per scrivere la UserFunc di un nuovo provider.
func GetJSON(ctx context.Context, client *http.Client, rawURL string, t *Token, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+t.AccessToken)
	req.Header.Set("Accept", "application/json")
	status, err := doJSON(client, req, out)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("HTTP %d da %s", status, rawURL)
	}
	return nil
}

func doJSON(client *http.Client, req *http.Request, out any) (int, error) {
	req.Header.Set("User-Agent", "gokit-oauthx")
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, err
	}
	if len(body) == 0 {
		return resp.StatusCode, nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return resp.StatusCode, fmt.Errorf("risposta non JSON (HTTP %d)", resp.StatusCode)
	}
	return resp.StatusCode, nil
}

// S256 calcola il code_challenge PKCE dal verifier.
func S256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
