package controller

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func riskResult(c *gin.Context, data any, err error) {
	switch {
	case err == nil:
		common.ApiSuccess(c, data)
	case errors.Is(err, model.ErrRiskRuleLimit):
		common.ApiErrorT(c, "You can configure up to 100 risk rules.")
	case errors.Is(err, model.ErrRiskOrderChanged):
		common.ApiErrorT(c, "The rule order changed. Refresh the list and try again.")
	case errors.Is(err, gorm.ErrRecordNotFound):
		common.ApiErrorT(c, "This rule or session block no longer exists.")
	case errors.Is(err, model.ErrInvalidRiskRule):
		common.ApiErrorT(c, "Invalid parameters")
	default:
		common.ApiErrorT(c, "Database error, please contact the administrator")
	}
}

func GetRiskAudit(c *gin.Context) {
	rules, events, err := model.ListRiskAudit()
	riskResult(c, gin.H{"rules": rules, "events": events}, err)
}

func GetRiskBlocks(c *gin.Context) {
	page := common.GetPageQuery(c)
	if page.Page < 1 || page.Page > 10000000 || page.PageSize < 1 {
		riskResult(c, nil, model.ErrInvalidRiskRule)
		return
	}
	blocks, total, err := model.ListRiskBlocks(page.GetStartIdx(), page.PageSize)
	page.SetItems(blocks)
	page.SetTotal(int(total))
	riskResult(c, page, err)
}

func SaveRiskRule(c *gin.Context) {
	var rule model.RiskRule
	if err := common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 8192), &rule); err != nil {
		riskResult(c, nil, model.ErrInvalidRiskRule)
		return
	}
	id := 0
	if c.Request.Method == http.MethodPut {
		var err error
		id, err = strconv.Atoi(c.Param("id"))
		if err != nil || id <= 0 {
			riskResult(c, nil, model.ErrInvalidRiskRule)
			return
		}
	}
	if rule.ID != 0 && rule.ID != id {
		riskResult(c, nil, model.ErrInvalidRiskRule)
		return
	}
	rule.ID = id
	riskResult(c, nil, model.SaveRiskRule(rule))
}

func ReorderRiskRules(c *gin.Context) {
	var order struct {
		Previous []int `json:"previous"`
		IDs      []int `json:"ids"`
	}
	if err := common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 8192), &order); err != nil {
		riskResult(c, nil, model.ErrInvalidRiskRule)
		return
	}
	riskResult(c, nil, model.ReorderRiskRules(order.Previous, order.IDs))
}

func DeleteRiskRule(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		riskResult(c, nil, model.ErrInvalidRiskRule)
		return
	}
	riskResult(c, nil, model.DeleteRiskRule(id))
}

func ReleaseRiskBlock(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		riskResult(c, nil, model.ErrInvalidRiskRule)
		return
	}
	riskResult(c, nil, model.ReleaseRiskBlock(id, c.GetInt("id")))
}
