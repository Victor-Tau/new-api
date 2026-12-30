//go:build release_bundle && cpr_gateway

// Package releasebundle isolates changing payloads from the Go packages
// imported by service and controller. Only the release assembler stages them.
// Note: .agents/notes/implemented/process/2026-12-30-local-development.md
package releasebundle

import "embed"

//go:embed dist
var Console embed.FS

//go:embed cpr-transfer
var Gateway []byte
