// Package contentx legge i contenuti pubblicati su content-hub (pagine legali,
// FAQ, template email, banner) e li tiene in cache, così le app non devono più
// avere i testi scritti nel codice.
//
// Il client è pensato per non far mai cadere l'app per colpa del CMS:
//
//   - entro TTL risponde dalla cache senza chiamate di rete;
//   - scaduto il TTL rivalida con If-None-Match (304 = nessun download);
//   - se content-hub non risponde usa la copia in cache anche se vecchia;
//   - se non ha mai letto quel contenuto usa la copia di riserva (Snapshot)
//     incorporata nel binario con go:embed.
//
// Esempio:
//
//	//go:embed content/snapshot.json
//	var snapshot []byte
//
//	cms := contentx.New(contentx.Options{
//		BaseURL:  envx.String("CONTENT_HUB_URL", ""),
//		Space:    "visto-easy",
//		Key:      envx.String("CONTENT_HUB_KEY", ""),
//		Fallback: snapshot,
//	})
//	page, err := cms.Page(ctx, "privacy", "it")
//	// page.HTML è già HTML sicuro, con le variabili dello spazio sostituite.
//
// Le variabili dello spazio ({{titolare.nome}}) sono sostituite da content-hub;
// quelle del singolo messaggio ({{.Link}}, {{.Nome}}) restano nei template email
// e si riempiono con Email.Render.
package contentx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Tipi di contenuto.
const (
	KindPage    = "page"
	KindEmail   = "email"
	KindSnippet = "snippet"
	KindPush    = "push"
)

// ErrNotFound indica che il contenuto non esiste (né su content-hub né nella copia di riserva).
var ErrNotFound = errors.New("contentx: contenuto non trovato")

// Entry è un contenuto pubblicato, già reso per una lingua.
type Entry struct {
	Space       string    `json:"space"`
	Kind        string    `json:"kind"`
	Slug        string    `json:"slug"`
	Locale      string    `json:"locale"`
	Version     int       `json:"version"`
	EffectiveAt time.Time `json:"effectiveAt"`
	PublishedAt time.Time `json:"publishedAt"`

	Title    string `json:"title"`
	Markdown string `json:"markdown,omitempty"`
	// HTML è il Markdown reso da content-hub: l'HTML grezzo nel sorgente viene
	// scartato, quindi si può inserire nella pagina così com'è (vedi SafeHTML).
	HTML string `json:"html,omitempty"`

	// Email: oggetto e testo semplice. Push: Text è il corpo della notifica.
	Subject string `json:"subject,omitempty"`
	Text    string `json:"text,omitempty"`

	// Banner (snippet); Link anche nelle push.
	Level    string     `json:"level,omitempty"` // info | success | warning | danger
	Link     string     `json:"link,omitempty"`
	StartsAt *time.Time `json:"startsAt,omitempty"`
	EndsAt   *time.Time `json:"endsAt,omitempty"`
}

// SafeHTML restituisce HTML pronto per html/template.
func (e Entry) SafeHTML() template.HTML { return template.HTML(e.HTML) } //nolint:gosec // reso e ripulito da content-hub

// ActiveAt indica se un banner è attivo nell'istante t.
func (e Entry) ActiveAt(t time.Time) bool {
	if e.StartsAt != nil && t.Before(*e.StartsAt) {
		return false
	}
	if e.EndsAt != nil && !t.Before(*e.EndsAt) {
		return false
	}
	return true
}

// Snapshot è l'esportazione di uno spazio (GET /v1/spaces/{space}/export):
// tutti i contenuti pubblicati in tutte le lingue. Si salva nel repo dell'app
// e si incorpora con go:embed come copia di riserva.
type Snapshot struct {
	Space         string    `json:"space"`
	DefaultLocale string    `json:"defaultLocale"`
	GeneratedAt   time.Time `json:"generatedAt"`
	Entries       []Entry   `json:"entries"`
}

// Options configura il client.
type Options struct {
	// BaseURL di content-hub, es. "https://cms.geniuscrafters.it".
	// Vuoto = solo copia di riserva (utile in sviluppo e nei test).
	BaseURL string
	// Space è lo spazio dell'app, es. "visto-easy".
	Space string
	// Key è la chiave di lettura dello spazio, se lo spazio non è pubblico.
	Key string
	// TTL è per quanto tempo un contenuto è servito dalla cache senza
	// ricontrollare; default 5 minuti.
	TTL time.Duration
	// Timeout di ogni chiamata; default 3 secondi.
	Timeout time.Duration
	// Fallback è il JSON di uno Snapshot (di solito incorporato con go:embed).
	Fallback []byte
	// HTTPClient facoltativo.
	HTTPClient *http.Client
	// Logger facoltativo; default slog.Default().
	Logger *slog.Logger
	// Now per i test.
	Now func() time.Time
}

type cached struct {
	entries   []Entry // una sola Entry per page/email, l'elenco per i banner
	etag      string
	checkedAt time.Time
}

// Client legge i contenuti di uno spazio. È sicuro per l'uso concorrente.
type Client struct {
	o        Options
	base     string
	mu       sync.Mutex
	cache    map[string]*cached
	fallback *Snapshot
}

// New crea il client. Una copia di riserva non valida viene ignorata e segnalata nel log.
func New(o Options) *Client {
	if o.TTL <= 0 {
		o.TTL = 5 * time.Minute
	}
	if o.Timeout <= 0 {
		o.Timeout = 3 * time.Second
	}
	if o.HTTPClient == nil {
		o.HTTPClient = &http.Client{Timeout: o.Timeout}
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	c := &Client{o: o, base: strings.TrimRight(o.BaseURL, "/"), cache: map[string]*cached{}}
	if len(o.Fallback) > 0 {
		s, err := ParseSnapshot(o.Fallback)
		if err != nil {
			o.Logger.Warn("contentx: copia di riserva non valida", "space", o.Space, "err", err)
		} else {
			c.fallback = s
		}
	}
	return c
}

// ParseSnapshot legge il JSON di uno Snapshot.
func ParseSnapshot(b []byte) (*Snapshot, error) {
	var s Snapshot
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// Page restituisce una pagina (privacy, cookie, termini, FAQ...).
func (c *Client) Page(ctx context.Context, slug, locale string) (Entry, error) {
	return c.one(ctx, KindPage, slug, locale)
}

// Email restituisce un template email.
func (c *Client) Email(ctx context.Context, slug, locale string) (Email, error) {
	e, err := c.one(ctx, KindEmail, slug, locale)
	return Email{Entry: e}, err
}

// Get restituisce un contenuto di qualunque tipo.
func (c *Client) Get(ctx context.Context, kind, slug, locale string) (Entry, error) {
	return c.one(ctx, kind, slug, locale)
}

// Snippets restituisce i banner attivi adesso.
func (c *Client) Snippets(ctx context.Context, locale string) ([]Entry, error) {
	q := url.Values{"locale": {locale}}
	path := "/v1/spaces/" + url.PathEscape(c.o.Space) + "/snippets?" + q.Encode()
	list, err := c.load(ctx, "snippets|"+locale, path, true, func() ([]Entry, bool) {
		return c.fallbackSnippets(locale), c.fallback != nil
	})
	if err != nil {
		return nil, err
	}
	now := c.o.Now()
	out := make([]Entry, 0, len(list))
	for _, e := range list {
		if e.ActiveAt(now) {
			out = append(out, e)
		}
	}
	return out, nil
}

// Invalidate svuota la cache (es. dopo un webhook di pubblicazione).
func (c *Client) Invalidate() {
	c.mu.Lock()
	c.cache = map[string]*cached{}
	c.mu.Unlock()
}

func (c *Client) one(ctx context.Context, kind, slug, locale string) (Entry, error) {
	q := url.Values{"locale": {locale}}
	path := "/v1/spaces/" + url.PathEscape(c.o.Space) + "/entries/" + url.PathEscape(kind) + "/" + url.PathEscape(slug) + "?" + q.Encode()
	list, err := c.load(ctx, kind+"|"+slug+"|"+locale, path, false, func() ([]Entry, bool) {
		e, ok := c.fallbackOne(kind, slug, locale)
		if !ok {
			return nil, false
		}
		return []Entry{e}, true
	})
	if err != nil {
		return Entry{}, err
	}
	if len(list) == 0 {
		return Entry{}, ErrNotFound
	}
	return list[0], nil
}

// load applica la strategia cache → rete → cache vecchia → copia di riserva.
func (c *Client) load(ctx context.Context, key, path string, isList bool, fb func() ([]Entry, bool)) ([]Entry, error) {
	now := c.o.Now()
	c.mu.Lock()
	hit := c.cache[key]
	c.mu.Unlock()
	if hit != nil && now.Sub(hit.checkedAt) < c.o.TTL {
		return hit.entries, nil
	}
	if c.base == "" {
		if list, ok := fb(); ok {
			return list, nil
		}
		return nil, ErrNotFound
	}

	etag := ""
	if hit != nil {
		etag = hit.etag
	}
	list, newTag, notModified, err := c.fetch(ctx, path, etag, isList)
	switch {
	case err == nil && notModified && hit != nil:
		c.store(key, hit.entries, hit.etag, now)
		return hit.entries, nil
	case err == nil:
		c.store(key, list, newTag, now)
		return list, nil
	case errors.Is(err, ErrNotFound):
		// Il contenuto è stato tolto: non usiamo copie vecchie.
		c.mu.Lock()
		delete(c.cache, key)
		c.mu.Unlock()
		return nil, ErrNotFound
	}

	c.o.Logger.Warn("contentx: content-hub non raggiungibile, uso la copia locale",
		"space", c.o.Space, "path", strings.SplitN(path, "?", 2)[0], "err", err)
	if hit != nil {
		// Riproviamo tra un TTL, non a ogni richiesta.
		c.store(key, hit.entries, hit.etag, now)
		return hit.entries, nil
	}
	if list, ok := fb(); ok {
		return list, nil
	}
	return nil, err
}

func (c *Client) store(key string, list []Entry, etag string, at time.Time) {
	c.mu.Lock()
	c.cache[key] = &cached{entries: list, etag: etag, checkedAt: at}
	c.mu.Unlock()
}

func (c *Client) fetch(ctx context.Context, path, etag string, isList bool) ([]Entry, string, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, c.o.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return nil, "", false, err
	}
	req.Header.Set("Accept", "application/json")
	if c.o.Key != "" {
		req.Header.Set("Authorization", "Bearer "+c.o.Key)
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	res, err := c.o.HTTPClient.Do(req)
	if err != nil {
		return nil, "", false, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusNotModified:
		return nil, etag, true, nil
	case http.StatusNotFound:
		return nil, "", false, ErrNotFound
	case http.StatusOK:
	default:
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		return nil, "", false, fmt.Errorf("contentx: content-hub ha risposto %d", res.StatusCode)
	}
	body := io.LimitReader(res.Body, 4<<20)
	var list []Entry
	if isList {
		var wrap struct {
			Entries []Entry `json:"entries"`
		}
		if err := json.NewDecoder(body).Decode(&wrap); err != nil {
			return nil, "", false, err
		}
		list = wrap.Entries
	} else {
		var e Entry
		if err := json.NewDecoder(body).Decode(&e); err != nil {
			return nil, "", false, err
		}
		list = []Entry{e}
	}
	return list, res.Header.Get("ETag"), false, nil
}

func (c *Client) fallbackOne(kind, slug, locale string) (Entry, bool) {
	if c.fallback == nil {
		return Entry{}, false
	}
	var def Entry
	found := false
	for _, e := range c.fallback.Entries {
		if e.Kind != kind || e.Slug != slug {
			continue
		}
		if e.Locale == locale {
			return e, true
		}
		if e.Locale == c.fallback.DefaultLocale || !found {
			def, found = e, true
		}
	}
	return def, found
}

func (c *Client) fallbackSnippets(locale string) []Entry {
	if c.fallback == nil {
		return nil
	}
	bySlug := map[string]Entry{}
	var order []string
	for _, e := range c.fallback.Entries {
		if e.Kind != KindSnippet {
			continue
		}
		prev, seen := bySlug[e.Slug]
		if !seen {
			order = append(order, e.Slug)
		}
		if !seen || e.Locale == locale || (prev.Locale != locale && e.Locale == c.fallback.DefaultLocale) {
			bySlug[e.Slug] = e
		}
	}
	out := make([]Entry, 0, len(order))
	for _, s := range order {
		out = append(out, bySlug[s])
	}
	return out
}
