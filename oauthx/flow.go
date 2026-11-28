package oauthx

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gigliofr/gokit/authx/session"
)

// Flow gestisce l'andata e il ritorno dal provider: genera state e verifier
// PKCE, li conserva in un cookie firmato di breve durata e li controlla al ritorno.
type Flow struct {
	signer    *session.Signer
	providers map[string]Provider
	// TTL del cookie con state e verifier; predefinito 10 minuti.
	TTL time.Duration
}

// NewFlow crea il flusso con i provider dati.
func NewFlow(signer *session.Signer, ps ...Provider) *Flow {
	m := make(map[string]Provider, len(ps))
	for _, p := range ps {
		m[p.Name()] = p
	}
	return &Flow{signer: signer, providers: m, TTL: 10 * time.Minute}
}

// Provider restituisce il provider con quel nome.
func (f *Flow) Provider(name string) (Provider, bool) {
	p, ok := f.providers[name]
	return p, ok
}

// Names elenca i provider configurati, in ordine alfabetico (per i pulsanti di login).
func (f *Flow) Names() []string {
	out := make([]string, 0, len(f.providers))
	for n := range f.providers {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func cookieName(provider string) string { return "oauth_" + provider }

// Start manda l'utente al provider.
func (f *Flow) Start(w http.ResponseWriter, r *http.Request, provider string) error {
	p, ok := f.providers[provider]
	if !ok {
		return ErrUnknownProvider
	}
	state, verifier := randomString(24), randomString(48)
	f.signer.SetSession(w, cookieName(provider), state+"|"+verifier, f.TTL)
	http.Redirect(w, r, p.AuthURL(state, S256(verifier)), http.StatusFound)
	return nil
}

// Finish gestisce il callback: controlla lo state, scambia il codice e
// restituisce l'identità. Il cookie temporaneo viene sempre cancellato.
func (f *Flow) Finish(w http.ResponseWriter, r *http.Request, provider string) (*User, error) {
	p, ok := f.providers[provider]
	if !ok {
		return nil, ErrUnknownProvider
	}
	saved, ok := f.signer.Get(r, cookieName(provider))
	f.signer.Clear(w, cookieName(provider))
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		return nil, fmt.Errorf("%w: %s", ErrDenied, e)
	}
	state, verifier, found := strings.Cut(saved, "|")
	got := q.Get("state")
	if !ok || !found || got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(state)) != 1 {
		return nil, ErrState
	}
	code := q.Get("code")
	if code == "" {
		return nil, fmt.Errorf("%w: codice mancante", ErrDenied)
	}
	t, err := p.Exchange(r.Context(), code, verifier)
	if err != nil {
		return nil, err
	}
	return p.User(r.Context(), t)
}

func randomString(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
