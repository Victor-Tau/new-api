package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/cprgateway"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCPRGatewayManagement(t *testing.T) {
	user, identity := setupSecurityEnrollmentTest(t)
	const path = "/api/cpr-gateways/"
	const scope = service.VerificationScopeCPRGateway
	const add = `{"action":"add","alias":"west","replacement":"","sha256":""}`
	for range 2 {
		require.NoError(t, model.DB.AutoMigrate(&model.CPRGateway{}))
	}
	token, _, err := service.IssueAccessToken(identity)
	require.NoError(t, err)
	previous := gatewayManager
	manager := service.NewGatewayManager()
	gatewayManager = manager
	t.Cleanup(func() { gatewayManager = previous })
	hosts := cprgateway.Hosts{"west": {}, "east": {}}
	manager.Inventory = func() cprgateway.Hosts { return hosts }
	probes := 0
	manager.ProbeHost = func(h cprgateway.Host, ctx context.Context) (cprgateway.Status, error) {
		probes++
		return cprgateway.Status{State: "active", Metrics: &cprgateway.Metrics{Exchanges: 13}, Logs: []cprgateway.Event{{At: 100, Event: "ready"}}}, nil
	}
	router := gin.New()
	group := router.Group("/api/cpr-gateways", middleware.RootAuth())
	group.GET("/", ListCPRGateways)
	group.GET("/:alias", ProbeCPRGateway)
	group.POST("/", ManageCPRGateway)
	send := func(body, proof string) *httptest.ResponseRecorder {
		return accessTokenRequest(router, "POST", path, token, proof, body)
	}
	prove := func(body string) string {
		return issueSecurityEnrollmentProof(t, identity, service.VerificationOperation{Scope: scope, Context: []byte(body)}, service.VerificationMethodPassword)
	}
	_, err = service.GetVerificationRequirements(identity, scope)
	require.ErrorIs(t, err, service.ErrVerificationForbidden)
	require.Equal(t, http.StatusForbidden, send(add, "").Code)
	require.NoError(t, model.DB.Model(user).Update("role", common.RoleRootUser).Error)
	require.NoError(t, model.PublishUserAuthCache(user.Id))
	pat, _ := createScopedAccessToken(t, user.Id, 0, "profile:read")
	require.Equal(t, http.StatusForbidden, accessTokenRequest(router, "GET", path, pat, "", "").Code)
	assert.Contains(t, send(add, "").Body.String(), "SECURITY_PROOF_REQUIRED")
	for _, body := range []string{
		strings.Replace(add, "west", "-o", 1), strings.Replace(add, "west", "remote;echo", 1),
		strings.Replace(add, "add", "exec", 1), strings.Replace(add, "add", "deploy", 1),
		strings.Replace(add, `"replacement":""`, `"replacement":null`, 1),
		strings.Replace(add, "}", `,"url":"https://example.org"}`, 1),
	} {
		assert.Contains(t, send(body, "").Body.String(), "Invalid gateway request")
	}
	proof := prove(add)
	r := httptest.NewRequest("POST", path, strings.NewReader(add))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("X-Security-Proof", proof)
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, r)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, send(strings.Replace(add, "west", "east", 1), proof).Body.String(), "SECURITY_PROOF_CONTEXT_MISMATCH")
	assert.Contains(t, send(add, proof).Body.String(), `"success":true`)
	assert.Contains(t, send(add, proof).Body.String(), "SECURITY_PROOF_CONSUMED")
	assert.Contains(t, send(add, prove(add)).Body.String(), "Gateway already exists")
	missing := strings.Replace(add, "west", "unknown", 1)
	assert.Contains(t, send(missing, prove(missing)).Body.String(), "SSH alias unavailable")
	assert.Contains(t, accessTokenRequest(router, "GET", path+"east", token, "", "").Body.String(), "Gateway not found")
	assert.Contains(t, accessTokenRequest(router, "GET", path+"unknown", token, "", "").Body.String(), "SSH alias unavailable")
	assert.Zero(t, probes)
	observed := accessTokenRequest(router, "GET", path+"west", token, "", "")
	assert.Contains(t, observed.Body.String(), `"exchanges":13`)
	assert.Contains(t, observed.Body.String(), `"event":"ready"`)
	assert.Equal(t, 1, probes)
	list := accessTokenRequest(router, "GET", path, token, "", "")
	assert.Contains(t, list.Body.String(), `"aliases":["east","west"]`)
	assert.Contains(t, list.Body.String(), `"alias":"west"`)
	assert.Equal(t, "no-store", list.Header().Get("Cache-Control"))

	// Use an unregistered alias so the request stops before any SSH job.
	configure := `{"action":"configure","alias":"east","replacement":"","sha256":"` + strings.Repeat("d", 64) +
		`","transport":{"allow_cache":true,"max_raw_mib":32,"max_cache_mib":128,"ttl_seconds":60,"multi_copy":true,"moved_images":false,"chat":false,"private_ws":true}}`
	const clearCache = `{"action":"clear","alias":"east","replacement":"","sha256":""}`
	for _, operation := range []string{configure, clearCache} {
		assert.Contains(t, send(operation, "").Body.String(), "SECURITY_PROOF_REQUIRED")
	}
	assert.Contains(t, send(strings.Replace(configure, `"chat":false`, `"chat":null`, 1), "").Body.String(), "Invalid gateway request")
	transportProof := prove(configure)
	for _, change := range []struct{ from, to string }{
		{"east", "other"}, {strings.Repeat("d", 64), strings.Repeat("e", 64)},
		{`"allow_cache":true`, `"allow_cache":false`}, {"32", "64"}, {"128", "64"}, {"60", "30"},
		{`"multi_copy":true`, `"multi_copy":false`}, {`"moved_images":false`, `"moved_images":true`},
		{`"chat":false`, `"chat":true`}, {`"private_ws":true`, `"private_ws":false`},
	} {
		changed := strings.Replace(configure, change.from, change.to, 1)
		assert.Contains(t, send(changed, transportProof).Body.String(), "SECURITY_PROOF_CONTEXT_MISMATCH", change.from)
	}
	assert.Contains(t, send(clearCache, transportProof).Body.String(), "SECURITY_PROOF_CONTEXT_MISMATCH")
	assert.Contains(t, send(configure, transportProof).Body.String(), "Gateway not found")
	assert.Contains(t, send(configure, transportProof).Body.String(), "SECURITY_PROOF_CONSUMED")
	assert.Contains(t, send(clearCache, prove(clearCache)).Body.String(), "Gateway not found")

	const edit = `{"action":"edit","alias":"west","replacement":"east","sha256":""}`
	const remove = `{"action":"remove","alias":"east","replacement":"","sha256":""}`
	hash := cprgateway.Digest()
	if hash == "" {
		hash = strings.Repeat("b", 64)
	}
	update := `{"action":"update","alias":"west","replacement":"","sha256":"` + hash + `"}`
	bound := prove(update)
	assert.Contains(t, send(strings.Replace(update, "update", "deploy", 1), bound).Body.String(), "SECURITY_PROOF_CONTEXT_MISMATCH")
	changed := strings.Replace(update, hash, strings.Repeat("f", 64), 1)
	assert.Contains(t, send(changed, bound).Body.String(), "SECURITY_PROOF_CONTEXT_MISMATCH")
	assert.Contains(t, send(changed, prove(changed)).Body.String(), "Gateway package unavailable")
	if cprgateway.Digest() == "" {
		assert.Contains(t, send(update, bound).Body.String(), "Gateway package unavailable")
	} else {
		require.True(t, cprgateway.HasSSH())
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		manager.InstallHost = func(_ cprgateway.Host, _ context.Context, action cprgateway.Action) string {
			<-release
			return "rolled_back"
		}
		accepted := send(update, bound)
		require.Equal(t, http.StatusAccepted, accepted.Code, accepted.Body.String())
		assert.Contains(t, send(edit, prove(edit)).Body.String(), "Gateway operation in progress")
		assert.Contains(t, send(update, prove(update)).Body.String(), "Gateway operation in progress")
		assert.Contains(t, accessTokenRequest(router, "GET", path+"west", token, "", "").Body.String(), "Gateway operation in progress")
		unblock()
		require.Eventually(t, func() bool {
			state, err := manager.List(t.Context())
			return err == nil && len(state.Gateways) == 1 && !state.Gateways[0].Busy && state.Gateways[0].LastResult == "rolled_back"
		}, 5*time.Second, 20*time.Millisecond)
	}
	require.Contains(t, send(edit, prove(edit)).Body.String(), `"success":true`)
	delete(hosts, "east")
	assert.Contains(t, accessTokenRequest(router, "GET", path+"east", token, "", "").Body.String(), "SSH alias unavailable")
	assert.Contains(t, send(remove, prove(remove)).Body.String(), `"success":true`)
	assert.Contains(t, accessTokenRequest(router, "GET", path, token, "", "").Body.String(), `"gateways":[]`)
	expired := prove(add)
	require.NoError(t, model.DB.Model(&model.AuthFlow{}).Where("purpose = ?", model.AuthFlowPurposeSecurityProof).Update("expires_at", time.Now().Add(-time.Minute)).Error)
	assert.Contains(t, send(add, expired).Body.String(), "SECURITY_PROOF_EXPIRED")
}
