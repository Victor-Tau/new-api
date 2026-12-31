package controller

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/management"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func RetailAccessOptions(c *gin.Context) {
	policy := model.CurrentRetailPricing()
	prices := []string{}
	discounts := []gin.H{}
	for _, r := range policy.Prices {
		prices = append(prices, r.Name)
	}
	for _, r := range policy.Discounts {
		discounts = append(discounts, gin.H{"name": r.Name, "source": model.DiscountSource(r.Name)})
	}
	groups := []gin.H{}
	snapshot, _ := publication.Current()
	legacy, err := service.LegacyRetailFilters(model.DB.WithContext(c.Request.Context()), snapshot)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if snapshot != nil {
		for _, g := range snapshot.Groups {
			if g.Enabled {
				groups = append(groups, gin.H{"code": g.Code, "name": g.Name, "retail_default": g.RetailDefault})
			}
		}
	}
	common.ApiSuccess(c, gin.H{"version": policy.Version, "prices": prices, "discounts": discounts, "groups": groups, "legacy": legacy})
}

// Only the retail service can count the accounts affected by a draft.
// The platform supplies codes, never an audience or a database predicate.
func RetailAccessImpact(c *gin.Context) {
	codes := c.QueryArray("code")
	if len(codes) > 256 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	current, _ := publication.Current()
	defaults := map[string]bool{}
	if current != nil {
		for _, g := range current.Groups {
			if g.Enabled && g.RetailDefault {
				defaults[g.Code] = true
			}
		}
	}
	eligible := map[string]int{}
	for _, code := range codes {
		eligible[code] = 0
	}
	review := 0
	var users []model.User
	err := model.DB.WithContext(c.Request.Context()).Select("id", "setting").Where("account_type=? AND organization_id=0", model.AccountPersonal).FindInBatches(&users, 256, func(_ *gorm.DB, _ int) error {
		for _, u := range users {
			settings := u.GetSetting()
			prefs, check := model.RetailPreferences(settings)
			if check {
				review++
				continue
			}
			for code := range eligible {
				if settings.PermissionGroups != nil && slices.Contains(*settings.PermissionGroups, code) || slices.Contains(prefs.Excluded, code) || prefs.Closed && !slices.Contains(prefs.Inherited, code) {
					continue
				}
				eligible[code]++
			}
		}
		return nil
	}).Error
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"eligible": eligible, "review": review, "defaults": defaults})
}

func RetailAccessDetail(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	user := personalUserForAdmin(c, id)
	if user == nil {
		return
	}
	prompt, e1 := strconv.Atoi(c.DefaultQuery("prompt", "1000"))
	completion, e2 := strconv.Atoi(c.DefaultQuery("completion", "0"))
	if e1 != nil || e2 != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	snapshot, _ := publication.Current()
	settings := user.GetSetting()
	prefs, review := model.RetailPreferences(settings)
	access := service.RetailAccessForUser(snapshot, id, user.Group, settings)
	p := model.CurrentRetailPricing()
	var preview []model.PersonalPreview
	if c.Query("prompt") != "" {
		var err error
		preview, err = p.Preview(*user, access.Groups, prompt, completion, c.Query("tier"))
		if err != nil {
			common.ApiError(c, err)
			return
		}
	}
	discounts, sources := p.ActiveDiscounts(*user)
	common.ApiSuccess(c, gin.H{
		"version": p.Version, "price_group": p.Customer(id).Price, "order": p.Customer(id).Order,
		"active_discounts": discounts, "discount_sources": sources,
		"grants": settings.PermissionGroups, "preferences": prefs, "review": review,
		"effective_groups": access.Groups, "preview": preview,
	})
}

func RetailKeys(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	if personalUserForAdmin(c, id) == nil {
		return
	}
	var keys []struct {
		ID          int    `json:"id"`
		Name        string `json:"name"`
		Status      int    `json:"status"`
		ExpiredTime int64  `json:"expired_time"`
	}
	if err := model.DB.Model(&model.Token{}).Select("id", "name", "status", "expired_time").Where("user_id=? AND organization_id=0 AND member_id=0", id).Order("id").Find(&keys).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, keys)
}

func ChangeRetailAccess(c *gin.Context) {
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20))
	var change model.RetailChange
	if err != nil || common.DecodeStrictJSON(bytes.NewReader(raw), &change) != nil || !change.Valid() {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	op := service.VerificationOperation{Scope: service.VerificationScopeRetailAccess, Context: raw}
	if proof, ok := management.AdminProof(c, op); !ok || proof == nil {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	if !change.Pricing() && !service.ValidRetailGrants(change.Values) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := change.Save(); err != nil {
		if errors.Is(err, model.ErrOrganizationInput) || errors.Is(err, gorm.ErrRecordNotFound) {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "user.access."+change.Action, map[string]any{"ids": change.IDs, "token_id": change.TokenID, "values": change.Values})
	common.ApiSuccess(c, nil)
}
