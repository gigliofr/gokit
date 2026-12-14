// Package pushx invia notifiche Web Push (RFC 8030/8291/8292) firmate con chiavi
// VAPID, senza fornitori esterni: funziona con le PWA su Chrome, Edge, Firefox e
// Safari (iOS 16.4+ con l'app installata nella schermata Home).
//
// Le iscrizioni restano nell'applicazione (interfaccia Store). Il service worker
// riceve il JSON di Message:
//
//	self.addEventListener("push", (e) => {
//	  const m = e.data.json(); // {title, body, url, tag, icon}
//	  e.waitUntil(self.registration.showNotification(m.title, {body: m.body, tag: m.tag, icon: m.icon, data: {url: m.url}}));
//	});
package pushx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
)

// Subscription è il PushSubscription del browser (endpoint e chiavi p256dh/auth
// in base64url, come da PushSubscription.toJSON()).
type Subscription struct {
	Endpoint string `json:"endpoint" bson:"endpoint"`
	Keys     Keys   `json:"keys" bson:"keys"`
}

// Keys sono le chiavi dell'iscrizione.
type Keys struct {
	P256dh string `json:"p256dh" bson:"p256dh"`
	Auth   string `json:"auth" bson:"auth"`
}

// Valid controlla che l'iscrizione abbia un endpoint HTTPS e le chiavi.
func (s Subscription) Valid() bool {
	return strings.HasPrefix(s.Endpoint, "https://") && s.Keys.P256dh != "" && s.Keys.Auth != ""
}

// Message è il contenuto della notifica, inviato come JSON al service worker.
type Message struct {
	Title string         `json:"title"`
	Body  string         `json:"body,omitempty"`
	URL   string         `json:"url,omitempty"`
	Tag   string         `json:"tag,omitempty"` // notifiche con lo stesso tag si sostituiscono sul dispositivo
	Icon  string         `json:"icon,omitempty"`
	Data  map[string]any `json:"data,omitempty"` // campi extra per l'app
}

// Urgency indica al servizio push quanto è importante il messaggio.
type Urgency = webpush.Urgency

const (
	UrgencyVeryLow = webpush.UrgencyVeryLow
	UrgencyLow     = webpush.UrgencyLow
	UrgencyNormal  = webpush.UrgencyNormal
	UrgencyHigh    = webpush.UrgencyHigh
)

// MaxPayload è la dimensione massima del JSON di Message. Il limite del protocollo
// è 4096 byte cifrati; si lascia margine per l'intestazione e il padding.
const MaxPayload = 3800

var (
	// ErrGone indica un'iscrizione non più valida (404/410): va eliminata.
	ErrGone = errors.New("pushx: iscrizione scaduta o revocata")
	// ErrInvalidSubscription indica endpoint o chiavi mancanti.
	ErrInvalidSubscription = errors.New("pushx: iscrizione non valida")
	// ErrPayloadTooLarge indica un messaggio oltre MaxPayload.
	ErrPayloadTooLarge = errors.New("pushx: messaggio troppo grande")
	// ErrDisabled indica che le chiavi VAPID non sono configurate.
	ErrDisabled = errors.New("pushx: chiavi VAPID non configurate")
)

// Config configura il Sender.
type Config struct {
	PublicKey  string // VAPID, base64url (applicationServerKey per pushManager.subscribe)
	PrivateKey string // VAPID, base64url
	// Subject: contatto del gestore, "mailto:admin@example.com", "admin@example.com" o un URL https.
	Subject string
	// TTL: per quanto il servizio push conserva il messaggio se il dispositivo è spento (default 24h).
	TTL time.Duration
	// Urgency predefinita (default normal).
	Urgency Urgency
	// HTTPClient: default client con timeout di 15 secondi.
	HTTPClient *http.Client
}

// Sender invia le notifiche. Un *Sender nil è valido e risulta disattivato.
type Sender struct {
	cfg Config
}

// New crea un Sender. Restituisce ErrDisabled se mancano le chiavi.
func New(cfg Config) (*Sender, error) {
	cfg.PublicKey = strings.TrimSpace(cfg.PublicKey)
	cfg.PrivateKey = strings.TrimSpace(cfg.PrivateKey)
	if cfg.PublicKey == "" || cfg.PrivateKey == "" {
		return nil, ErrDisabled
	}
	cfg.Subject = normalizeSubject(cfg.Subject)
	if cfg.Subject == "" {
		return nil, errors.New("pushx: VAPID subject obbligatorio (email o URL https)")
	}
	if cfg.TTL <= 0 {
		cfg.TTL = 24 * time.Hour
	}
	if cfg.Urgency == "" {
		cfg.Urgency = UrgencyNormal
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 15 * time.Second}
	}
	return &Sender{cfg: cfg}, nil
}

// FromEnv legge VAPID_PUBLIC_KEY, VAPID_PRIVATE_KEY e VAPID_SUBJECT. Senza chiavi
// restituisce un Sender nil (disattivato). Il secondo valore descrive la scelta
// o cosa manca (per i log di avvio).
func FromEnv() (*Sender, string) {
	s, err := New(Config{
		PublicKey:  os.Getenv("VAPID_PUBLIC_KEY"),
		PrivateKey: os.Getenv("VAPID_PRIVATE_KEY"),
		Subject:    os.Getenv("VAPID_SUBJECT"),
	})
	switch {
	case errors.Is(err, ErrDisabled):
		return nil, "push disattivate: imposta VAPID_PUBLIC_KEY e VAPID_PRIVATE_KEY (go run github.com/gigliofr/gokit/pushx/cmd/vapidkeys)"
	case err != nil:
		return nil, "push disattivate: " + strings.TrimPrefix(err.Error(), "pushx: ")
	}
	return s, "push via Web Push (VAPID)"
}

// webpush-go antepone da sé "mailto:" a tutto ciò che non è un URL https.
func normalizeSubject(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "https://") {
		return s
	}
	return strings.TrimSpace(strings.TrimPrefix(s, "mailto:"))
}

// Enabled indica se le chiavi sono configurate.
func (s *Sender) Enabled() bool { return s != nil }

// PublicKey è la chiave da passare a pushManager.subscribe({applicationServerKey}).
func (s *Sender) PublicKey() string {
	if s == nil {
		return ""
	}
	return s.cfg.PublicKey
}

// SendOptions modificano un singolo invio.
type SendOptions struct {
	TTL     time.Duration // 0 = quella del Sender
	Urgency Urgency       // "" = quella del Sender
	// Topic: un messaggio non ancora consegnato con lo stesso topic viene sostituito
	// (max 32 caratteri base64url).
	Topic string
}

// Send invia msg a una iscrizione. Restituisce ErrGone se l'iscrizione va eliminata.
func (s *Sender) Send(ctx context.Context, sub Subscription, msg Message, opts ...SendOptions) error {
	if s == nil {
		return ErrDisabled
	}
	payload, err := encode(msg)
	if err != nil {
		return err
	}
	return s.send(ctx, sub, payload, s.options(opts))
}

func encode(msg Message) ([]byte, error) {
	if strings.TrimSpace(msg.Title) == "" {
		return nil, errors.New("pushx: titolo obbligatorio")
	}
	payload, err := json.Marshal(msg)
	if err != nil {
		return nil, fmt.Errorf("pushx: %w", err)
	}
	if len(payload) > MaxPayload {
		return nil, ErrPayloadTooLarge
	}
	return payload, nil
}

func (s *Sender) options(opts []SendOptions) *webpush.Options {
	o := &webpush.Options{
		HTTPClient:      s.cfg.HTTPClient,
		Subscriber:      s.cfg.Subject,
		VAPIDPublicKey:  s.cfg.PublicKey,
		VAPIDPrivateKey: s.cfg.PrivateKey,
		TTL:             int(s.cfg.TTL / time.Second),
		Urgency:         s.cfg.Urgency,
	}
	if len(opts) > 0 {
		if opts[0].TTL > 0 {
			o.TTL = int(opts[0].TTL / time.Second)
		}
		if opts[0].Urgency != "" {
			o.Urgency = opts[0].Urgency
		}
		o.Topic = opts[0].Topic
	}
	return o
}

func (s *Sender) send(ctx context.Context, sub Subscription, payload []byte, o *webpush.Options) error {
	if !sub.Valid() {
		return ErrInvalidSubscription
	}
	resp, err := webpush.SendNotificationWithContext(ctx, payload, &webpush.Subscription{
		Endpoint: sub.Endpoint,
		Keys:     webpush.Keys{P256dh: sub.Keys.P256dh, Auth: sub.Keys.Auth},
	}, o)
	if err != nil {
		return fmt.Errorf("pushx: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return ErrGone
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	default:
		return fmt.Errorf("pushx: servizio push %s: %d %s", host(sub.Endpoint), resp.StatusCode, strings.TrimSpace(string(body)))
	}
}

// host evita di scrivere nei log l'endpoint completo, che identifica il dispositivo.
func host(endpoint string) string {
	h := strings.TrimPrefix(endpoint, "https://")
	if i := strings.IndexByte(h, '/'); i >= 0 {
		h = h[:i]
	}
	return h
}

// Result riassume un invio a più iscrizioni.
type Result struct {
	Sent   int
	Gone   []string // endpoint da eliminare
	Errors []error
}

// Err unisce gli errori diversi da ErrGone (nil se nessuno).
func (r Result) Err() error { return errors.Join(r.Errors...) }

// SendAll invia msg a tutte le iscrizioni, una dopo l'altra.
func (s *Sender) SendAll(ctx context.Context, subs []Subscription, msg Message, opts ...SendOptions) Result {
	var r Result
	if s == nil {
		if len(subs) > 0 {
			r.Errors = append(r.Errors, ErrDisabled)
		}
		return r
	}
	payload, err := encode(msg)
	if err != nil {
		r.Errors = append(r.Errors, err)
		return r
	}
	o := s.options(opts)
	for _, sub := range subs {
		if ctx.Err() != nil {
			r.Errors = append(r.Errors, ctx.Err())
			break
		}
		switch err := s.send(ctx, sub, payload, o); {
		case err == nil:
			r.Sent++
		case errors.Is(err, ErrGone), errors.Is(err, ErrInvalidSubscription):
			r.Gone = append(r.Gone, sub.Endpoint)
		default:
			r.Errors = append(r.Errors, err)
		}
	}
	return r
}

// Store è dove l'applicazione conserva le iscrizioni.
type Store interface {
	ListSubscriptions(ctx context.Context, userID string) ([]Subscription, error)
	DeleteSubscription(ctx context.Context, endpoint string) error
}

// Notify invia msg a tutti i dispositivi di userID ed elimina dallo Store le
// iscrizioni scadute. Con il Sender disattivato non fa nulla.
func (s *Sender) Notify(ctx context.Context, st Store, userID string, msg Message, opts ...SendOptions) (Result, error) {
	if s == nil {
		return Result{}, nil
	}
	subs, err := st.ListSubscriptions(ctx, userID)
	if err != nil {
		return Result{}, fmt.Errorf("pushx: lettura iscrizioni: %w", err)
	}
	r := s.SendAll(ctx, subs, msg, opts...)
	for _, ep := range r.Gone {
		if err := st.DeleteSubscription(ctx, ep); err != nil {
			r.Errors = append(r.Errors, fmt.Errorf("pushx: eliminazione iscrizione: %w", err))
		}
	}
	return r, r.Err()
}

// GenerateKeys crea una coppia di chiavi VAPID (base64url), da generare una
// volta per applicazione e tenere nelle variabili d'ambiente.
func GenerateKeys() (publicKey, privateKey string, err error) {
	privateKey, publicKey, err = webpush.GenerateVAPIDKeys()
	return publicKey, privateKey, err
}
