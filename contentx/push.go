package contentx

import (
	"context"
	"errors"
	"strings"
)

// Push è un template di notifica push pubblicato: titolo, testo semplice
// (Entry.Text) e link (Entry.Link), con le variabili del messaggio in sintassi
// Go: {{.Nome}}, {{.Link}}.
type Push struct {
	Entry
}

// PushRendered è una notifica pronta, da copiare in pushx.Message
// (Title, Body, URL).
type PushRendered struct {
	Title string
	Body  string
	URL   string
}

// ErrUnsafeLink indica un link della push che, dopo la sostituzione delle
// variabili, non è un URL https né un percorso del sito.
var ErrUnsafeLink = errors.New("contentx: link della push non ammesso (serve https:// o un percorso /...)")

// Push restituisce un template di notifica push.
func (c *Client) Push(ctx context.Context, slug, locale string) (Push, error) {
	e, err := c.one(ctx, KindPush, slug, locale)
	return Push{Entry: e}, err
}

// Render riempie le variabili del messaggio con data (struct o map). Una
// variabile mancante produce un errore; il link risultante deve essere un URL
// https o un percorso del sito, perché il service worker lo apre al clic.
func (p Push) Render(data any) (PushRendered, error) {
	var out PushRendered
	var err error
	if out.Title, err = execText("title", p.Title, data); err != nil {
		return out, err
	}
	if out.Body, err = execText("body", p.Text, data); err != nil {
		return out, err
	}
	if out.URL, err = execText("url", p.Link, data); err != nil {
		return out, err
	}
	out.URL = strings.TrimSpace(out.URL)
	if !safeLink(out.URL) {
		return out, ErrUnsafeLink
	}
	return out, nil
}

func safeLink(l string) bool {
	switch {
	case l == "", strings.HasPrefix(l, "https://"):
		return !strings.ContainsAny(l, " \t\r\n")
	case strings.HasPrefix(l, "/"):
		return !strings.HasPrefix(l, "//") && !strings.HasPrefix(l, "/\\") && !strings.ContainsAny(l, " \t\r\n")
	}
	return false
}
