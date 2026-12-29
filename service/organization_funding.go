package service

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// A missing site for a previously selected enterprise route must not cause
// the account's personal billing preference to be consulted.
func requiresOrganizationBilling(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if organizationRequest(c) || organizationBilled(info) {
		return true
	}
	if info != nil {
		if s, ok := info.Billing.(*BillingSession); ok && s != nil {
			if _, organization := s.funding.(*OrganizationFunding); organization {
				return true
			}
		}
	}
	if c != nil {
		_, selected := c.Get("organization_candidate")
		return selected
	}
	return false
}

func organizationBillingError(lang string, err error, estimate int) *types.NewAPIError {
	code, status := types.ErrorCodeUpdateDataError, http.StatusInternalServerError
	message := i18n.Translate(lang, i18n.MsgDatabaseError)
	switch {
	case errors.Is(err, model.ErrOrganizationFunds):
		code, status = types.ErrorCodeInsufficientUserQuota, http.StatusForbidden
		message = i18n.Translate(lang, i18n.MsgQuotaPreConsumeInsufficient, map[string]any{
			"Remaining": "—", "Required": logger.FormatQuota(estimate),
		})
	case errors.Is(err, model.ErrSiteMismatch), errors.Is(err, gorm.ErrRecordNotFound):
		code, status = types.ErrorCodeAccessDenied, http.StatusForbidden
		message = i18n.Translate(lang, i18n.MsgDistributorGroupAccessDenied)
	case errors.Is(err, model.ErrOrganizationConflict), errors.Is(err, model.ErrOrganizationOperation), errors.Is(err, model.ErrContractPrice):
		code, status = types.ErrorCodeModelPriceError, http.StatusBadRequest
		message = i18n.Translate(lang, i18n.MsgRelayRequestRejected)
	}
	return types.NewErrorWithStatusCode(errors.New(message), code, status, types.ErrOptionWithSkipRetry())
}

// The distributor's identity and selected route are authoritative. ChannelMeta
// may still describe the previous attempt when a retry is priced.
func organizationAttempt(c *gin.Context, info *relaycommon.RelayInfo) (model.OrganizationCharge, error) {
	var attempt model.OrganizationCharge
	if !organizationRequest(c) || info == nil || c.GetBool("use_access_token") {
		return attempt, model.ErrSiteMismatch
	}
	userID, tokenID := c.GetInt("id"), c.GetInt("token_id")
	value, _ := c.Get("organization_candidate")
	chosen, ok := value.(model.OrganizationCandidate)
	if !ok || userID <= 0 || info.UserId != userID || info.TokenId != tokenID || tokenID < 0 ||
		(tokenID == 0) != info.IsPlayground || chosen.Route.Model != info.OriginModelName ||
		chosen.Route.ChannelID != common.GetContextKeyInt(c, constant.ContextKeyChannelId) ||
		chosen.Group.Code != common.GetContextKeyString(c, constant.ContextKeyUsingGroup) {
		return attempt, model.ErrSiteMismatch
	}
	price, ok := info.OrganizationPrice.(model.ContractPrice)
	if !ok || price.Revision != chosen.Price.Revision || price.ChannelType != chosen.Route.ChannelType ||
		price.Validate() != nil {
		return attempt, model.ErrContractPrice
	}
	ctx := c.Request.Context()
	binding, err := model.ResolveSiteUser(model.DB.WithContext(ctx), model.RequestSite(ctx), userID)
	if err != nil {
		return attempt, err
	}
	if binding.OrganizationID != chosen.Contract.OrganizationID {
		return attempt, model.ErrSiteMismatch
	}
	if tokenID == 0 {
		session, _, err := ValidateLoginSession(AuthIdentity{
			UserID: userID, SessionID: c.GetString("session_id"),
			UserAuthVersion: c.GetInt64("auth_version"), SessionVersion: c.GetInt64("session_version"),
		})
		if err != nil || session.SiteBinding != binding || (c.GetString("organization_playground_group") != chosen.Group.Code && c.GetString("organization_playground_group") != "auto") {
			return attempt, model.ErrSiteMismatch
		}
	}
	if price.TaskUsageBilling {
		if info.TaskRelayInfo == nil {
			return attempt, model.ErrContractPrice
		}
		attempt.TaskID = info.PublicTaskID
		attempt.TaskSnapshot, err = model.OrganizationTaskDigest(attempt.TaskID, price.Revision, info.TieredBillingSnapshot)
		if err != nil {
			return attempt, err
		}
	}
	return model.OrganizationCharge{
		TaskID: attempt.TaskID, TaskSnapshot: attempt.TaskSnapshot,
		SiteID: binding.SiteID, OrganizationID: binding.OrganizationID, MemberID: binding.MemberID,
		UserID: userID, TokenID: tokenID, ContractID: chosen.Contract.ID, ContractVersion: chosen.Contract.Version,
		ModelGroupID: chosen.Group.ID, Model: chosen.Route.Model, ChannelID: chosen.Route.ChannelID, Price: chosen.Price,
	}, nil
}

func organizationSession(info *relaycommon.RelayInfo) (*BillingSession, *OrganizationFunding, error) {
	if info == nil || info.BillingSource != BillingSourceOrganization {
		return nil, nil, model.ErrSiteMismatch
	}
	s, ok := info.Billing.(*BillingSession)
	if !ok || s == nil || s.relayInfo != info {
		return nil, nil, model.ErrSiteMismatch
	}
	f, ok := s.funding.(*OrganizationFunding)
	if !ok || f == nil {
		return nil, nil, model.ErrSiteMismatch
	}
	return s, f, nil
}

// Note: .agents/notes/implemented/architecture/2026-12-29-organization-ledger.md
func reserveOrganizationBilling(c *gin.Context, info *relaycommon.RelayInfo, estimate int) (*BillingSession, *types.NewAPIError) {
	lang := i18n.StatedLang(c)
	attempt, err := organizationAttempt(c, info)
	if err != nil {
		return nil, organizationBillingError(lang, err, estimate)
	}
	var s *BillingSession
	var f *OrganizationFunding
	if info.Billing == nil {
		if info.BillingSource != "" || info.RealtimeChargedQuota != 0 {
			return nil, organizationBillingError(lang, model.ErrOrganizationConflict, estimate)
		}
		// Never derive the charge ID from a header, request body or socket ID.
		f = &OrganizationFunding{chargeID: uuid.NewString(), requestID: info.RequestId}
		if f.requestID == "" {
			f.requestID = f.chargeID
		}
		s = &BillingSession{relayInfo: info, funding: f, lang: lang}
	} else {
		s, f, err = organizationSession(info)
		if err != nil {
			return nil, organizationBillingError(lang, err, estimate)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if apiErr := s.reserveOrganizationLocked(f, attempt, estimate); apiErr != nil {
		return nil, apiErr
	}
	return s, nil
}

func (s *BillingSession) reserveOrganizationLocked(f *OrganizationFunding, attempt model.OrganizationCharge, estimate int) *types.NewAPIError {
	if estimate >= common.MaxQuota {
		return organizationBillingError(s.lang, model.ErrOrganizationFunds, estimate)
	}
	if s.settled || s.refunded || f.review || s.relayInfo.RealtimeCommitUnknown ||
		s.relayInfo.QuotaClamp != nil || estimate < 0 {
		return organizationBillingError(s.lang, model.ErrOrganizationOperation, estimate)
	}
	// A failed admission must not replace the last successful price.
	previous := f.attempt
	if f.sequence > 0 && (attempt.OrganizationID != previous.OrganizationID || attempt.SiteID != previous.SiteID ||
		attempt.MemberID != previous.MemberID || attempt.UserID != previous.UserID || attempt.TokenID != previous.TokenID) {
		return organizationBillingError(s.lang, model.ErrSiteMismatch, estimate)
	}
	f.attempt = attempt
	if err := f.PreConsume(estimate); err != nil {
		f.attempt = previous
		return organizationBillingError(s.lang, err, estimate)
	}
	s.preConsumedQuota = f.total
	s.relayInfo.OrganizationPrice = attempt.Price
	s.syncRelayInfo()
	return nil
}

func (f *OrganizationFunding) operation(kind string, amount int, usage string) model.OrganizationOperation {
	return model.OrganizationOperation{
		OrganizationID: f.attempt.OrganizationID, ChargeID: f.chargeID, Kind: kind,
		OperationID: kind + ":" + f.chargeID, Amount: int64(amount), Usage: usage,
		Actor: model.Actor{SiteID: f.attempt.SiteID, UserID: f.attempt.UserID, RequestID: f.requestID},
	}
}

// PreConsume accepts a cumulative target. Even an unchanged or cheaper retry
// must refresh the selected group and validate the current entitlement.
func (f *OrganizationFunding) PreConsume(amount int) error {
	kind := model.OrgReserve
	if f.sequence > 0 {
		kind = model.OrgIncrease
	}
	op := f.operation(kind, amount, "")
	op.Attempt = &f.attempt
	if kind == model.OrgIncrease {
		op.OperationID += ":" + strconv.Itoa(f.sequence)
	}
	if _, err := model.ApplyOrganizationOperation(op); err != nil {
		return err
	}
	f.sequence++
	f.total = max(f.total, amount)
	return nil
}

func (f *OrganizationFunding) load() (*model.OrganizationCharge, error) {
	a := &f.attempt
	var charge model.OrganizationCharge
	err := model.DB.Where("organization_id = ? AND charge_id = ? AND site_id = ? AND member_id = ? AND user_id = ? AND token_id = ?",
		a.OrganizationID, f.chargeID, a.SiteID, a.MemberID, a.UserID, a.TokenID).Take(&charge).Error
	if err != nil {
		return nil, err
	}
	if charge.ChargeID != f.chargeID || charge.Model != a.Model || charge.ContractID != a.ContractID ||
		charge.ContractVersion != a.ContractVersion || charge.ModelGroupID != a.ModelGroupID || charge.ChannelID != a.ChannelID ||
		common.UnmarshalJsonStr(charge.PriceSnapshot, &charge.Price) != nil || charge.Price.Validate() != nil ||
		charge.Price.Revision != a.Price.Revision {
		return nil, model.ErrContractPrice
	}
	return &charge, nil
}

// OrganizationBillingCharge reads the persisted snapshot, never the current
// price table. It remains usable after the contract or membership expires.
func OrganizationBillingCharge(info *relaycommon.RelayInfo) (*model.OrganizationCharge, error) {
	s, f, err := organizationSession(info)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return f.load()
}

func (s *BillingSession) reviewOrganizationLocked(f *OrganizationFunding) error {
	if s.settled || s.refunded {
		return nil
	}
	// Never allow cleanup to release a possibly delivered response, even
	// when the primary is unavailable for the review transition itself.
	f.review = true
	_, err := model.ApplyOrganizationOperation(f.operation(model.OrgReview, 0, ""))
	return err
}

func ReviewOrganizationBilling(info *relaycommon.RelayInfo) error {
	s, f, err := organizationSession(info)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reviewOrganizationLocked(f)
}

func (s *BillingSession) settleOrganizationLocked(f *OrganizationFunding, quota int, usage string) error {
	if s.refunded || f.review {
		return model.ErrOrganizationConflict
	}
	if s.relayInfo.RealtimeCommitUnknown {
		return errors.Join(model.ErrSettlementCommitUnknown, s.reviewOrganizationLocked(f))
	}
	// Replay reaches the primary even for zero or unchanged totals. Its
	// receipt rejects a different amount or usage for the same operation.
	if err := f.settleTotal(quota, usage); err != nil {
		return errors.Join(err, s.reviewOrganizationLocked(f))
	}
	organizationRequestLimits.measured(s.relayInfo, "", usage)
	s.settled = true
	return nil
}

// SettleOrganizationUsage takes the final bill including all prior segments.
func SettleOrganizationUsage(info *relaycommon.RelayInfo, quota int, usage string) error {
	s, f, err := organizationSession(info)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settleOrganizationLocked(f, quota, usage)
}

func SegmentOrganizationUsage(info *relaycommon.RelayInfo, eventID string, quota int, usage string) error {
	s, f, err := organizationSession(info)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refunded || f.review {
		return model.ErrOrganizationConflict
	}
	if strings.TrimSpace(eventID) == "" || info.RealtimeCommitUnknown {
		return errors.Join(model.ErrOrganizationOperation, s.reviewOrganizationLocked(f))
	}
	op := f.operation(model.OrgSegment, quota, usage)
	op.OperationID += fmt.Sprintf(":%x", sha256.Sum256([]byte(eventID)))
	if _, err := model.ApplyOrganizationOperation(op); err != nil {
		return errors.Join(err, s.reviewOrganizationLocked(f))
	}
	organizationRequestLimits.measured(info, op.OperationID, usage)
	// A replay may be older than the latest segment. Reload the persisted
	// cumulative figure instead of adding the amount of a replayed receipt.
	charge, err := f.load()
	if err != nil {
		return errors.Join(err, s.reviewOrganizationLocked(f))
	}
	if !s.settled {
		if charge.Charged < 0 || charge.Charged > common.MaxQuota {
			return errors.Join(model.ErrOrganizationOperation, s.reviewOrganizationLocked(f))
		}
		f.segmented = true
		info.RealtimeChargedQuota = int(charge.Charged)
		f.total = max(f.total, info.RealtimeChargedQuota)
		s.preConsumedQuota = f.total
		s.syncRelayInfo()
	}
	return nil
}
