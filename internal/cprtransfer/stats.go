package cprtransfer

import (
	"sync"
	"time"
)

type sample struct {
	id                  int
	at                  time.Time
	raw, wire, reusable int64
	eligible, private   bool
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

// Estimate literal bytes from the actual direct encoding ratio, without
// compressing observed bodies twice. Different entropy in retained history
// and new literals can skew this estimate. Small literals always use identity.
func (s sample) estimatedFrameBytes() int64 {
	literal := s.raw - s.reusable
	if literal >= 32<<10 && s.wire < s.raw {
		literal = (literal*s.wire + s.raw - 1) / s.raw
	}
	return headerSize + literal
}

// Stats reports a bounded, process-local sample. Session labels never leave
// this process and are only retained for explicitly cache-authorized requests.
func Stats(id int) map[string]any {
	recent.Lock()
	defer recent.Unlock()
	sessions := map[digest]bool{}
	var raw, wire, reusable, privateWire int64
	var observedRaw, observedWire, estimated int64
	var output float64
	var n, eligible, measured, hits, failures, refills, outputs int
	var observed, observedHits int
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
		if s.eligible {
			eligible++
		}
		if s.refill {
			refills++
		}
		if s.output > 0 {
			output += s.output
			outputs++
		}
		// Declared lengths cannot establish delivery for a failed upload.
		// Both sides of each byte comparison use the same completed requests.
		if s.failed {
			failures++
			continue
		}
		if s.raw <= 0 || s.wire <= 0 {
			continue
		}
		measured++
		raw += s.raw
		wire += s.wire
		if s.private {
			privateWire += s.wire
			if s.hit {
				hits++
			}
		} else if s.eligible {
			observed++
			observedRaw += s.raw
			observedWire += s.wire
			reusable += s.reusable
			estimated += s.estimatedFrameBytes()
			if s.hit {
				observedHits++
			}
		}
	}
	return map[string]any{
		"requests":                n,
		"eligible":                eligible,
		"sessions":                len(sessions),
		"failures":                failures,
		"refills":                 refills,
		"hits":                    hits,
		"first_output_ms":         output / float64(max(1, outputs)),
		"measured":                measured,
		"raw_bytes":               raw,
		"wire_bytes":              wire,
		"private_wire_bytes":      privateWire,
		"observed":                observed,
		"observed_hits":           observedHits,
		"reusable_bytes":          reusable,
		"observed_raw_bytes":      observedRaw,
		"observed_wire_bytes":     observedWire,
		"estimated_private_bytes": estimated,
	}
}
