package logx

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func jsonLogger(buf *bytes.Buffer) *slog.Logger {
	return New(Options{App: "test", Env: "production", JSON: true, Output: buf, Level: slog.LevelDebug})
}

func lastLine(t *testing.T, buf *bytes.Buffer) map[string]any {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	var m map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &m); err != nil {
		t.Fatalf("riga non JSON: %v\n%s", err, buf.String())
	}
	return m
}

func TestRedaction(t *testing.T) {
	var buf bytes.Buffer
	l := jsonLogger(&buf)
	l.Info("login di mario.rossi@example.com con Bearer abc.def-123",
		"password", "segreta",
		"refresh_token", "xyz",
		"Authorization", "Bearer qqq",
		"ip", "93.44.12.201:5050",
		"email", "anna@example.org",
		"uri", "mongodb+srv://utente:pw@cluster0.example.net/db",
		"jwt", "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2lnbmF0dXJl",
		"err", errors.New("utente luca@example.it non trovato"),
		slog.Group("user", "email", "g@x.io", "api_key", "k"),
		"count", 3,
		"otp", "123456",
		"footprint", "ok",
	)
	m := lastLine(t, &buf)
	want := map[string]any{
		"msg":           "login di m***@example.com con Bearer [REDACTED]",
		"password":      Redacted,
		"refresh_token": Redacted,
		"Authorization": Redacted,
		"ip":            "93.44.12.0",
		"email":         "a***@example.org",
		"uri":           "mongodb+srv://[REDACTED]@cluster0.example.net/db",
		"jwt":           Redacted,
		"err":           "utente l***@example.it non trovato",
		"count":         float64(3),
		"otp":           Redacted,
		"footprint":     "ok",
		"app":           "test",
		"env":           "production",
	}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("%s = %#v, atteso %#v", k, m[k], v)
		}
	}
	u := m["user"].(map[string]any)
	if u["email"] != "g***@x.io" || u["api_key"] != Redacted {
		t.Errorf("gruppo non mascherato: %v", u)
	}
}

func TestWithAttrsRedacted(t *testing.T) {
	var buf bytes.Buffer
	l := jsonLogger(&buf).With("session_cookie", "abc", "owner", "z@z.it").WithGroup("g")
	l.Info("ok", "x", 1)
	m := lastLine(t, &buf)
	if m["session_cookie"] != Redacted || m["owner"] != "z***@z.it" {
		t.Errorf("With non mascherato: %v", m)
	}
}

func TestExtraKeysAndNoRedact(t *testing.T) {
	var buf bytes.Buffer
	New(Options{JSON: true, Output: &buf, RedactKeys: []string{"iban"}}).Info("x", "iban_cliente", "IT60X")
	if m := lastLine(t, &buf); m["iban_cliente"] != Redacted {
		t.Errorf("chiave extra non mascherata: %v", m)
	}
	buf.Reset()
	New(Options{JSON: true, Output: &buf, NoRedact: true}).Info("x", "password", "p")
	if m := lastLine(t, &buf); m["password"] != "p" {
		t.Errorf("NoRedact ignorato: %v", m)
	}
}

func TestAnonymizeIP(t *testing.T) {
	cases := map[string]string{
		"1.2.3.4":                    "1.2.3.0",
		"1.2.3.4:443":                "1.2.3.0",
		"2001:db8:abcd:12:1:2:3:4":   "2001:db8:abcd::",
		"[2001:db8:abcd:12::1]:8080": "2001:db8:abcd::",
		"non-un-ip":                  "non-un-ip",
		"":                           "",
	}
	for in, want := range cases {
		if got := AnonymizeIP(in); got != want {
			t.Errorf("AnonymizeIP(%q) = %q, atteso %q", in, got, want)
		}
	}
}

func TestParseLevelAndFromEnv(t *testing.T) {
	if ParseLevel("WARNING") != slog.LevelWarn || ParseLevel("debug") != slog.LevelDebug || ParseLevel("boh") != slog.LevelInfo || ParseLevel("error") != slog.LevelError {
		t.Fatal("ParseLevel errato")
	}
	t.Setenv("ENVIRONMENT", "production")
	t.Setenv("LOG_LEVEL", "warn")
	t.Setenv("LOG_FORMAT", "")
	l := FromEnv("app")
	if l.Enabled(nil, slog.LevelInfo) || !l.Enabled(nil, slog.LevelWarn) { //nolint:staticcheck
		t.Fatal("livello da LOG_LEVEL non applicato")
	}
	if _, ok := l.Handler().(*RedactHandler); !ok {
		t.Fatal("mascheramento assente")
	}
}

func TestSetupRedirectsStdLog(t *testing.T) {
	old := slog.Default()
	defer slog.SetDefault(old)
	var buf bytes.Buffer
	slog.SetDefault(jsonLogger(&buf))
	log.Printf("reset inviato a %s", "x@y.com")
	if m := lastLine(t, &buf); m["msg"] != "reset inviato a x***@y.com" {
		t.Errorf("log.Printf non passa dal logger: %v", m)
	}
}

func TestMiddleware(t *testing.T) {
	var buf bytes.Buffer
	l := jsonLogger(&buf)
	var seenID string
	h := Middleware(l, MiddlewareOptions{SkipPaths: []string{"/healthz"}})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenID = RequestID(r.Context())
		FromContext(r.Context()).Info("dentro")
		if r.URL.Path == "/boom" {
			http.Error(w, "x", 500)
			return
		}
		_, _ = w.Write([]byte("ciao"))
	}))

	req := httptest.NewRequest("GET", "/ordini?token=segreto", nil)
	req.RemoteAddr = "10.1.2.3:999"
	req.Header.Set(RequestIDHeader, "abc-123")
	rw := httptest.NewRecorder()
	h.ServeHTTP(rw, req)
	if seenID != "abc-123" || rw.Header().Get(RequestIDHeader) != "abc-123" {
		t.Fatalf("request id non propagato: %q", seenID)
	}
	m := lastLine(t, &buf)
	if m["path"] != "/ordini" || m["status"] != float64(200) || m["bytes"] != float64(4) || m["ip"] != "10.1.2.0" || m["request_id"] != "abc-123" || m["level"] != "INFO" {
		t.Errorf("riga richiesta errata: %v", m)
	}
	if strings.Contains(buf.String(), "segreto") {
		t.Error("la query string non deve finire nei log")
	}
	lines := strings.Count(buf.String(), "\n")
	if lines != 2 {
		t.Errorf("attese 2 righe (dentro + richiesta), trovate %d", lines)
	}

	buf.Reset()
	req = httptest.NewRequest("GET", "/boom", nil)
	req.Header.Set(RequestIDHeader, "<script>")
	rw = httptest.NewRecorder()
	h.ServeHTTP(rw, req)
	m = lastLine(t, &buf)
	if m["level"] != "ERROR" || m["status"] != float64(500) || m["request_id"] == "<script>" || len(m["request_id"].(string)) != 16 {
		t.Errorf("errore 500 o id non valido gestiti male: %v", m)
	}

	buf.Reset()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/healthz", nil))
	if strings.Contains(buf.String(), "richiesta HTTP") {
		t.Error("/healthz andava saltato")
	}
}

func TestFromContextDefault(t *testing.T) {
	if FromContext(httptest.NewRequest("GET", "/", nil).Context()) != slog.Default() {
		t.Fatal("senza middleware deve tornare slog.Default()")
	}
}

func TestRecorderFlusher(t *testing.T) {
	h := Middleware(slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), MiddlewareOptions{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := w.(http.Flusher); !ok {
			t.Error("il writer deve restare un Flusher")
		}
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("ResponseController.Flush: %v", err)
		}
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
}
