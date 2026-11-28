package onetime

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestIssueRedeem(t *testing.T) {
	ctx := context.Background()
	store := NewMemory()
	tk := New(store, 30*time.Minute)
	now := time.Unix(1_700_000_000, 0)
	tk.now = func() time.Time { return now }

	tok, err := tk.Issue(ctx, ResetPassword, "user-1")
	if err != nil || len(tok) != 43 {
		t.Fatalf("Issue: %q %v", tok, err)
	}
	for _, r := range store.recs {
		if r.Hash == tok || strings.Contains(r.Hash, tok) {
			t.Fatal("il token in chiaro non deve essere salvato")
		}
	}
	// Scopo sbagliato: non consuma il token.
	if _, err := tk.Redeem(ctx, VerifyEmail, tok); !errors.Is(err, ErrInvalid) {
		t.Fatalf("scopo diverso: %v", err)
	}
	sub, err := tk.Redeem(ctx, ResetPassword, tok)
	if err != nil || sub != "user-1" {
		t.Fatalf("Redeem: %q %v", sub, err)
	}
	if _, err := tk.Redeem(ctx, ResetPassword, tok); !errors.Is(err, ErrInvalid) {
		t.Fatalf("secondo uso: %v", err)
	}

	tok2, _ := tk.Issue(ctx, VerifyEmail, "user-2")
	now = now.Add(31 * time.Minute)
	if _, err := tk.Redeem(ctx, VerifyEmail, tok2); !errors.Is(err, ErrExpired) {
		t.Fatalf("scaduto: %v", err)
	}
	for _, bad := range []string{"", "corto", strings.Repeat("a", 200)} {
		if _, err := tk.Redeem(ctx, VerifyEmail, bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("token %q: %v", bad, err)
		}
	}
}

func TestConcurrentRedeemOnce(t *testing.T) {
	ctx := context.Background()
	tk := New(NewMemory(), time.Hour)
	tok, _ := tk.Issue(ctx, MagicLink, "u")
	var ok int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := tk.Redeem(ctx, MagicLink, tok); err == nil {
				atomic.AddInt32(&ok, 1)
			}
		}()
	}
	wg.Wait()
	if ok != 1 {
		t.Fatalf("il link deve valere una sola volta, riuscito %d volte", ok)
	}
}

type failingStore struct{}

func (failingStore) Save(context.Context, Record) error { return errors.New("db giù") }
func (failingStore) Take(context.Context, string, string) (Record, error) {
	return Record{}, errors.New("db giù")
}

func TestStoreErrors(t *testing.T) {
	tk := New(failingStore{}, time.Hour)
	if _, err := tk.Issue(context.Background(), Invite, "u"); err == nil {
		t.Fatal("errore di Save ignorato")
	}
	if _, err := tk.Redeem(context.Background(), Invite, strings.Repeat("a", 43)); err == nil || errors.Is(err, ErrInvalid) {
		t.Fatalf("errore del database da propagare: %v", err)
	}
}
