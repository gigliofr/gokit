// Package lockout blocca temporaneamente un account dopo troppi tentativi
// falliti. Si somma al rate limit per IP (mw.RateLimit e la regola Cloudflare):
// quello ferma chi prova tante password da un indirizzo, questo chi prova la
// stessa utenza da molti indirizzi.
//
//	locks := lockout.New(5, 15*time.Minute, 15*time.Minute)
//	if ok, wait := locks.Allowed(email); !ok { /* 429 con Retry-After: wait */ }
//	if !authx.CheckPassword(hash, pw) { locks.Fail(email); ... }
//	locks.Reset(email) // login riuscito
//
// Lo stato è in memoria: va bene per un'istanza sola (come su Coolify);
// con più repliche ogni replica conta per sé.
package lockout

import (
	"strings"
	"sync"
	"time"
)

// MaxBlock è il blocco massimo raggiungibile con i raddoppi.
const MaxBlock = 24 * time.Hour

// Limiter conta i fallimenti per chiave (di solito l'email).
type Limiter struct {
	max    int
	window time.Duration
	block  time.Duration
	mu     sync.Mutex
	m      map[string]*entry
	now    func() time.Time
}

type entry struct {
	fails        []time.Time
	blockedUntil time.Time
	lastBlock    time.Duration
}

// New blocca per block dopo max fallimenti in window; ogni blocco successivo
// raddoppia la durata (fino a MaxBlock) finché non arriva un login riuscito.
func New(max int, window, block time.Duration) *Limiter {
	if max < 1 {
		max = 1
	}
	return &Limiter{max: max, window: window, block: block, m: map[string]*entry{}, now: time.Now}
}

func norm(key string) string { return strings.ToLower(strings.TrimSpace(key)) }

// Allowed dice se si può tentare ora e, se no, quanto aspettare.
func (l *Limiter) Allowed(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.m[norm(key)]
	if !ok {
		return true, 0
	}
	if wait := e.blockedUntil.Sub(l.now()); wait > 0 {
		return false, wait
	}
	return true, 0
}

// Fail registra un tentativo fallito e dice se ora la chiave è bloccata.
func (l *Limiter) Fail(key string) (blocked bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if len(l.m) > 10000 {
		l.prune(now)
	}
	k := norm(key)
	e, ok := l.m[k]
	if !ok {
		e = &entry{}
		l.m[k] = e
	}
	cut := now.Add(-l.window)
	kept := e.fails[:0]
	for _, t := range e.fails {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	e.fails = append(kept, now)
	if len(e.fails) >= l.max {
		d := l.block
		if e.lastBlock > 0 {
			d = e.lastBlock * 2
		}
		if d > MaxBlock {
			d = MaxBlock
		}
		e.lastBlock = d
		e.blockedUntil = now.Add(d)
		e.fails = e.fails[:0]
		return true
	}
	return false
}

// Reset azzera la chiave dopo un login riuscito.
func (l *Limiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.m, norm(key))
}

// prune toglie le chiavi senza blocchi né fallimenti recenti.
func (l *Limiter) prune(now time.Time) {
	cut := now.Add(-l.window)
	for k, e := range l.m {
		recent := len(e.fails) > 0 && e.fails[len(e.fails)-1].After(cut)
		if !recent && now.After(e.blockedUntil.Add(MaxBlock)) {
			delete(l.m, k)
		}
	}
}
