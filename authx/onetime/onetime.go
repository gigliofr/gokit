// Package onetime gestisce i link monouso inviati via email: verifica
// dell'indirizzo, reset della password, inviti, login senza password.
//
// Nel database si salva solo l'hash SHA-256 del token: chi legge il database
// (o un backup) non può usare i link ancora validi. Ogni token vale una volta
// sola, per un solo scopo, e scade.
//
//	tokens := onetime.New(store, 30*time.Minute)
//	tok, _ := tokens.Issue(ctx, onetime.ResetPassword, user.ID)
//	mailer.Send(user.Email, "Reimposta la password", "", "<a href='https://app/reset?t="+tok+"'>...</a>")
//	// alla conferma:
//	userID, err := tokens.Redeem(ctx, onetime.ResetPassword, r.FormValue("t"))
package onetime

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"sync"
	"time"
)

// Scopi predefiniti; se ne possono usare altri.
const (
	VerifyEmail   = "verify-email"
	ResetPassword = "reset-password"
	Invite        = "invite"
	MagicLink     = "magic-link"
)

var (
	// ErrInvalid indica un token sconosciuto, già usato o di un altro scopo.
	ErrInvalid = errors.New("onetime: link non valido o già usato")
	// ErrExpired indica un token scaduto.
	ErrExpired = errors.New("onetime: link scaduto")
	// ErrNotFound va restituito da Store.Take quando il record non c'è.
	ErrNotFound = errors.New("onetime: record non trovato")
)

// Record è ciò che si salva: mai il token in chiaro.
type Record struct {
	Purpose   string    `bson:"purpose" json:"purpose"`
	Hash      string    `bson:"hash" json:"hash"`
	Subject   string    `bson:"subject" json:"subject"`
	ExpiresAt time.Time `bson:"expires_at" json:"expires_at"`
}

// Store conserva i record. Take deve leggere e cancellare in un solo passo
// (con Mongo: FindOneAndDelete su {purpose, hash}), così un link non può essere
// usato due volte nemmeno con due clic contemporanei.
type Store interface {
	Save(ctx context.Context, rec Record) error
	Take(ctx context.Context, purpose, hash string) (Record, error)
}

// Tokens emette e riscatta i token.
type Tokens struct {
	store Store
	ttl   time.Duration
	now   func() time.Time
}

// New crea il gestore; ttl è la validità dei link.
func New(store Store, ttl time.Duration) *Tokens {
	return &Tokens{store: store, ttl: ttl, now: time.Now}
}

// Issue crea un token per subject (di solito l'ID utente) e lo salva hashato.
func (t *Tokens) Issue(ctx context.Context, purpose, subject string) (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	tok := base64.RawURLEncoding.EncodeToString(b[:])
	err := t.store.Save(ctx, Record{Purpose: purpose, Hash: Hash(tok), Subject: subject, ExpiresAt: t.now().Add(t.ttl)})
	if err != nil {
		return "", err
	}
	return tok, nil
}

// Redeem consuma il token e restituisce il subject.
func (t *Tokens) Redeem(ctx context.Context, purpose, token string) (string, error) {
	if len(token) < 20 || len(token) > 128 {
		return "", ErrInvalid
	}
	rec, err := t.store.Take(ctx, purpose, Hash(token))
	if errors.Is(err, ErrNotFound) {
		return "", ErrInvalid
	}
	if err != nil {
		return "", err
	}
	if rec.Purpose != purpose {
		return "", ErrInvalid
	}
	if !t.now().Before(rec.ExpiresAt) {
		return "", ErrExpired
	}
	return rec.Subject, nil
}

// Hash è l'hash salvato al posto del token.
func Hash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Memory è uno Store in memoria, per test e sviluppo locale.
type Memory struct {
	mu   sync.Mutex
	recs map[string]Record
}

// NewMemory crea uno Store in memoria.
func NewMemory() *Memory { return &Memory{recs: map[string]Record{}} }

// Save implementa Store.
func (m *Memory) Save(_ context.Context, rec Record) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.recs[rec.Purpose+"|"+rec.Hash] = rec
	return nil
}

// Take implementa Store.
func (m *Memory) Take(_ context.Context, purpose, hash string) (Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := purpose + "|" + hash
	rec, ok := m.recs[k]
	if !ok {
		return Record{}, ErrNotFound
	}
	delete(m.recs, k)
	return rec, nil
}
