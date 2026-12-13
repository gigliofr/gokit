package httpx

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// BearerToken estrae il token da "Authorization: Bearer <token>" ("" se assente).
func BearerToken(r *http.Request) string {
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(h) > 7 && strings.EqualFold(h[:7], "Bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

// ClientIP restituisce l'IP del client.
//
// Con trustProxy=false usa solo RemoteAddr (corretto senza proxy davanti o dopo
// mw.RealIP, che riscrive RemoteAddr).
//
// Con trustProxy=true parte dall'IP che si è collegato al proxy (Traefik di Coolify):
// l'ultimo valore valido di X-Forwarded-For, perché i precedenti li scrive il client,
// oppure X-Real-IP, oppure RemoteAddr. Se quell'IP appartiene a Cloudflare
// (IsCloudflare) restituisce CF-Connecting-IP; altrimenti restituisce l'IP stesso.
//
// CF-Connecting-IP non viene mai accettato da chi non è Cloudflare: se l'origine è
// raggiungibile anche direttamente (porte del proxy aperte su Internet), chiunque
// potrebbe impostarlo a piacere e aggirare i limiti di frequenza basati sull'IP.
// Resta necessario che il proxy davanti all'app sovrascriva X-Forwarded-For con l'IP
// reale (comportamento predefinito di Traefik senza forwardedHeaders.trustedIPs).
func ClientIP(r *http.Request, trustProxy bool) string {
	if trustProxy {
		if peer, ok := proxyPeer(r); ok {
			if IsCloudflare(peer) {
				if cf, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("CF-Connecting-IP"))); err == nil {
					return cf.Unmap().String()
				}
			}
			return peer.Unmap().String()
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return strings.TrimSpace(host)
}

// proxyPeer è l'IP che si è collegato al proxy: l'ultimo valore valido di
// X-Forwarded-For, poi X-Real-IP, poi RemoteAddr.
func proxyPeer(r *http.Request) (netip.Addr, bool) {
	if xff := r.Header.Values("X-Forwarded-For"); len(xff) > 0 {
		parts := strings.Split(strings.Join(xff, ","), ",")
		for i := len(parts) - 1; i >= 0; i-- {
			if ip, err := netip.ParseAddr(strings.TrimSpace(parts[i])); err == nil {
				return ip, true
			}
		}
	}
	if ip, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("X-Real-IP"))); err == nil {
		return ip, true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip, err := netip.ParseAddr(strings.TrimSpace(host)); err == nil {
		return ip, true
	}
	return netip.Addr{}, false
}
