package notifyx

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gigliofr/gokit/contentx"
	"github.com/gigliofr/gokit/mailx"
)

const tplSnap = `{"space":"app","defaultLocale":"it","entries":[
 {"space":"app","kind":"email","slug":"rata","locale":"it","subject":"Rata di {{.Mese}}","text":"Ciao {{.Nome}}","html":"<p>Ciao {{.Nome}}</p>"},
 {"space":"app","kind":"email","slug":"rata","locale":"en","subject":"Payment for {{.Mese}}","text":"Hi {{.Nome}}","html":"<p>Hi {{.Nome}}</p>"},
 {"space":"app","kind":"push","slug":"rata","locale":"it","title":"Rata di {{.Mese}}","text":"Scade il 31","link":"/rate/{{.ID}}"},
 {"space":"app","kind":"email","slug":"solo-email","locale":"it","subject":"Solo email","text":"x"},
 {"space":"app","kind":"push","slug":"link-cattivo","locale":"it","title":"t","link":"{{.Link}}"}
]}`

type sentMail struct{ to, subject, text string }

type fakeMailer struct {
	mu   sync.Mutex
	sent []sentMail
	err  error
}

func (f *fakeMailer) Send(to, subject, text, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.sent = append(f.sent, sentMail{to, subject, text})
	return nil
}

type chanRecorder struct {
	mu  sync.Mutex
	got []string
	err error
}

func (r *chanRecorder) fn(ctx context.Context, userID string, m Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return r.err
	}
	r.got = append(r.got, userID+"|"+m.Event+"|"+m.Title+"|"+m.Body+"|"+m.URL)
	return nil
}

func newDispatcher(t *testing.T) (*Dispatcher, *fakeMailer, *chanRecorder, *chanRecorder) {
	t.Helper()
	m, p, in := &fakeMailer{}, &chanRecorder{}, &chanRecorder{}
	return &Dispatcher{
		Templates: contentx.New(contentx.Options{Space: "app", Fallback: []byte(tplSnap)}),
		Mailer:    m,
		Push:      p.fn,
		InApp:     in.fn,
	}, m, p, in
}

var tplData = map[string]string{"Mese": "dicembre", "Nome": "Ada", "ID": "7"}

func TestNotifyAllChannels(t *testing.T) {
	d, m, p, in := newDispatcher(t)
	r := d.Notify(context.Background(), Recipient{UserID: "u1", Email: "ada@example.com", Prefs: AllChannels}, "rata", tplData)
	if r.Err != nil || len(r.Sent) != 3 || len(r.Skipped) != 0 {
		t.Fatalf("risultato: %+v", r)
	}
	if m.sent[0] != (sentMail{"ada@example.com", "Rata di dicembre", "Ciao Ada"}) {
		t.Errorf("email: %+v", m.sent)
	}
	want := "u1|rata|Rata di dicembre|Scade il 31|/rate/7"
	if !slices.Equal(p.got, []string{want}) || !slices.Equal(in.got, []string{want}) {
		t.Errorf("push %v, in-app %v", p.got, in.got)
	}
}

func TestNotifyPrefsAndLocale(t *testing.T) {
	d, m, p, in := newDispatcher(t)
	r := d.Notify(context.Background(), Recipient{UserID: "u1", Email: "ada@example.com", Locale: "en", Prefs: Prefs{Email: true}}, "rata", tplData)
	if r.Err != nil || !r.SentTo(ChannelEmail) || r.SentTo(ChannelPush) || len(p.got)+len(in.got) != 0 {
		t.Fatalf("solo email: %+v", r)
	}
	if m.sent[0].subject != "Payment for dicembre" {
		t.Errorf("lingua: %+v", m.sent)
	}
	// Push in inglese assente: ripiega sull'italiano.
	r = d.Notify(context.Background(), Recipient{UserID: "u1", Locale: "en", Prefs: Prefs{Push: true}}, "rata", tplData)
	if !r.SentTo(ChannelPush) || !strings.Contains(p.got[0], "Rata di dicembre") {
		t.Fatalf("push: %+v %v", r, p.got)
	}
}

func TestNotifyPartialTemplates(t *testing.T) {
	d, m, p, _ := newDispatcher(t)
	r := d.Notify(context.Background(), Recipient{UserID: "u1", Email: "a@example.com", Prefs: AllChannels}, "solo-email", nil)
	if r.Err != nil || !slices.Equal(r.Sent, []Channel{ChannelEmail}) || len(r.Skipped) != 2 || len(m.sent) != 1 || len(p.got) != 0 {
		t.Fatalf("solo email: %+v", r)
	}
	r = d.Notify(context.Background(), Recipient{UserID: "u1", Email: "a@example.com", Prefs: AllChannels}, "inesistente", nil)
	if !errors.Is(r.Err, ErrNoTemplate) || len(r.Sent) != 0 {
		t.Fatalf("evento senza template: %+v", r)
	}
	// Nessun canale scelto: niente errori.
	if r = d.Notify(context.Background(), Recipient{UserID: "u1"}, "inesistente", nil); r.Err != nil {
		t.Fatalf("nessun canale: %+v", r)
	}
}

func TestNotifyErrorsAreIndependent(t *testing.T) {
	d, m, p, in := newDispatcher(t)
	m.err = fmt.Errorf("smtp: 550 mailbox ada@example.com non esiste")
	p.err = errors.New("servizio push giù")
	r := d.Notify(context.Background(), Recipient{UserID: "u1", Email: "ada@example.com", Prefs: AllChannels}, "rata", tplData)
	if !slices.Equal(r.Sent, []Channel{ChannelInApp}) || len(in.got) != 1 {
		t.Fatalf("in-app deve partire comunque: %+v", r)
	}
	if r.Err == nil || strings.Contains(r.Err.Error(), "ada@example.com") || !strings.Contains(r.Err.Error(), "servizio push giù") {
		t.Fatalf("errori: %v", r.Err)
	}
	// Variabile mancante e link non sicuro: errore, nessun invio push.
	r = d.Notify(context.Background(), Recipient{UserID: "u1", Prefs: Prefs{Push: true}}, "rata", map[string]string{"Mese": "x"})
	if r.Err == nil || r.SentTo(ChannelPush) {
		t.Fatalf("variabile mancante: %+v", r)
	}
	p.err = nil
	r = d.Notify(context.Background(), Recipient{UserID: "u1", Prefs: Prefs{Push: true}}, "link-cattivo", map[string]string{"Link": "javascript:x"})
	if !errors.Is(r.Err, contentx.ErrUnsafeLink) || len(p.got) != 0 {
		t.Fatalf("link non sicuro: %+v", r)
	}
}

func TestNotifyDisabledChannels(t *testing.T) {
	d := &Dispatcher{Templates: contentx.New(contentx.Options{Space: "app", Fallback: []byte(tplSnap)}), Mailer: mailx.Noop{}}
	r := d.Notify(context.Background(), Recipient{UserID: "u1", Email: "a@example.com", Prefs: AllChannels}, "rata", tplData)
	if r.Err != nil || len(r.Sent) != 0 || len(r.Skipped) != 3 {
		t.Fatalf("canali disattivati: %+v", r)
	}
}

func TestNotifyAll(t *testing.T) {
	d, _, p, _ := newDispatcher(t)
	var rs []Recipient
	for i := range 10 {
		rs = append(rs, Recipient{UserID: fmt.Sprint("u", i), Prefs: Prefs{Push: true}})
	}
	out := d.NotifyAll(context.Background(), rs, "rata", func(r Recipient) any {
		return map[string]string{"Mese": "gennaio", "ID": r.UserID}
	})
	if len(out) != 10 || len(p.got) != 10 {
		t.Fatalf("risultati %d, push %d", len(out), len(p.got))
	}
	for i, r := range out {
		if !r.SentTo(ChannelPush) {
			t.Errorf("destinatario %d: %+v", i, r)
		}
	}
	if !slices.ContainsFunc(p.got, func(s string) bool { return strings.HasSuffix(s, "/rate/u9") }) {
		t.Errorf("dati per destinatario: %v", p.got)
	}
}

func TestSendGroup(t *testing.T) {
	d, _, _, _ := newDispatcher(t)
	var got string
	d.Group = Func(func(_ context.Context, text string) error { got = text; return nil })
	if err := d.SendGroup(context.Background(), "rata", tplData); err != nil || got != "Rata di dicembre\nScade il 31" {
		t.Fatalf("gruppo: %q %v", got, err)
	}
	if err := d.SendGroup(context.Background(), "solo-email", nil); !errors.Is(err, ErrNoTemplate) {
		t.Fatalf("senza push: %v", err)
	}
	d.Group = nil
	if err := d.SendGroup(context.Background(), "rata", tplData); err != nil {
		t.Fatal(err)
	}
}
