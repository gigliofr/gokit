package privacyx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestExportAndHandler(t *testing.T) {
	r := New("Quota Zero").
		Export("profilo", func(_ context.Context, id string) (any, error) {
			return map[string]string{"id": id, "email": "a@b.it"}, nil
		}).
		Export("spese", func(_ context.Context, id string) (any, error) { return []int{1, 2}, nil })
	r.now = func() time.Time { return time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC) }

	a, err := r.BuildExport(context.Background(), "u1")
	if err != nil || a.App != "Quota Zero" || len(a.Sections) != 2 {
		t.Fatalf("export: %+v %v", a, err)
	}
	if _, err := r.BuildExport(context.Background(), " "); err == nil {
		t.Fatal("soggetto vuoto accettato")
	}

	h := r.ExportHandler(func(req *http.Request) (string, bool) {
		return req.Header.Get("X-User"), req.Header.Get("X-User") != ""
	})
	rw := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/me/export", nil)
	req.Header.Set("X-User", "u1")
	h.ServeHTTP(rw, req)
	if rw.Code != 200 || rw.Header().Get("Cache-Control") != "no-store" || rw.Header().Get("Content-Disposition") != `attachment; filename="dati-quota-zero-20261129.json"` {
		t.Fatalf("risposta export errata: %d %v", rw.Code, rw.Header())
	}
	var got Archive
	if err := json.Unmarshal(rw.Body.Bytes(), &got); err != nil || got.Subject != "u1" {
		t.Fatalf("JSON export: %v %+v", err, got)
	}

	rw = httptest.NewRecorder()
	h.ServeHTTP(rw, httptest.NewRequest("GET", "/me/export", nil))
	if rw.Code != http.StatusUnauthorized {
		t.Fatalf("senza utente: %d", rw.Code)
	}
	rw = httptest.NewRecorder()
	h.ServeHTTP(rw, httptest.NewRequest("POST", "/me/export", nil))
	if rw.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST: %d", rw.Code)
	}
}

func TestExportErrorStops(t *testing.T) {
	r := New("x").Export("rotta", func(context.Context, string) (any, error) { return nil, errors.New("db giù") })
	if _, err := r.BuildExport(context.Background(), "u"); err == nil || !strings.Contains(err.Error(), "rotta") {
		t.Fatalf("errore della sezione da propagare: %v", err)
	}
	h := r.ExportHandler(func(*http.Request) (string, bool) { return "u", true })
	rw := httptest.NewRecorder()
	h.ServeHTTP(rw, httptest.NewRequest("GET", "/", nil))
	if rw.Code != 500 || strings.Contains(rw.Body.String(), "db giù") {
		t.Fatalf("errore interno esposto o codice errato: %d %s", rw.Code, rw.Body.String())
	}
}

func TestEraseAllStopsAndResumes(t *testing.T) {
	done := map[string]bool{}
	fail := true
	step := func(name string) Eraser {
		return func(context.Context, string) error { done[name] = true; return nil }
	}
	r := New("x").
		Erase("sessioni", step("sessioni")).
		Erase("documenti", func(context.Context, string) error {
			if fail {
				return errors.New("storage giù")
			}
			done["documenti"] = true
			return nil
		}).
		Erase("profilo", step("profilo"))

	rep, err := r.EraseAll(context.Background(), "u1")
	if err == nil || rep.Failed != "documenti" || len(rep.Completed) != 1 || done["profilo"] {
		t.Fatalf("doveva fermarsi a documenti senza toccare il profilo: %+v %v", rep, err)
	}
	fail = false
	rep, err = r.EraseAll(context.Background(), "u1")
	if err != nil || len(rep.Completed) != 3 || !done["profilo"] {
		t.Fatalf("ripetendo deve completare: %+v %v", rep, err)
	}
	if _, err := r.EraseAll(context.Background(), ""); err == nil {
		t.Fatal("soggetto vuoto accettato")
	}
}

func TestPseudonym(t *testing.T) {
	a := Pseudonym("segreto", "", "Mario.Rossi@example.com ")
	b := Pseudonym("segreto", "", "mario.rossi@example.com")
	c := Pseudonym("altro", "", "mario.rossi@example.com")
	if a != b || a == c || !strings.HasPrefix(a, "utente-") || len(a) != len("utente-")+10 {
		t.Fatalf("pseudonimi: %s %s %s", a, b, c)
	}
	if strings.Contains(a, "mario") {
		t.Fatal("lo pseudonimo non deve contenere il valore")
	}
	if p := Pseudonym("s", "condomino", "x"); !strings.HasPrefix(p, "condomino-") {
		t.Fatalf("prefisso ignorato: %s", p)
	}
}

func TestRetentionValidate(t *testing.T) {
	ok := Retention{Collection: "audit", Field: "created_at", After: 90 * 24 * time.Hour}
	if ok.Validate() != nil {
		t.Fatal("regola valida rifiutata")
	}
	for _, bad := range []Retention{{Field: "f", After: time.Hour}, {Collection: "c", After: time.Hour}, {Collection: "c", Field: "f", After: time.Minute}} {
		if bad.Validate() == nil {
			t.Fatalf("regola non valida accettata: %+v", bad)
		}
	}
}

func TestRenderPolicy(t *testing.T) {
	p := Policy{
		App:        "Visto Easy",
		URL:        "https://visto-easy.example",
		Controller: Party{Name: "Agenzia Esempio Srl", Email: "privacy@agenzia.example"},
		Processor:  &Party{Name: "Francesco Giglio", Email: "dev@example.it"},
		Data:       []string{"dati del passaporto"},
		Purposes:   []Purpose{{What: "gestire la richiesta di visto", LegalBasis: "esecuzione di un contratto (art. 6.1.b)"}},
		Recipients: []Recipient{{Name: "MongoDB Inc.", Role: "database", Country: "UE"}, {Name: "Cloudflare Inc.", Role: "rete e sicurezza", Country: "USA", Safeguards: "Data Privacy Framework"}},
		Retention:  []RetentionText{{What: "pratiche", Period: "10 anni"}},
		Cookies:    []Cookie{{Name: "refresh_token", Purpose: "mantenere l'accesso", Duration: "7 giorni", Technical: true}},
		ExportURL:  "https://visto-easy.example/account/export",
		UpdatedAt:  "29 novembre 2026",
	}
	var buf bytes.Buffer
	if err := RenderPolicy(&buf, p); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{"Agenzia Esempio Srl", "responsabile del trattamento (art. 28 GDPR)", "Data Privacy Framework", "tecnico, non richiede consenso", "garanteprivacy.it", "29 novembre 2026", "/account/export"} {
		if !strings.Contains(out, want) {
			t.Errorf("manca %q nell'informativa", want)
		}
	}
	if strings.Contains(out, "Elimina il tuo account") {
		t.Error("senza DeleteURL non va mostrato il link di cancellazione")
	}

	// I testi vengono escapati.
	p.App = `<script>alert(1)</script>`
	buf.Reset()
	_ = RenderPolicy(&buf, p)
	if strings.Contains(buf.String(), "<script>alert") {
		t.Fatal("HTML non escapato")
	}

	if err := RenderPolicy(&buf, Policy{App: "x"}); err == nil {
		t.Fatal("informativa incompleta accettata")
	}
}
