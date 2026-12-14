# gokit

Librerie Go condivise dai progetti **heroquest-studio**, **mana-wise**, **qr-menu**, **quota-zero**, **visto-easy** e **dev-folio**.
Raccolgono le logiche che finora erano state riscritte, con piccole differenze, in ogni progetto.

```
go get github.com/gigliofr/gokit@v0.3.0
```

Ogni sottopackage è indipendente: si importa solo ciò che serve e si compilano solo le relative dipendenze.

| Package  | Contenuto | Sostituisce |
|----------|-----------|-------------|
| `envx`   | `String`, `First`, `Int`, `Int64`, `Bool`, `Duration`, `List`, `Required`, `LoadDotEnv` | `getEnv`/`envInt`/`envOr`/`firstNonEmpty`/`loadDotEnv` sparsi nei `main.go` |
| `mongox` | `Connect` (timeout, ping sul primario, chiusura se il ping fallisce), `Disconnect`, `Ping`, `EnsureIndexes` | le 5 versioni di `mongo.Connect` + ping |
| `httpx`  | `JSON`, `Error`, `ErrorCode`, `Decode` (limite 1 MiB, campi sconosciuti rifiutati), `BearerToken`, `ClientIP`, `NewServer` (timeout anti-slowloris), `Run` (graceful shutdown) | `writeJSON`/`writeErr`/`decodeJSON`/`extractBearer` e avvio server |
| `mw`     | `SecurityHeaders`, `CORS` (allowlist con `Vary: Origin`), `RateLimit`/`Limiter` (token bucket per chiave), `RealIP`, `Recover` (con hook per gli avvisi) | i middleware scritti a mano, i rate limiter e `chi/middleware.RealIP` |
| `authx`  | `TokenManager` generico JWT HS256 access/refresh (verifica algoritmo, scadenza, issuer, tipo; `jti` sui refresh), `HashPassword`, `CheckPassword`, `SecureToken` | i 3 `TokenManager` e gli helper bcrypt |
| `mailx`  | `Sender` con `Resend` (API HTTP, senza SDK), `SMTP` (STARTTLS o TLS su 465, header anti-injection, Message-ID), `Noop`, `Log`, `Failover` (provider di riserva con attesa per quello che fallisce); `FromEnv` sceglie il provider | i 3 client SMTP e l'SDK Resend |
| `pushx`  | Web Push con VAPID: `FromEnv`, `Send`/`SendAll`, `Notify` su uno `Store` dell'app con pulizia delle iscrizioni scadute, `GenerateKeys` | il dispatcher push di quota-zero |
| `notifyx`| `Telegram`, `Multi`, `Ops` (avvisi operativi: avvio, arresto, errori, panic, `Watch` sulle dipendenze, con deduplica), `Dispatcher` (un evento su email, push, in-app e gruppo con i template di content-hub e le preferenze del destinatario) | il client Telegram e il dispatcher di quota-zero; avvisi prima assenti |
| `storagex` | interfaccia `Storage`, `Local` (scrittura atomica, limite dimensione, estensioni ammesse), `Policy.SafeName`, `ValidKey`, `NewKey`, `ExtFromMIME` | `localfs` di heroquest-studio e `LocalStorage` di quota-zero |
| `authx/totp` | `Generate`, `Validate`, `Code` (RFC 6238, compatibile con le app di autenticazione) | `auth/totp.go` di visto-easy |
| `storagex/s3` | **modulo separato** (richiede Go 1.23): `Presigner` per URL firmati di upload/download su S3/MinIO, `ConfigFromEnv`, `Key`, `SafeFileName` | `storage/presign.go` di visto-easy |
| `logx` | `Setup`/`FromEnv`/`New` (slog JSON in produzione, testo in sviluppo, `LOG_LEVEL`, campi `app`/`env`), `RedactHandler` (oscura password/token/cookie, maschera email, anonimizza IP, toglie credenziali dagli URI), `Middleware` (request ID, una riga per richiesta), `FromContext` | `log.Printf` sparsi, il logger di qr-menu, i log con email e IP in chiaro |
| `authx/session` | `Signer` (cookie firmati HMAC con scadenza), `RefreshCookie` (refresh token in cookie HttpOnly), `CSRF` (controllo origine + token double submit) | i token in `localStorage` di mana-wise, visto-easy e quota-zero; il `Signer` di heroquest-studio |
| `oauthx` | `Provider` estendibile, `Google`, `Discord`, `GitHub`, `NewOIDC`/`DiscoverOIDC` (qualunque IdP OpenID Connect), `NewOAuth2` (provider solo OAuth2), `Flow` (PKCE + state firmato), `ProvidersFromEnv` | `adapters/identity/oauth.go` di heroquest-studio |
| `authx/onetime` | link monouso hashati con scopo e scadenza (`VerifyEmail`, `ResetPassword`, `Invite`, `MagicLink`), `Store` con `Take` atomico, `Memory` | i token di reset/verifica di mana-wise e visto-easy |
| `authx/lockout` | blocco dell'account dopo N fallimenti con raddoppio fino a 24h | il `Limiter` dei login di heroquest-studio |
| `contentx` | client di [content-hub](https://github.com/gigliofr/content-hub): pagine, template email e push e banner con cache, ETag, copia vecchia se il CMS non risponde e snapshot `go:embed`; `Email.Render`, `Push.Render` | i testi legali e i template email scritti nel codice delle app |
| `privacyx` | `Registry` per esportazione dei dati (`Export`, `ExportHandler`) e cancellazione a passi (`Erase`, `EraseAll`), `Pseudonym` per i dati da conservare senza identità, `Retention`, `Policy`/`RenderPolicy` (pagina di informativa artt. 13-14) | le pagine privacy scritte a mano, gli export e le cancellazioni assenti o parziali |
| `analyticsx` | `FromEnv`/`New`, `Middleware` (visite alle pagine HTML, esclusi API, asset, bot, prefetch e frammenti htmx), `Track` (eventi personalizzati), `Flush`, `Close`; invio a blocchi in background verso [site-analytics](https://github.com/gigliofr/site-analytics), senza cookie | le analytics separate per progetto |

## Esempi

```go
// main.go
_ = envx.LoadDotEnv(".env")
client, err := mongox.Connect(ctx, envx.First("MONGODB_URI", "MONGO_URL"), mongox.WithAppName("mia-app"))

r := chi.NewRouter()
r.Use(mw.CORS(mw.CORSOptions{AllowedOrigins: envx.List("CORS_ALLOWED_ORIGINS", nil)}))
r.Use(mw.SecurityHeaders(mw.SecurityOptions{HSTSMaxAge: 31536000}))
r.With(mw.RateLimit(mw.RateLimitOptions{Requests: 10, Window: time.Minute})).Post("/auth/login", login)

ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
defer stop()
log.Fatal(httpx.Run(ctx, httpx.NewServer(":"+envx.String("PORT", "8080"), r), 10*time.Second))
```

```go
// JWT con claims dell'applicazione
type Claims struct {
	UserID string `json:"uid"`
	Role   string `json:"role"`
	authx.BaseClaims // aggiunge "typ" e sub/exp/iat/iss/jti
}

tm, err := authx.NewTokenManager(secret, func() *Claims { return &Claims{} },
	authx.WithIssuer("mia-app"), authx.WithTTL(15*time.Minute, 7*24*time.Hour))
access, refresh, err := tm.IssuePair(func() *Claims { return &Claims{UserID: u.ID, Role: u.Role} })
claims, err := tm.Verify(token, authx.Access) // ErrInvalidToken / ErrWrongTokenType
```

Il formato JSON delle claims resta quello dei progetti (`uid`, `role`, `typ`, …),
quindi i token già emessi restano validi dopo la migrazione.

## Email

```go
mailer, why := mailx.FromEnv(mailx.Options{DefaultSubject: "Notifica", SubjectPrefix: "[MiaApp] "})
log.Println(why) // "email via Resend" | "email via SMTP host:587" | "email via Resend, riserva SMTP host:587" | "email disattivate: ..."
err := mailer.Send("utente@example.com", "Benvenuto", "", "<p>Ciao!</p>") // il testo è ricavato dall'HTML
```

| Variabile | Uso |
|-----------|-----|
| `RESEND_API_KEY`, `RESEND_FROM_EMAIL` | Resend (ha la precedenza) |
| `SMTP_HOST`, `SMTP_PORT` (587), `SMTP_USER`, `SMTP_PASSWORD`/`SMTP_PASS`/`SMTP_KEY`, `MAIL_FROM` | SMTP; con Resend configurato diventa la riserva |

Con entrambi configurati `FromEnv` restituisce un `Failover`: se Resend risponde con un errore o ha esaurito
la quota (piano gratuito: 100 email al giorno, 3.000 al mese) l'email parte via SMTP, e per 5 minuti si usa
direttamente SMTP prima di riprovare Resend. Come riserva gratuita va bene Brevo (300 email al giorno):
`SMTP_HOST=smtp-relay.brevo.com`, `SMTP_PORT=587`, utente e chiave SMTP dal pannello Brevo, mittente verificato
in `MAIL_FROM` (o `SMTP_FROM`, se diverso da quello di Resend in `RESEND_FROM_EMAIL`).
Destinatario o corpo non validi non passano alla riserva: fallirebbero anche lì.

```go
f := mailx.NewFailover(resend, smtp)                                   // o costruito a mano
// avviso quando si passa alla riserva; l'errore può contenere il destinatario, quindi resta nel log
f.OnError = func(p string, err error) { ops.Error("mailx-"+p, "Email: "+p+" non disponibile, uso la riserva", nil) }
```

## Avvisi operativi e Telegram

Ogni app crea un `notifyx.Ops` con `OpsFromEnv("nome-app")` e invia su Telegram:
🟢 avvio, 🟡 arresto, 🔴 errori e dipendenze giù (con ✅ al ritorno), 💥 panic.
Lo stesso avviso non viene ripetuto per 15 minuti.

```go
ops := notifyx.OpsFromEnv("mia-app")              // OPS_TELEGRAM_BOT_TOKEN, OPS_TELEGRAM_CHAT_ID, ENVIRONMENT
ops.Watch(ctx, "MongoDB", time.Minute, store.Ping) // avvisa ai cambi di stato
r.Use(mw.Recover(ops.PanicHook()))
ops.Started(version)
// ...
ops.Stopping("SIGTERM")
```

Per ricevere tutto in un unico posto usa **lo stesso bot e la stessa chat configurati in
Uptime Kuma**: Kuma segnala se il sito è raggiungibile dall'esterno, `Ops` cosa succede
dentro l'app (Mongo giù, panic, riavvii). Le variabili `OPS_*` sono separate da
`TELEGRAM_*`, che le app usano per i messaggi agli utenti (es. il gruppo di quota-zero).

Per creare il bot: @BotFather → `/newbot` → token; aggiungi il bot alla chat o al gruppo,
scrivi un messaggio e leggi il `chat.id` da `https://api.telegram.org/bot<TOKEN>/getUpdates`.

## Notifiche push

`pushx` invia Web Push firmate con VAPID, senza fornitori esterni (PWA su Chrome, Edge, Firefox,
Safari iOS 16.4+ installata nella Home). Le iscrizioni restano nel database dell'app.

```go
push, why := pushx.FromEnv() // nil se mancano le chiavi: tutti i metodi restano utilizzabili
log.Println(why)

// GET /push/key → applicationServerKey per pushManager.subscribe
httpx.JSON(w, 200, map[string]string{"key": push.PublicKey()})

// store implementa ListSubscriptions(ctx, userID) e DeleteSubscription(ctx, endpoint)
res, err := push.Notify(ctx, store, user.ID, pushx.Message{Title: "Nuova rata", Body: "Scade il 31", URL: "/rate"},
	pushx.SendOptions{Topic: "rata", Urgency: pushx.UrgencyHigh}) // le iscrizioni scadute (404/410) vengono eliminate
```

I testi stanno su content-hub (tipo `push`: titolo, testo e link con le variabili `{{.X}}`):

```go
tpl, err := cms.Push(ctx, "nuova-rata", lang)
n, err := tpl.Render(map[string]string{"Mese": "dicembre", "Link": "/rate/" + id}) // link: solo https:// o /percorso
res, err := push.Notify(ctx, store, user.ID, pushx.Message{Title: n.Title, Body: n.Body, URL: n.URL, Tag: "rata"})
```

| Variabile | Uso |
|-----------|-----|
| `VAPID_PUBLIC_KEY`, `VAPID_PRIVATE_KEY` | una coppia per app: `go run github.com/gigliofr/gokit/pushx/cmd/vapidkeys` |
| `VAPID_SUBJECT` | contatto del gestore, `mailto:admin@example.com` o URL https |

Il service worker riceve `{title, body, url, tag, icon, data}` (esempio nella documentazione del package).
Decisione e piano (template push in content-hub, dispatcher multi-canale, failover email):
[content-hub ADR 0002](https://github.com/gigliofr/content-hub/blob/main/docs/adr/0002-notifiche.md).


## Notifiche agli utenti (dispatcher)

`notifyx.Dispatcher` consegna un evento su tutti i canali scelti dal destinatario. I testi vengono da
content-hub: per l'evento `nuova-rata` si usano l'email e la push con slug `nuova-rata` (basta averne una).
Push, in-app e gruppo usano il template push; ogni canale è indipendente e un errore non ferma gli altri.

```go
d := &notifyx.Dispatcher{
	Templates: cms,    // *contentx.Client
	Mailer:    mailer, // mailx.FromEnv
	Push: func(ctx context.Context, userID string, m notifyx.Message) error {
		_, err := push.Notify(ctx, subs, userID, pushx.Message{Title: m.Title, Body: m.Body, URL: m.URL, Tag: m.Event})
		return err
	},
	InApp: func(ctx context.Context, userID string, m notifyx.Message) error { return store.AddNotification(ctx, userID, m) },
	Group: notifyx.TelegramFromEnv(""), // facoltativo: gruppo Telegram degli utenti
}

r := d.Notify(ctx, notifyx.Recipient{
	UserID: u.ID, Email: u.Email, Locale: u.Lang,
	Prefs: notifyx.Prefs{Email: u.Prefs.Email, Push: u.Prefs.Push, InApp: true},
}, "nuova-rata", map[string]string{"Nome": u.Name, "Mese": "dicembre", "ID": rata.ID})
if r.Err != nil {
	log.Warn("notifica", "evento", "nuova-rata", "inviata", r.Sent, "err", r.Err) // l'errore non contiene l'email
}

d.NotifyAll(ctx, condomini, "nuova-rata", func(r notifyx.Recipient) any { return dati[r.UserID] }) // 4 alla volta
_ = d.SendGroup(ctx, "nuova-rata", map[string]string{"Mese": "dicembre", "ID": rata.ID})
```

`Notify` è sincrono: per non rallentare la risposta HTTP chiamalo in una goroutine con
`context.WithoutCancel(ctx)` e un timeout. `ErrNoTemplate` indica un evento senza né email né push su content-hub.

## Log

```go
logger := logx.Setup("mia-app") // LOG_LEVEL, LOG_FORMAT, ENVIRONMENT; anche log.Printf passa da qui
r.Use(logx.Middleware(logger, logx.MiddlewareOptions{SkipPaths: []string{"/healthz"}, TrustProxy: true}))

logx.FromContext(r.Context()).Info("ordine creato", "id", id, "email", u.Email) // email → "m***@example.com"
```

In produzione ogni riga è JSON con `app`, `env`, `request_id`: Alloy la manda a Loki e in Grafana
si filtra per app o per richiesta. Il mascheramento è attivo di default:

| Cosa | Diventa |
|------|---------|
| chiavi con `password`, `secret`, `token`, `authorization`, `cookie`, `api_key`, `private_key`; `otp`, `pin` | `[REDACTED]` |
| chiavi `ip`, `client_ip`, `remote_addr`, `ip_address` | IPv4 con ultimo byte a 0, IPv6 al /48 |
| email in qualunque stringa, anche nel messaggio | `m***@example.com` |
| `Bearer …`, JWT, `mongodb+srv://utente:password@…` | `[REDACTED]` |

La riga di ogni richiesta registra il percorso **senza query string** (può contenere token).

## Sessione, CSRF e login

Per le SPA: l'access token resta **in memoria**, il refresh token va in un cookie HttpOnly che
JavaScript non può leggere (un XSS non ruba più la sessione).

```go
rc := session.RefreshCookie{Secure: prod, Path: "/api/auth"}
rc.Set(w, refresh, 7*24*time.Hour) // login: nel JSON restituisci solo l'access token
token := rc.Get(r)                 // POST /api/auth/refresh
rc.Clear(w)                        // logout

r.Use(session.CSRF(session.CSRFOptions{Secure: prod, Exempt: isWebhook}))
// il frontend legge il cookie "csrf_token" e lo rimanda in X-CSRF-Token;
// nei template: {{ .CSRF }} con session.CSRFToken(r), con htmx hx-headers sul <body>
```

Accesso con provider esterni (PKCE + state firmato):

```go
signer, _ := session.NewSigner(os.Getenv("SESSION_SECRET"), prod)
ps, _ := oauthx.ProvidersFromEnv(ctx, "https://app.example.com/auth/callback")
flow := oauthx.NewFlow(signer, ps...)
r.Get("/auth/login/{p}", func(w http.ResponseWriter, r *http.Request) { _ = flow.Start(w, r, chi.URLParam(r, "p")) })
r.Get("/auth/callback/{p}", func(w http.ResponseWriter, r *http.Request) {
	u, err := flow.Finish(w, r, chi.URLParam(r, "p"))
	// collega con u.Provider+u.Subject; usa u.Email per account esistenti solo se u.EmailVerified
})
```

| Variabile | Provider |
|-----------|----------|
| `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET` | Google |
| `DISCORD_CLIENT_ID`, `DISCORD_CLIENT_SECRET` | Discord |
| `GITHUB_CLIENT_ID`, `GITHUB_CLIENT_SECRET` | GitHub |
| `OIDC_NAME`, `OIDC_ISSUER`, `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET` | qualunque IdP OpenID Connect (Microsoft, Zitadel, Keycloak, l'IdP di un cliente) |

Un provider nuovo solo OAuth2 si aggiunge con `oauthx.NewOAuth2(nome, endpoints, cfg, scope, leggiUtente)`.

Link monouso e blocco account:

```go
tokens := onetime.New(store, 30*time.Minute)
tok, _ := tokens.Issue(ctx, onetime.ResetPassword, user.ID) // nel DB solo l'hash
userID, err := tokens.Redeem(ctx, onetime.ResetPassword, tok) // ErrInvalid, ErrExpired

locks := lockout.New(5, 15*time.Minute, 15*time.Minute)
if ok, wait := locks.Allowed(email); !ok { /* 429 + Retry-After */ }
```

Lo `Store` con Mongo sono due metodi: `InsertOne` in `Save` e `FindOneAndDelete({purpose, hash})`
in `Take` (restituendo `onetime.ErrNotFound` se manca), più un indice TTL su `expires_at`
(`mongox.EnsureIndexes`) che pulisce i link mai usati.

## Privacy (GDPR)

```go
priv := privacyx.New("quota-zero").
	Export("profilo", users.ExportByID).
	Export("spese", expenses.ExportByUser).
	Erase("sessioni", sessions.DeleteByUser). // passi idempotenti, in ordine
	Erase("profilo", users.Delete)           // il profilo per ultimo

r.Get("/api/v1/me/export", priv.ExportHandler(currentUserID).ServeHTTP) // file JSON da scaricare
rep, err := priv.EraseAll(ctx, userID) // si ferma al primo errore: richiamarla completa il lavoro

// dati da conservare per legge (es. contabilità) senza identificare la persona
autore := privacyx.Pseudonym(os.Getenv("PSEUDONYM_SECRET"), "condomino", user.Email)

// conservazione automatica con indici TTL
_ = mongox.EnsureRetention(ctx, db,
	privacyx.Retention{Collection: "audit_log", Field: "created_at", After: 180 * 24 * time.Hour, Reason: "sicurezza"},
)

// pagina di informativa generata da una struttura dati
_ = privacyx.RenderPolicy(w, privacyx.Policy{ /* titolare, finalità, fornitori, conservazione, cookie */ })
```

`RenderPolicy` produce un **modello**: il testo va rivisto da chi segue la privacy del titolare
prima di pubblicarlo. Quando l'app è gestita per un cliente (es. visto-easy per un'agenzia), il
titolare è il cliente e `Processor` indica chi gestisce la piattaforma (art. 28).

Fornitori comuni dell'infrastruttura, da adattare in `Recipients`: MongoDB Atlas (database),
Cloudflare (rete e protezione), Resend (email), Grafana Cloud (log tecnici), Raspberry Pi con
Coolify (server, in Italia). Per i fornitori statunitensi indicare in `Safeguards` il Data Privacy
Framework o le clausole contrattuali standard.

## File

```go
files, err := storagex.NewLocal(envx.String("STORAGE_PATH", "./data"), storagex.Policy{
	AllowedExt: []string{".png", ".jpg", ".pdf"},
	MaxBytes:   15 << 20,
})
name, err := files.Policy().SafeName(header.Filename) // "../Foto Casa.JPG" -> "Foto_Casa.jpg"
obj, err := files.Put(ctx, storagex.NewKey(filepath.Ext(name)), r)
rc, err := files.Open(ctx, obj.Key) // storagex.ErrNotFound se manca
```

Per S3/MinIO (`go get github.com/gigliofr/gokit/storagex/s3@v0.1.0`):

```go
cfg, ok := s3.ConfigFromEnv() // S3_ENDPOINT, S3_BUCKET, S3_ACCESS_KEY, S3_SECRET_KEY, S3_REGION, S3_USE_SSL
p, err := s3.New(cfg)
uploadURL, exp, err := p.PresignPut(ctx, s3.Key("pratiche", id, "documenti", nomeFile))
```

`storagex/s3` è un modulo a sé perché minio-go richiede Go 1.23: i progetti ancora su
Go 1.22 (heroquest-studio, mana-wise) possono aggiornare gokit senza cambiare toolchain.
I suoi tag hanno il prefisso della cartella: `storagex/s3/v0.1.0`.

## Contenuti (content-hub)

Pagine legali, FAQ, template email e banner si gestiscono su content-hub e si leggono con `contentx`:

```go
//go:embed content/snapshot.json
var snapshot []byte

cms := contentx.New(contentx.Options{
	BaseURL:  envx.String("CONTENT_HUB_URL", ""), // vuoto = solo snapshot
	Space:    "visto-easy",
	Key:      envx.String("CONTENT_HUB_KEY", ""),
	Fallback: snapshot,
})
page, err := cms.Page(ctx, "privacy", "it")       // page.SafeHTML() in html/template
mail, err := cms.Email(ctx, "verifica-email", "it")
msg, err := mail.Render(map[string]string{"Nome": "Ada", "Link": link})
err = sender.Send(to, msg.Subject, msg.Text, msg.HTML)
banners, err := cms.Snippets(ctx, "it")             // solo quelli attivi adesso
```

Entro il TTL (5 minuti) risponde dalla cache, poi rivalida con `If-None-Match`. Se content-hub
non risponde usa l'ultima copia letta o lo snapshot: l'app non si ferma mai per colpa del CMS.
`contentx.ErrNotFound` indica un contenuto inesistente o ritirato.

## IP del client dietro proxy

`httpx.ClientIP(r, true)` e `mw.RealIP` partono dall'**ultimo** valore di `X-Forwarded-For`,
cioè l'IP che si è collegato al proxy. Il primo valore lo scrive il client: usarlo
(come fa `chi/middleware.RealIP`) permette di aggirare rate limit e blocchi per IP.
`CF-Connecting-IP` vale solo se quell'IP è di Cloudflare (`httpx.IsCloudflare`): l'origine
può essere raggiungibile anche direttamente sulle porte di Traefik, e lì chiunque può
impostare l'header a piacere.

## Sviluppo

```
go test -race ./...
MONGOX_TEST_URI=mongodb://localhost:27017 go test ./mongox   # test di integrazione
```

Versioni: semver con tag `vX.Y.Z`. Fino a `v1` le API possono cambiare tra versioni minori.

## Adozione nei progetti

| Progetto | Package usati |
|----------|---------------|
| quota-zero | tutti tranne authx/totp e storagex/s3 |
| visto-easy | authx, authx/totp, envx, httpx, mailx, mongox, mw, notifyx, storagex/s3 |
| heroquest-studio | envx, httpx, mongox, mw, notifyx, storagex |
| mana-wise | mailx, mongox, mw (RealIP), notifyx — JWT e formato errori restano propri (contratto API) |
| qr-menu | httpx, mongox, notifyx |
| gokit-starter | il modello per i progetti nuovi: envx, logx, httpx, mw, mongox, mailx, notifyx, authx, authx/session, authx/lockout, privacyx |
| dev-folio | envx, httpx, mongox, mw, authx, authx/session, authx/lockout, logx, mailx, notifyx, oauthx, storagex |


## Versioni

- **v0.9.0**: `pushx` (Web Push con VAPID, estratto da quota-zero) e il comando `pushx/cmd/vapidkeys`; `contentx.Client.Push` e `Push.Render` per i template push di content-hub (il link risultante deve essere https o un percorso del sito, altrimenti `ErrUnsafeLink`). `notifyx.Dispatcher`: un evento su email, push, in-app e gruppo con i template di content-hub, le preferenze e la lingua del destinatario. Il subject VAPID viene normalizzato: `webpush-go` antepone da sé `mailto:`, quindi `mailto:x@y` diventava `mailto:mailto:x@y`. `mailx.Failover` e `ErrInvalidAddress`; **cambia `FromEnv`**: con Resend e SMTP entrambi configurati restituisce un failover Resend → SMTP (prima SMTP veniva ignorato), e con `RESEND_API_KEY` senza mittente usa SMTP se configurato invece di disattivare le email.
- **v0.8.0**: `httpx.ClientIP` (e quindi `mw.RealIP`, `logx`, `analyticsx`) accetta `CF-Connecting-IP` solo se la richiesta arriva da un IP di Cloudflare: prima chiunque raggiungesse direttamente l'origine poteva sceglierlo e aggirare i limiti per IP. Nuova `httpx.IsCloudflare`. Con Cloudflare Tunnel il collegamento arriva da `cloudflared`, non da Cloudflare: in quel caso l'IP restituito è quello di `cloudflared`.
- **v0.7.1**: Go 1.26; aggiornate le dipendenze con correzioni di sicurezza (x/crypto, x/net, x/text, compress; nel modulo `storagex/s3` minio-go v7.4.1).
- **v0.7.0**: `analyticsx` (visite ed eventi verso site-analytics, senza cookie).
- **v0.6.0**: `contentx` (client di content-hub, solo libreria standard).
- **v0.5.0**: `privacyx` (esportazione, cancellazione, pseudonimi, conservazione, informativa) e `mongox.EnsureRetention`.
- **v0.4.0**: `logx`, `authx/session`, `oauthx`, `authx/onetime`, `authx/lockout` (solo libreria standard, nessuna dipendenza nuova).
- **v0.3.0** (+ `storagex/s3/v0.1.0`): `storagex`, `authx/totp`, modulo `storagex/s3`.
- **v0.2.0**: `mailx`, `notifyx`, `mw.RealIP`, `mw.Recover`, `CORSOptions.RejectDisallowedPreflight`;
  `httpx.ClientIP` usa l'ultimo X-Forwarded-For (prima il primo, falsificabile);
  `httpx.NewServer` senza `ReadTimeout` (upload lenti); go.sum ripulito.
- **v0.1.0**: envx, mongox, httpx, mw, authx.
