// Package logx configura log/slog in modo uniforme per tutte le app: JSON in
// produzione e testo leggibile in sviluppo, livello da variabile d'ambiente,
// campi fissi app/env e mascheramento automatico dei dati personali e dei segreti.
//
//	logger := logx.Setup("mia-app") // anche log.Printf passa da qui
//	r.Use(logx.Middleware(logger, logx.MiddlewareOptions{SkipPaths: []string{"/healthz"}}))
//	logx.FromContext(r.Context()).Info("ordine creato", "id", id)
package logx

import (
	"io"
	"log/slog"
	"os"
	"strings"
)

// Options configura il logger.
type Options struct {
	// App e Env diventano i campi "app" e "env" di ogni riga.
	App string
	Env string
	// Level è il livello minimo registrato.
	Level slog.Level
	// JSON sceglie il formato JSON (per Loki/Grafana) invece del testo.
	JSON bool
	// Output è dove si scrive; nil vale os.Stdout.
	Output io.Writer
	// AddSource aggiunge file e riga di chi ha scritto il log.
	AddSource bool
	// RedactKeys aggiunge chiavi da oscurare a quelle predefinite
	// (password, secret, token, authorization, cookie, api_key...).
	RedactKeys []string
	// NoRedact disattiva il mascheramento (solo per test o casi particolari).
	NoRedact bool
}

// New crea un logger con le opzioni date.
func New(o Options) *slog.Logger {
	out := o.Output
	if out == nil {
		out = os.Stdout
	}
	ho := &slog.HandlerOptions{Level: o.Level, AddSource: o.AddSource}
	var h slog.Handler
	if o.JSON {
		h = slog.NewJSONHandler(out, ho)
	} else {
		h = slog.NewTextHandler(out, ho)
	}
	if !o.NoRedact {
		h = NewRedactHandler(h, o.RedactKeys...)
	}
	var attrs []any
	if o.App != "" {
		attrs = append(attrs, "app", o.App)
	}
	if o.Env != "" {
		attrs = append(attrs, "env", o.Env)
	}
	return slog.New(h).With(attrs...)
}

// FromEnv crea il logger leggendo:
//   - LOG_LEVEL: debug | info | warn | error (predefinito info);
//   - LOG_FORMAT: json | text (predefinito json se ENVIRONMENT è production o staging, altrimenti text);
//   - ENVIRONMENT: finisce nel campo "env".
func FromEnv(app string) *slog.Logger {
	env := strings.ToLower(strings.TrimSpace(os.Getenv("ENVIRONMENT")))
	format := strings.ToLower(strings.TrimSpace(os.Getenv("LOG_FORMAT")))
	json := format == "json" || (format == "" && (env == "production" || env == "staging"))
	return New(Options{
		App:   app,
		Env:   env,
		Level: ParseLevel(os.Getenv("LOG_LEVEL")),
		JSON:  json,
	})
}

// Setup crea il logger con FromEnv e lo rende predefinito: slog.Info e anche
// i vecchi log.Printf passano dallo stesso handler (formato e mascheramento).
func Setup(app string) *slog.Logger {
	l := FromEnv(app)
	slog.SetDefault(l)
	return l
}

// ParseLevel converte "debug", "info", "warn"/"warning", "error" nel livello slog;
// un valore vuoto o sconosciuto vale info.
func ParseLevel(s string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
