package controller

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// A scheduled renewal may already be the latest version. Show both versions
// so the editor can display today's terms and submit the right version guard.
func GetOrganizationContracts(c *gin.Context) {
	actor, _, ok := organizationActor(c, model.SitePlatform)
	if !ok {
		return
	}
	orgID, ok := organizationID(c)
	if !ok {
		return
	}
	current, err := model.CurrentContract(actor, orgID)
	if err != nil {
		contractFailure(c, err)
		return
	}
	latest, err := model.LatestContract(actor, orgID)
	if err != nil {
		contractFailure(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"current": current, "latest": latest})
}

func PreviewOrganizationContract(c *gin.Context) {
	organizationContractCommand(c, false)
}

func PublishOrganizationContract(c *gin.Context) {
	organizationContractCommand(c, true)
}

func organizationContractCommand(c *gin.Context, publish bool) {
	actor, _, ok := organizationActor(c, model.SitePlatform)
	if !ok {
		return
	}
	if site := c.GetHeader("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	orgID, ok := organizationID(c)
	if !ok {
		return
	}
	var input struct {
		model.ContractDraft
		ExpectedVersion *int64 `json:"expected_version"`
		EffectiveAt     *int64 `json:"effective_at"`
		Reason          string `json:"reason"`
	}
	body, ok := organizationCommand(c, &input)
	if !ok {
		return
	}
	if input.ExpectedVersion == nil || input.EffectiveAt == nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	input.ContractDraft.ExpectedVersion = *input.ExpectedVersion
	input.ContractDraft.EffectiveAt = *input.EffectiveAt
	actor.Reason = input.Reason
	var result *model.ContractPreview
	var err error
	if publish {
		if !authorizeOrganizationCommand(c, actor, orgID, 0, "publish_contract", body) {
			return
		}
		result, err = model.PublishContract(actor, orgID, input.ContractDraft)
	} else {
		result, err = model.PreviewContract(actor, orgID, input.ContractDraft)
	}
	if err != nil {
		contractFailure(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

func contractFailure(c *gin.Context, err error) {
	switch {
	case errors.Is(err, model.ErrContractConflict):
		c.AbortWithStatus(http.StatusConflict)
	case errors.Is(err, model.ErrContractPrice):
		c.AbortWithStatus(http.StatusUnprocessableEntity)
	default:
		organizationFailure(c, err)
	}
}
