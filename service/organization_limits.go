package service

import (
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

type organizationLimits struct {
	MaxConcurrent int
	RPM           int
	TPM           int
}

// Zero means use the site defaults. Negative settings fail closed.
func (l *organizationLimits) defaults(concurrent, rpm, tpm int) {
	if l.MaxConcurrent == 0 {
		l.MaxConcurrent = concurrent
	}
	if l.RPM == 0 {
		l.RPM = rpm
	}
	if l.TPM == 0 {
		l.TPM = tpm
	}
}

type organizationLimitPolicy struct {
	OrganizationID int
	MemberID       int
	Organization   organizationLimits `gorm:"embedded;embeddedPrefix:org_"`
	Member         organizationLimits `gorm:"embedded;embeddedPrefix:member_"`
}

func loadOrganizationLimitPolicy(c *gin.Context, info *relaycommon.RelayInfo) (organizationLimitPolicy, error) {
	var p organizationLimitPolicy
	if !organizationRequest(c) || info == nil || info.UserId <= 0 || info.UserId != c.GetInt("id") || c.GetBool("use_access_token") {
		return p, model.ErrSiteMismatch
	}
	ctx := c.Request.Context()
	site := model.RequestSite(ctx)
	if site.OrganizationID == nil || *site.OrganizationID <= 0 || site.Status != "active" {
		return p, model.ErrSiteMismatch
	}
	err := model.DB.WithContext(ctx).Table("organization_members AS m").
		Select("m.organization_id, m.id AS member_id, o.max_concurrent AS org_max_concurrent, o.rpm AS org_rpm, o.tpm AS org_tpm, "+
			"m.max_concurrent AS member_max_concurrent, m.rpm AS member_rpm, m.tpm AS member_tpm").
		Joins("JOIN organizations o ON o.id = m.organization_id").
		Joins("JOIN sites s ON s.organization_id = o.id").
		Where("s.id = ? AND s.kind = ? AND o.id = ? AND m.user_id = ?", site.ID, model.SiteOrganization, *site.OrganizationID, info.UserId).
		Where("s.status = ? AND o.status = ? AND m.status = ?", "active", "active", model.MemberActive).Take(&p).Error
	if err != nil {
		return p, err
	}
	if p.MemberID <= 0 || p.OrganizationID != *site.OrganizationID {
		return p, model.ErrSiteMismatch
	}
	p.Organization.defaults(32, 240, 1000000)
	p.Member.defaults(4, 60, 200000)
	return p, nil
}

// Use a rolling minute of one-second buckets. A clock-minute boundary or
// midnight must not let a caller spend two whole minutes' budgets at once.
type organizationRateSample struct {
	second, requests, tokens int64
}

type organizationRateWindow struct {
	active  int
	samples []organizationRateSample
}

func (w *organizationRateWindow) expire(now int64) {
	for len(w.samples) > 0 && w.samples[0].second <= now-60 {
		w.samples = w.samples[1:]
	}
}

func (w *organizationRateWindow) allows(l organizationLimits, open, requests int, tokens int64) bool {
	if l.MaxConcurrent < w.active+open || l.RPM <= 0 || l.TPM <= 0 {
		return false
	}
	rpm, tpm := int64(requests), tokens
	for _, sample := range w.samples {
		rpm += sample.requests
		tpm += sample.tokens
	}
	return rpm <= int64(l.RPM) && tpm <= int64(l.TPM)
}

func (w *organizationRateWindow) record(now int64, requests int, tokens int64) {
	if requests == 0 && tokens == 0 {
		return
	}
	w.expire(now)
	if len(w.samples) == 0 || w.samples[len(w.samples)-1].second != now {
		w.samples = append(w.samples, organizationRateSample{second: now})
	}
	b := &w.samples[len(w.samples)-1]
	b.requests += int64(requests)
	// Untrusted upstream totals cannot wrap subsequent admission checks.
	b.tokens = min(b.tokens+tokens, common.MaxWalletQuota)
}

type organizationRateKey struct {
	org, member int
}

type organizationAdmission struct {
	key          organizationRateKey
	windows      [2]*organizationRateWindow
	pendingInput int64
	output       int64
	seen         map[string]bool
}

// Single-instance request admission only. Wallet correctness is enforced by
// the primary database independently of this short-lived process state.
type organizationLimiter struct {
	mu      sync.Mutex
	clock   func() time.Time
	last    int64
	sweep   int64
	windows map[organizationRateKey]*organizationRateWindow
	active  map[*relaycommon.RelayInfo]*organizationAdmission
}

func newOrganizationLimiter(clock func() time.Time) *organizationLimiter {
	return &organizationLimiter{
		clock: clock, windows: make(map[organizationRateKey]*organizationRateWindow),
		active: make(map[*relaycommon.RelayInfo]*organizationAdmission),
	}
}

var organizationRequestLimits = newOrganizationLimiter(time.Now)
var errOrganizationRateLimit = errors.New("organization rate limit exceeded")

func (l *organizationLimiter) now() int64 {
	l.last = max(l.last, l.clock().Unix())
	if l.last >= l.sweep {
		for key, w := range l.windows {
			w.expire(l.last)
			if w.active == 0 && len(w.samples) == 0 {
				delete(l.windows, key)
			}
		}
		l.sweep = l.last + 60
	}
	return l.last
}

func (l *organizationLimiter) admit(info *relaycommon.RelayInfo, p organizationLimitPolicy, tokens int, initial, newTurn bool) error {
	if tokens < 0 || tokens > common.MaxQuota {
		return model.ErrOrganizationOperation
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	key := organizationRateKey{p.OrganizationID, p.MemberID}
	current := l.active[info]
	if current != nil && current.key != key || !initial && current == nil {
		return model.ErrSiteMismatch
	}
	if initial && current != nil {
		return nil // Retries retain the existing concurrency slot and RPM.
	}
	open, requests := 0, 0
	if initial {
		open = 1
		current = &organizationAdmission{key: key}
		for i, k := range [2]organizationRateKey{{org: key.org}, key} {
			if l.windows[k] == nil {
				l.windows[k] = &organizationRateWindow{}
			}
			current.windows[i] = l.windows[k]
		}
	}
	if initial || newTurn {
		requests = 1
	}
	for i, limit := range [2]organizationLimits{p.Organization, p.Member} {
		window := current.windows[i]
		window.expire(now)
		if !window.allows(limit, open, requests, int64(tokens)) {
			return errOrganizationRateLimit
		}
	}
	// Neither level is charged when the other rejects the request.
	for _, w := range current.windows {
		w.active += open
		w.record(now, requests, int64(tokens))
	}
	current.pendingInput = min(common.MaxQuota, current.pendingInput+int64(tokens))
	l.active[info] = current
	return nil
}

// Charge only input beyond the admitted estimate, plus the observed output.
// A realtime final bill is cumulative and repeats the already reported events.
func (l *organizationLimiter) measured(info *relaycommon.RelayInfo, event, usage string) {
	var meter organizationUsage
	if usage == "" || common.UnmarshalJsonStr(usage, &meter) != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	current := l.active[info]
	if current == nil || current.seen[event] || event == "" && len(current.seen) != 0 {
		return
	}
	if current.seen == nil {
		current.seen = make(map[string]bool)
	}
	current.seen[event] = true
	input := max(int64(min(meter.PromptTokens, common.MaxQuota))-current.pendingInput, 0)
	output := int64(max(0, min(meter.CompletionTokens, common.MaxQuota)))
	now := l.now()
	for _, w := range current.windows {
		w.record(now, 0, input+output)
	}
	current.pendingInput = 0
	current.output = min(common.MaxQuota, current.output+output)
}

func (l *organizationLimiter) finish(info *relaycommon.RelayInfo) {
	l.mu.Lock()
	defer l.mu.Unlock()
	current := l.active[info]
	if current == nil {
		return
	}
	delete(l.active, info)
	now := l.now()
	// Include measured output on failures even when no settlement was made.
	output := max(0, min(info.PerformanceOutputTokens, common.MaxQuota)-current.output)
	for _, w := range current.windows {
		w.active--
		w.record(now, 0, output)
	}
}

func AdmitOrganizationRequest(c *gin.Context, info *relaycommon.RelayInfo, tokens int) *types.NewAPIError {
	p, err := loadOrganizationLimitPolicy(c, info)
	if err == nil {
		err = organizationRequestLimits.admit(info, p, tokens, true, false)
	}
	if err == nil {
		return nil
	}
	if errors.Is(err, errOrganizationRateLimit) {
		return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgRelayBusy)),
			"rate_limit_error", http.StatusTooManyRequests, types.ErrOptionWithSkipRetry())
	}
	return organizationBillingError(i18n.StatedLang(c), err, tokens)
}

func FinishOrganizationRequest(_ *gin.Context, info *relaycommon.RelayInfo) {
	organizationRequestLimits.finish(info)
}

func OrganizationRealtimeLimit(c *gin.Context, info *relaycommon.RelayInfo, tokens int, newTurn bool) error {
	p, err := loadOrganizationLimitPolicy(c, info)
	if err != nil {
		return err
	}
	return organizationRequestLimits.admit(info, p, tokens, false, newTurn)
}
