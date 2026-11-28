package logx

import (
	"context"
	"log/slog"
	"net"
	"regexp"
	"strings"
)

// Redacted sostituisce il valore delle chiavi sensibili.
const Redacted = "[REDACTED]"

// defaultSensitive sono sottostringhe di chiave che fanno oscurare il valore.
var defaultSensitive = []string{"password", "passwd", "secret", "token", "authorization", "cookie", "api_key", "apikey", "private_key"}

// exactSensitive sono chiavi oscurate solo se coincidono (evita falsi positivi come "footprint").
var exactSensitive = map[string]bool{"otp": true, "totp": true, "otp_code": true, "totp_code": true, "pin": true}

// ipKeys sono le chiavi il cui valore è un indirizzo IP da anonimizzare.
var ipKeys = map[string]bool{"ip": true, "client_ip": true, "remote_addr": true, "remote_ip": true, "ip_address": true}

var (
	emailRe  = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	bearerRe = regexp.MustCompile(`(?i)\b(bearer)\s+[A-Za-z0-9._~+/=\-]+`)
	jwtRe    = regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]+\.[A-Za-z0-9_\-]+\.[A-Za-z0-9_\-]+`)
	// URI di connessione con credenziali, es. mongodb+srv://utente:password@host.
	credURIRe = regexp.MustCompile(`([a-z][a-z0-9+.\-]*://)[^/\s:@]+:[^/\s@]+@`)
)

// RedactHandler maschera dati personali e segreti prima di passare il record
// all'handler successivo:
//   - chiavi sensibili (password, token, cookie, ...) → "[REDACTED]";
//   - chiavi IP (ip, client_ip, remote_addr, ...) → IP anonimizzato;
//   - in ogni stringa, compreso il messaggio: email mascherate, token Bearer,
//     JWT e credenziali dentro gli URI.
type RedactHandler struct {
	next      slog.Handler
	sensitive []string
}

// NewRedactHandler avvolge h; extraKeys si aggiungono alle chiavi sensibili predefinite.
func NewRedactHandler(h slog.Handler, extraKeys ...string) *RedactHandler {
	s := append([]string(nil), defaultSensitive...)
	for _, k := range extraKeys {
		if k = strings.ToLower(strings.TrimSpace(k)); k != "" {
			s = append(s, k)
		}
	}
	return &RedactHandler{next: h, sensitive: s}
}

// Enabled implementa slog.Handler.
func (h *RedactHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return h.next.Enabled(ctx, l)
}

// Handle implementa slog.Handler.
func (h *RedactHandler) Handle(ctx context.Context, r slog.Record) error {
	nr := slog.NewRecord(r.Time, r.Level, RedactString(r.Message), r.PC)
	r.Attrs(func(a slog.Attr) bool {
		nr.AddAttrs(h.attr(a))
		return true
	})
	return h.next.Handle(ctx, nr)
}

// WithAttrs implementa slog.Handler.
func (h *RedactHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	red := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		red[i] = h.attr(a)
	}
	return &RedactHandler{next: h.next.WithAttrs(red), sensitive: h.sensitive}
}

// WithGroup implementa slog.Handler.
func (h *RedactHandler) WithGroup(name string) slog.Handler {
	return &RedactHandler{next: h.next.WithGroup(name), sensitive: h.sensitive}
}

func (h *RedactHandler) isSensitive(key string) bool {
	k := strings.ToLower(key)
	if exactSensitive[k] {
		return true
	}
	for _, s := range h.sensitive {
		if strings.Contains(k, s) {
			return true
		}
	}
	return false
}

func (h *RedactHandler) attr(a slog.Attr) slog.Attr {
	a.Value = a.Value.Resolve()
	if a.Value.Kind() == slog.KindGroup {
		g := a.Value.Group()
		red := make([]any, len(g))
		for i, ga := range g {
			red[i] = h.attr(ga)
		}
		return slog.Group(a.Key, red...)
	}
	if h.isSensitive(a.Key) {
		return slog.String(a.Key, Redacted)
	}
	if ipKeys[strings.ToLower(a.Key)] {
		return slog.String(a.Key, AnonymizeIP(a.Value.String()))
	}
	switch a.Value.Kind() {
	case slog.KindString:
		return slog.String(a.Key, RedactString(a.Value.String()))
	case slog.KindAny:
		if err, ok := a.Value.Any().(error); ok && err != nil {
			return slog.String(a.Key, RedactString(err.Error()))
		}
	}
	return a
}

// RedactString maschera email, token Bearer, JWT e credenziali negli URI.
func RedactString(s string) string {
	if s == "" {
		return s
	}
	if strings.Contains(s, "://") {
		s = credURIRe.ReplaceAllString(s, "${1}"+Redacted+"@")
	}
	if strings.Contains(s, "eyJ") {
		s = jwtRe.ReplaceAllString(s, Redacted)
	}
	s = bearerRe.ReplaceAllString(s, "${1} "+Redacted)
	if strings.Contains(s, "@") {
		s = emailRe.ReplaceAllStringFunc(s, MaskEmail)
	}
	return s
}

// MaskEmail lascia la prima lettera e il dominio: "mario.rossi@example.com" → "m***@example.com".
func MaskEmail(email string) string {
	at := strings.LastIndexByte(email, '@')
	if at <= 0 {
		return email
	}
	return email[:1] + "***" + email[at:]
}

// AnonymizeIP azzera l'ultimo byte degli IPv4 e tiene il /48 degli IPv6
// (come fa Google Analytics): abbastanza per capire rete e provenienza,
// non per identificare la persona. Accetta anche "host:porta".
func AnonymizeIP(s string) string {
	host := s
	if h, _, err := net.SplitHostPort(s); err == nil {
		host = h
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	if ip == nil {
		return s
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.Mask(net.CIDRMask(24, 32)).String()
	}
	return ip.Mask(net.CIDRMask(48, 128)).String()
}
