//go:build !release_bundle

package webassets

import "embed"

// Only the platform command references this filesystem. Customer processes
// use the email illustrations, but do not link the console bundle.
//
//go:embed dist
var Console embed.FS
