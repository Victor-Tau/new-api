package service

import (
	"github.com/QuantumNous/new-api/common"
	"net/http"

	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

// PrepareOrganizationBilling prices the public model, before the provider
// mapping. A retry may change the group but never the original price book.
func PrepareOrganizationBilling(c *gin.Context, info *relaycommon.RelayInfo, input billingexpr.RequestInput) *types.NewAPIError {
	value, _ := c.Get("organization_candidate")
	candidate, ok := value.(model.OrganizationCandidate)
	lang := i18n.StatedLang(c)
	if !ok || !organizationRequest(c) || info.OriginModelName != candidate.Route.Model {
		return organizationBillingError(lang, model.ErrSiteMismatch, 0)
	}
	price := candidate.Price
	if info.Billing != nil {
		charge, err := OrganizationBillingCharge(info)
		if err != nil {
			return organizationBillingError(lang, err, 0)
		}
		price, err = charge.PriceForAttempt(candidate)
		if err != nil {
			return organizationBillingError(lang, err, 0)
		}
	}
	task := info.RelayFormat == types.RelayFormatTask
	if task != price.TaskUsageBilling || task && !price.SupportsTask(c.GetString("expected_task_plugin_key")) ||
		info.RelayFormat == types.RelayFormatOpenAIRealtime &&
			(price.BillingMode == "per_call" || price.ExprString != "" && billingexpr.UsesFixedPricing(price.ExprString)) {
		return organizationBillingError(lang, model.ErrContractPrice, 0)
	}
	input.ServiceTierOverride = price.ServiceTierOverride
	data, snapshot, err := price.Estimate(info.GetEstimatePromptTokens(), input)
	if err != nil {
		return types.NewErrorWithStatusCode(model.ErrContractPrice, types.ErrorCodeModelPriceError, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	old, oldSnapshot := info.OrganizationPrice, info.TieredBillingSnapshot
	info.TieredBillingSnapshot = snapshot
	candidate.Price = price
	c.Set("organization_candidate", candidate)
	info.OrganizationPrice = price
	if problem := PreConsumeBilling(c, data.QuotaToPreConsume, info); problem != nil {
		info.OrganizationPrice, info.TieredBillingSnapshot = old, oldSnapshot
		return problem
	}
	info.PriceData = data
	info.UsingGroup = candidate.Group.Code
	info.BillingModelName = price.BillingModel
	info.BillingRequestInput = &input
	return nil
}

// The realtime adapter holds its usage mutex through this call. Re-read
// permissions even for an event with no estimated charge. The charge itself
// keeps the original contract and its previous segments.
func AdmitOrganizationRealtimeEvent(c *gin.Context, info *relaycommon.RelayInfo, text, audio int) error {
	if info == nil || info.RealtimeCommitUnknown || info.BillingRequestInput == nil || text < 0 || audio < 0 ||
		text > common.MaxQuota || audio > common.MaxQuota {
		return model.ErrOrganizationOperation
	}
	price, ok := info.OrganizationPrice.(model.ContractPrice)
	if !ok {
		return model.ErrContractPrice
	}
	charge, err := OrganizationBillingCharge(info)
	if err != nil {
		return err
	}
	params := billingexpr.TokenParams{P: float64(text), AI: float64(audio), Len: float64(text + audio)}
	if !price.TokenVariables()["ai"] {
		params.P = params.Len
	}
	quote, err := price.Settle(params, *info.BillingRequestInput)
	if err != nil || quote.Clamp != nil || quote.ActualQuotaAfterGroup < 0 {
		return model.ErrContractPrice
	}
	target := charge.Charged + charge.Reserved + int64(quote.ActualQuotaAfterGroup)
	if target >= common.MaxQuota {
		return model.ErrOrganizationFunds
	}
	if problem := PreConsumeBilling(c, int(target), info); problem != nil {
		return problem
	}
	return nil
}
