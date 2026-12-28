// Komut komut, ansible/ dizininin güvenlik kurallarını denetler: go run ./ansible/denetim/komut <depo kökü>
package main

import (
	"fmt"
	"os"

	"github.com/skylab-kulubu/skylab-infra/ansible/denetim"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "kullanım: komut <depo kökü>")
		os.Exit(64)
	}
	b, err := denetim.Denetle(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, "ansible denetimi:", err)
		os.Exit(2)
	}
	for _, x := range b {
		fmt.Println(x)
	}
	if len(b) > 0 {
		fmt.Fprintf(os.Stderr, "%d bulgu\n", len(b))
		os.Exit(1)
	}
	fmt.Println("ansible/ güvenlik kurallarına uyuyor")
}
