package main

import (
	"log"

	"github.com/QuantumNous/new-api/internal/siteapp"
)

func main() {
	if err := siteapp.RunRelay(); err != nil {
		log.Fatal(err)
	}
}
