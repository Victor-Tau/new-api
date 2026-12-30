package controller

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func Administrators(c *gin.Context) {
	if domain.Current() != domain.Platform || c.GetInt("role") != common.RoleRootUser {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	page := common.GetPageQuery(c)
	if page.Page <= 0 || page.PageSize <= 0 || page.Page > common.MaxQuota/page.PageSize {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	var rows []model.User
	q := model.DB.WithContext(c.Request.Context()).Model(&model.User{}).Where("role = ?", common.RoleAdminUser)
	if keyword := strings.TrimSpace(c.Query("keyword")); keyword != "" {
		if len(keyword) > 128 || strings.ContainsRune(keyword, 0) {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		q = q.Where("strpos(lower(username), lower(?)) > 0", keyword)
	}
	switch c.Query("status") {
	case "":
	case "1":
		q = q.Where("status = ?", common.UserStatusEnabled)
	case "2":
		q = q.Where("status = ?", common.UserStatusDisabled)
	default:
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	var count int64
	if err := q.Count(&count).Error; err != nil {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	if err := q.Select("id", "username", "status", "auth_version").Order("id").Offset(page.GetStartIdx()).Limit(page.PageSize).Find(&rows).Error; err != nil {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	items := make([]gin.H, 0, len(rows))
	for _, row := range rows {
		items = append(items, gin.H{"id": row.Id, "username": row.Username, "status": row.Status, "version": row.AuthVersion, "admin_permissions": authz.ExplicitUserPermissions(row.Id)})
	}
	page.SetItems(items)
	page.SetTotal(int(count))
	common.ApiSuccess(c, page)
}

func ChangeAdministrator(c *gin.Context) {
	if domain.Current() != domain.Platform || c.GetInt("role") != common.RoleRootUser {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	actor, _, ok := organizationActor(c, model.SitePlatform)
	if !ok {
		return
	}
	id, ok := organizationID(c)
	if !ok {
		return
	}
	var input struct {
		Username        string               `json:"username"`
		Email           string               `json:"email"`
		ExpectedVersion int64                `json:"expected_version"`
		Status          int                  `json:"status"`
		Permissions     authz.PermissionsMap `json:"admin_permissions"`
	}
	body, ok := organizationCommand(c, &input)
	if !ok {
		return
	}
	// Require an explicit, complete matrix so a missing field can never grant
	// baseline write privileges by accident.
	for _, grant := range authz.AllPermissions() {
		if _, ok := input.Permissions[grant.Resource][grant.Action]; !ok {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
	}
	action := "update_operator"
	if id == 0 {
		action = "invite_operator"
		email, err := service.ValidateAccountEmail(input.Email)
		if err != nil || input.Status != 0 || input.ExpectedVersion != 0 {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		input.Email = email
	} else if input.Email != "" || input.Username != "" {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	if !authorizeOrganizationCommand(c, actor, 0, id, action, body) {
		return
	}
	err := model.DB.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if id == 0 {
			user, err := model.InviteAdministrator(tx, strings.TrimSpace(input.Username), input.Email)
			if err != nil {
				return err
			}
			id = user.Id
		} else if err := model.UpdateAdministrator(tx, id, input.ExpectedVersion, input.Status); err != nil {
			return err
		}
		return authz.SetUserPermissionsInTx(tx, id, input.Permissions)
	})
	if err != nil {
		if err == model.ErrOrganizationConflict {
			c.AbortWithStatus(http.StatusConflict)
			return
		}
		organizationFailure(c, err)
		return
	}
	if err := authz.ReloadPolicy(); err != nil {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	recordManageAuditFor(c, id, "user.manage", map[string]any{"action": action})
	if action == "invite_operator" {
		dispatchAccountEmail(c, input.Email, deliverPasswordResetEmail)
		return
	}
	common.ApiSuccess(c, nil)
}

func ResetAdministratorPassword(c *gin.Context) {
	setAuthNoStore(c)
	if !requirePasswordLogin(c) {
		return
	}
	var req struct {
		Token             string `json:"token"`
		Password          string `json:"password"`
		PasswordEncrypted string `json:"password_encrypted"`
		EncryptionKeyID   string `json:"encryption_key_id"`
	}
	if common.DecodeStrictJSON(c.Request.Body, &req) != nil || req.Token == "" || len(req.Token) > 128 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	password, err := (organizationAdminRequest{Password: req.Password, PasswordEncrypted: req.PasswordEncrypted, EncryptionKeyID: req.EncryptionKeyID}).initialPassword()
	if err == nil {
		if policy := common.ValidateNewAccountPassword(password); policy != nil {
			writeSecurityOperationError(c, policy)
			return
		}
	}
	if err != nil || model.RedeemAdministratorRecovery(model.RequestSite(c.Request.Context()), req.Token, password) != nil {
		common.ApiErrorT(c, "Password reset link is invalid or has expired")
		return
	}
	common.ApiSuccess(c, nil)
}
