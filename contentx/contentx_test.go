package contentx

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }

func pageServer(t *testing.T, calls *int32, down *atomic.Bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(calls, 1)
		if down.Load() {
			http.Error(w, "giù", http.StatusBadGateway)
			return
		}
		if r.Header.Get("Authorization") != "Bearer k" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/v1/spaces/app/entries/page/missing" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path != "/v1/spaces/app/entries/page/privacy" {
			t.Errorf("percorso inatteso %s", r.URL.Path)
		}
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		_ = json.NewEncoder(w).Encode(Entry{Space: "app", Kind: KindPage, Slug: "privacy", Locale: r.URL.Query().Get("locale"), Version: 1, Title: "Privacy", HTML: "<p>ok</p>"})
	}))
}

func TestCacheRevalidateAndStale(t *testing.T) {
	var calls int32
	var down atomic.Bool
	srv := pageServer(t, &calls, &down)
	defer srv.Close()
	clk := &clock{t: time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)}
	c := New(Options{BaseURL: srv.URL, Space: "app", Key: "k", TTL: time.Minute, Now: clk.now})
	ctx := context.Background()

	p, err := c.Page(ctx, "privacy", "it")
	if err != nil || p.Title != "Privacy" || p.Locale != "it" {
		t.Fatalf("prima lettura: %+v %v", p, err)
	}
	if _, err := c.Page(ctx, "privacy", "it"); err != nil || calls != 1 {
		t.Fatalf("entro il TTL non deve chiamare: calls=%d err=%v", calls, err)
	}
	clk.add(2 * time.Minute)
	if p, err := c.Page(ctx, "privacy", "it"); err != nil || p.Title != "Privacy" || calls != 2 {
		t.Fatalf("rivalidazione 304: calls=%d err=%v", calls, err)
	}
	down.Store(true)
	clk.add(2 * time.Minute)
	if p, err := c.Page(ctx, "privacy", "it"); err != nil || p.Title != "Privacy" {
		t.Fatalf("con content-hub giù serve la copia vecchia: %v", err)
	}
	if _, err := c.Page(ctx, "privacy", "it"); calls != 3 || err != nil {
		t.Fatalf("dopo un errore aspetta un TTL prima di riprovare: calls=%d", calls)
	}
}

func TestNotFound(t *testing.T) {
	var calls int32
	var down atomic.Bool
	srv := pageServer(t, &calls, &down)
	defer srv.Close()
	c := New(Options{BaseURL: srv.URL, Space: "app", Key: "k"})
	if _, err := c.Page(context.Background(), "missing", "it"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("atteso ErrNotFound, ottenuto %v", err)
	}
}

const snap = `{"space":"app","defaultLocale":"it","entries":[
 {"space":"app","kind":"page","slug":"privacy","locale":"en","title":"Privacy EN"},
 {"space":"app","kind":"page","slug":"privacy","locale":"it","title":"Privacy IT"},
 {"space":"app","kind":"snippet","slug":"manut","locale":"it","title":"Manutenzione","startsAt":"2026-11-01T00:00:00Z","endsAt":"2026-12-01T00:00:00Z"},
 {"space":"app","kind":"snippet","slug":"old","locale":"it","title":"Vecchio","endsAt":"2026-01-01T00:00:00Z"},
 {"space":"app","kind":"email","slug":"welcome","locale":"it","subject":"Ciao {{.Nome}}","text":"Vai su {{.Link}}","html":"<p><a href=\"{{.Link}}\">Entra</a> {{.Nome}}</p>"}
]}`

func TestFallbackWhenDown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "giù", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	clk := &clock{t: time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)}
	c := New(Options{BaseURL: srv.URL, Space: "app", Fallback: []byte(snap), Now: clk.now})
	ctx := context.Background()

	if p, err := c.Page(ctx, "privacy", "it"); err != nil || p.Title != "Privacy IT" {
		t.Fatalf("riserva IT: %+v %v", p, err)
	}
	if p, err := c.Page(ctx, "privacy", "de"); err != nil || p.Title != "Privacy IT" {
		t.Fatalf("lingua mancante → lingua predefinita: %+v %v", p, err)
	}
	s, err := c.Snippets(ctx, "it")
	if err != nil || len(s) != 1 || s[0].Slug != "manut" {
		t.Fatalf("banner attivi: %+v %v", s, err)
	}
}

func TestOfflineOnlyFallback(t *testing.T) {
	c := New(Options{Space: "app", Fallback: []byte(snap)})
	if _, err := c.Page(context.Background(), "nope", "it"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("atteso ErrNotFound, ottenuto %v", err)
	}
}

func TestEmailRender(t *testing.T) {
	c := New(Options{Space: "app", Fallback: []byte(snap)})
	e, err := c.Email(context.Background(), "welcome", "it")
	if err != nil {
		t.Fatal(err)
	}
	out, err := e.Render(map[string]string{"Nome": "<Ada>", "Link": "https://x.it/a?b=1"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Subject != "Ciao <Ada>" || out.Text != "Vai su https://x.it/a?b=1" {
		t.Fatalf("testo: %+v", out)
	}
	if !strings.Contains(out.HTML, "&lt;Ada&gt;") || !strings.Contains(out.HTML, `href="https://x.it/a?b=1"`) {
		t.Fatalf("html non sicuro o sbagliato: %s", out.HTML)
	}
	if _, err := e.Render(map[string]string{"Nome": "x"}); err == nil {
		t.Fatal("una variabile mancante deve dare errore")
	}
}
