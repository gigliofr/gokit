package oauthx

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
)

// OIDCEndpoints sono gli indirizzi di un provider OpenID Connect.
type OIDCEndpoints struct {
	Issuer      string
	AuthURL     string
	TokenURL    string
	UserInfoURL string
}

// NewOIDC crea un provider OpenID Connect con endpoint noti; l'identità viene
// letta dall'endpoint userinfo (chiamata server-to-server su TLS con il token
// appena ottenuto, quindi non serve verificare la firma dell'id_token).
func NewOIDC(name string, ep OIDCEndpoints, cfg Config, authParams url.Values) Provider {
	return NewOAuth2(name, Endpoints{AuthURL: ep.AuthURL, TokenURL: ep.TokenURL, AuthParams: authParams}, cfg,
		[]string{"openid", "email", "profile"},
		func(ctx context.Context, c *http.Client, t *Token) (*User, error) {
			var ui struct {
				Sub           string          `json:"sub"`
				Email         string          `json:"email"`
				EmailVerified json.RawMessage `json:"email_verified"`
				Name          string          `json:"name"`
				Picture       string          `json:"picture"`
			}
			if err := GetJSON(ctx, c, ep.UserInfoURL, t, &ui); err != nil {
				return nil, err
			}
			return &User{Subject: ui.Sub, Email: ui.Email, EmailVerified: truthy(ui.EmailVerified), Name: ui.Name, AvatarURL: ui.Picture}, nil
		})
}

// truthy accetta true e "true": alcuni provider (es. AWS Cognito) usano la stringa.
func truthy(raw json.RawMessage) bool {
	s := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	return strings.EqualFold(s, "true")
}

// DiscoverOIDC legge {issuer}/.well-known/openid-configuration e crea il
// provider: serve per un IdP personalizzato (Zitadel, Keycloak, Microsoft, ...).
func DiscoverOIDC(ctx context.Context, name, issuer string, cfg Config) (Provider, error) {
	issuer = strings.TrimRight(issuer, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, issuer+"/.well-known/openid-configuration", nil)
	if err != nil {
		return nil, err
	}
	var d struct {
		Issuer   string `json:"issuer"`
		Auth     string `json:"authorization_endpoint"`
		Token    string `json:"token_endpoint"`
		UserInfo string `json:"userinfo_endpoint"`
	}
	status, err := doJSON(cfg.client(), req, &d)
	if err != nil {
		return nil, fmt.Errorf("oauthx %s: discovery: %w", name, err)
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("oauthx %s: discovery: HTTP %d", name, status)
	}
	if strings.TrimRight(d.Issuer, "/") != issuer {
		return nil, fmt.Errorf("oauthx %s: issuer %q diverso da quello configurato %q", name, d.Issuer, issuer)
	}
	if d.Auth == "" || d.Token == "" || d.UserInfo == "" {
		return nil, fmt.Errorf("oauthx %s: discovery incompleta (servono authorization, token e userinfo endpoint)", name)
	}
	return NewOIDC(name, OIDCEndpoints{Issuer: issuer, AuthURL: d.Auth, TokenURL: d.Token, UserInfoURL: d.UserInfo}, cfg, nil), nil
}

// GoogleEndpoints sono gli endpoint OIDC di Google (fissi: niente discovery all'avvio).
var GoogleEndpoints = OIDCEndpoints{
	Issuer:      "https://accounts.google.com",
	AuthURL:     "https://accounts.google.com/o/oauth2/v2/auth",
	TokenURL:    "https://oauth2.googleapis.com/token",
	UserInfoURL: "https://openidconnect.googleapis.com/v1/userinfo",
}

// Google crea il provider "google"; mostra sempre la scelta dell'account.
func Google(cfg Config) Provider {
	return NewOIDC("google", GoogleEndpoints, cfg, url.Values{"prompt": {"select_account"}})
}

// DiscordEndpoints sono gli endpoint OAuth2 di Discord.
var DiscordEndpoints = struct {
	Endpoints
	UserURL string
}{
	Endpoints: Endpoints{AuthURL: "https://discord.com/oauth2/authorize", TokenURL: "https://discord.com/api/oauth2/token"},
	UserURL:   "https://discord.com/api/users/@me",
}

// Discord crea il provider "discord" (scope identify, email).
func Discord(cfg Config) Provider {
	ep := DiscordEndpoints
	return NewOAuth2("discord", ep.Endpoints, cfg, []string{"identify", "email"},
		func(ctx context.Context, c *http.Client, t *Token) (*User, error) {
			var u struct {
				ID         string `json:"id"`
				Username   string `json:"username"`
				GlobalName string `json:"global_name"`
				Email      string `json:"email"`
				Verified   bool   `json:"verified"`
				Avatar     string `json:"avatar"`
			}
			if err := GetJSON(ctx, c, ep.UserURL, t, &u); err != nil {
				return nil, err
			}
			name := u.GlobalName
			if name == "" {
				name = u.Username
			}
			out := &User{Subject: u.ID, Email: u.Email, EmailVerified: u.Verified, Name: name}
			if u.Avatar != "" {
				out.AvatarURL = "https://cdn.discordapp.com/avatars/" + u.ID + "/" + u.Avatar + ".png"
			}
			return out, nil
		})
}

// GitHubEndpoints sono gli endpoint OAuth2 di GitHub.
var GitHubEndpoints = struct {
	Endpoints
	UserURL, EmailsURL string
}{
	Endpoints: Endpoints{AuthURL: "https://github.com/login/oauth/authorize", TokenURL: "https://github.com/login/oauth/access_token"},
	UserURL:   "https://api.github.com/user",
	EmailsURL: "https://api.github.com/user/emails",
}

// GitHub crea il provider "github"; l'email è la primaria verificata.
func GitHub(cfg Config) Provider {
	ep := GitHubEndpoints
	return NewOAuth2("github", ep.Endpoints, cfg, []string{"read:user", "user:email"},
		func(ctx context.Context, c *http.Client, t *Token) (*User, error) {
			var u struct {
				ID        int64  `json:"id"`
				Login     string `json:"login"`
				Name      string `json:"name"`
				AvatarURL string `json:"avatar_url"`
			}
			if err := GetJSON(ctx, c, ep.UserURL, t, &u); err != nil {
				return nil, err
			}
			if u.ID == 0 {
				return &User{}, nil
			}
			out := &User{Subject: fmt.Sprint(u.ID), Name: u.Name, AvatarURL: u.AvatarURL}
			if out.Name == "" {
				out.Name = u.Login
			}
			var emails []struct {
				Email    string `json:"email"`
				Primary  bool   `json:"primary"`
				Verified bool   `json:"verified"`
			}
			if err := GetJSON(ctx, c, ep.EmailsURL, t, &emails); err == nil {
				for _, e := range emails {
					if e.Primary && e.Verified {
						out.Email, out.EmailVerified = e.Email, true
					}
				}
			}
			return out, nil
		})
}

// ProvidersFromEnv crea i provider configurati con variabili d'ambiente;
// il redirect di ognuno è callbackBase + "/" + nome.
//
//	GOOGLE_CLIENT_ID, GOOGLE_CLIENT_SECRET
//	DISCORD_CLIENT_ID, DISCORD_CLIENT_SECRET
//	GITHUB_CLIENT_ID, GITHUB_CLIENT_SECRET
//	OIDC_NAME (es. "azienda"), OIDC_ISSUER, OIDC_CLIENT_ID, OIDC_CLIENT_SECRET  (provider OIDC personalizzato)
func ProvidersFromEnv(ctx context.Context, callbackBase string) ([]Provider, error) {
	base := strings.TrimRight(callbackBase, "/")
	cfg := func(prefix, name string) (Config, bool) {
		id, sec := os.Getenv(prefix+"_CLIENT_ID"), os.Getenv(prefix+"_CLIENT_SECRET")
		return Config{ClientID: id, ClientSecret: sec, RedirectURL: base + "/" + name}, id != "" && sec != ""
	}
	var ps []Provider
	if c, ok := cfg("GOOGLE", "google"); ok {
		ps = append(ps, Google(c))
	}
	if c, ok := cfg("DISCORD", "discord"); ok {
		ps = append(ps, Discord(c))
	}
	if c, ok := cfg("GITHUB", "github"); ok {
		ps = append(ps, GitHub(c))
	}
	if issuer := os.Getenv("OIDC_ISSUER"); issuer != "" {
		name := strings.ToLower(strings.TrimSpace(os.Getenv("OIDC_NAME")))
		if name == "" {
			name = "oidc"
		}
		c, ok := cfg("OIDC", name)
		if !ok {
			return ps, fmt.Errorf("oauthx: OIDC_ISSUER impostato ma mancano OIDC_CLIENT_ID o OIDC_CLIENT_SECRET")
		}
		p, err := DiscoverOIDC(ctx, name, issuer, c)
		if err != nil {
			return ps, err
		}
		ps = append(ps, p)
	}
	return ps, nil
}
