package main

import (
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/siteapp"
	"github.com/QuantumNous/new-api/router"
	"log"
)

func main() {
	if err := siteapp.Run(domain.Enterprise, router.WebAssets{}); err != nil {
		log.Fatal(err)
	}
}
