package analyticsx

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

const chromeUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36"

type collector struct {
	mu     sync.Mutex
	events []Event
	auth   []string
	status int
}

func (c *collector) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/ingest" || r.Method != http.MethodPost {
			t.Errorf("richiesta inattesa %s %s", r.Method, r.URL.Path)
		}
		var body struct {
			Events []Event `json:"events"`
		}
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &body); err != nil {
			t.Errorf("json: %v", err)
		}
		c.mu.Lock()
		c.events = append(c.events, body.Events...)
		c.auth = append(c.auth, r.Header.Get("Authorization"))
		st := c.status
		c.mu.Unlock()
		if st == 0 {
			st = http.StatusAccepted
		}
		w.WriteHeader(st)
	}
}

func (c *collector) got() []Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]Event(nil), c.events...)
}

func newTest(t *testing.T, o Options) (*Client, *collector) {
	t.Helper()
	col := &collector{}
	srv := httptest.NewServer(col.handler(t))
	t.Cleanup(srv.Close)
	o.Endpoint = srv.URL + "/"
	if o.Token == "" {
		o.Token = "sa_test"
	}
	if o.FlushInterval == 0 {
		o.FlushInterval = time.Hour // invii solo espliciti nei test
	}
	c := New(o)
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c, col
}

func page(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, "<html></html>")
}

func get(h http.Handler, target string, hdr map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, target, nil)
	r.Header.Set("User-Agent", chromeUA)
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestDisabledIsNoop(t *testing.T) {
	var c *Client
	if c.Enabled() {
		t.Fatal("nil deve essere disattivato")
	}
	if New(Options{Endpoint: "https://x"}) != nil || New(Options{Token: "t"}) != nil {
		t.Fatal("senza endpoint o token deve restituire nil")
	}
	h := c.Middleware(http.HandlerFunc(page))
	if w := get(h, "/", nil); w.Code != 200 {
		t.Fatalf("status %d", w.Code)
	}
	c.Track(httptest.NewRequest("GET", "/", nil), "x", nil)
	if err := c.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestMiddlewareFilters(t *testing.T) {
	c, col := newTest(t, Options{TrustProxy: true})
	mux := http.NewServeMux()
	mux.HandleFunc("/", page)
	mux.HandleFunc("/sniff", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "<!doctype html><html><body>ciao</body></html>")
	})
	mux.HandleFunc("/api/x", func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Content-Type", "text/html") })
	mux.HandleFunc("/json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "{}")
	})
	mux.HandleFunc("/missing", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	h := c.Middleware(mux)

	get(h, "/menu?id=7&utm_source=ig&token=segreto", map[string]string{
		"X-Forwarded-For":  "162.158.10.20", // la richiesta arriva da Cloudflare
		"CF-Connecting-IP": "203.0.113.9", "CF-IPCountry": "IT", "Referer": "https://google.com/",
	})
	get(h, "/sniff", nil)                                                           // Content-Type ricavato dal contenuto
	get(h, "/api/x", nil)                                                           // API
	get(h, "/json", nil)                                                            // non HTML
	get(h, "/missing", nil)                                                         // 404
	get(h, "/style.css", nil)                                                       // asset
	get(h, "/", map[string]string{"User-Agent": "Googlebot/2.1"})                   // bot
	get(h, "/", map[string]string{"Sec-Fetch-Dest": "empty"})                       // fetch/XHR
	get(h, "/", map[string]string{"Sec-Purpose": "prefetch"})                       // prefetch
	get(h, "/", map[string]string{"HX-Request": "true"})                            // frammento htmx
	get(h, "/boost", map[string]string{"HX-Request": "true", "HX-Boosted": "true"}) // navigazione htmx: sì

	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.Header.Set("User-Agent", chromeUA)
	h.ServeHTTP(httptest.NewRecorder(), r) // POST

	if err := c.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	ev := col.got()
	if len(ev) != 3 {
		t.Fatalf("attesi 3 eventi, ricevuti %d: %+v", len(ev), ev)
	}
	e := ev[0]
	if e.URL != "/menu?utm_source=ig" {
		t.Errorf("URL = %q: la query deve tenere solo le UTM", e.URL)
	}
	if e.IP != "203.0.113.9" || e.Country != "IT" || e.Referrer != "https://google.com/" || e.UA != chromeUA || e.Name != "" {
		t.Errorf("evento inatteso: %+v", e)
	}
	if ev[1].URL != "/sniff" || ev[2].URL != "/boost" {
		t.Errorf("URL inattesi: %q %q", ev[1].URL, ev[2].URL)
	}
	if col.auth[0] != "Bearer sa_test" {
		t.Errorf("Authorization = %q", col.auth[0])
	}
}

func TestTrustProxyOff(t *testing.T) {
	c, col := newTest(t, Options{})
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "198.51.100.1:5555"
	r.Header.Set("CF-Connecting-IP", "203.0.113.9")
	r.Header.Set("CF-IPCountry", "IT")
	c.Pageview(r)
	_ = c.Flush(context.Background())
	ev := col.got()
	if len(ev) != 1 || ev[0].IP != "198.51.100.1" || ev[0].Country != "" {
		t.Fatalf("senza TrustProxy gli header del proxy vanno ignorati: %+v", ev)
	}
}

func TestTrackAndBatching(t *testing.T) {
	c, col := newTest(t, Options{BatchSize: 3})
	r := httptest.NewRequest(http.MethodGet, "/register", nil)
	c.Track(r, "signup", map[string]any{"plan": "free"})
	c.Track(r, "", nil)         // ignorato
	c.Track(r, "pageview", nil) // riservato
	c.Track(r, "a", nil)
	c.Track(r, "b", nil) // terzo evento: invio automatico
	deadline := time.Now().Add(3 * time.Second)
	for len(col.got()) < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	ev := col.got()
	if len(ev) != 3 || ev[0].Name != "signup" || ev[0].Props["plan"] != "free" {
		t.Fatalf("eventi: %+v", ev)
	}
}

func TestCloseFlushesAndQueueOverflow(t *testing.T) {
	c, col := newTest(t, Options{QueueSize: 2, BatchSize: 500})
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	// Riempie la coda: la goroutine può averne già prelevati alcuni, ma
	// nessuna chiamata deve bloccarsi.
	for i := 0; i < 100; i++ {
		c.Pageview(r)
	}
	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	n := len(col.got())
	if n == 0 || n > 100 {
		t.Fatalf("eventi inviati alla chiusura: %d", n)
	}
	c.Pageview(r) // dopo Close: nessun panic
	if err := c.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestCollectorDownDoesNotBlock(t *testing.T) {
	c := New(Options{Endpoint: "http://127.0.0.1:1", Token: "x", FlushInterval: time.Hour,
		HTTPClient: &http.Client{Timeout: 200 * time.Millisecond}})
	defer c.Close(context.Background())
	h := c.Middleware(http.HandlerFunc(page))
	start := time.Now()
	for i := 0; i < 50; i++ {
		get(h, "/", nil)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("le richieste non devono aspettare il collettore (%s)", d)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Flush(ctx); err != nil {
		t.Fatal(err)
	}
}
