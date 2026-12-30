package controller

import (
	"encoding/csv"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/internal/management"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

func listManagedUsers(c *gin.Context, query management.UserQuery) {
	if c.Query("export") != "csv" {
		management.Call(c, management.ListUsers, 0, "", "", query)
		return
	}
	actor, site, ok := organizationActor(c, model.SitePlatform)
	if !ok {
		return
	}
	db := model.DB.WithContext(c.Request.Context())
	allowed := func() bool { return exportViewer(c, db, actor, site, authz.RetailRead) }
	fail := func(status int) {
		if c.Writer.Written() {
			c.Abort()
			return
		}
		c.AbortWithStatus(status)
	}
	out := csv.NewWriter(c.Writer)
	for {
		if !allowed() {
			fail(http.StatusForbidden)
			return
		}
		users, status := management.UserExportPage(c, query)
		if status != http.StatusOK {
			fail(status)
			return
		}
		if !allowed() {
			fail(http.StatusForbidden)
			return
		}
		if query.Before == 0 {
			c.Header("Content-Type", "text/csv; charset=utf-8")
			c.Header("Content-Disposition", "attachment; filename=retail-users.csv")
			c.Header("X-Content-Type-Options", "nosniff")
			if out.Write([]string{"id", "username", "display_name", "status", "group"}) != nil {
				return
			}
		}
		for _, row := range users {
			if out.Write(retailCSVRecord(row)) != nil {
				return
			}
			query.Before = row.ID
		}
		out.Flush()
		if out.Error() != nil || len(users) < management.ExportBatchSize {
			return
		}
	}
}

func retailCSVRecord(row management.ExportUser) []string {
	return []string{strconv.Itoa(row.ID), organizationCSVText(row.Username), organizationCSVText(row.DisplayName), strconv.Itoa(row.Status), organizationCSVText(row.Group)}
}
