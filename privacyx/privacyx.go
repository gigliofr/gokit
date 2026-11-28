// Package privacyx raccoglie gli strumenti comuni per i diritti degli utenti
// previsti dal GDPR, uguali in tutte le app:
//   - esportazione dei dati di una persona in un unico file JSON (accesso e
//     portabilità, artt. 15 e 20);
//   - cancellazione a passi, uno per ogni collezione o servizio (art. 17);
//   - pseudonimi stabili per i dati che vanno conservati per obbligo di legge
//     (es. la contabilità di un condominio) senza più identificare la persona;
//   - regole di conservazione da trasformare in indici TTL (mongox.EnsureRetention);
//   - una pagina di informativa privacy generata da una struttura dati (policy.go).
//
// Ogni app registra le proprie collezioni:
//
//	priv := privacyx.New("quota-zero").
//		Export("profilo", func(ctx context.Context, id string) (any, error) { return users.Get(ctx, id) }).
//		Export("spese", func(ctx context.Context, id string) (any, error) { return expenses.ByUser(ctx, id) }).
//		Erase("sessioni", sessions.DeleteByUser).
//		Erase("profilo", users.Delete)
//	r.Get("/api/v1/me/export", priv.ExportHandler(currentUserID))
package privacyx

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Exporter restituisce i dati di una sezione per la persona indicata.
type Exporter func(ctx context.Context, subject string) (any, error)

// Eraser cancella (o rende anonimi) i dati di una sezione. Deve essere
// idempotente: se la cancellazione si interrompe, ripeterla deve completarla.
type Eraser func(ctx context.Context, subject string) error

type namedExporter struct {
	name string
	fn   Exporter
}

type namedEraser struct {
	name string
	fn   Eraser
}

// Registry tiene le sezioni da esportare e i passi di cancellazione di un'app.
type Registry struct {
	app     string
	exports []namedExporter
	erasers []namedEraser
	now     func() time.Time
}

// New crea il registro per l'app indicata.
func New(app string) *Registry {
	return &Registry{app: app, now: time.Now}
}

// Export aggiunge una sezione all'esportazione; l'ordine è quello di registrazione.
func (r *Registry) Export(name string, fn Exporter) *Registry {
	r.exports = append(r.exports, namedExporter{name, fn})
	return r
}

// Erase aggiunge un passo di cancellazione. Conviene registrare per ultimo il
// profilo, così una cancellazione interrotta lascia l'utente in grado di riprovare.
func (r *Registry) Erase(name string, fn Eraser) *Registry {
	r.erasers = append(r.erasers, namedEraser{name, fn})
	return r
}

// Archive è il contenuto del file di esportazione.
type Archive struct {
	App         string         `json:"app"`
	Subject     string         `json:"subject"`
	GeneratedAt time.Time      `json:"generated_at"`
	Sections    map[string]any `json:"sections"`
}

// BuildExport raccoglie tutte le sezioni; si ferma al primo errore, perché un
// export incompleto presentato come completo sarebbe peggio di un errore.
func (r *Registry) BuildExport(ctx context.Context, subject string) (*Archive, error) {
	if strings.TrimSpace(subject) == "" {
		return nil, errors.New("privacyx: soggetto mancante")
	}
	a := &Archive{App: r.app, Subject: subject, GeneratedAt: r.now().UTC(), Sections: make(map[string]any, len(r.exports))}
	for _, e := range r.exports {
		v, err := e.fn(ctx, subject)
		if err != nil {
			return nil, fmt.Errorf("privacyx: sezione %q: %w", e.name, err)
		}
		a.Sections[e.name] = v
	}
	return a, nil
}

// ErasureReport dice quali passi sono stati completati.
type ErasureReport struct {
	Subject   string   `json:"subject"`
	Completed []string `json:"completed"`
	Failed    string   `json:"failed,omitempty"`
}

// EraseAll esegue i passi in ordine e si ferma al primo errore: il report dice
// dove ripartire. I passi sono idempotenti, quindi basta richiamare EraseAll.
func (r *Registry) EraseAll(ctx context.Context, subject string) (ErasureReport, error) {
	rep := ErasureReport{Subject: subject, Completed: []string{}}
	if strings.TrimSpace(subject) == "" {
		return rep, errors.New("privacyx: soggetto mancante")
	}
	for _, e := range r.erasers {
		if err := e.fn(ctx, subject); err != nil {
			rep.Failed = e.name
			return rep, fmt.Errorf("privacyx: cancellazione %q: %w", e.name, err)
		}
		rep.Completed = append(rep.Completed, e.name)
	}
	return rep, nil
}

// SubjectFunc restituisce l'identificativo dell'utente autenticato.
type SubjectFunc func(*http.Request) (string, bool)

// ExportHandler risponde a GET con il file JSON da scaricare
// ("dati-<app>-AAAAMMGG.json"), mai salvato in cache.
func (r *Registry) ExportHandler(subject SubjectFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "metodo non consentito", http.StatusMethodNotAllowed)
			return
		}
		id, ok := subject(req)
		if !ok || id == "" {
			http.Error(w, "accesso richiesto", http.StatusUnauthorized)
			return
		}
		a, err := r.BuildExport(req.Context(), id)
		if err != nil {
			http.Error(w, "esportazione non riuscita, riprova più tardi", http.StatusInternalServerError)
			return
		}
		name := fmt.Sprintf("dati-%s-%s.json", safeName(r.app), a.GeneratedAt.Format("20060102"))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		w.Header().Set("Cache-Control", "no-store")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(a)
	})
}

func safeName(s string) string {
	var b strings.Builder
	for _, c := range strings.ToLower(s) {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' {
			b.WriteRune(c)
		} else {
			b.WriteByte('-')
		}
	}
	if b.Len() == 0 {
		return "app"
	}
	return b.String()
}

// Pseudonym restituisce un identificativo stabile e non reversibile per value
// (es. "utente-3f9a12c4b7"), da usare al posto di nome o email nei dati che
// vanno conservati dopo la cancellazione. Con lo stesso secret lo stesso valore
// dà sempre lo stesso pseudonimo; senza il secret non si risale al valore.
func Pseudonym(secret, prefix, value string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(strings.ToLower(strings.TrimSpace(value))))
	if prefix == "" {
		prefix = "utente"
	}
	return prefix + "-" + hex.EncodeToString(m.Sum(nil))[:10]
}

// Retention descrive per quanto si conserva un tipo di dato. Con Field e After
// diventa un indice TTL di MongoDB (mongox.EnsureRetention): i documenti
// spariscono da soli dopo After a partire dalla data in Field.
type Retention struct {
	// Collection su cui vale la regola.
	Collection string
	// Field è il campo data da cui parte il conteggio (es. "created_at").
	Field string
	// After è il tempo di conservazione.
	After time.Duration
	// Reason spiega il perché, per l'informativa (es. "sicurezza degli accessi").
	Reason string
}

// Validate controlla che la regola sia completa.
func (r Retention) Validate() error {
	switch {
	case r.Collection == "":
		return errors.New("privacyx: Retention senza Collection")
	case r.Field == "":
		return fmt.Errorf("privacyx: Retention di %s senza Field", r.Collection)
	case r.After < time.Hour:
		return fmt.Errorf("privacyx: Retention di %s con durata troppo breve (%s)", r.Collection, r.After)
	}
	return nil
}
