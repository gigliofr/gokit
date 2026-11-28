// Package session gestisce la sessione nel browser con cookie sicuri invece
// che con token in localStorage, dove qualunque script nella pagina potrebbe leggerli.
//
// Contiene tre strumenti indipendenti:
//   - Signer: cookie firmati con HMAC-SHA256 e scadenza (per app con pagine
//     generate dal server, come heroquest-studio, e per lo stato OAuth);
//   - RefreshCookie: il refresh token JWT in un cookie HttpOnly, per le SPA che
//     tengono l'access token solo in memoria;
//   - CSRF: protezione delle richieste che modificano dati (controllo
//     dell'origine più token "double submit").
package session

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// MinSecretLength è la lunghezza minima del segreto di firma.
const MinSecretLength = 32

// ErrShortSecret indica un segreto troppo corto.
var ErrShortSecret = errors.New("session: il segreto deve avere almeno 32 caratteri")

// Signer firma valori con scadenza e li scrive in cookie HttpOnly.
// Il valore è leggibile da chi ha il cookie (è firmato, non cifrato):
// non metterci segreti, solo identificativi.
type Signer struct {
	key []byte
	// Secure imposta il flag Secure (in produzione deve essere true).
	Secure bool
	// SameSite dei cookie scritti; predefinito Lax, che permette il ritorno
	// dai login OAuth. Usa Strict per i cookie che non servono nei redirect.
	SameSite http.SameSite
	// Path dei cookie; predefinito "/".
	Path string
	now  func() time.Time
}

// NewSigner crea un Signer; secret deve avere almeno MinSecretLength caratteri.
func NewSigner(secret string, secure bool) (*Signer, error) {
	if len(secret) < MinSecretLength {
		return nil, ErrShortSecret
	}
	return &Signer{key: []byte(secret), Secure: secure, SameSite: http.SameSiteLaxMode, Path: "/", now: time.Now}, nil
}

// Sign restituisce "valore.scadenza.firma"; name lega la firma al nome del
// cookie, così un valore firmato per un cookie non vale per un altro.
func (s *Signer) Sign(name, value string, exp time.Time) string {
	v := base64.RawURLEncoding.EncodeToString([]byte(value))
	e := strconv.FormatInt(exp.Unix(), 10)
	return v + "." + e + "." + s.mac(name, v, e)
}

// Verify controlla firma e scadenza e restituisce il valore originale.
func (s *Signer) Verify(name, signed string) (string, bool) {
	parts := strings.Split(signed, ".")
	if len(parts) != 3 {
		return "", false
	}
	v, e, sig := parts[0], parts[1], parts[2]
	if !hmac.Equal([]byte(sig), []byte(s.mac(name, v, e))) {
		return "", false
	}
	exp, err := strconv.ParseInt(e, 10, 64)
	if err != nil || s.now().Unix() >= exp {
		return "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(v)
	if err != nil {
		return "", false
	}
	return string(raw), true
}

func (s *Signer) mac(name, v, e string) string {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(name))
	m.Write([]byte{0})
	m.Write([]byte(v))
	m.Write([]byte{'.'})
	m.Write([]byte(e))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// Set scrive un cookie persistente che scade dopo ttl.
func (s *Signer) Set(w http.ResponseWriter, name, value string, ttl time.Duration) {
	exp := s.now().Add(ttl)
	http.SetCookie(w, s.cookie(name, s.Sign(name, value, exp), int(ttl/time.Second)))
}

// SetSession scrive un cookie di sessione: il browser lo cancella alla
// chiusura e la firma comunque scade dopo ttl.
func (s *Signer) SetSession(w http.ResponseWriter, name, value string, ttl time.Duration) {
	http.SetCookie(w, s.cookie(name, s.Sign(name, value, s.now().Add(ttl)), 0))
}

// Get legge e verifica il cookie name.
func (s *Signer) Get(r *http.Request, name string) (string, bool) {
	c, err := r.Cookie(name)
	if err != nil {
		return "", false
	}
	return s.Verify(name, c.Value)
}

// Clear cancella il cookie name.
func (s *Signer) Clear(w http.ResponseWriter, name string) {
	http.SetCookie(w, s.cookie(name, "", -1))
}

func (s *Signer) cookie(name, value string, maxAge int) *http.Cookie {
	path := s.Path
	if path == "" {
		path = "/"
	}
	ss := s.SameSite
	if ss == 0 {
		ss = http.SameSiteLaxMode
	}
	return &http.Cookie{Name: name, Value: value, Path: path, MaxAge: maxAge, HttpOnly: true, Secure: s.Secure, SameSite: ss}
}
