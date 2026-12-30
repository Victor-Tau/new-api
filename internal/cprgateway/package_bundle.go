//go:build release_bundle && cpr_gateway

package cprgateway

import "github.com/QuantumNous/new-api/internal/releasebundle"

var binary = releasebundle.Gateway
