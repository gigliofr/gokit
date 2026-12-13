package mw

import (
	"net"
	"net/http"

	"github.com/gigliofr/gokit/httpx"
)

// RealIP riscrive r.RemoteAddr con l'IP del client ricavato da
// httpx.ClientIP(r, true): l'ultimo X-Forwarded-For, sostituito da CF-Connecting-IP
// solo se la richiesta arriva da un IP di Cloudflare.
// Sostituisce chi/middleware.RealIP, che usa il primo valore di
// X-Forwarded-For (scelto dal client, quindi falsificabile).
// Da usare dietro un proxy che sovrascrive X-Forwarded-For (Traefik di Coolify).
func RealIP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ip := httpx.ClientIP(r, true); ip != "" {
			r.RemoteAddr = net.JoinHostPort(ip, "0")
		}
		next.ServeHTTP(w, r)
	})
}
