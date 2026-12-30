package main

import (
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/siteapp"
	"github.com/QuantumNous/new-api/router"
	webassets "github.com/QuantumNous/new-api/web"
	"log"
)

func main() {
	index, err := webassets.Console.ReadFile("dist/index.html")
	if err != nil || len(index) == 0 {
		log.Fatal("build web/dist before compiling the platform")
	}
	if err = siteapp.Run(domain.Platform, router.WebAssets{BuildFS: webassets.Console, Directory: "dist", IndexPage: index}); err != nil {
		log.Fatal(err)
	}
}
