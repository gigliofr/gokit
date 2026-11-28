package privacyx

import (
	"bytes"
	_ "embed"
	"errors"
	"html/template"
	"io"
)

// Policy descrive il trattamento dei dati di un'app. RenderPolicy la trasforma
// nella pagina di informativa (artt. 13-14 GDPR), uguale nella forma per tutte
// le app. Il testo prodotto è un modello: va rivisto da chi segue la privacy
// del titolare prima della pubblicazione.
type Policy struct {
	// App è il nome del servizio mostrato nella pagina.
	App string
	// URL del servizio (es. "https://quota-zero.example.it").
	URL string
	// Controller è il titolare del trattamento. Se l'app è gestita per conto di
	// un cliente (es. un'agenzia), il titolare è il cliente.
	Controller Party
	// Processor, se presente, è chi gestisce la piattaforma per conto del
	// titolare (responsabile del trattamento, art. 28).
	Processor *Party
	// DPOContact è il contatto del responsabile della protezione dei dati, se nominato.
	DPOContact string
	// Data sono le categorie di dati trattati (es. "nome ed email", "spese del condominio").
	Data []string
	// Purposes sono le finalità con la rispettiva base giuridica.
	Purposes []Purpose
	// Recipients sono i fornitori che trattano dati per conto del titolare.
	Recipients []Recipient
	// Retention dice per quanto si conservano i dati.
	Retention []RetentionText
	// Cookies sono i cookie e gli spazi del browser usati.
	Cookies []Cookie
	// ExportURL e DeleteURL, se presenti, sono le pagine dove l'utente esercita
	// da solo i diritti di accesso e cancellazione.
	ExportURL string
	DeleteURL string
	// UpdatedAt è la data dell'ultimo aggiornamento, già formattata (es. "29 novembre 2026").
	UpdatedAt string
}

// Party identifica titolare o responsabile.
type Party struct {
	Name    string
	Address string
	Email   string
}

// Purpose è una finalità con la base giuridica (art. 6).
type Purpose struct {
	What       string
	LegalBasis string
}

// Recipient è un fornitore che riceve dati (responsabile esterno).
type Recipient struct {
	Name    string
	Role    string
	Country string
	// Safeguards per i trasferimenti fuori dallo SEE (es. "Data Privacy Framework",
	// "clausole contrattuali standard"); vuoto se i dati restano nello SEE.
	Safeguards string
}

// RetentionText è un periodo di conservazione spiegato a parole.
type RetentionText struct {
	What   string
	Period string
}

// Cookie descrive un cookie o un dato salvato nel browser.
type Cookie struct {
	Name     string
	Purpose  string
	Duration string
	// Technical indica i cookie necessari al servizio, che non richiedono consenso.
	Technical bool
}

//go:embed policy.html.tmpl
var policyHTML string

var policyTmpl = template.Must(template.New("policy").Parse(policyHTML))

// Validate controlla i campi senza i quali l'informativa non è utilizzabile.
func (p Policy) Validate() error {
	switch {
	case p.App == "":
		return errors.New("privacyx: Policy senza App")
	case p.Controller.Name == "" || p.Controller.Email == "":
		return errors.New("privacyx: Policy senza nome o email del titolare")
	case len(p.Purposes) == 0:
		return errors.New("privacyx: Policy senza finalità")
	case p.UpdatedAt == "":
		return errors.New("privacyx: Policy senza data di aggiornamento")
	}
	return nil
}

// RenderPolicy scrive la pagina HTML completa dell'informativa.
func RenderPolicy(w io.Writer, p Policy) error {
	if err := p.Validate(); err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := policyTmpl.Execute(&buf, p); err != nil {
		return err
	}
	_, err := buf.WriteTo(w)
	return err
}
