// Command domain-init creates one 1.0.0 domain on empty PostgreSQL databases.
package main

import (
	"fmt"
	"os"

	_ "github.com/QuantumNous/new-api/internal/management"
	_ "github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/model"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: domain-init <platform|retail|enterprise>")
		os.Exit(2)
	}
	if err := model.CreateDomainDB(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("initialized %s databases\n", os.Args[1])
}
