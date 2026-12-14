package mailx

import (
	"os"
	"strconv"
	"strings"
)

// FromEnv sceglie il provider dalle variabili d'ambiente:
//
//  1. Resend se RESEND_API_KEY è impostata (mittente: RESEND_FROM_EMAIL o MAIL_FROM);
//  2. SMTP se SMTP_HOST e MAIL_FROM sono impostate
//     (SMTP_PORT default 587; password da SMTP_PASSWORD, SMTP_PASS o SMTP_KEY);
//  3. con entrambi, un Failover: Resend e, se fallisce o ha esaurito la quota, SMTP
//     (es. Brevo: smtp-relay.brevo.com, porta 587);
//  4. altrimenti Noop.
//
// I campi vuoti di o vengono completati con il mittente letto dall'ambiente.
// Il secondo valore descrive la scelta o cosa manca (per i log di avvio).
func FromEnv(o Options) (Sender, string) {
	resend, whyResend := resendFromEnv(o)
	smtp, whySMTP := smtpFromEnv(o)
	switch {
	case resend != nil && smtp != nil:
		return NewFailover(resend, smtp), "email via Resend, riserva SMTP " + smtp.Host + ":" + strconv.Itoa(smtp.Port)
	case resend != nil:
		return resend, "email via Resend"
	case smtp != nil:
		return smtp, "email via SMTP " + smtp.Host + ":" + strconv.Itoa(smtp.Port)
	case whyResend != "":
		return Noop{}, whyResend
	default:
		return Noop{}, whySMTP
	}
}

func env(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func resendFromEnv(o Options) (*Resend, string) {
	key := env("RESEND_API_KEY")
	if key == "" {
		return nil, ""
	}
	if o.From == "" {
		o.From = env("RESEND_FROM_EMAIL", "MAIL_FROM")
	}
	if o.From == "" {
		return nil, "email disattivate: RESEND_API_KEY senza RESEND_FROM_EMAIL/MAIL_FROM"
	}
	return NewResend(key, o), ""
}

func smtpFromEnv(o Options) (*SMTP, string) {
	host := env("SMTP_HOST")
	if o.From == "" {
		o.From = env("MAIL_FROM", "SMTP_FROM")
	}
	if host == "" || o.From == "" {
		var missing []string
		if host == "" {
			missing = append(missing, "SMTP_HOST")
		}
		if o.From == "" {
			missing = append(missing, "MAIL_FROM")
		}
		return nil, "email disattivate: imposta RESEND_API_KEY oppure " + strings.Join(missing, ", ")
	}
	port, err := strconv.Atoi(env("SMTP_PORT"))
	if err != nil || port <= 0 {
		port = 587
	}
	return NewSMTP(host, port, env("SMTP_USER", "SMTP_USERNAME"), env("SMTP_PASSWORD", "SMTP_PASS", "SMTP_KEY"), o), ""
}
