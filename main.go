// Command new-api is the multi-purpose release binary. One process always
// selects exactly one role. cmd/<role> builds the isolated service binaries.
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/cprgateway"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/serviceconfig"
	"github.com/QuantumNous/new-api/internal/sharedrelay/engine"
	"github.com/QuantumNous/new-api/internal/siteapp"
	"github.com/QuantumNous/new-api/internal/update"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/router"
	webassets "github.com/QuantumNous/new-api/web"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--stack-updater":
			if err := update.RunStack(os.Args[2:]); err != nil {
				log.Fatal(err)
			}
			return
		case "--stack-ready":
			if err := update.StackReady(); err != nil {
				log.Fatal(err)
			}
			return
		case "--stack-gateways":
			if len(os.Args) != 3 || os.Getenv("NEW_API_SERVICE") != domain.Platform {
				log.Fatal("invalid platform gateway operation")
			}
			domain.Set(domain.Platform)
			if err := serviceconfig.GatewayProfiles(); err != nil {
				log.Fatal(err)
			}
			if err := cprgateway.StackGateways(context.Background(), os.Args[2], os.Stdin, os.Stdout); err != nil {
				log.Fatal(err)
			}
			return
		case "--docker-supervisor":
			if err := update.Supervise(os.Args[2:]); err != nil {
				log.Fatal(err)
			}
			return
		case "--docker-worker":
			update.Managed = true
			os.Args = append(os.Args[:1], os.Args[2:]...)
		case "--relay-engine":
			fmt.Println(engine.Version())
			return
		case "--version", "-version":
			fmt.Println(common.Version)
			return
		case "--help", "-help":
			fmt.Println("new-api <platform|retail|enterprise|relay|domain-init OWNER> [options]")
			return
		case "domain-init":
			if len(os.Args) != 3 {
				log.Fatal("usage: new-api domain-init <platform|retail|enterprise>")
			}
			if err := model.CreateDomainDB(os.Args[2]); err != nil {
				log.Fatal(err)
			}
			return
		}
	}
	role := os.Getenv("NEW_API_SERVICE")
	if len(os.Args) > 1 && len(os.Args[1]) > 0 && os.Args[1][0] != '-' {
		if role != "" && role != os.Args[1] {
			log.Fatal("conflicting service roles")
		}
		role = os.Args[1]
		os.Args = append(os.Args[:1], os.Args[2:]...)
	}
	var err error
	switch role {
	case domain.Platform:
		index, e := webassets.Console.ReadFile("dist/index.html")
		if e != nil || len(index) == 0 {
			log.Fatal("build web/dist before compiling the platform")
		}
		err = siteapp.Run(role, router.WebAssets{BuildFS: webassets.Console, Directory: "dist", IndexPage: index})
	case domain.Retail, domain.Enterprise:
		err = siteapp.Run(role, router.WebAssets{})
	case domain.Relay:
		err = siteapp.RunRelay()
	default:
		log.Fatal("select one service: platform, retail, enterprise or relay")
	}
	if err != nil {
		log.Fatal(err)
	}
}
