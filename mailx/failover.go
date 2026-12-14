package mailx

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

// DefaultCooldown è per quanto un provider che ha appena fallito viene provato
// dopo gli altri.
const DefaultCooldown = 5 * time.Minute

// Failover prova i provider in ordine finché uno accetta l'email: per esempio
// Resend (3.000 email al mese, 100 al giorno sul piano gratuito) e, quando
// risponde con un errore o ha esaurito la quota, Brevo via SMTP.
//
// Un provider che fallisce passa in fondo alla fila per Cooldown, così durante
// un disservizio o a quota esaurita non si paga un tentativo a vuoto per ogni
// email; resta comunque l'ultima possibilità, quindi nessuna email viene
// scartata finché qualcuno può inviarla. Gli errori del messaggio stesso
// (destinatario vuoto o non valido, corpo vuoto) non passano al provider
// successivo: fallirebbero anche lì.
type Failover struct {
	Senders []Sender
	// Cooldown: 0 = DefaultCooldown, negativo = nessuna attesa (ordine sempre fisso).
	Cooldown time.Duration
	// OnError, se impostata, riceve ogni errore di un provider seguito da un
	// tentativo sul successivo (per log e avvisi operativi). Il messaggio di
	// errore può contenere l'indirizzo del destinatario.
	OnError func(provider string, err error)

	mu    sync.Mutex
	until map[int]time.Time
	now   func() time.Time // nei test
}

// NewFailover crea un Failover; i provider nil o Noop vengono ignorati.
func NewFailover(senders ...Sender) *Failover {
	f := &Failover{}
	for _, s := range senders {
		if s == nil {
			continue
		}
		if _, noop := s.(Noop); noop {
			continue
		}
		f.Senders = append(f.Senders, s)
	}
	return f
}

// Send invia con il primo provider disponibile.
func (f *Failover) Send(to, subject, textBody, htmlBody string) error {
	if len(f.Senders) == 0 {
		return errors.New("mailx: nessun provider nel failover")
	}
	var errs []error
	for _, i := range f.order() {
		s := f.Senders[i]
		err := s.Send(to, subject, textBody, htmlBody)
		if err == nil {
			f.mark(i, false)
			return nil
		}
		if permanent(err) {
			return err
		}
		f.mark(i, true)
		errs = append(errs, fmt.Errorf("%s: %w", Describe(s), err))
		if f.OnError != nil {
			f.OnError(Describe(s), err)
		}
	}
	return fmt.Errorf("mailx: tutti i provider hanno fallito: %w", errors.Join(errs...))
}

func permanent(err error) bool {
	return errors.Is(err, ErrNoRecipient) || errors.Is(err, ErrEmptyBody) || errors.Is(err, ErrInvalidAddress)
}

// order mette prima i provider disponibili, poi quelli in attesa, ognuno
// nell'ordine dichiarato.
func (f *Failover) order() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.clock()
	var ready, waiting []int
	for i := range f.Senders {
		if t, ok := f.until[i]; ok && now.Before(t) {
			waiting = append(waiting, i)
		} else {
			ready = append(ready, i)
		}
	}
	return append(ready, waiting...)
}

func (f *Failover) mark(i int, failed bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !failed {
		delete(f.until, i)
		return
	}
	d := f.Cooldown
	if d == 0 {
		d = DefaultCooldown
	}
	if d < 0 {
		return
	}
	if f.until == nil {
		f.until = map[int]time.Time{}
	}
	f.until[i] = f.clock().Add(d)
}

func (f *Failover) clock() time.Time {
	if f.now != nil {
		return f.now()
	}
	return time.Now()
}
