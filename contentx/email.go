package contentx

import (
	"bytes"
	htmltemplate "html/template"
	"text/template"
)

// Email è un template email pubblicato. Oggetto, testo e HTML possono
// contenere le variabili del messaggio in sintassi Go: {{.Nome}}, {{.Link}}.
type Email struct {
	Entry
}

// Rendered è un'email pronta per mailx.Sender.Send(to, Subject, Text, HTML).
type Rendered struct {
	Subject string
	Text    string
	HTML    string
}

// Render riempie le variabili del messaggio con data (struct o map).
// L'HTML passa da html/template, quindi i valori vengono sempre resi innocui;
// una variabile mancante produce un errore invece di un'email a metà.
func (e Email) Render(data any) (Rendered, error) {
	var out Rendered
	var err error
	if out.Subject, err = execText("subject", e.Subject, data); err != nil {
		return out, err
	}
	if out.Text, err = execText("text", e.Text, data); err != nil {
		return out, err
	}
	if e.HTML != "" {
		t, err := htmltemplate.New("html").Option("missingkey=error").Parse(e.HTML)
		if err != nil {
			return out, err
		}
		var b bytes.Buffer
		if err := t.Execute(&b, data); err != nil {
			return out, err
		}
		out.HTML = b.String()
	}
	return out, nil
}

func execText(name, src string, data any) (string, error) {
	if src == "" {
		return "", nil
	}
	t, err := template.New(name).Option("missingkey=error").Parse(src)
	if err != nil {
		return "", err
	}
	var b bytes.Buffer
	if err := t.Execute(&b, data); err != nil {
		return "", err
	}
	return b.String(), nil
}
