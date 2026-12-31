//go:build !relay_rust

package sharedrelay

import (
	"encoding/binary"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/QuantumNous/new-api/relaykit/types"
)

// Development counterpart to the statically linked release engine. Both
// implementations run the identical mesh, policy and recovery tests.
type admission struct {
	mu               sync.Mutex
	plans            map[attemptKey]Plan
	planned, running map[siteKey]int
}

func newAdmission() *admission {
	return &admission{plans: map[attemptKey]Plan{}, planned: map[siteKey]int{}, running: map[siteKey]int{}}
}

func (a *admission) apply(op string, p Plan, now, deadline int64) (Plan, int) {
	if p.Domain != domain.Retail && p.Domain != domain.Enterprise || p.SiteID <= 0 {
		return Plan{}, 403
	}
	key := attemptKey{p.Domain, p.AttemptID}
	site, all := siteKey{p.Domain, p.SiteID}, siteKey{p.Domain, 0}
	a.mu.Lock()
	defer a.mu.Unlock()
	drop := func(counts map[siteKey]int) {
		for _, k := range []siteKey{site, all} {
			if counts[k] <= 1 {
				delete(counts, k)
			} else {
				counts[k]--
			}
		}
	}
	old, ok := a.plans[key]
	switch op {
	case "expire", "midjourney", "execute", "task":
	default:
		return Plan{}, 400
	case "release":
		drop(a.running)
		return Plan{}, 204
	case "socket", "recheck", "task_read":
		if p.ChannelID <= 0 || p.PolicyVersion <= 0 || p.PolicyVersion != deadline || p.ExpiresAt <= now {
			return Plan{}, 403
		}
		if op != "recheck" {
			if a.running[site] >= 32 || a.running[all] >= 128 {
				return Plan{}, 429
			}
			a.running[site]++
			a.running[all]++
		}
		return p, 200
	case "reserve", "task_plan":
		if (op == "task_plan") != (p.Protocol == "relay_task") {
			return Plan{}, 403
		}
		if ok {
			if op != "reserve" || old.Candidate != p.Candidate || old.ExpiresAt <= now {
				return Plan{}, 409
			}
			return old, 200
		}
		if a.planned[site] >= 1024 || a.planned[all] >= 4096 {
			return Plan{}, 429
		}
		a.plans[key] = p
		a.planned[site]++
		a.planned[all]++
		return p, 200
	}
	if !ok || old.PlanID != p.PlanID || old.SiteID != p.SiteID || old.RequestID != p.RequestID || old.Digest != p.Digest {
		return Plan{}, 409
	}
	busy := old.ExpiresAt <= now || a.running[site] >= 32 || a.running[all] >= 128
	if op != "expire" && (op == "task") != (old.Protocol == "relay_task") {
		return Plan{}, 409
	}
	if op == "task" && (old.Candidate != p.Candidate || p.PolicyVersion <= 0) {
		return Plan{}, 409
	}
	if op == "midjourney" && (old.Candidate != p.Candidate || busy) {
		return Plan{}, 409
	}
	delete(a.plans, key)
	drop(a.planned)
	if op == "expire" {
		return Plan{}, 204
	}
	limit := MaxDuration
	if op == "task" {
		limit = taskDuration
	}
	if busy || op != "midjourney" && (deadline <= now || deadline > now+int64(limit/time.Second)) {
		return old, 429
	}
	a.running[site]++
	a.running[all]++
	return old, 200
}

func persist(path string, raw []byte, first bool) error {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	f, err := os.CreateTemp(dir.Name(), ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	if first {
		// A second executor, even in another process, cannot claim the ID.
		err = os.Link(f.Name(), path)
	} else {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		return err
	}
	return dir.Sync()
}

func (a *admission) WaitNS() uint64 { return 0 }

func dispatchRequest(protocol string, wire []byte, req *Request) ([]byte, error) {
	data, err := decodeHeader(wire, req)
	if err != nil || int64(len(data)) > mesh.RelayPayloadLimit() || !protocolPath(req.Path, types.RelayFormat(protocol)) {
		return nil, errInvalid
	}
	return data, nil
}

func (s *server) begin(claim Plan, record *entry) (Plan, *entry, bool, error) {
	peer, e := claim.Domain, record.Result
	stored, err := s.journal.load(peer, e.AttemptID)
	if err != nil {
		return Plan{}, nil, false, err
	}
	if stored != nil {
		if stored.Fingerprint != record.Fingerprint || stored.Result.Reference != e.Reference {
			return Plan{}, nil, false, errInvalid
		}
		if stored.Pending && stored.Deadline+60 >= s.now().Unix() {
			return Plan{}, nil, false, errInvalid
		}
		return Plan{}, stored, false, nil
	}

	op := "execute"
	if record.Task != nil {
		op = "task"
	}
	p, status := s.admission.apply(op, claim, s.now().Unix(), record.Deadline)
	if status != http.StatusOK && status != http.StatusTooManyRequests {
		return Plan{}, nil, false, errInvalid
	}

	if status == http.StatusOK {
		record.Pending = true
		record.Result.Status = Unknown
	}
	if err := s.journal.save(record, true); err != nil {
		if record.Pending {
			s.release(peer, e.SiteID)
		}
		return Plan{}, nil, false, err
	}
	return p, record, record.Pending, nil
}

func (s *server) finish(record *entry) error { return s.journal.save(record, false) }

func framePrefix(control []byte, size int) ([]byte, error) {
	if len(control) > mesh.RelayHeaderLimit || size > maxResponse || len(control) == 0 && size == 0 {
		return nil, errInvalid
	}
	buf := make([]byte, 0, len(control)+8)
	if len(control) > 0 {
		buf = binary.BigEndian.AppendUint32(buf, uint32(len(control))|controlBit)
		buf = append(buf, control...)
	}
	if size > 0 {
		buf = binary.BigEndian.AppendUint32(buf, uint32(size))
	}
	return buf, nil
}
