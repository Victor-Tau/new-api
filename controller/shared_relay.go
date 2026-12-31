package controller

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/internal/sharedrelay"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func sharedFailure(c *gin.Context, status int) *types.NewAPIError {
	code := types.ErrorCodeDoRequestFailed
	if status == http.StatusForbidden {
		code = types.ErrorCodeAccessDenied
	}
	if status == http.StatusBadRequest {
		code = types.ErrorCodeInvalidRequest
	}
	return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgRelayRequestRejected)), code, status, types.ErrOptionWithSkipRetry())
}

// A pin, a stale cache hit, or a changed ingress body must never enlarge the
// token's model or route scope. Enterprise admission rechecks its contract,
// group, channel and three balances in the reservation transaction.
func authorizeSharedRequest(c *gin.Context, info *relaycommon.RelayInfo, site *model.Site) bool {
	if site == nil || site.Status != "active" || info.UserId <= 0 || info.ChannelId <= 0 || info.OriginModelName == "" ||
		(!info.IsPlayground && info.TokenId <= 0) || info.IsPlayground && (info.TokenId != 0 || c.GetBool("use_access_token") || c.GetString("session_id") == "") {
		return false
	}
	switch domain.Current() {
	case domain.Enterprise:
		return site.Kind == model.SiteOrganization
	case domain.Retail:
		if site.Kind != model.SiteRetail || info.UserId != c.GetInt("id") {
			return false
		}
		userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
		access := service.RequestRetailAccess(c, userGroup)
		group := info.UsingGroup
		if group == "auto" {
			selected := common.GetContextKeyString(c, constant.ContextKeyAutoGroup)
			group = ""
			for _, code := range service.GetRequestAutoGroups(c, userGroup) {
				if (selected == "" || selected == code) && model.IsChannelEnabledForGroupModel(code, info.OriginModelName, info.ChannelId) {
					group = code
					common.SetContextKey(c, constant.ContextKeyAutoGroup, group)
					info.UsingGroup = group
					break
				}
			}
		}
		if group == "" || !access.Allows(group) || !model.IsChannelEnabledForGroupModel(group, info.OriginModelName, info.ChannelId) {
			return false
		}
		if info.IsPlayground {
			return true
		}
		token, err := model.ValidateSiteToken(c.Request.Context(), info.TokenKey)
		if err != nil || token.Id != info.TokenId || token.UserId != info.UserId || token.ModelLimitsEnabled && !middleware.TokenModelLimitAllows(token.GetModelLimitsMap(), info.OriginModelName) {
			return false
		}
		switch token.Group {
		case "auto":
			groups, err := token.GetAutoGroups()
			if err != nil {
				return false
			}
			if token.AutoGroups == "" {
				groups = access.Order
			} else {
				groups = access.Select(groups)
			}
			return slices.Contains(groups, group)
		case "":
			return access.Default == group
		default:
			return token.Group == group
		}
	}
	return false
}

func relaySharedRequest(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	ctx := c.Request.Context()
	site := model.RequestSite(ctx)
	info.InitChannelMeta(c)
	if !authorizeSharedRequest(c, info, site) {
		return sharedFailure(c, http.StatusForbidden)
	}
	metadata, body, err := sharedrelay.EncodeRequest(c, info)
	if err != nil {
		return sharedFailure(c, http.StatusBadRequest)
	}
	snapshot, err := publication.Current()
	if err != nil || snapshot == nil || snapshot.ExpiresAt <= time.Now().Unix() {
		return sharedFailure(c, http.StatusServiceUnavailable)
	}
	candidate := sharedrelay.Candidate{Domain: domain.Current(), SiteID: site.ID, RequestID: info.RequestId,
		AttemptID: uuid.NewString(), Model: info.OriginModelName, ChannelID: info.ChannelId, PolicyVersion: snapshot.Version,
		Protocol: string(info.RelayFormat), Stream: info.IsStream, Digest: sharedrelay.Digest(metadata, body)}
	plan, err := sharedrelay.RequestPlan(ctx, candidate)
	if err != nil {
		return sharedFailure(c, http.StatusServiceUnavailable)
	}

	// The reservation remains entirely in this site, including trusted
	// wallets. A failure before Execute is safe to release.
	info.ForcePreConsume = true
	if problem := relay.PrepareRequestBilling(c, info); problem != nil {
		return problem
	}
	if info.OrganizationPrice != nil {
		defer service.FinishOrganizationRequest(c, info)
	}
	journaled, released := false, false
	defer func() {
		if info.Billing == nil {
			return
		}
		if !journaled {
			info.Billing.Refund(c)
		} else if info.OrganizationPrice != nil && info.Billing.NeedsRefund() && !released {
			_ = service.ReviewOrganizationBilling(info)
		}
	}()
	if problem := service.PrepareTieredBillingForSelectedGroup(c, info); problem != nil {
		return problem
	}
	if image, ok := info.Request.(*dto.ImageRequest); ok {
		n, err := image.ImageCount(false)
		if err != nil {
			return sharedFailure(c, http.StatusBadRequest)
		}
		if problem := service.PrepareImageBillingForRequest(c, info, n); problem != nil {
			return problem
		}
	}
	settlementID := uuid.NewString()
	var orgID, memberID int
	price := ""
	if info.OrganizationPrice != nil {
		charge, err := service.OrganizationBillingCharge(info)
		if err != nil {
			return sharedFailure(c, http.StatusServiceUnavailable)
		}
		settlementID = charge.ChargeID
		orgID, memberID = charge.OrganizationID, charge.MemberID
		price = charge.Price.Revision
	} else {
		price = service.SharedRetailPrice(info, c.ClientIP())
	}
	a := model.SharedRelayAttempt{Protocol: plan.Protocol, ChannelType: info.ChannelType, Playground: info.IsPlayground, Domain: plan.Domain, SiteID: plan.SiteID, RequestID: plan.RequestID, AttemptID: plan.AttemptID, PlanID: plan.PlanID,
		SettlementID: settlementID, OrganizationID: orgID, MemberID: memberID, PriceSnapshot: price, Stream: info.IsStream, Group: info.UsingGroup, LogUsage: common.LogConsumeEnabled, ChannelID: plan.ChannelID, PolicyVersion: plan.PolicyVersion, Model: plan.Model,
		UserID: info.UserId, TokenID: info.TokenId, FundingSource: info.BillingSource, SubscriptionID: info.SubscriptionId,
		Reserved: info.FinalPreConsumedQuota, Deadline: time.Now().Add(sharedrelay.MaxDuration).Unix(), State: model.RelayAwaiting}
	// Keep the trusted request origin local. The final meter replaces
	// these attributes when posting. A lost live receipt can still recover it.
	if orgID > 0 {
		initial, err := common.Marshal(gin.H{"client_ip": c.ClientIP()})
		if err != nil {
			return sharedFailure(c, http.StatusServiceUnavailable)
		}
		a.Meter = string(initial)
	}
	a.NextCheck = a.Deadline + 60
	if err := model.DB.Create(&a).Error; err != nil {
		return sharedFailure(c, http.StatusServiceUnavailable)
	}
	info.SharedAttemptID = a.AttemptID
	// A persistent attempt now owns all settlement and release operations.
	journaled = true
	current, err := publication.Current()
	if err != nil || current == nil || current.Version != a.PolicyVersion || current.ExpiresAt <= time.Now().Unix() ||
		plan.ExpiresAt <= time.Now().Unix() || ctx.Err() != nil {
		declineSharedAttempt(a)
		released = true
		return sharedFailure(c, http.StatusServiceUnavailable)
	}
	service.AppendUsedChannel(c, a.ChannelID)
	exec := sharedrelay.Execution{Reference: reference(a), Deadline: a.Deadline, Metadata: metadata, Body: body, Estimate: info.GetEstimatePromptTokens(), Images: info.ImageRequestCount}

	// After dispatch a browser disconnect may suppress further writes, but
	// the origin must still collect and settle a definitive final receipt.
	drain := context.WithoutCancel(ctx)
	var response bytes.Buffer
	var contentType string
	var status int
	delivered, streaming := false, info.IsStream
	finishReply := requestplugin.Reply(c, info.RelayFormat, info)
	defer finishReply()
	receipt, err := sharedrelay.ExecuteWithAudit(drain, exec, func(code int, mime string, data []byte) {
		if !delivered {
			info.SetFirstResponseTime()
			contentType, status = mime, code
			if contentType == "" {
				contentType = "application/json"
			}
			streaming = streaming || strings.HasPrefix(mime, "text/event-stream") || strings.HasPrefix(mime, "audio/")
		}
		delivered = true
		if !streaming {
			_, _ = response.Write(data)
			return
		}
		if ctx.Err() != nil || c.GetBool("relay_response_write_failed") {
			return
		}
		if !c.Writer.Written() {
			c.Header("Content-Type", contentType)
			c.Header("Cache-Control", "no-cache")
			c.Header("X-Accel-Buffering", "no")
			c.Status(status)
		}
		if _, err := c.Writer.Write(data); err != nil {
			c.Set("relay_response_write_failed", true)
		}
		c.Writer.Flush()
	}, func(audit *sharedrelay.PluginAudit) { audit.AppendTo(info) })
	if errors.Is(err, sharedrelay.ErrNotSent) {
		declineSharedAttempt(a)
		released = true
		return sharedFailure(c, http.StatusServiceUnavailable)
	}
	completeDelivery := err == nil && delivered
	if err != nil {
		receipt, err = sharedrelay.Lookup(drain, exec.Reference)
	}
	if err != nil {
		model.DB.Model(&a).Where("state = ?", model.RelayAwaiting).Update("state", model.RelayReview)
		return sharedFailure(c, http.StatusBadGateway)
	}
	fresh, err := captureSharedReceipt(receipt)
	if err != nil || !fresh {
		return sharedFailure(c, http.StatusBadGateway)
	}
	switch receipt.Status {
	case sharedrelay.Declined:
		if !delivered {
			declineSharedAttempt(a)
			released = true
		}
		if receipt.HTTPStatus >= 400 && receipt.HTTPStatus <= 499 {
			return sharedFailure(c, receipt.HTTPStatus)
		}
		return sharedFailure(c, http.StatusServiceUnavailable)
	case sharedrelay.Completed:
		// The durable receipt fixes the settlement. Run the local reply
		// checks before the consume log captures their audit entries.
		if completeDelivery && !streaming {
			c.Data(status, contentType, response.Bytes())
		}
		if info.IsStream {
			info.StreamStatus = relaycommon.NewStreamStatus()
			info.StreamStatus.MarkCompleted()
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
		}
		// Provider completion, not downstream cancellation, determines
		// whether the final usage is reliable.
		original := c.Request
		c.Request = original.WithContext(drain)
		defer func() { c.Request = original }()
		facts := receipt.Usage
		if facts.Images > 0 {
			info.UpdateImageCount(int64(facts.Images))
		}
		for name, n := range facts.Tools {
			info.SetBillableToolCount(name, n)
		}
		switch {
		case facts.Waived:
			declineSharedAttempt(a)
			released = true
		case facts.Audio:
			service.PostAudioConsumeQuota(c, info, facts.DTO(), nil)
		default:
			service.PostTextConsumeQuota(c, info, facts.DTO(), nil)
		}
		session, _ := info.Billing.(*service.BillingSession)
		if info.OrganizationPrice != nil && session != nil && session.Settled() {
			model.DB.Model(&a).Where("state = ? AND target_state = ?", model.RelayReview, model.RelaySettled).Update("state", model.RelaySettled)
		}
	default:
		return sharedFailure(c, http.StatusBadGateway)
	}
	if !completeDelivery {
		return sharedFailure(c, http.StatusBadGateway)
	}
	service.MarkRequestPolicySuccess(c, info.StreamStatus)
	return nil
}

func reference(a model.SharedRelayAttempt) sharedrelay.Reference {
	return sharedrelay.Reference{Domain: a.Domain, SiteID: a.SiteID, RequestID: a.RequestID, AttemptID: a.AttemptID, PlanID: a.PlanID, SettlementID: a.SettlementID}
}

func declineSharedAttempt(a model.SharedRelayAttempt) {
	posting, err := model.PrepareSharedPosting(a.AttemptID, model.RelayDeclined, 0, "")
	if err == nil {
		if a.Domain == domain.Enterprise {
			err = posting.PostSharedEnterprise()
		} else {
			_, err = model.PostSharedRetail(a.AttemptID)
		}
	}
	if err != nil {
		common.SysError(common.LogText("error settling billing: %s", err.Error()))
	}
}

func captureSharedReceipt(r *sharedrelay.Receipt) (bool, error) {
	data, err := common.Marshal(r)
	if err != nil {
		return false, err
	}
	return model.CaptureRelayReceipt(model.DB, r.AttemptID, string(data))
}

// RecoverSharedRelayReceipts serves the local durable outbox. A restart or
// lost acknowledgement never authorizes a second provider execution.
func RecoverSharedRelayReceipts(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		ReconcileSharedRelayReceipts(ctx)
		reconcileTaskDispatches(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func ReconcileSharedRelayReceipts(ctx context.Context) {
	var batch []model.SharedRelayAttempt
	if err := model.DB.WithContext(ctx).Where("domain = ? AND next_check > 0 AND next_check <= ?", domain.Current(), time.Now().Unix()).
		Order("next_check").Limit(100).Find(&batch).Error; err != nil {
		common.SysError(common.LogText("error settling billing: %s", err.Error()))
		return
	}
	for _, a := range batch {
		if ctx.Err() != nil {
			return
		}
		next := time.Now().Add(time.Minute).Unix()
		if err := recoverSharedReceipt(ctx, a); err == nil {
			next = 0
		}
		if err := model.DB.WithContext(ctx).Model(&a).Update("next_check", next).Error; err != nil {
			common.SysError(common.LogText("error settling billing: %s", err.Error()))
		}
	}
}

func recoverSharedReceipt(ctx context.Context, a model.SharedRelayAttempt) error {
	var r sharedrelay.Receipt
	localRelease := a.Receipt == "" && a.TargetState == model.RelayDeclined
	if a.Receipt == "" && !localRelease {
		event, err := sharedrelay.Lookup(ctx, reference(a))
		if err != nil {
			model.DB.Model(&a).Where("state = ?", model.RelayAwaiting).Update("state", model.RelayReview)
			if a.Domain == domain.Enterprise {
				_ = a.PostSharedEnterprise()
			}
			return err
		}
		if _, err := captureSharedReceipt(event); err != nil {
			return err
		}
		if err := model.DB.First(&a, "attempt_id = ?", a.AttemptID).Error; err != nil {
			return err
		}
		r = *event
	} else if !localRelease && (common.DecodeStrictJSON(bytes.NewBufferString(a.Receipt), &r) != nil || !r.Valid(reference(a))) {
		return model.ErrOrganizationConflict
	}
	canRecoverChat := a.ChannelType == constant.ChannelTypeOpenAI && a.Protocol == string(types.RelayFormatOpenAI) && r.Usage != nil && !r.Usage.Audio && len(r.Usage.Tools) == 0 && r.Usage.Images == 0 && !r.Usage.PerCall
	if a.State == model.RelayReview {
		if a.TargetState == "" && r.Status != sharedrelay.Unknown {
			target, quota, meter := model.RelayDeclined, 0, ""
			if r.Status == sharedrelay.Completed && !r.Usage.Waived {
				if !canRecoverChat {
					if a.Domain == domain.Enterprise {
						if err := a.PostSharedEnterprise(); err != nil {
							return err
						}
					}
					return sharedrelay.Ack(ctx, &r)
				}
				var err error
				target = model.RelaySettled
				quota, meter, err = service.RecoverChatPrice(a, r.Usage.DTO())
				if err != nil {
					// Missing request-only inputs cannot safely be reconstructed.
					// Preserve the original receipt and hold for manual review.
					if a.Domain == domain.Enterprise {
						if markErr := a.PostSharedEnterprise(); markErr != nil {
							return markErr
						}
					}
					return sharedrelay.Ack(ctx, &r)
				}
			}
			posting, err := model.PrepareSharedPosting(a.AttemptID, target, quota, meter)
			if err != nil {
				return err
			}
			a = *posting
		}
		if a.Domain == domain.Enterprise {
			if err := a.PostSharedEnterprise(); err != nil {
				return err
			}
		} else if a.TargetState != "" {
			if _, err := model.PostSharedRetail(a.AttemptID); err != nil {
				return err
			}
		}
	}
	if localRelease {
		return nil
	}
	if a.Domain == domain.Retail && a.TargetState == model.RelaySettled && a.LogUsage {
		if r.Status != sharedrelay.Completed || r.Usage == nil {
			return model.ErrOrganizationConflict
		}
		log := &model.Log{SiteID: a.SiteID, UserId: a.UserID, TokenId: a.TokenID, ChannelId: a.ChannelID,
			Type: model.LogTypeConsume, CreatedAt: a.CreatedAt, ModelName: a.Model, IsStream: a.Stream, Group: a.Group,
			RequestId: a.RequestID, Quota: a.ActualQuota, PromptTokens: r.Usage.Prompt, CompletionTokens: r.Usage.Completion}
		var usage *dto.Usage
		if canRecoverChat && !r.Usage.Waived {
			usage = r.Usage.DTO()
		}
		service.RecoverRetailLog(a, usage, log)
		if err := model.RecordSharedRetailLog(a.AttemptID, log); err != nil {
			return err
		}
	}
	return sharedrelay.Ack(ctx, &r)
}

func reconcileTaskDispatches(ctx context.Context) {
	var attempts []model.TaskDispatch
	if err := model.DB.WithContext(ctx).Where("state IN ? AND next_check > 0 AND next_check <= ?", []string{"pending", "accepted"}, time.Now().Unix()).Order("next_check").Limit(50).Find(&attempts).Error; err != nil {
		common.SysError(common.LogText("error settling billing: %s", err.Error()))
		return
	}
	for _, attempt := range attempts {
		if ctx.Err() != nil {
			return
		}
		if err := sharedrelay.RecoverTaskDispatch(ctx, domain.Current(), attempt); err != nil {
			model.DB.WithContext(ctx).Model(&attempt).Where("state = ?", attempt.State).Update("next_check", time.Now().Add(time.Minute).Unix())
		}
	}
}
