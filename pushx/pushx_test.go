package pushx

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type recorded struct {
	path, auth, ttl, urgency, topic, encoding string
	bodyLen                                   int
}

// pushService simula un servizio push: /gone/... risponde 410, /fail/... 500, il resto 201.
func pushService(t *testing.T) (*httptest.Server, *[]recorded, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	var got []recorded
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, recorded{r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("TTL"),
			r.Header.Get("Urgency"), r.Header.Get("Topic"), r.Header.Get("Content-Encoding"), len(b)})
		mu.Unlock()
		switch {
		case strings.HasPrefix(r.URL.Path, "/gone/"):
			w.WriteHeader(http.StatusGone)
		case strings.HasPrefix(r.URL.Path, "/fail/"):
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("boom"))
		default:
			w.WriteHeader(http.StatusCreated)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &got, &mu
}

func newSub(t *testing.T, endpoint string) Subscription {
	t.Helper()
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	_, _ = rand.Read(auth)
	return Subscription{Endpoint: endpoint, Keys: Keys{
		P256dh: base64.RawURLEncoding.EncodeToString(k.PublicKey().Bytes()),
		Auth:   base64.RawURLEncoding.EncodeToString(auth),
	}}
}

func newSender(t *testing.T, srv *httptest.Server, subject string) *Sender {
	t.Helper()
	pub, priv, err := GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{PublicKey: pub, PrivateKey: priv, Subject: subject, HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSend(t *testing.T) {
	srv, got, _ := pushService(t)
	s := newSender(t, srv, "mailto:admin@example.com")
	err := s.Send(context.Background(), newSub(t, srv.URL+"/ok/1"), Message{Title: "Ciao", Body: "b", URL: "/x"},
		SendOptions{Urgency: UrgencyHigh, Topic: "rata", TTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	r := (*got)[0]
	if !strings.HasPrefix(r.auth, "vapid t=") || !strings.Contains(r.auth, "k="+s.PublicKey()) {
		t.Errorf("Authorization = %q", r.auth)
	}
	if r.ttl != "3600" || r.urgency != "high" || r.topic != "rata" || r.encoding != "aes128gcm" || r.bodyLen == 0 {
		t.Errorf("richiesta = %+v", r)
	}
}

func TestSubjectNormalized(t *testing.T) {
	for in, want := range map[string]string{
		"mailto:admin@example.com": "admin@example.com",
		" admin@example.com ":      "admin@example.com",
		"https://example.com":      "https://example.com",
	} {
		if got := normalizeSubject(in); got != want {
			t.Errorf("normalizeSubject(%q) = %q, want %q", in, got, want)
		}
	}
	// Il JWT deve contenere un solo "mailto:".
	srv, got, _ := pushService(t)
	s := newSender(t, srv, "mailto:admin@example.com")
	if err := s.Send(context.Background(), newSub(t, srv.URL+"/ok/1"), Message{Title: "t"}); err != nil {
		t.Fatal(err)
	}
	tok := strings.TrimPrefix(strings.Split((*got)[0].auth, ",")[0], "vapid t=")
	claims, err := base64.RawURLEncoding.DecodeString(strings.Split(tok, ".")[1])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(claims), `"sub":"mailto:admin@example.com"`) {
		t.Errorf("claims = %s", claims)
	}
}

func TestSendErrors(t *testing.T) {
	srv, _, _ := pushService(t)
	s := newSender(t, srv, "admin@example.com")
	ctx := context.Background()
	if err := s.Send(ctx, newSub(t, srv.URL+"/gone/1"), Message{Title: "t"}); !errors.Is(err, ErrGone) {
		t.Errorf("410: %v", err)
	}
	if err := s.Send(ctx, newSub(t, srv.URL+"/fail/1"), Message{Title: "t"}); err == nil || !strings.Contains(err.Error(), "500 boom") || strings.Contains(err.Error(), "/fail/") {
		t.Errorf("500: %v", err)
	}
	if err := s.Send(ctx, Subscription{Endpoint: "http://x"}, Message{Title: "t"}); !errors.Is(err, ErrInvalidSubscription) {
		t.Errorf("non valida: %v", err)
	}
	if err := s.Send(ctx, newSub(t, srv.URL+"/ok/1"), Message{Title: "t", Body: strings.Repeat("x", MaxPayload)}); !errors.Is(err, ErrPayloadTooLarge) {
		t.Errorf("troppo grande: %v", err)
	}
	if err := s.Send(ctx, newSub(t, srv.URL+"/ok/1"), Message{}); err == nil {
		t.Error("senza titolo: atteso errore")
	}
}

type memStore struct {
	subs    map[string][]Subscription
	deleted []string
}

func (m *memStore) ListSubscriptions(_ context.Context, id string) ([]Subscription, error) {
	return m.subs[id], nil
}

func (m *memStore) DeleteSubscription(_ context.Context, ep string) error {
	m.deleted = append(m.deleted, ep)
	return nil
}

func TestNotify(t *testing.T) {
	srv, _, _ := pushService(t)
	s := newSender(t, srv, "admin@example.com")
	st := &memStore{subs: map[string][]Subscription{"u1": {
		newSub(t, srv.URL+"/ok/1"), newSub(t, srv.URL+"/gone/2"), newSub(t, srv.URL+"/fail/3"), newSub(t, srv.URL+"/ok/4"),
	}}}
	r, err := s.Notify(context.Background(), st, "u1", Message{Title: "t"})
	if r.Sent != 2 || len(r.Gone) != 1 || len(r.Errors) != 1 || err == nil {
		t.Fatalf("risultato = %+v, err = %v", r, err)
	}
	if len(st.deleted) != 1 || !strings.HasSuffix(st.deleted[0], "/gone/2") {
		t.Errorf("eliminate = %v", st.deleted)
	}
}

func TestDisabled(t *testing.T) {
	t.Setenv("VAPID_PUBLIC_KEY", "")
	t.Setenv("VAPID_PRIVATE_KEY", "")
	s, why := FromEnv()
	if s != nil || s.Enabled() || s.PublicKey() != "" || !strings.Contains(why, "disattivate") {
		t.Fatalf("FromEnv = %v, %q", s, why)
	}
	if err := s.Send(context.Background(), Subscription{}, Message{Title: "t"}); !errors.Is(err, ErrDisabled) {
		t.Errorf("Send: %v", err)
	}
	if r, err := s.Notify(context.Background(), &memStore{}, "u", Message{Title: "t"}); err != nil || r.Sent != 0 {
		t.Errorf("Notify: %+v %v", r, err)
	}
}

func TestFromEnv(t *testing.T) {
	pub, priv, _ := GenerateKeys()
	t.Setenv("VAPID_PUBLIC_KEY", pub)
	t.Setenv("VAPID_PRIVATE_KEY", priv)
	t.Setenv("VAPID_SUBJECT", "")
	if s, why := FromEnv(); s != nil || !strings.Contains(why, "subject") {
		t.Errorf("senza subject: %v %q", s, why)
	}
	t.Setenv("VAPID_SUBJECT", "mailto:admin@example.com")
	if s, why := FromEnv(); !s.Enabled() || s.PublicKey() != pub {
		t.Errorf("FromEnv: %q", why)
	}
}
