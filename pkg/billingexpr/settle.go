package billingexpr

import (
	"fmt"

	"github.com/QuantumNous/new-api/common"
)

// quotaConversion converts raw expression output to quota based on the
// expression version. This is the central dispatch point for future versions
// that may use a different conversion formula.
func quotaConversion(exprOutput float64, snap *BillingSnapshot) float64 {
	if snap.TaskUsageBilling {
		return exprOutput * snap.QuotaPerUnit
	}
	switch snap.ExprVersion {
	default: // v1: coefficients are $/1M tokens prices
		return exprOutput / 1_000_000 * snap.QuotaPerUnit
	}
}

// EstimateRequest prices an initial request or a channel retry with the same
// frozen expression, token estimate and pre-consume multiplier.
func (snap *BillingSnapshot) EstimateRequest(input RequestInput, groupRatio float64) error {
	cost, trace, err := RunExprByHashWithRequest(snap.ExprString, snap.ExprHash, TokenParams{
		P: float64(snap.EstimatedPromptTokens), Len: float64(snap.EstimatedPromptTokens),
		C: float64(snap.EstimatedCompletionTokens),
	}, input)
	if err != nil {
		return fmt.Errorf("model %s tiered expr run failed: %w", snap.ModelName, err)
	}
	beforeGroup := quotaConversion(cost, snap)
	if trace.BillingUnit != BillingUnitRequest && snap.PreConsumeMultiplier != 0 {
		beforeGroup *= snap.PreConsumeMultiplier
	}
	quota, err := QuotaRoundStrict(beforeGroup * groupRatio)
	if err != nil {
		return err
	}
	snap.GroupRatio = groupRatio
	snap.EstimatedImageCount = trace.ImageCount
	snap.EstimatedQuotaBeforeGroup = beforeGroup
	snap.EstimatedQuotaAfterGroup = quota
	snap.EstimatedTier = trace.MatchedTier
	snap.EstimatedBillingUnit = trace.BillingUnit
	snap.EstimatedFixedPrice = trace.FixedPrice
	return nil
}

// ComputeTieredQuota runs the Expr from a frozen BillingSnapshot against
// actual token counts and returns the settlement result.
func ComputeTieredQuota(snap *BillingSnapshot, params TokenParams) (TieredResult, error) {
	return ComputeTieredQuotaWithRequest(snap, params, RequestInput{})
}

func ComputeTieredQuotaWithRequest(snap *BillingSnapshot, params TokenParams, request RequestInput) (TieredResult, error) {
	if snap.TaskUsageBilling && UsesFixedPricingByHash(snap.ExprString, snap.ExprHash) {
		return TieredResult{}, fmt.Errorf("fixed pricing is not supported for task usage expressions")
	}
	cost, trace, err := RunExprByHashWithRequest(snap.ExprString, snap.ExprHash, params, request)
	if err != nil {
		return TieredResult{}, err
	}

	quotaBeforeGroup := quotaConversion(cost, snap)
	afterGroup, clamp := common.QuotaRoundChecked(quotaBeforeGroup * snap.GroupRatio)
	crossed := trace.MatchedTier != snap.EstimatedTier

	result := TieredResult{
		ImageCount:             trace.ImageCount,
		BillingUnit:            trace.BillingUnit,
		FixedPrice:             trace.FixedPrice,
		ActualQuotaBeforeGroup: quotaBeforeGroup,
		ActualQuotaAfterGroup:  afterGroup,
		MatchedTier:            trace.MatchedTier,
		RequestRules:           trace.RequestRules,
		CrossedTier:            crossed,
		Clamp:                  clamp,
	}
	if trace.BillingUnit == BillingUnitToken && UsedVarsByHash(snap.ExprString, snap.ExprHash)["img_cr"] {
		result.BillingTokens = &params
	}
	return result, nil
}
