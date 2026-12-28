//go:build !cpr_gateway

package cprgateway

// Ordinary unit builds have no deployable gateway payload.
var binary []byte
