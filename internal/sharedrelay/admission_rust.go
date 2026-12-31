//go:build relay_rust && cgo

package sharedrelay

import (
	"bytes"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/QuantumNous/new-api/internal/sharedrelay/engine"
	"github.com/QuantumNous/new-api/relaykit/types"
)

type admission struct{ *engine.Gateway }

func newAdmission() *admission { return &admission{engine.New()} }

func (a *admission) apply(op string, p Plan, now, deadline int64) (Plan, int) {
	raw, err := common.Marshal(p)
	if err != nil {
		return Plan{}, 503
	}
	result, status := a.Apply(op, raw, now, deadline)
	if status != 200 {
		return Plan{}, status
	}
	var plan Plan
	if common.Unmarshal(result, &plan) != nil {
		return Plan{}, 503
	}
	return plan, 200
}

func persist(path string, data []byte, first bool) error { return engine.Persist(path, data, first) }

func dispatchRequest(protocol string, wire []byte, req *Request) ([]byte, error) {
	n := engine.Dispatch(protocol, wire, mesh.RelayPayloadLimit())
	// Also check the exact value Go decoded. The host decoder accepts
	// case-insensitive member names, while the native decoder is strict.
	if n <= 4 || n >= len(wire) || common.DecodeStrictJSON(bytes.NewReader(wire[4:n]), req) != nil ||
		!protocolPath(req.Path, types.RelayFormat(protocol)) {
		return nil, errInvalid
	}
	return wire[n:], nil
}

// The native engine returns a provider dispatch only after committing an
// exclusive pending record. Replays carry the terminal receipt alone.
func (s *server) begin(claim Plan, record *entry) (Plan, *entry, bool, error) {
	ref := record.Result.Reference
	raw, err := common.Marshal(struct {
		Plan   Plan   `json:"plan"`
		Record *entry `json:"record"`
	}{claim, record})
	if err != nil {
		return Plan{}, nil, false, err
	}
	result, status := s.admission.Execution(s.journal.path(ref.Domain, ref.AttemptID), raw, s.now().Unix(), false)
	if status == 409 {
		return Plan{}, nil, false, errInvalid
	}
	var out struct {
		Plan   Plan   `json:"plan"`
		Record *entry `json:"record"`
		Run    bool   `json:"run"`
	}
	if status != 200 || common.Unmarshal(result, &out) != nil || out.Record == nil || !out.Record.Result.Valid(ref) {
		return Plan{}, nil, false, fmt.Errorf("relay admission failed (%d)", status)
	}
	return out.Plan, out.Record, out.Run, nil
}

func (s *server) finish(record *entry) error {
	ref := record.Result.Reference
	if !record.Result.Valid(ref) {
		return errInvalid
	}
	raw, err := common.Marshal(record)
	if err != nil {
		return err
	}
	_, status := s.admission.Execution(s.journal.path(ref.Domain, ref.AttemptID), raw, 0, true)
	if status != 200 {
		return fmt.Errorf("relay commit failed (%d)", status)
	}
	return nil
}

func framePrefix(control []byte, size int) ([]byte, error) {
	buf, status := engine.Prefix(control, size)
	if status != 200 {
		return nil, errInvalid
	}
	return buf, nil
}
