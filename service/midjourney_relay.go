package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/model"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

const MJPath = "/relay/midjourney"

// The site never forwards a URL or user credential for a billable operation.
// Path must be a known MJ route. A separate image read is credentialless.
type MJOperation struct {
	PlanID          string `json:",omitempty"`
	ProviderBinding string `json:",omitempty"`
	SiteID          int
	TaskID          string
	RequestID       string
	ChannelID       int
	Model           string
	Version         int64
	Path            string
	Deadline        int64
	Body            common.RawMessage `json:",omitempty"`
	UpstreamID      string            `json:",omitempty"`
	KeySlot         *int              `json:",omitempty"`
	ImageURL        string            `json:",omitempty"`
}

// MJReceipt is the entire replayable record. Prompts, images, response
// bodies, credentials and API tokens never enter the relay journal.
type MJReceipt struct {
	PlanID          string
	ProviderBinding string
	SiteID          int
	TaskID          string
	RequestID       string
	ChannelID       int
	Version         int64
	Code            int
	KeySlot         int
	UpstreamID      string
	Accepted        bool
}

type MJReply struct {
	PlanID   string                  `json:",omitempty"`
	Receipt  *MJReceipt              `json:",omitempty"`
	Response *dto.MidjourneyResponse `json:",omitempty"`
	Upload   []string                `json:",omitempty"`
	Task     *dto.MidjourneyDto      `json:",omitempty"`
}

func ValidMJPath(path string, body []byte, modelName string) bool {
	switch path {
	case "/mj/submit/action", "/mj/submit/shorten", "/mj/submit/modal", "/mj/submit/imagine", "/mj/submit/change",
		"/mj/submit/simple-change", "/mj/submit/describe", "/mj/submit/blend", "/mj/submit/edits", "/mj/submit/video",
		"/mj/insight-face/swap", "/mj/submit/upload-discord-images":
	default:
		return false
	}
	var request dto.MidjourneyRequest
	if common.Unmarshal(body, &request) != nil || constant.MidjourneyModel2Action[modelName] == "" {
		return false
	}
	resolved, _, ok := GetMjRequestModel(relayconstant.Path2RelayModeMidjourney(path), &request)
	return ok && resolved == modelName
}

func NewMJOperation(task *model.Midjourney, path string) (MJOperation, error) {
	op := MJOperation{SiteID: task.SiteID, TaskID: task.MjId, RequestID: task.RequestID, ChannelID: task.ChannelId,
		PlanID: task.PlanID, Version: task.PolicyVersion, Model: task.ModelName, Path: path}
	if domain.Current() != domain.Retail || task.SiteID <= 0 {
		return op, model.ErrSiteMismatch
	}
	if path == "receipt" || path == "ack" {
		return op, nil
	}
	snapshot, err := publication.Current()
	if err != nil {
		return op, err
	}
	for _, ch := range snapshot.Channels {
		if ch.ID != task.ChannelId || ch.Variant == "" || ch.Variant != task.ChannelVariant ||
			(ch.Type != constant.ChannelTypeMidjourney && ch.Type != constant.ChannelTypeMidjourneyPlus) {
			continue
		}
		op.Version = snapshot.Version
		if path == "poll" || path == "seed" || path == "image" {
			op.UpstreamID = task.UpstreamID
			op.KeySlot = &task.KeySlot
			op.ProviderBinding = task.ProviderBinding
		}
		return op, nil
	}
	return op, model.ErrSiteMismatch
}

func sendMJOperation(ctx context.Context, op MJOperation) (*http.Response, error) {
	if domain.Current() != domain.Retail {
		return nil, model.ErrSiteMismatch
	}
	data, err := common.Marshal(op)
	if err != nil {
		return nil, err
	}
	res, err := mesh.Do(ctx, domain.Relay, MJPath, data)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, errors.New("Midjourney relay unavailable")
	}
	return res, nil
}

func CallMJ(ctx context.Context, op MJOperation) (*MJReply, error) {
	timeout := 20 * time.Second
	if strings.HasPrefix(op.Path, "/mj/") && op.PlanID != "" {
		timeout = 65 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, err := sendMJOperation(ctx, op)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var reply MJReply
	if common.DecodeStrictJSON(io.LimitReader(res.Body, 32<<20), &reply) != nil {
		return nil, errors.New("invalid Midjourney relay response")
	}
	return &reply, nil
}

func AckMJ(ctx context.Context, task *model.Midjourney) {
	op, err := NewMJOperation(task, "ack")
	if err != nil {
		return
	}
	if _, err = CallMJ(ctx, op); err == nil {
		if err := model.DB.Model(&model.Midjourney{}).Where("id=? AND site_id=? AND mj_id=?", task.Id, task.SiteID, task.MjId).Update("pending_ack", false).Error; err == nil {
			task.PendingAck = false
		}
	}
}

// ApplyMJReceipt is shared by the original request and the recovery poller.
// Only the caller that committed the transition may write a consumption log.
func ApplyMJReceipt(task *model.Midjourney, r *MJReceipt) (bool, error) {
	if r == nil || r.SiteID != task.SiteID || r.ChannelID != task.ChannelId || r.TaskID != task.MjId ||
		r.PlanID != task.PlanID || r.RequestID != task.RequestID || r.Version != task.PolicyVersion || r.KeySlot < 0 || r.Accepted && r.ProviderBinding == "" {
		return false, model.ErrSiteMismatch
	}
	task.Code, task.KeySlot, task.UpstreamID = r.Code, r.KeySlot, r.UpstreamID
	task.ProviderBinding = r.ProviderBinding
	if r.Accepted {
		task.Status = "SUBMITTED"
		if task.Action == constant.MjActionUpload {
			task.Status, task.Progress, task.FinishTime = "SUCCESS", "100%", time.Now().UnixMilli()
		}
	} else {
		task.FailReason = "Midjourney submission rejected"
		task.FinishTime = time.Now().UnixMilli()
	}
	return model.PostMidjourney(task, model.MJReserved, r.Accepted)
}

func imageKey(task *model.Midjourney, expires int64) string {
	return fmt.Sprintf("mj-image:%d:%d:%d:%d", task.SiteID, task.UserId, task.Id, expires)
}

func MJImageURL(task *model.Midjourney) string {
	if task == nil || task.ImageUrl == "" || task.UserId <= 0 || task.SiteID <= 0 || task.Posting != model.MJAccepted {
		return ""
	}
	expires := time.Now().Add(15 * time.Minute).Unix()
	access, err := IssueTaskArtifactAccess(task.MjId, imageKey(task, expires))
	if err != nil {
		return ""
	}
	path := common.RetailSiteURL(system_setting.ServerAddress, "mj/image/"+url.PathEscape(task.MjId))
	if path == "" {
		return ""
	}
	return path + "?expires=" + strconv.FormatInt(expires, 10) + "&access=" + access
}

func VerifyMJImage(task *model.Midjourney, access, expiry string) bool {
	expires, err := strconv.ParseInt(expiry, 10, 64)
	return err == nil && expires > time.Now().Unix() && task != nil && task.SiteID > 0 && task.UserId > 0 && task.Posting == model.MJAccepted && task.ImageUrl != "" &&
		VerifyTaskArtifactAccess(access, task.MjId, imageKey(task, expires))
}

func StreamMJImage(ctx context.Context, w http.ResponseWriter, task *model.Midjourney) error {
	op, err := NewMJOperation(task, "image")
	if err != nil {
		return err
	}
	op.ImageURL = task.ImageUrl
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	res, err := sendMJOperation(ctx, op)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	_, err = io.Copy(w, res.Body)
	return err
}

// A private task identifier is resolved only after authenticating the
// original site, user and API token. Console queries remain user-scoped.
func OwnedMJTask(ctx context.Context, userID, tokenID int, id string) *model.Midjourney {
	site := model.RequestSite(ctx)
	if domain.Current() != domain.Retail || site == nil || site.Kind != model.SiteRetail || site.Status != "active" || userID <= 0 || tokenID <= 0 || id == "" {
		return nil
	}
	var task model.Midjourney
	if err := model.DB.Where("site_id = ? AND user_id = ? AND token_id = ? AND mj_id = ?", site.ID, userID, tokenID, id).Take(&task).Error; err != nil {
		return nil
	}
	return &task
}
