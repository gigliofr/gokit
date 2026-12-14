package notifyx

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/gigliofr/gokit/contentx"
	"github.com/gigliofr/gokit/mailx"
)

// Channel è un canale di consegna del Dispatcher.
type Channel string

const (
	ChannelEmail Channel = "email"
	ChannelPush  Channel = "push"
	ChannelInApp Channel = "in-app"
	ChannelGroup Channel = "group" // Dispatcher.Group (es. il gruppo Telegram)
)

// Templates fornisce i template degli eventi: *contentx.Client la soddisfa.
// Per ogni evento si cercano un'email e una push con lo stesso slug; un evento
// può averne solo uno dei due.
type Templates interface {
	Email(ctx context.Context, slug, locale string) (contentx.Email, error)
	Push(ctx context.Context, slug, locale string) (contentx.Push, error)
}

// Message è una notifica breve già resa (dal template push): la ricevono il
// canale push, quello in-app e il gruppo.
type Message struct {
	Event string
	Title string
	Body  string
	URL   string
}

// PushFunc consegna una push a tutti i dispositivi dell'utente. Con gokit/pushx:
//
//	func(ctx context.Context, userID string, m notifyx.Message) error {
//		_, err := push.Notify(ctx, subs, userID, pushx.Message{Title: m.Title, Body: m.Body, URL: m.URL, Tag: m.Event})
//		return err
//	}
type PushFunc func(ctx context.Context, userID string, m Message) error

// InAppFunc salva la notifica nel centro notifiche dell'app.
type InAppFunc func(ctx context.Context, userID string, m Message) error

// Prefs sono i canali che il destinatario vuole ricevere.
type Prefs struct {
	Email bool
	Push  bool
	InApp bool
}

// AllChannels attiva email, push e in-app.
var AllChannels = Prefs{Email: true, Push: true, InApp: true}

// Recipient è il destinatario di una notifica.
type Recipient struct {
	UserID string
	Email  string
	Locale string // vuota = Dispatcher.DefaultLocale
	Prefs  Prefs
}

// Dispatcher invia gli eventi su più canali con i testi presi da content-hub.
// I campi nil disattivano il canale; il Dispatcher è sicuro per l'uso concorrente.
type Dispatcher struct {
	Templates     Templates
	Mailer        mailx.Sender // nil o mailx.Noop: niente email
	Push          PushFunc
	InApp         InAppFunc
	Group         Notifier // es. *Telegram del gruppo; riceve titolo e testo
	DefaultLocale string   // default "it"
}

// ErrNoTemplate indica un evento senza template né email né push.
var ErrNoTemplate = errors.New("notifyx: nessun template per l'evento")

// Result dice dove è stata consegnata una notifica.
type Result struct {
	Sent    []Channel
	Skipped []Channel // canale disattivato, non scelto dal destinatario o senza template
	Err     error     // errori dei canali, uniti; nil se tutto è andato bene
}

// SentTo indica se la notifica è stata consegnata su c.
func (r Result) SentTo(c Channel) bool {
	for _, s := range r.Sent {
		if s == c {
			return true
		}
	}
	return false
}

// Notify rende l'evento per il destinatario e lo consegna sui canali che ha
// scelto. data riempie le variabili del messaggio ({{.Nome}}, {{.Link}}).
// I canali sono indipendenti: l'errore di uno non ferma gli altri. Gli errori
// non contengono l'indirizzo email del destinatario.
func (d *Dispatcher) Notify(ctx context.Context, r Recipient, event string, data any) Result {
	var res Result
	var errs []error
	locale := d.locale(r.Locale)
	looked, missing := 0, 0 // template cercati e non trovati
	skip := func(c Channel) { res.Skipped = append(res.Skipped, c) }
	fail := func(err error) { errs = append(errs, err) }

	// Email.
	if r.Prefs.Email && d.mailEnabled() && strings.TrimSpace(r.Email) != "" && d.Templates != nil {
		looked++
		tpl, err := d.Templates.Email(ctx, event, locale)
		switch {
		case errors.Is(err, contentx.ErrNotFound):
			missing++
			skip(ChannelEmail)
		case err != nil:
			fail(fmt.Errorf("notifyx: template email %q: %w", event, err))
		default:
			if err := d.sendEmail(r.Email, event, tpl, data); err != nil {
				fail(err)
			} else {
				res.Sent = append(res.Sent, ChannelEmail)
			}
		}
	} else {
		skip(ChannelEmail)
	}

	// Push e in-app condividono il template push.
	wantPush := r.Prefs.Push && d.Push != nil && r.UserID != ""
	wantInApp := r.Prefs.InApp && d.InApp != nil && r.UserID != ""
	var msg Message
	ok := false
	if wantPush || wantInApp {
		looked++
		m, err := d.message(ctx, event, locale, data)
		switch {
		case errors.Is(err, contentx.ErrNotFound):
			missing++
		case err != nil:
			fail(err)
		default:
			msg, ok = m, true
		}
	}
	deliver := func(want bool, c Channel, f func(context.Context, string, Message) error) {
		if !want || !ok {
			skip(c)
			return
		}
		if err := f(ctx, r.UserID, msg); err != nil {
			fail(fmt.Errorf("notifyx: %s %q: %w", c, event, err))
			return
		}
		res.Sent = append(res.Sent, c)
	}
	deliver(wantPush, ChannelPush, d.Push)
	deliver(wantInApp, ChannelInApp, d.InApp)

	if looked > 0 && looked == missing {
		fail(fmt.Errorf("%w %q", ErrNoTemplate, event))
	}
	res.Err = errors.Join(errs...)
	return res
}

// NotifyAll invia l'evento a più destinatari, al massimo 4 alla volta. data
// riceve il destinatario e restituisce i suoi dati (nil se uguali per tutti).
// Restituisce un Result per destinatario, nello stesso ordine.
func (d *Dispatcher) NotifyAll(ctx context.Context, rs []Recipient, event string, data func(Recipient) any) []Result {
	out := make([]Result, len(rs))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, r := range rs {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			var v any
			if data != nil {
				v = data(r)
			}
			out[i] = d.Notify(ctx, r, event, v)
		}()
	}
	wg.Wait()
	return out
}

// SendGroup invia titolo e testo del template push dell'evento al canale di
// gruppo (Dispatcher.Group), nella lingua predefinita.
func (d *Dispatcher) SendGroup(ctx context.Context, event string, data any) error {
	if d.Group == nil {
		return nil
	}
	m, err := d.message(ctx, event, d.locale(""), data)
	if errors.Is(err, contentx.ErrNotFound) {
		return fmt.Errorf("%w %q", ErrNoTemplate, event)
	}
	if err != nil {
		return err
	}
	text := m.Title
	if m.Body != "" {
		text += "\n" + m.Body
	}
	if err := d.Group.Notify(ctx, text); err != nil {
		return fmt.Errorf("notifyx: %s %q: %w", ChannelGroup, event, err)
	}
	return nil
}

func (d *Dispatcher) locale(l string) string {
	if l = strings.TrimSpace(l); l != "" {
		return l
	}
	if d.DefaultLocale != "" {
		return d.DefaultLocale
	}
	return "it"
}

func (d *Dispatcher) mailEnabled() bool {
	if d.Mailer == nil {
		return false
	}
	_, noop := d.Mailer.(mailx.Noop)
	return !noop
}

func (d *Dispatcher) message(ctx context.Context, event, locale string, data any) (Message, error) {
	if d.Templates == nil {
		return Message{}, errors.New("notifyx: Dispatcher senza Templates")
	}
	tpl, err := d.Templates.Push(ctx, event, locale)
	if err != nil {
		if errors.Is(err, contentx.ErrNotFound) {
			return Message{}, err
		}
		return Message{}, fmt.Errorf("notifyx: template push %q: %w", event, err)
	}
	p, err := tpl.Render(data)
	if err != nil {
		return Message{}, fmt.Errorf("notifyx: template push %q: %w", event, err)
	}
	return Message{Event: event, Title: p.Title, Body: p.Body, URL: p.URL}, nil
}

func (d *Dispatcher) sendEmail(to, event string, tpl contentx.Email, data any) error {
	m, err := tpl.Render(data)
	if err != nil {
		return fmt.Errorf("notifyx: template email %q: %w", event, err)
	}
	if err := d.Mailer.Send(to, m.Subject, m.Text, m.HTML); err != nil {
		return fmt.Errorf("notifyx: email %q: %s", event, redact(err.Error(), to))
	}
	return nil
}

func redact(s, email string) string {
	if email == "" {
		return s
	}
	return strings.ReplaceAll(s, email, "[destinatario]")
}
