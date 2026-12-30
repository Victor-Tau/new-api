//go:build cpr_gateway && !release_bundle

package cprgateway

import _ "embed"

// Compiled into the signed application so an online update or rollback
// always selects the matching gateway, independent of the image filesystem.
//
//go:embed dist/cpr-transfer
var binary []byte
