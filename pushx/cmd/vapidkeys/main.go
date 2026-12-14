// Comando vapidkeys stampa una nuova coppia di chiavi VAPID da mettere nell'ambiente:
//
//	go run github.com/gigliofr/gokit/pushx/cmd/vapidkeys
package main

import (
	"fmt"
	"os"

	"github.com/gigliofr/gokit/pushx"
)

func main() {
	pub, priv, err := pushx.GenerateKeys()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("VAPID_PUBLIC_KEY=%s\nVAPID_PRIVATE_KEY=%s\nVAPID_SUBJECT=mailto:admin@example.com\n", pub, priv)
}
