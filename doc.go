// Package gokit raccoglie le logiche comuni ai progetti Go di gigliofr
// (heroquest-studio, mana-wise, qr-menu, quota-zero, visto-easy).
//
// Ogni sottopackage è indipendente: un progetto importa solo ciò che usa e
// compila solo le dipendenze di quei package.
//
//   - envx:   lettura di variabili d'ambiente tipizzate e file .env
//   - mongox: connessione MongoDB con ping, timeout e creazione indici
//   - httpx:  risposte/decodifica JSON, IP client, avvio server con graceful shutdown
//   - mw:     middleware HTTP (header di sicurezza, CORS, rate limit, IP reale, recover)
//   - authx:  JWT access/refresh, hash password bcrypt, token casuali
//     (authx/session: cookie firmati, refresh token HttpOnly, CSRF;
//     authx/onetime: link monouso; authx/lockout: blocco dopo troppi tentativi;
//     authx/totp: codici per le app di autenticazione)
//   - oauthx: accesso con Google, Discord, GitHub o qualunque provider OIDC
//   - logx:   log strutturati con slog e mascheramento dei dati personali
//   - privacyx: diritti GDPR (export, cancellazione), pseudonimi, conservazione, informativa
//   - mailx:  email via Resend o SMTP
//   - notifyx: Telegram e avvisi operativi
//   - contentx: pagine, template email e banner da content-hub, con cache e copia di riserva
//   - analyticsx: visite ed eventi verso site-analytics (Cloudflare), senza cookie
//   - storagex: file locali con nomi sicuri e scrittura atomica
//     (il modulo separato storagex/s3 firma gli URL S3/MinIO)
package gokit
