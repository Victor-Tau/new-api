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
	current      func() (*publication.Snapshot, error)
	now          func() time.Time
	client       *http.Client
	journal      journal
	mu           sync.Mutex
	admission    *admission
	claiming     sync.Map
	beforeCommit func(*entry) error
	tasks        map[attemptKey]*preparedTask
	taskBytes    int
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
	}
	s.register(mux)
	s.registerWebSockets(ctx, mux)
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
	s.admission = newAdmission()

	s.registerMJ(mux)
	s.registerTasks(mux)
	mux.HandleFunc("POST "+planPath, serve(s.plan))
	mux.Handle("POST "+executePath, publication.Hold(http.HandlerFunc(s.serveExecution)))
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
		c.ChannelID <= 0 || c.Model == "" || len(c.Model) > 256 || len(c.Protocol) > 128 || err != nil || len(digest) != 32 {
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

// Only callers for the same domain and attempt wait for an in-progress
// claim. Journal I/O and upstream work never hold the admission lock.
func (s *server) lockAttempt(key attemptKey) func() {
	done := make(chan struct{})
	for {
		previous, loaded := s.claiming.LoadOrStore(key, done)
		if !loaded {
			return func() { s.claiming.Delete(key); close(done) }
		}
		<-previous.(chan struct{})
	}
}

func (s *server) reservePlan(c Candidate, now time.Time, expires int64) (Plan, int) {
	defer s.lockAttempt(attemptKey{c.Domain, c.AttemptID})()
	if previous, err := s.journal.load(c.Domain, c.AttemptID); err != nil || previous != nil {
		return Plan{}, http.StatusConflict
	}
	p := Plan{Candidate: c, PlanID: uuid.NewString(), ExpiresAt: min(now.Add(planLifetime).Unix(), expires)}
	gate := s.admission
	result, code := gate.apply("reserve", p, now.Unix(), 0)
	if code == http.StatusOK && result.PlanID == p.PlanID {
		time.AfterFunc(planLifetime, func() { gate.apply("expire", p, 0, 0) })
	}
	return result, code
}

func (s *server) takeMJPlan(candidate Candidate, id string) bool {
	_, code := s.admission.apply("midjourney", Plan{Candidate: candidate, PlanID: id}, s.now().Unix(), 0)
	return code == http.StatusOK
}

func (s *server) claim(peer string, e Execution) (Plan, *entry, bool, error) {
	raw, err := common.Marshal(e)
	if err != nil {
		return Plan{}, nil, false, err
	}
	bodyDigest := Digest(e.Body)
	fingerprint := Digest(raw, []byte(bodyDigest))
	defer s.lockAttempt(attemptKey{peer, e.AttemptID})()
	claim := Plan{Candidate: Candidate{Domain: peer, SiteID: e.SiteID, AttemptID: e.AttemptID, RequestID: e.RequestID, Digest: bodyDigest}, PlanID: e.PlanID}
	record := &entry{Fingerprint: fingerprint, Deadline: e.Deadline, Result: Receipt{Reference: e.Reference, EventID: uuid.NewString(), Status: Declined}}
	if s.beforeCommit != nil {
		if err := s.beforeCommit(record); err != nil {
			return Plan{}, nil, false, err
		}
	}
	return s.begin(claim, record)
}

func (s *server) release(peer string, siteID int) {
	s.admission.apply("release", Plan{Candidate: Candidate{Domain: peer, SiteID: siteID}}, 0, 0)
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
	w.Header().Set("Content-Type", "application/octet-stream")
	frames := frameWriter{dst: w}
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
				writeErr = frames.write(f)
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
		if err := s.finish(record); err != nil {
			common.SysError(common.LogText("relay error: %s", err.Error()))
			return
		}
	}
	_ = frames.write(frame{Receipt: &record.Result})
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
