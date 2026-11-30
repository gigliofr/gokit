// Package analyticsx invia visite ed eventi a site-analytics
// (https://github.com/gigliofr/site-analytics), il collettore centralizzato su
// Cloudflare Workers + D1.
//
// Le visite si registrano lato server, quindi non serve JavaScript nel browser
// e gli adblocker non le bloccano. Non usa cookie: IP e User-Agent arrivano al
// collettore solo per calcolare un hash con salt giornaliero e non vengono salvati.
//
// Gli eventi vanno in una coda in memoria e partono a blocchi in background:
// le richieste HTTP non aspettano mai il collettore, e se è irraggiungibile gli
// eventi vengono scartati.
//
//	a := analyticsx.FromEnv(logger)           // ANALYTICS_ENDPOINT, ANALYTICS_SITE, ANALYTICS_TOKEN
//	defer a.Close(context.Background())
//	r.Use(a.Middleware)                       // visite alle pagine HTML
//	a.Track(r, "signup", map[string]any{"plan": "free"})
//
// Se endpoint o token mancano, il client è disattivato e ogni metodo è un no-op,
// come anche su un *Client nil.
package analyticsx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gigliofr/gokit/envx"
	"github.com/gigliofr/gokit/httpx"
)

// Options configura il client.
type Options struct {
	// Endpoint è l'origine del collettore, es. "https://edge.geniuscrafters.it".
	Endpoint string
	// Site è l'ID del sito (solo per i log: il collettore lo ricava dal token).
	Site string
	// Token è il token del sito, generato dalla dashboard.
	Token string
	// TrustProxy usa CF-Connecting-IP / X-Forwarded-For e CF-IPCountry.
	// Da abilitare solo se l'app è raggiungibile esclusivamente via Cloudflare.
	TrustProxy bool
	// FlushInterval è l'intervallo massimo tra due invii (default 5s).
	FlushInterval time.Duration
	// BatchSize è il numero di eventi che forza un invio (default 50, max 500).
	BatchSize int
	// QueueSize è la capacità della coda; oltre, gli eventi sono scartati (default 2000).
	QueueSize int
	// HTTPClient per l'invio (default: timeout 10s).
	HTTPClient *http.Client
	// Logger per gli errori di invio (default slog.Default()).
	Logger *slog.Logger
	// Skip esclude altre richieste dal middleware, oltre ai filtri predefiniti.
	Skip func(*http.Request) bool
}

// Event è il formato atteso da POST /api/ingest.
type Event struct {
	Name     string         `json:"name,omitempty"`
	URL      string         `json:"url"`
	Referrer string         `json:"referrer,omitempty"`
	Props    map[string]any `json:"props,omitempty"`
	IP       string         `json:"ip,omitempty"`
	UA       string         `json:"ua,omitempty"`
	Country  string         `json:"country,omitempty"`
	TS       int64          `json:"ts"`
}

// Client invia gli eventi in background. È sicuro per l'uso concorrente.
type Client struct {
	opts    Options
	queue   chan Event
	flushCh chan chan struct{}
	stop    chan struct{}
	done    chan struct{}
	once    sync.Once
	ingest  string

	mu      sync.Mutex
	lastErr time.Time
	dropped int
}

// New crea il client e avvia la goroutine di invio. Restituisce nil (no-op) se
// Endpoint o Token sono vuoti.
func New(o Options) *Client {
	o.Endpoint = strings.TrimRight(strings.TrimSpace(o.Endpoint), "/")
	o.Token = strings.TrimSpace(o.Token)
	if o.Endpoint == "" || o.Token == "" {
		return nil
	}
	if o.FlushInterval <= 0 {
		o.FlushInterval = 5 * time.Second
	}
	if o.BatchSize <= 0 {
		o.BatchSize = 50
	}
	if o.BatchSize > 500 {
		o.BatchSize = 500
	}
	if o.QueueSize <= 0 {
		o.QueueSize = 2000
	}
	if o.HTTPClient == nil {
		o.HTTPClient = &http.Client{Timeout: 10 * time.Second}
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	c := &Client{
		opts:    o,
		queue:   make(chan Event, o.QueueSize),
		flushCh: make(chan chan struct{}),
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
		ingest:  o.Endpoint + "/api/ingest",
	}
	go c.loop()
	return c
}

// FromEnv legge ANALYTICS_ENDPOINT, ANALYTICS_SITE, ANALYTICS_TOKEN e
// ANALYTICS_TRUST_PROXY (default true: le app sono dietro Cloudflare Tunnel).
// logger può essere nil.
func FromEnv(logger *slog.Logger) *Client {
	c := New(Options{
		Endpoint:   envx.String("ANALYTICS_ENDPOINT", ""),
		Site:       envx.String("ANALYTICS_SITE", ""),
		Token:      envx.String("ANALYTICS_TOKEN", ""),
		TrustProxy: envx.Bool("ANALYTICS_TRUST_PROXY", true),
		Logger:     logger,
	})
	if c == nil && logger != nil {
		logger.Info("analytics disattivate: ANALYTICS_ENDPOINT o ANALYTICS_TOKEN mancanti")
	}
	return c
}

// Enabled indica se il client invia davvero gli eventi.
func (c *Client) Enabled() bool { return c != nil }

// Pageview registra la visita alla pagina della richiesta.
func (c *Client) Pageview(r *http.Request) {
	if c == nil || r == nil {
		return
	}
	c.enqueue(c.eventFrom(r, "", nil))
}

// Track registra un evento personalizzato (es. "signup", "checkout") legato
// al visitatore della richiesta. Nomi: lettere, cifre, spazi e _ . : - (max 64).
// Proprietà: al massimo 10 valori scalari (stringhe, numeri, booleani).
func (c *Client) Track(r *http.Request, name string, props map[string]any) {
	if c == nil || r == nil || strings.TrimSpace(name) == "" || name == "pageview" {
		return
	}
	c.enqueue(c.eventFrom(r, name, props))
}

func (c *Client) eventFrom(r *http.Request, name string, props map[string]any) Event {
	e := Event{
		Name:     name,
		URL:      pageURL(r),
		Referrer: r.Referer(),
		Props:    props,
		IP:       httpx.ClientIP(r, c.opts.TrustProxy),
		UA:       r.UserAgent(),
		TS:       time.Now().UnixMilli(),
	}
	if c.opts.TrustProxy {
		e.Country = r.Header.Get("CF-IPCountry")
	}
	return e
}

// pageURL ricostruisce l'URL pubblico tenendo dalla query solo i parametri
// di campagna: niente token, email o altri dati nei parametri.
func pageURL(r *http.Request) string {
	path := r.URL.EscapedPath()
	if path == "" {
		path = "/"
	}
	if r.URL.RawQuery == "" {
		return path
	}
	keep := url.Values{}
	for k, v := range r.URL.Query() {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "utm_") || lk == "ref" || lk == "source" {
			keep[k] = v
		}
	}
	if len(keep) == 0 {
		return path
	}
	return path + "?" + keep.Encode()
}

func (c *Client) enqueue(e Event) {
	select {
	case c.queue <- e:
	default:
		c.mu.Lock()
		c.dropped++
		c.mu.Unlock()
	}
}

// Flush invia subito gli eventi in coda e aspetta l'esito (o ctx).
func (c *Client) Flush(ctx context.Context) error {
	if c == nil {
		return nil
	}
	ack := make(chan struct{})
	select {
	case c.flushCh <- ack:
	case <-c.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-ack:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close invia gli eventi rimasti e ferma la goroutine. Da chiamare allo shutdown.
func (c *Client) Close(ctx context.Context) error {
	if c == nil {
		return nil
	}
	c.once.Do(func() { close(c.stop) })
	select {
	case <-c.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Client) loop() {
	defer close(c.done)
	t := time.NewTicker(c.opts.FlushInterval)
	defer t.Stop()
	batch := make([]Event, 0, c.opts.BatchSize)
	send := func() {
		if len(batch) == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		err := c.send(ctx, batch)
		cancel()
		if err != nil {
			c.logErr(err, len(batch))
		}
		batch = batch[:0]
	}
	drain := func() {
		for {
			select {
			case e := <-c.queue:
				batch = append(batch, e)
				if len(batch) >= c.opts.BatchSize {
					send()
				}
			default:
				return
			}
		}
	}
	for {
		select {
		case e := <-c.queue:
			batch = append(batch, e)
			if len(batch) >= c.opts.BatchSize {
				send()
			}
		case <-t.C:
			send()
		case ack := <-c.flushCh:
			drain()
			send()
			close(ack)
		case <-c.stop:
			drain()
			send()
			return
		}
	}
}

func (c *Client) send(ctx context.Context, events []Event) error {
	body, err := json.Marshal(struct {
		Events []Event `json:"events"`
	}{events})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.ingest, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.opts.Token)
	req.Header.Set("User-Agent", "gokit-analyticsx/1")
	res, err := c.opts.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
	if res.StatusCode == http.StatusUnauthorized {
		return errors.New("token rifiutato dal collettore (401): controlla ANALYTICS_TOKEN")
	}
	if res.StatusCode >= 300 {
		return fmt.Errorf("collettore: HTTP %d", res.StatusCode)
	}
	return nil
}

// logErr limita i log a uno al minuto, per non inondarli se il collettore è giù.
func (c *Client) logErr(err error, n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.lastErr) < time.Minute {
		c.dropped += n
		return
	}
	c.opts.Logger.Warn("analytics: invio fallito, eventi scartati",
		"err", err, "site", c.opts.Site, "events", n, "dropped_since_last_log", c.dropped)
	c.lastErr = time.Now()
	c.dropped = 0
}

// ------------------------------------------------------------------ middleware

var botRE = regexp.MustCompile(`(?i)bot|crawl|spider|slurp|curl|wget|python|go-http|okhttp|headless|lighthouse|monitor|uptime|kuma|preview|facebookexternalhit|whatsapp|telegram`)

var skipPrefixes = []string{
	"/api/", "/static/", "/assets/", "/_next/", "/public/", "/uploads/", "/media/",
	"/health", "/healthz", "/ready", "/metrics", "/favicon", "/robots.txt", "/sitemap",
	"/.well-known/", "/admin/api/", "/ws",
}

// shouldTrack applica i filtri prima di eseguire l'handler.
func (c *Client) shouldTrack(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	p := strings.ToLower(r.URL.Path)
	for _, s := range skipPrefixes {
		if strings.HasPrefix(p, s) {
			return false
		}
	}
	// file con estensione diversa da .html (immagini, css, js, pdf...)
	if i := strings.LastIndexByte(p, '.'); i > strings.LastIndexByte(p, '/') && !strings.HasSuffix(p, ".html") {
		return false
	}
	h := r.Header
	// solo navigazioni vere: niente fetch/XHR, iframe, prefetch e frammenti htmx
	if d := h.Get("Sec-Fetch-Dest"); d != "" && d != "document" {
		return false
	}
	if h.Get("Sec-Purpose") != "" || strings.EqualFold(h.Get("Purpose"), "prefetch") || strings.EqualFold(h.Get("X-Moz"), "prefetch") {
		return false
	}
	if h.Get("HX-Request") != "" && h.Get("HX-Boosted") == "" {
		return false
	}
	if ua := r.UserAgent(); ua == "" || botRE.MatchString(ua) {
		return false
	}
	if c.opts.Skip != nil && c.opts.Skip(r) {
		return false
	}
	return true
}

// Middleware registra una visita per ogni GET che risponde 200 con una pagina
// HTML. Esclude API, asset statici, health check, bot, prefetch e richieste
// htmx/fetch.
func (c *Client) Middleware(next http.Handler) http.Handler {
	if c == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !c.shouldTrack(r) {
			next.ServeHTTP(w, r)
			return
		}
		rec := &recorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if rec.status == 0 {
			rec.capture(http.StatusOK, nil)
		}
		if rec.status == http.StatusOK && strings.HasPrefix(strings.ToLower(rec.ctype), "text/html") {
			c.Pageview(r)
		}
	})
}

// recorder registra status e Content-Type della risposta.
type recorder struct {
	http.ResponseWriter
	status int
	ctype  string
}

func (r *recorder) capture(code int, body []byte) {
	if r.status != 0 {
		return
	}
	r.status = code
	r.ctype = r.Header().Get("Content-Type")
	if r.ctype == "" && body != nil {
		r.ctype = http.DetectContentType(body) // come fa net/http se l'handler non lo imposta
	}
}

func (r *recorder) WriteHeader(code int) {
	r.capture(code, nil)
	r.ResponseWriter.WriteHeader(code)
}

func (r *recorder) Write(b []byte) (int, error) {
	r.capture(http.StatusOK, b)
	return r.ResponseWriter.Write(b)
}

// Unwrap permette a http.ResponseController di raggiungere il writer originale.
func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// Flush mantiene il supporto allo streaming.
func (r *recorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
