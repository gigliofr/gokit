package lockout

import (
	"testing"
	"time"
)

func TestLockout(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	l := New(3, 10*time.Minute, 5*time.Minute)
	l.now = func() time.Time { return now }

	if l.Fail("Ada@X.it") || l.Fail(" ada@x.it ") {
		t.Fatal("bloccato troppo presto")
	}
	if ok, _ := l.Allowed("ada@x.it"); !ok {
		t.Fatal("ancora consentito prima del terzo errore")
	}
	if !l.Fail("ADA@x.it") {
		t.Fatal("al terzo errore deve bloccare (chiave normalizzata)")
	}
	if ok, wait := l.Allowed("ada@x.it"); ok || wait != 5*time.Minute {
		t.Fatalf("Allowed = %v %v", ok, wait)
	}
	if ok, _ := l.Allowed("altro@x.it"); !ok {
		t.Fatal("le altre utenze non vanno toccate")
	}

	// Scade il blocco; altri tre errori: blocco raddoppiato.
	now = now.Add(6 * time.Minute)
	if ok, _ := l.Allowed("ada@x.it"); !ok {
		t.Fatal("blocco non scaduto")
	}
	l.Fail("ada@x.it")
	l.Fail("ada@x.it")
	l.Fail("ada@x.it")
	if _, wait := l.Allowed("ada@x.it"); wait != 10*time.Minute {
		t.Fatalf("secondo blocco = %v, atteso 10m", wait)
	}

	// Login riuscito: tutto azzerato.
	now = now.Add(11 * time.Minute)
	l.Reset("ada@x.it")
	l.Fail("ada@x.it")
	l.Fail("ada@x.it")
	if !l.Fail("ada@x.it") {
		t.Fatal("dopo Reset il conteggio riparte")
	}
	if _, wait := l.Allowed("ada@x.it"); wait != 5*time.Minute {
		t.Fatalf("dopo Reset il blocco torna al minimo, ottenuto %v", wait)
	}
}

func TestWindowAndCap(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	l := New(2, time.Minute, 20*time.Hour)
	l.now = func() time.Time { return now }
	l.Fail("k")
	now = now.Add(2 * time.Minute)
	if l.Fail("k") {
		t.Fatal("i fallimenti fuori finestra non contano")
	}
	l.Fail("k") // blocco 20h
	now = now.Add(21 * time.Hour)
	l.Fail("k")
	l.Fail("k") // raddoppio a 40h, limitato a MaxBlock
	if _, wait := l.Allowed("k"); wait != MaxBlock {
		t.Fatalf("blocco = %v, atteso il massimo %v", wait, MaxBlock)
	}
}

func TestPrune(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	l := New(5, time.Minute, time.Minute)
	l.now = func() time.Time { return now }
	for i := 0; i < 10001; i++ {
		l.m[string(rune(i))] = &entry{fails: []time.Time{now}}
	}
	now = now.Add(MaxBlock + time.Hour)
	l.Fail("nuova")
	if len(l.m) != 1 {
		t.Fatalf("le chiavi vecchie andavano rimosse: %d rimaste", len(l.m))
	}
}
