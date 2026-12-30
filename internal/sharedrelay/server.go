package sharedrelay

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/google/uuid"
)

type attemptKey struct {
	peer string
	id   string
}

type siteKey struct {
	peer string
	id   int
}

type server struct {
	current   func() (*publication.Snapshot, error)
	now       func() time.Time
	client    *http.Client
	journal   journal
	mu        sync.Mutex
	plans     map[attemptKey]Plan
	planned   map[siteKey]int
	running   map[siteKey]int
	tasks     map[attemptKey]*preparedTask
	taskBytes int
}

func Register(ctx context.Context, mux *http.ServeMux, dir string, current func() (*publication.Snapshot, error)) error {
	j, err := openJournal(dir)
	if err != nil {
		return err
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	s := &server{
		journal: j, current: current, now: time.Now,
		client: &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		plans:  make(map[attemptKey]Plan), planned: make(map[siteKey]int), running: make(map[siteKey]int),
	}
	s.register(mux)
	go func() {
		tick := time.NewTicker(time.Hour)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-tick.C:
				if err := j.prune(now); err != nil {
					common.SysError(common.LogText("relay error: %s", err.Error()))
				}
			}
		}
	}()
	return nil
}

func (s *server) register(mux *http.ServeMux) {
	s.registerMJ(mux)
	s.registerTasks(mux)
	mux.HandleFunc("POST "+planPath, serve(s.plan))
	mux.Handle("POST "+executePath, publication.Hold(serve(s.execute)))
	mux.HandleFunc("POST "+receiptPath, serve(s.receipt))
	mux.HandleFunc("POST "+ackPath, serve(s.ack))
}

func serve[T any](handler func(http.ResponseWriter, *http.Request, string, T)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		peer := mesh.Peer(r.Context())
		if peer != domain.Retail && peer != domain.Enterprise {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var req T
		if common.DecodeStrictJSON(http.MaxBytesReader(w, r.Body, mesh.BodyLimit(r.URL.Path)), &req) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		handler(w, r, peer, req)
	}
}

func sendJSON(w http.ResponseWriter, v any) error {
	data, err := common.Marshal(v)
	if err != nil {
		return err
	}
	_, err = w.Write(append(data, '\n'))
	return err
}

func (s *server) plan(w http.ResponseWriter, _ *http.Request, peer string, c Candidate) {
	digest, err := hex.DecodeString(c.Digest)
	if c.Protocol == "" && domain.Current() != "" {
		w.WriteHeader(403)
		return
	}
	if c.Domain != peer || c.SiteID <= 0 || c.RequestID == "" || len(c.RequestID) > 128 || len(c.AttemptID) != 36 ||
		c.ChannelID <= 0 || c.Model == "" || len(c.Model) > 256 || err != nil || len(digest) != 32 {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	snapshot, err := s.current()
	now := s.now()
	if err != nil || snapshot == nil || snapshot.ExpiresAt <= now.Unix() {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if c.Protocol != "" {
		_, err = executionChannel(snapshot, c)
	} else {
		_, err = resolve(snapshot, c)
	}
	if err != nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}

	plan, status := s.reservePlan(c, now, snapshot.ExpiresAt)
	if status != http.StatusOK {
		w.WriteHeader(status)
		return
	}
	_ = sendJSON(w, plan)
}

func (s *server) reservePlan(c Candidate, now time.Time, expires int64) (Plan, int) {
	key := attemptKey{c.Domain, c.AttemptID}
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.plans[key]; ok {
		if existing.Candidate != c || existing.ExpiresAt <= now.Unix() {
			return Plan{}, http.StatusConflict
		}
		return existing, http.StatusOK
	}
	site, all := siteKey{c.Domain, c.SiteID}, siteKey{c.Domain, 0}
	if s.planned[site] >= 1024 || s.planned[all] >= 4096 {
		return Plan{}, http.StatusTooManyRequests
	}
	if previous, err := s.journal.load(c.Domain, c.AttemptID); err != nil || previous != nil {
		return Plan{}, http.StatusConflict
	}
	p := Plan{Candidate: c, PlanID: uuid.NewString(), ExpiresAt: min(now.Add(planLifetime).Unix(), expires)}
	s.plans[key] = p
	s.planned[site]++
	s.planned[all]++
	time.AfterFunc(planLifetime, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.plans[key].PlanID == p.PlanID {
			s.dropPlan(key, p)
		}
	})
	return p, http.StatusOK
}

func (s *server) dropPlan(key attemptKey, p Plan) {
	delete(s.plans, key)
	decrement(s.planned, p.Domain, p.SiteID)
}

func decrement(counts map[siteKey]int, peer string, id int) {
	for _, k := range []siteKey{{peer, 0}, {peer, id}} {
		counts[k]--
		if counts[k] == 0 {
			delete(counts, k)
		}
	}
}

// claim holds the process lock only through local admission and journal
// creation. Network I/O never takes place under this lock.
func (s *server) claim(peer string, e Execution) (Plan, *entry, bool, error) {
	raw, err := common.Marshal(e)
	if err != nil {
		return Plan{}, nil, false, err
	}
	fingerprint := Digest(raw)
	bodyDigest := Digest(e.Body)
	key := attemptKey{peer, e.AttemptID}
	s.mu.Lock()
	defer s.mu.Unlock()
	stored, err := s.journal.load(peer, e.AttemptID)
	if err != nil {
		return Plan{}, nil, false, err
	}
	if stored != nil {
		if stored.Fingerprint != fingerprint || stored.Result.Reference != e.Reference {
			return Plan{}, nil, false, errInvalid
		}
		if stored.Pending && stored.Deadline+60 >= s.now().Unix() {
			return Plan{}, nil, false, errInvalid
		}
		return Plan{}, stored, false, nil
	}
	p, found := s.plans[key]
	if !found || p.PlanID != e.PlanID || p.RequestID != e.RequestID || p.SiteID != e.SiteID || p.Digest != bodyDigest {
		return Plan{}, nil, false, errInvalid
	}
	now := s.now()
	site := siteKey{peer, e.SiteID}
	all := siteKey{peer, 0}
	record := &entry{Fingerprint: fingerprint, Deadline: e.Deadline, Result: Receipt{Reference: e.Reference, EventID: uuid.NewString(), Status: Declined}}
	if p.ExpiresAt > now.Unix() && now.Unix() < e.Deadline && e.Deadline <= now.Add(MaxDuration).Unix() &&
		s.running[site] < 32 && s.running[all] < 128 {
		record.Pending = true
		record.Result.Status = Unknown
	}
	if err := s.journal.save(record, true); err != nil {
		return Plan{}, nil, false, err
	}
	s.dropPlan(key, p)
	if record.Pending {
		s.running[site]++
		s.running[all]++
	}
	return p, record, record.Pending, nil
}

func (s *server) release(peer string, siteID int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	decrement(s.running, peer, siteID)
}

func (s *server) execute(w http.ResponseWriter, r *http.Request, peer string, e Execution) {
	if !e.Reference.valid(peer) || len(e.Body) == 0 || int64(len(e.Body)) > mesh.BodyLimit(executePath) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	plan, record, run, err := s.claim(peer, e)
	if err != nil {
		if errors.Is(err, errInvalid) {
			w.WriteHeader(http.StatusConflict)
		} else {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)
	stream := http.NewResponseController(w)
	_ = stream.SetWriteDeadline(time.Unix(e.Deadline, 0).Add(10 * time.Second))
	_ = stream.Flush()
	if run {
		defer s.release(peer, e.SiteID)
		// Client cancellation is not a zero-usage signal. Drain to the
		// authorized deadline to capture a definitive provider receipt.
		ctx, cancel := context.WithDeadline(context.WithoutCancel(r.Context()), time.Unix(e.Deadline, 0))
		defer cancel()
		var writeErr error
		send := func(f frame) {
			if writeErr == nil {
				writeErr = sendJSON(w, f)
				if writeErr == nil {
					writeErr = stream.Flush()
				}
			}
		}
		if plan.Protocol == "" {
			record.Result.Status, record.Result.Usage = s.forward(ctx, plan, e.Body, func(data []byte) { send(frame{Data: data}) })
		} else {
			record.Result.Status = Declined
			if snapshot, err := s.current(); err == nil && snapshot != nil && snapshot.ExpiresAt > s.now().Unix() {
				if channel, err := executionChannel(snapshot, plan.Candidate); err == nil {
					record.Result.Status, record.Result.Usage, record.Result.HTTPStatus = runNative(ctx, plan, e, channel, send)
				}
			}
		}
		record.Pending = false
		if err := s.journal.save(record, false); err != nil {
			common.SysError(common.LogText("relay error: %s", err.Error()))
			return
		}
	}
	_ = sendJSON(w, frame{Receipt: &record.Result})
}

func (s *server) lookup(peer string, ref Reference) (*entry, error) {
	if !ref.valid(peer) {
		return nil, errInvalid
	}
	stored, err := s.journal.load(peer, ref.AttemptID)
	if err != nil || stored == nil || stored.Result.Reference != ref || stored.Pending && stored.Deadline+60 >= s.now().Unix() {
		return nil, errInvalid
	}
	return stored, nil
}

func (s *server) receipt(w http.ResponseWriter, _ *http.Request, peer string, ref Reference) {
	stored, err := s.lookup(peer, ref)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	_ = sendJSON(w, stored.Result)
}

func (s *server) ack(w http.ResponseWriter, _ *http.Request, peer string, r Receipt) {
	stored, err := s.lookup(peer, r.Reference)
	if err != nil || stored.Result.EventID != r.EventID || !r.Valid(stored.Result.Reference) {
		w.WriteHeader(http.StatusConflict)
		return
	}
	want, _ := common.Marshal(stored.Result)
	got, _ := common.Marshal(r)
	if Digest(want) != Digest(got) {
		w.WriteHeader(http.StatusConflict)
		return
	}
	if !stored.Acked {
		stored.Acked = true
		if s.journal.save(stored, false) != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}
