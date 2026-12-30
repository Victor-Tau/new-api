package sharedrelay

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/google/uuid"
)

func (s *server) registerMJ(mux *http.ServeMux) {
	mux.Handle("POST "+service.MJPath, publication.Hold(serve(s.midjourney)))
}

var mjUpstreamID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,191}$`)

func (s *server) midjourney(w http.ResponseWriter, r *http.Request, peer string, op service.MJOperation) {
	if _, err := uuid.Parse(op.TaskID); err != nil || len(op.TaskID) != 36 || peer != domain.Retail || op.SiteID <= 0 ||
		op.ChannelID <= 0 || op.Version <= 0 || op.RequestID == "" || len(op.RequestID) > 128 || constant.MidjourneyModel2Action[op.Model] == "" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	switch op.Path {
	case "receipt", "ack":
		s.mjLookup(w, op)
	case "poll", "seed", "image":
		if op.KeySlot == nil || !mjUpstreamID.MatchString(op.UpstreamID) || len(op.Body) != 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		s.mjRead(w, r, op)
	default:
		if op.ImageURL != "" || !service.ValidMJPath(op.Path, op.Body, op.Model) || !validMJOrigin(op) ||
			op.Deadline <= s.now().Unix() || op.Deadline > s.now().Add(65*time.Second).Unix() {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		candidate := mjCandidate(op)
		if op.PlanID == "" {
			snap, err := s.current()
			if err != nil || snap == nil || snap.ExpiresAt <= s.now().Unix() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			ch, err := executionChannel(snap, candidate)
			if err != nil || (ch.Type != constant.ChannelTypeMidjourney && ch.Type != constant.ChannelTypeMidjourneyPlus) {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			plan, status := s.reservePlan(candidate, s.now(), snap.ExpiresAt)
			if status != http.StatusOK {
				w.WriteHeader(status)
				return
			}
			_ = sendJSON(w, service.MJReply{PlanID: plan.PlanID})
			return
		}
		if !s.takeMJPlan(candidate, op.PlanID) {
			w.WriteHeader(http.StatusConflict)
			return
		}
		defer s.release(domain.Retail, op.SiteID)
		s.mjSubmit(w, op)
	}
}

func (s *server) mjLookup(w http.ResponseWriter, op service.MJOperation) {
	item, err := s.journal.load(domain.Retail, op.TaskID)
	if err != nil || item == nil || item.MJ == nil || item.MJ.SiteID != op.SiteID || item.MJ.RequestID != op.RequestID ||
		item.MJ.Version != op.Version || item.MJ.ChannelID != op.ChannelID || item.MJ.TaskID != op.TaskID || item.MJ.PlanID != op.PlanID {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if item.Pending {
		w.WriteHeader(http.StatusConflict)
		return
	}
	if op.Path == "ack" && !item.Acked {
		item.Acked = true
		if s.journal.save(item, false) != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
	}
	_ = sendJSON(w, service.MJReply{Receipt: item.MJ})
}

func (s *server) mjChannel(op service.MJOperation) (*model.Channel, string, int, error) {
	snap, err := s.current()
	if err != nil {
		return nil, "", 0, errInvalid
	}
	c, err := executionChannel(snap, Candidate{ChannelID: op.ChannelID, Model: op.Model, PolicyVersion: op.Version})
	if err != nil || c.Type != constant.ChannelTypeMidjourney && c.Type != constant.ChannelTypeMidjourneyPlus {
		return nil, "", 0, errInvalid
	}
	var key string
	var slot int
	if op.KeySlot != nil {
		slot = *op.KeySlot
		if slot < 0 || slot >= len(c.Keys) || c.ChannelInfo.MultiKeyStatusList[slot] != 0 && c.ChannelInfo.MultiKeyStatusList[slot] != common.ChannelStatusEnabled {
			return nil, "", 0, errInvalid
		}
		key = c.Keys[slot]
	} else {
		selected, index, failure := c.GetNextEnabledKey()
		if failure != nil {
			return nil, "", 0, errInvalid
		}
		key, slot = selected, index
	}
	key = strings.TrimPrefix(key, "Bearer ")
	if key == "" || strings.ContainsAny(key, "\r\n") {
		return nil, "", 0, errInvalid
	}
	if op.KeySlot != nil && !hmac.Equal([]byte(op.ProviderBinding), []byte(mjBinding(c, key, op.SiteID, op.UpstreamID))) {
		return nil, "", 0, errInvalid
	}
	return c, key, slot, nil
}

// The link operation in journal.save(first=true) is the durable single
// dispatch gate. A submission is never retried, even after a lost response.
func (s *server) mjSubmit(w http.ResponseWriter, op service.MJOperation) {
	receipt := &service.MJReceipt{PlanID: op.PlanID, SiteID: op.SiteID, RequestID: op.RequestID, TaskID: op.TaskID, ChannelID: op.ChannelID, Version: op.Version}
	ref := Reference{Domain: domain.Retail, SiteID: op.SiteID, RequestID: op.RequestID, AttemptID: op.TaskID, PlanID: op.PlanID, SettlementID: op.TaskID}
	e := entry{Deadline: op.Deadline, Fingerprint: Digest(op.Body), Pending: true, MJ: receipt,
		Result: Receipt{Reference: ref, EventID: uuid.NewString(), Status: Unknown}}
	if s.journal.save(&e, true) != nil {
		w.WriteHeader(http.StatusConflict)
		return
	}
	reply := service.MJReply{Receipt: receipt}
	c, key, slot, err := s.mjChannel(op)
	if err == nil {
		receipt.KeySlot = slot
		ctx, cancel := context.WithDeadline(context.Background(), time.Unix(op.Deadline, 0))
		defer cancel()
		body, err := s.mjRequest(ctx, c, key, http.MethodPost, op.Path, op.Body)
		if err != nil || !decodeMJReply(body, op.Path, &reply) {
			// A provider may have created a task. Keep this entry pending
			// and the site reservation intact for reconciliation.
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if receipt.Accepted {
			receipt.ProviderBinding = mjBinding(c, key, op.SiteID, receipt.UpstreamID)
		}
	} else {
		receipt.Code = constant.MjRequestError
	}
	e.Pending = false
	if !receipt.Accepted {
		e.Result.Status = Declined
	}
	if s.journal.save(&e, false) != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	_ = sendJSON(w, reply)
}

func decodeMJReply(body []byte, path string, out *service.MJReply) bool {
	r := out.Receipt
	var response dto.MidjourneyResponse
	if common.Unmarshal(body, &response) != nil {
		var uploaded dto.MidjourneyUploadResponse
		if path != "/mj/submit/upload-discord-images" || common.Unmarshal(body, &uploaded) != nil || uploaded.Code != 1 || len(uploaded.Result) == 0 {
			return false
		}
		response.Code = uploaded.Code
		out.Upload = uploaded.Result
	}
	if response.Code <= 0 {
		return false
	}
	r.Code = response.Code
	r.Accepted = r.Code == 1 || r.Code == 21 || r.Code == 22
	if status, ok := response.Properties.(map[string]any); ok && status["status"] == "FAILURE" {
		r.Accepted = false
	}
	if r.Accepted && path != "/mj/submit/upload-discord-images" {
		if !mjUpstreamID.MatchString(response.Result) {
			return false
		}
		r.UpstreamID = response.Result
	}
	// Only the local public ID is returned by the site. Limit the free-form
	// fields a provider can echo in this reply.
	response.Result = ""
	response.Description = common.PublicErrorText(response.Description)
	if p, ok := response.Properties.(map[string]any); ok {
		response.Properties = map[string]any{"status": p["status"], "numberOfQueues": p["numberOfQueues"]}
	} else {
		response.Properties = nil
	}
	out.Response = &response
	return true
}

func (s *server) mjRequest(ctx context.Context, c *model.Channel, key, method, path string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.GetBaseURL(), "/")+path, bytes.NewReader(body))
	if err != nil {
		return nil, errInvalid
	}
	req.Header.Set("Mj-Api-Secret", key)
	req.Header.Set("Content-Type", "application/json")
	client := *s.client
	if settings := c.GetSetting(); settings.Proxy != "" {
		proxy, err := service.GetHttpClientWithProxySettings(settings.Proxy, settings)
		if err != nil {
			return nil, errInvalid
		}
		client = *proxy
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return nil, errInvalid
	}
	defer res.Body.Close()
	if res.StatusCode >= 400 && res.StatusCode < 500 && res.StatusCode != http.StatusRequestTimeout {
		return []byte(`{"code":4,"description":"do_request_failed"}`), nil
	}
	if res.StatusCode != http.StatusOK {
		return nil, errInvalid
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil || len(raw) > maxResponse || bytes.Contains(raw, []byte(key)) {
		return nil, errInvalid
	}
	return raw, nil
}

func (s *server) mjRead(w http.ResponseWriter, r *http.Request, op service.MJOperation) {
	c, key, _, err := s.mjChannel(op)
	if err != nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if op.Path == "image" {
		streamMJImage(w, r, op.ImageURL)
		return
	}
	var out service.MJReply
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if op.Path == "seed" {
		raw, err := s.mjRequest(ctx, c, key, http.MethodGet, "/mj/task/"+op.UpstreamID+"/image-seed", nil)
		var response dto.MidjourneyResponse
		if err != nil || common.Unmarshal(raw, &response) != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		out.Response = &response
	} else {
		body, _ := common.Marshal(map[string][]string{"ids": {op.UpstreamID}})
		raw, err := s.mjRequest(ctx, c, key, http.MethodPost, "/mj/task/list-by-condition", body)
		var tasks []dto.MidjourneyDto
		if err != nil || common.Unmarshal(raw, &tasks) != nil || len(tasks) != 1 || tasks[0].MjId != op.UpstreamID {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		out.Task = &tasks[0]
	}
	_ = sendJSON(w, out)
}

func streamMJImage(w http.ResponseWriter, r *http.Request, address string) {
	if address == "" || service.ValidateSSRFProtectedFetchURL(address) != nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil || req.URL.User != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	// Files have no authority to receive the channel credential, including
	// when the provider names its own origin.
	res, err := service.GetSSRFProtectedHTTPClient().Do(req)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	contentType, _, _ := strings.Cut(res.Header.Get("Content-Type"), ";")
	if res.StatusCode != http.StatusOK {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	switch contentType {
	case "image/webp", "image/jpeg", "image/png", "image/gif", "image/avif":
	default:
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	w.Header().Set("Content-Type", contentType)
	_, _ = io.Copy(w, res.Body)
}

// A changed key in the same slot must not read a previous account's job.
// The site receives only a task-scoped proof, never the key or its index alone.
func mjBinding(c *model.Channel, key string, site int, upstreamID string) string {
	mac := hmac.New(sha256.New, []byte(key))
	_, _ = fmt.Fprintf(mac, "new-api/midjourney/v1/%d/%d/%s/%s", site, c.Id, c.GetBaseURL(), upstreamID)
	return hex.EncodeToString(mac.Sum(nil))
}

func validMJOrigin(op service.MJOperation) bool {
	var input dto.MidjourneyRequest
	if common.Unmarshal(op.Body, &input) != nil {
		return false
	}
	id := input.TaskId
	if op.Path == "/mj/submit/simple-change" {
		ref := service.ConvertSimpleChangeParams(input.Content)
		if ref == nil || id != "" {
			return false
		}
		id = ref.TaskId
	}
	if id == "" {
		if op.Path == "/mj/submit/action" || op.Path == "/mj/submit/change" || op.Path == "/mj/submit/modal" {
			return false
		}
		return op.KeySlot == nil && op.UpstreamID == "" && op.ProviderBinding == ""
	}
	return op.KeySlot != nil && op.ProviderBinding != "" && op.UpstreamID == id && mjUpstreamID.MatchString(id)
}

func mjCandidate(op service.MJOperation) Candidate {
	op.PlanID = ""
	data, _ := common.Marshal(op)
	return Candidate{Domain: domain.Retail, SiteID: op.SiteID, AttemptID: op.TaskID, RequestID: op.RequestID, Model: op.Model,
		ChannelID: op.ChannelID, PolicyVersion: op.Version, Protocol: "mj_proxy", Digest: Digest(data)}
}

func (s *server) takeMJPlan(candidate Candidate, id string) bool {
	key := attemptKey{candidate.Domain, candidate.AttemptID}
	site, all := siteKey{candidate.Domain, candidate.SiteID}, siteKey{candidate.Domain, 0}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.plans[key]
	if !ok || p.PlanID != id || p.Candidate != candidate || p.ExpiresAt <= s.now().Unix() || s.running[site] >= 32 || s.running[all] >= 128 {
		return false
	}
	s.dropPlan(key, p)
	s.running[site]++
	s.running[all]++
	return true
}
