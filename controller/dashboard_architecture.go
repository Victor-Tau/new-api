package controller

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/management"
	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

type siteCalls struct {
	FromPlatform uint64  `json:"from_platform"`
	ToRelay      *uint64 `json:"to_relay"`
}

type architectureCalls struct {
	Retail          *siteCalls `json:"retail,omitempty"`
	Enterprise      *siteCalls `json:"enterprise,omitempty"`
	PlatformToRelay *uint64    `json:"platform_to_relay,omitempty"`
}

// The origin exposes only its own scalar counter through the private listener.
func readRelayCalls(c *gin.Context) {
	common.ApiSuccess(c, mesh.OutgoingCalls(domain.Relay))
}

// Note: .agents/notes/implemented/feature/2026-12-30-service-map.md
func GetDashboardArchitecture(c *gin.Context) {
	if domain.Current() != domain.Platform {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	id, role := c.GetInt("id"), c.GetInt("role")
	retail := authz.Can(id, role, authz.RetailLogs)
	enterprise := authz.Can(id, role, authz.OrganizationLogs)
	if !retail && !enterprise {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	var result architectureCalls
	if authz.Can(id, role, authz.ChannelRead) {
		count := mesh.OutgoingCalls(domain.Relay)
		result.PlatformToRelay = &count
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 4*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	var failures [2]int
	read := func(owner, action string, failure *int) *siteCalls {
		calls := &siteCalls{FromPlatform: mesh.OutgoingCalls(owner)}
		origin := c.Copy()
		origin.Request = c.Request.WithContext(ctx)
		wg.Go(func() {
			status, data := management.RunRead(origin, action, nil)
			if status != http.StatusOK {
				if status < 500 {
					*failure = status
				}
				return
			}
			var reply struct {
				Success bool
				Data    *uint64
			}
			if common.Unmarshal(data, &reply) == nil && reply.Success {
				calls.ToRelay = reply.Data
			}
		})
		return calls
	}
	if retail {
		result.Retail = read(domain.Retail, "Retail.Architecture", &failures[0])
	}
	if enterprise {
		result.Enterprise = read(domain.Enterprise, "Org.Architecture", &failures[1])
	}
	wg.Wait()
	for _, status := range failures {
		if status != 0 {
			c.AbortWithStatus(status)
			return
		}
	}
	common.ApiSuccess(c, result)
}
