package contentx

import (
	"context"
	"errors"
	"testing"
)

const pushSnap = `{"space":"app","defaultLocale":"it","entries":[
 {"space":"app","kind":"push","slug":"rata","locale":"it","title":"Rata {{.Mese}}","text":"Ciao {{.Nome}}, scade il {{.Giorno}}","link":"{{.Link}}"}
]}`

func TestPushRender(t *testing.T) {
	c := New(Options{Space: "app", Fallback: []byte(pushSnap)})
	p, err := c.Push(context.Background(), "rata", "en") // ripiego sulla lingua predefinita
	if err != nil {
		t.Fatal(err)
	}
	data := map[string]string{"Mese": "dicembre", "Nome": "<Ada>", "Giorno": "31", "Link": "/rate/7"}
	out, err := p.Render(data)
	if err != nil {
		t.Fatal(err)
	}
	if out != (PushRendered{Title: "Rata dicembre", Body: "Ciao <Ada>, scade il 31", URL: "/rate/7"}) {
		t.Fatalf("resa: %+v", out)
	}
	for _, link := range []string{"javascript:alert(1)", "//evil.example", "http://x.it", "/a b"} {
		data["Link"] = link
		if _, err := p.Render(data); !errors.Is(err, ErrUnsafeLink) {
			t.Errorf("link %q: %v", link, err)
		}
	}
	for _, link := range []string{"https://x.it/a?b=1", "/rate/7", ""} {
		data["Link"] = link
		if _, err := p.Render(data); err != nil {
			t.Errorf("link %q: %v", link, err)
		}
	}
	delete(data, "Giorno")
	if _, err := p.Render(data); err == nil {
		t.Fatal("una variabile mancante deve dare errore")
	}
}
