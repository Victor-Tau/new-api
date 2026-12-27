package cprtransfer

import (
	"sync"
	"time"
)

type sample struct {
	id                  int
	at                  time.Time
	raw, wire, reusable int64
	refill, failed, hit bool
	output              float64
	session             digest
}

var recent struct {
	sync.Mutex
	samples [8192]sample
	pos     int
}

func (s sample) record() {
	s.at = time.Now()
	recent.Lock()
	defer recent.Unlock()
	recent.samples[recent.pos] = s
	recent.pos = (recent.pos + 1) % len(recent.samples)
}

// Stats reports a bounded, process-local sample. Session labels never leave
// this process and are only retained for explicitly cache-authorized requests.
func Stats(id int) map[string]any {
	recent.Lock()
	defer recent.Unlock()
	sessions := map[digest]bool{}
	var raw, wire, reusable int64
	var output float64
	var n, hits, failures, refills, outputs int
	cutoff := time.Now().Add(-15 * time.Minute)
	for i, s := range recent.samples {
		if s.at.Before(cutoff) {
			recent.samples[i] = sample{}
			continue
		}
		if s.id != id {
			continue
		}
		n++
		if s.session != (digest{}) {
			sessions[s.session] = true
		}
		if s.hit {
			hits++
		}
		if s.failed {
			failures++
		}
		if s.refill {
			refills++
		}
		if s.output > 0 {
			output += s.output
			outputs++
		}
		raw += s.raw
		wire += s.wire
		reusable += s.reusable
	}
	return map[string]any{"requests": n, "hits": hits, "sessions": len(sessions), "failures": failures, "refills": refills,
		"raw_bytes": raw, "wire_bytes": wire, "reusable_bytes": reusable, "first_output_ms": output / float64(max(1, outputs))}
}
