package logx

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"time"

	"github.com/gigliofr/gokit/httpx"
)

// RequestIDHeader è l'intestazione letta e restituita con l'ID della richiesta.
const RequestIDHeader = "X-Request-ID"

type ctxKey int

const (
	loggerKey ctxKey = iota
	requestIDKey
)

var validRequestID = regexp.MustCompile(`^[A-Za-z0-9._\-]{1,64}$`)

// MiddlewareOptions configura Middleware.
type MiddlewareOptions struct {
	// SkipPaths non vengono registrati se la risposta è < 400 (es. "/healthz").
	SkipPaths []string
	// TrustProxy usa CF-Connecting-IP / X-Forwarded-For per l'IP (vedi httpx.ClientIP).
	TrustProxy bool
}

// Middleware assegna un ID a ogni richiesta (riusa X-Request-ID se valido),
// mette nel contesto un logger con quel campo e registra una riga per richiesta:
// metodo, percorso (senza query, che può contenere token), stato, byte, durata
// e IP anonimizzato. Livello: info < 400, warn 4xx, error 5xx.
func Middleware(l *slog.Logger, o MiddlewareOptions) func(http.Handler) http.Handler {
	if l == nil {
		l = slog.Default()
	}
	skip := make(map[string]bool, len(o.SkipPaths))
	for _, p := range o.SkipPaths {
		skip[p] = true
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			id := r.Header.Get(RequestIDHeader)
			if !validRequestID.MatchString(id) {
				id = newRequestID()
			}
			w.Header().Set(RequestIDHeader, id)
			rl := l.With("request_id", id)
			ctx := context.WithValue(r.Context(), requestIDKey, id)
			ctx = context.WithValue(ctx, loggerKey, rl)

			rec := &recorder{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(rec, r.WithContext(ctx))

			if skip[r.URL.Path] && rec.status < 400 {
				return
			}
			level := slog.LevelInfo
			switch {
			case rec.status >= 500:
				level = slog.LevelError
			case rec.status >= 400:
				level = slog.LevelWarn
			}
			rl.LogAttrs(ctx, level, "richiesta HTTP",
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.Int("status", rec.status),
				slog.Int64("bytes", rec.bytes),
				slog.Int64("duration_ms", time.Since(start).Milliseconds()),
				slog.String("ip", httpx.ClientIP(r, o.TrustProxy)),
			)
		})
	}
}

// FromContext restituisce il logger della richiesta, o quello predefinito.
func FromContext(ctx context.Context) *slog.Logger {
	if l, ok := ctx.Value(loggerKey).(*slog.Logger); ok {
		return l
	}
	return slog.Default()
}

// WithContext mette l (ad esempio arricchito con l'utente) nel contesto.
func WithContext(ctx context.Context, l *slog.Logger) context.Context {
	return context.WithValue(ctx, loggerKey, l)
}

// RequestID restituisce l'ID della richiesta in corso, o "".
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey).(string)
	return id
}

func newRequestID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// recorder cattura stato e byte senza nascondere le interfacce opzionali.
type recorder struct {
	http.ResponseWriter
	status      int
	bytes       int64
	wroteHeader bool
}

func (r *recorder) WriteHeader(code int) {
	if !r.wroteHeader {
		r.status, r.wroteHeader = code, true
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *recorder) Write(b []byte) (int, error) {
	r.wroteHeader = true
	n, err := r.ResponseWriter.Write(b)
	r.bytes += int64(n)
	return n, err
}

// Unwrap permette a http.ResponseController di raggiungere il writer originale.
func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// Flush mantiene lo streaming (SSE) per chi usa w.(http.Flusher).
func (r *recorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Hijack mantiene i WebSocket per chi usa w.(http.Hijacker).
func (r *recorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := r.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, errors.New("logx: Hijack non supportato")
}
