package mailx

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

type stubSender struct {
	name  string
	mu    sync.Mutex
	calls int
	err   error
}

func (s *stubSender) Send(to, _, _, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return fmt.Errorf("%s: %w (%s)", s.name, s.err, to)
	}
	return nil
}

func TestFailoverOrderAndCooldown(t *testing.T) {
	a, b := &stubSender{name: "a"}, &stubSender{name: "b"}
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	var reported []string
	f := NewFailover(a, nil, Noop{}, b)
	f.now = func() time.Time { return now }
	f.OnError = func(p string, err error) { reported = append(reported, p) }
	if len(f.Senders) != 2 {
		t.Fatalf("nil e Noop vanno ignorati: %d", len(f.Senders))
	}

	if err := f.Send("x@y.it", "s", "t", ""); err != nil || a.calls != 1 || b.calls != 0 {
		t.Fatalf("primario: %v a=%d b=%d", err, a.calls, b.calls)
	}
	a.err = errors.New("HTTP 429: daily quota exceeded")
	if err := f.Send("x@y.it", "s", "t", ""); err != nil || a.calls != 2 || b.calls != 1 || len(reported) != 1 {
		t.Fatalf("riserva: %v a=%d b=%d %v", err, a.calls, b.calls, reported)
	}
	// In attesa: si va subito sulla riserva.
	now = now.Add(time.Minute)
	if err := f.Send("x@y.it", "s", "t", ""); err != nil || a.calls != 2 || b.calls != 2 {
		t.Fatalf("attesa: %v a=%d b=%d", err, a.calls, b.calls)
	}
	// Finita l'attesa si riprova il primario, che ora funziona.
	now = now.Add(DefaultCooldown)
	a.err = nil
	if err := f.Send("x@y.it", "s", "t", ""); err != nil || a.calls != 3 || b.calls != 2 {
		t.Fatalf("ritorno al primario: %v a=%d b=%d", err, a.calls, b.calls)
	}
}

func TestFailoverAllFailAndWaitingStillTried(t *testing.T) {
	a, b := &stubSender{name: "a", err: errors.New("giù")}, &stubSender{name: "b", err: errors.New("anche")}
	f := NewFailover(a, b)
	err := f.Send("x@y.it", "s", "t", "")
	if err == nil || !strings.Contains(err.Error(), "tutti i provider") || !strings.Contains(err.Error(), "giù") || !strings.Contains(err.Error(), "anche") {
		t.Fatalf("errore: %v", err)
	}
	// Entrambi in attesa: si provano comunque, nell'ordine dichiarato.
	b.err = nil
	if err := f.Send("x@y.it", "s", "t", ""); err != nil || a.calls != 2 || b.calls != 2 {
		t.Fatalf("in attesa ma unici: %v a=%d b=%d", err, a.calls, b.calls)
	}
}

func TestFailoverPermanentErrors(t *testing.T) {
	for _, e := range []error{ErrNoRecipient, ErrEmptyBody, ErrInvalidAddress} {
		a, b := &stubSender{name: "a", err: e}, &stubSender{name: "b"}
		f := NewFailover(a, b)
		if err := f.Send("x@y.it", "s", "t", ""); !errors.Is(err, e) || b.calls != 0 {
			t.Errorf("%v: err=%v b=%d", e, err, b.calls)
		}
	}
	// Con i provider veri: destinatario non valido per SMTP, nessun passaggio oltre.
	f := NewFailover(NewSMTP("127.0.0.1", 1, "", "", Options{From: "a@b.it"}), &stubSender{name: "b"})
	if err := f.Send("non valido", "s", "t", ""); !errors.Is(err, ErrInvalidAddress) {
		t.Fatalf("smtp destinatario non valido: %v", err)
	}
	if err := NewFailover().Send("x@y.it", "s", "t", ""); err == nil {
		t.Fatal("failover vuoto")
	}
}

func TestFailoverNoCooldown(t *testing.T) {
	a, b := &stubSender{name: "a", err: errors.New("giù")}, &stubSender{name: "b"}
	f := NewFailover(a, b)
	f.Cooldown = -1
	for range 3 {
		if err := f.Send("x@y.it", "s", "t", ""); err != nil {
			t.Fatal(err)
		}
	}
	if a.calls != 3 || b.calls != 3 {
		t.Fatalf("senza attesa il primario va sempre provato: a=%d b=%d", a.calls, b.calls)
	}
}
