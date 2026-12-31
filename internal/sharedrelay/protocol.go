// Package sharedrelay implements the private execution contract. The site
// narrows its authorization to one candidate. Only the site may authorize a
// different variant or create a new attempt after a definitive rejection.
package sharedrelay

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

const (
	planPath     = "/relay/plan"
	executePath  = "/relay/execute"
	receiptPath  = "/relay/receipt"
	ackPath      = "/relay/ack"
	planLifetime = 30 * time.Second
	MaxDuration  = 5 * time.Minute
	maxRequest   = 20 << 20
	maxResponse  = 32 << 20
	Declined     = "declined"
	Unknown      = "unknown"
	Completed    = "completed"
)

var errInvalid = errors.New("invalid relay operation")

type Candidate struct {
	Domain        string `json:"domain"`
	SiteID        int    `json:"site_id"`
	RequestID     string `json:"request_id"`
	AttemptID     string `json:"attempt_id"`
	Model         string `json:"model"`
	ChannelID     int    `json:"channel_id"`
	PolicyVersion int64  `json:"policy_version"`
	Stream        bool   `json:"stream"`
	Protocol      string `json:"protocol,omitempty"`
	Digest        string `json:"digest"`
}

type Plan struct {
	Candidate
	PlanID    string `json:"plan_id"`
	ExpiresAt int64  `json:"expires_at"`
}

type Reference struct {
	Domain       string `json:"domain"`
	SiteID       int    `json:"site_id"`
	RequestID    string `json:"request_id"`
	AttemptID    string `json:"attempt_id"`
	PlanID       string `json:"plan_id"`
	SettlementID string `json:"settlement_id"`
}

type Execution struct {
	Reference
	Deadline int64  `json:"deadline"`
	Metadata []byte `json:"-"`
	Body     []byte `json:"-"`
	Estimate int    `json:"estimate,omitempty"`
	Images   int    `json:"images,omitempty"`
}

type Receipt struct {
	Reference
	EventID    string `json:"event_id"`
	Status     string `json:"status"`
	Usage      *Usage `json:"usage,omitempty"`
	HTTPStatus int    `json:"http_status,omitempty"`
}

type PluginAudit = relaycommon.RequestPluginAudit

// Data frames are transient. A replay returns only the terminal receipt.
type frame struct {
	Audit       *PluginAudit `json:"plugin_audit,omitempty"`
	Data        []byte       `json:"-"`
	ContentType string       `json:"content_type,omitempty"`
	Status      int          `json:"status,omitempty"`
	Receipt     *Receipt     `json:"receipt,omitempty"`
}

func Digest(parts ...[]byte) string {
	sum := sha256.New()
	for _, b := range parts {
		_, _ = sum.Write(b)
	}
	return hex.EncodeToString(sum.Sum(nil))
}

func (r Reference) valid(peer string) bool {
	return r.Domain == peer && r.SiteID > 0 && len(r.RequestID) > 0 && len(r.RequestID) <= 128 &&
		len(r.PlanID) == 36 && len(r.AttemptID) == 36 && len(r.SettlementID) > 0 && len(r.SettlementID) <= 128
}

// EncodeChat creates a fresh DTO instead of relaying the client's headers,
// query string, opaque passthrough fields or user identifiers. Unsupported
// pricing variants are rejected before any reservation.
func EncodeChat(req dto.GeneralOpenAIRequest) ([]byte, error) {
	if req.Model == "" || len(req.Messages) == 0 || req.N != nil && *req.N != 1 ||
		len(req.ServiceTier) > 0 || len(req.ExtraBody) > 0 || len(req.Audio) > 0 ||
		len(req.Modalities) > 0 || len(req.SearchParameters) > 0 || req.WebSearchOptions != nil ||
		helper.ExceedsMaxTokensLimit(req.MaxTokens, req.MaxCompletionTokens, req.MinTokens) {
		return nil, errInvalid
	}
	req.User, req.Metadata, req.SafetyIdentifier, req.Store = nil, nil, nil, nil
	req.StreamOptions = nil
	if req.Stream != nil && *req.Stream {
		req.StreamOptions = &dto.StreamOptions{IncludeUsage: true}
	}
	raw, err := common.Marshal(req)
	if err != nil || len(raw) > maxRequest {
		return nil, errInvalid
	}
	return raw, nil
}

// Only normalized usage facts are accepted. In particular, upstream
// billing overrides, metadata and provider-defined objects never enter the
// execution journal or the site's pricing engine.
type Usage struct {
	Audio      bool                   `json:"audio,omitempty"`
	Waived     bool                   `json:"waived,omitempty"`
	Images     int                    `json:"images,omitempty"`
	Tools      map[string]int         `json:"tools,omitempty"`
	Semantic   string                 `json:"semantic,omitempty"`
	Source     string                 `json:"source,omitempty"`
	Cache5m    int                    `json:"cache_5m,omitempty"`
	Cache1h    int                    `json:"cache_1h,omitempty"`
	Cached     int                    `json:"cache_hit,omitempty"`
	PerCall    bool                   `json:"per_call,omitempty"`
	Prompt     int                    `json:"prompt_tokens"`
	Completion int                    `json:"completion_tokens"`
	Total      int                    `json:"total_tokens"`
	Input      dto.InputTokenDetails  `json:"prompt_tokens_details"`
	Output     dto.OutputTokenDetails `json:"completion_tokens_details"`
}

func (u *Usage) valid() bool {
	if u == nil || u.Prompt < 0 || u.Prompt > common.MaxQuota || u.Completion < 0 || u.Completion > common.MaxQuota ||
		u.Total < 0 || (u.Total == 0 && !u.PerCall && !u.Waived) || u.Total != u.Prompt+u.Completion || u.Total > common.MaxQuota ||
		u.Images < 0 || u.Images > dto.MaxImageN || u.Cached < 0 || u.Cached > common.MaxQuota || u.Cache5m < 0 || u.Cache1h < 0 || u.Cache5m > common.MaxQuota || u.Cache1h > common.MaxQuota || len(u.Tools) > 128 {
		return false
	}
	for k, n := range u.Tools {
		if len(k) == 0 || len(k) > 128 || n < 0 || n > 10000 {
			return false
		}
	}
	switch u.Semantic {
	case "", dto.BillingUsageSemanticGemini, dto.BillingUsageSemanticOpenAI, dto.BillingUsageSemanticAnthropic:
	default:
		return false
	}
	switch u.Source {
	case "", dto.BillingUsageSourceGeminiChat, dto.BillingUsageSourceClaudeMessages, dto.BillingUsageSourceOAIChat, dto.BillingUsageSourceOAIResponses:
	default:
		return false
	}
	d := u.Input
	for _, n := range []int{d.CachedTokens, d.CachedCreationTokens, d.CacheWriteTokens, d.TextTokens, d.AudioTokens, d.ImageTokens, d.CacheCreationInputTokens} {
		if n < 0 || n > common.MaxQuota || (n > u.Prompt && u.Semantic != dto.BillingUsageSemanticAnthropic) {
			return false
		}
	}
	if split := d.CacheWriteTokensDetails; split != nil && (split.TTL30mTokens < 0 || split.TTL30mTokens > d.CacheWriteTokens ||
		split.TTL12hTokens < 0 || split.TTL12hTokens != d.CacheWriteTokens-split.TTL30mTokens) {
		return false
	}
	if cached := d.CachedTokensDetails; cached != nil {
		for _, n := range []*int{cached.TextTokens, cached.ImageTokens, cached.AudioTokens} {
			if n != nil && (*n < 0 || *n > d.CachedTokens) {
				return false
			}
		}
	}
	return u.Output.AudioTokens >= 0 && u.Output.AudioTokens <= u.Completion && u.Output.ImageTokens >= 0 &&
		u.Output.ImageTokens <= u.Completion && u.Output.ReasoningTokens >= 0 && u.Output.ReasoningTokens <= u.Completion
}

func (u *Usage) DTO() *dto.Usage {
	return &dto.Usage{UsageSemantic: u.Semantic, UsageSource: u.Source, ClaudeCacheCreation5mTokens: u.Cache5m, ClaudeCacheCreation1hTokens: u.Cache1h, PromptCacheHitTokens: u.Cached, PromptTokens: u.Prompt, CompletionTokens: u.Completion, TotalTokens: u.Total, PromptTokensDetails: u.Input, CompletionTokenDetails: u.Output}
}

func (r *Receipt) Valid(ref Reference) bool {
	if r == nil || r.Reference != ref || len(r.EventID) != 36 {
		return false
	}
	switch r.Status {
	case Completed:
		return r.Usage.valid()
	case Declined, Unknown:
		return r.Usage == nil
	}
	return false
}
