//go:build linux && relay_load

package sharedrelay

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/internal/sharedrelay/engine"
	"github.com/stretchr/testify/require"
)

func setupLoadServer(s *server, mux *http.ServeMux) { s.register(mux) }
func loadEngine(s *server) (string, float64) {
	return engine.Version(), float64(s.admission.WaitNS()) / 1e6
}
func loadExecution(t *testing.T, data []byte) (Execution, string) {
	meta, err := encodeHeader(Request{Path: "/v1/chat/completions", Header: http.Header{"Content-Type": {"application/json"}}})
	require.NoError(t, err)
	return Execution{Metadata: meta, Body: data}, Digest(meta, data)
}
