package mesh

import (
	"sync/atomic"

	"github.com/QuantumNous/new-api/internal/domain"
)

// Note: .agents/notes/implemented/feature/2026-12-30-service-map.md
// Each process has one immutable identity. Bound the counters by destination,
// never by URL, tenant, operation ID or other request data.
type callCounters struct {
	retail, enterprise, relay atomic.Uint64
}

var outgoing callCounters

func (c *callCounters) record(target, path string) {
	switch path {
	case "/management/Retail.Architecture", "/management/Org.Architecture":
		return // Reading the diagram must not increase its own counts.
	}
	switch target {
	case domain.Retail:
		c.retail.Add(1)
	case domain.Enterprise:
		c.enterprise.Add(1)
	case domain.Relay:
		c.relay.Add(1)
	}
}

// OutgoingCalls returns the number of dispatch attempts since startup. A
// transport error still counts. A WebSocket counts once at the handshake.
func OutgoingCalls(target string) uint64 {
	switch target {
	case domain.Retail:
		return outgoing.retail.Load()
	case domain.Enterprise:
		return outgoing.enterprise.Load()
	case domain.Relay:
		return outgoing.relay.Load()
	}
	return 0
}
