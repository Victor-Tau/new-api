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
	preflightRejected   bool
	directReason        string
	output              float64
	session             digest
}

const statsWindow = 15 * time.Minute

var recent struct {
	sync.Mutex
	samples    [8192]sample
	pos, count int
	timer      *time.Timer
}

func (s sample) record() {
	// Serialize session labels with Invalidate. A late reply may still
	// contribute its byte counts after revocation, never a retired digest.
	if s.session != (digest{}) {
		cache.Lock()
		defer cache.Unlock()
		if e := cache.entries[s.session]; e == nil || e.channel != s.id {
			s.session = digest{}
		}
	}
	recent.Lock()
	defer recent.Unlock()
	s.at = time.Now()
	recent.samples[recent.pos] = s
	recent.pos = (recent.pos + 1) % len(recent.samples)
	recent.count = min(recent.count+1, len(recent.samples))
	if recent.timer == nil {
		recent.timer = time.AfterFunc(statsWindow, expireSamples)
	}
}

// RecordPreflightRejection accounts for attempts rejected before Prepare
// returned a Pending. They carry no session identifier or delivery estimate.
func RecordPreflightRejection(id int) {
	sample{id: id, failed: true, preflightRejected: true}.record()
}

// One timer follows the oldest remaining sample, so an idle channel never
// keeps a session digest indefinitely, even if nobody opens the dashboard.
func expireSamples() {
	recent.Lock()
	defer recent.Unlock()
	now := time.Now()
	for recent.count > 0 {
		i := (recent.pos + len(recent.samples) - recent.count) % len(recent.samples)
		deadline := recent.samples[i].at.Add(statsWindow)
		if deadline.After(now) {
			recent.timer.Reset(deadline.Sub(now))
			return
		}
		recent.samples[i] = sample{}
		recent.count--
	}
	recent.timer = nil
}

// Revocation removes session identifiers immediately. Counts, sizes and
// timing remain available for operational diagnosis until normal expiry.
func forgetCPRSessions(channel int) {
	recent.Lock()
	defer recent.Unlock()
	for i := range recent.samples {
		if recent.samples[i].id == channel {
			recent.samples[i].session = digest{}
		}
	}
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
	directByReason := map[string]int{}
	var raw, wire, reusable, privateWire int64
	var observedRaw, observedWire, estimated int64
	var output float64
	var n, eligible, measured, hits, failures, refills, outputs int
	var observed, observedHits, preflightRejected int
	cutoff := time.Now().Add(-statsWindow)
	for _, s := range recent.samples {
		if s.id != id || !s.at.After(cutoff) {
			continue
		}
		n++
		if s.directReason != "" {
			directByReason[s.directReason]++
		}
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
			if s.preflightRejected {
				preflightRejected++
			}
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
		"direct_by_reason": directByReason,
		"process_resources": map[string]any{
			"http_admission_wait_ms": httpAdmissionWait.Milliseconds(),
			"upload_buffer":          buffers.snapshot(),
			"encoder":                jobs.snapshot(),
			"remote_upload_busy":     remoteUploadRejected.Load(),
			"ws":                     wsCapacityMetrics(),
		},
		"requests":                n,
		"eligible":                eligible,
		"sessions":                len(sessions),
		"failures":                failures,
		"preflight_rejected":      preflightRejected,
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
