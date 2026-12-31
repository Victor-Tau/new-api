package router

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/QuantumNous/new-api/internal/meshtest"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/internal/sharedrelay"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The active database owner, TLS identity and installed policy cannot be
// reset between requests. Run each owner in its own test process.
func TestSharedRelaySiteCutover(t *testing.T) {
	if os.Getenv("TEST_DOMAIN_DATABASES") != "1" {
		t.Skip("requires isolated domain PostgreSQL databases")
	}
	owner := os.Getenv("TEST_CHAT_OWNER")
	if owner == "" {
		for _, site := range []string{domain.Retail, domain.Enterprise} {
			t.Run(site, func(t *testing.T) {
				cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSharedRelaySiteCutover$")
				cmd.Env = append(os.Environ(), "TEST_CHAT_OWNER="+site)
				out, err := cmd.CombinedOutput()
				require.NoError(t, err, "%s", out)
			})
		}
		return
	}
	prefix, key := setupSharedSite(t, owner)

	var calls atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := calls.Add(1)
		assert.Equal(t, "Bearer provider-credential", r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get("Cookie"))
		assert.Equal(t, "/v1/chat/completions", r.URL.RequestURI())
		var k model.Token
		assert.NoError(t, model.DB.First(&k, key.Id).Error)
		if owner == domain.Enterprise {
			assert.EqualValues(t, 100, k.ReservedQuota)
			var wallet model.OrganizationWallet
			assert.NoError(t, model.DB.First(&wallet, key.OrganizationID).Error)
			assert.EqualValues(t, 100, wallet.Reserved)
		} else {
			assert.EqualValues(t, 700-100*i, k.RemainQuota)
		}
		if i == 1 || i == 3 || i == 4 {
			_, _ = io.WriteString(w, chatReply)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if i == 2 {
			_, _ = io.WriteString(w, chatStream)
			return
		}
		first, _, _ := strings.Cut(chatStream, "\n\n")
		_, _ = io.WriteString(w, first+"\n\n")
	}))
	t.Cleanup(upstream.Close)
	startChatExecutor(t, upstream, owner)
	engine := gin.New()
	engine.Use(middleware.RequestId(), middleware.I18n())
	site := publication.Hold(DomainRouter(engine, owner, WebAssets{}))
	const clientIP = "192.0.2.75"
	call := func(root, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/"+root+"/v1/chat/completions", strings.NewReader(body))
		request.RemoteAddr = clientIP + ":17220"
		request.Header.Set("Authorization", "Bearer sk-"+key.Key)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Cookie", "site-secret")
		w := httptest.NewRecorder()
		site.ServeHTTP(w, request)
		return w
	}
	assert.Equal(t, http.StatusNotFound, call("platform", organizationChat).Code)
	assert.GreaterOrEqual(t, call(prefix, strings.Replace(organizationChat, `"X"`, `"Y"`, 1)).Code, 400)
	require.Zero(t, calls.Load())
	stream := strings.Replace(organizationChat, "{", `{"stream":true,`, 1)
	// Inject two different crash windows. The first loses the site's receipt
	// after successful execution. The second loses the local terminal marker
	// after pricing, or the entire posting transaction for a retail wallet.
	for i, tc := range []struct {
		body, want, fail string
		status           int
	}{
		{organizationChat, "chatcmpl-1", "", 200},
		{stream, "[DONE]", "", 200},
		{organizationChat, "", "receipt", 502},
		{organizationChat, "chatcmpl-1", "state", 200},
		{stream, "chatcmpl-1", "", 200},
	} {
		if tc.fail != "" {
			require.NoError(t, model.DB.Exec("CREATE OR REPLACE FUNCTION fail_post() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'outage'; END; $$ LANGUAGE plpgsql").Error)
			when := "new.receipt <> ''"
			if tc.fail == "state" {
				when = "new.state = 'settled'"
			}
			require.NoError(t, model.DB.Exec("CREATE TRIGGER outage BEFORE UPDATE ON shared_relay_attempts FOR EACH ROW WHEN ("+when+") EXECUTE PROCEDURE fail_post()").Error)
		}
		w := call(prefix, tc.body)
		require.Equal(t, tc.status, w.Code, "%s", w.Body)
		if tc.want != "" {
			require.Contains(t, w.Body.String(), tc.want)
		}
		require.EqualValues(t, i+1, calls.Load())
		var a model.SharedRelayAttempt
		requestID := w.Header().Get(common.RequestIdKey)
		require.NoError(t, model.DB.Where("request_id = ?", requestID).Take(&a).Error)
		if tc.fail != "" {
			assert.NotEqual(t, model.RelaySettled, a.State)
			require.NoError(t, model.DB.Exec("DROP TRIGGER outage ON shared_relay_attempts").Error)
			require.NoError(t, model.CloseDB())
			require.NoError(t, model.InitDomainDB(owner))
			require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"X":90}`))
			for range 2 {
				require.NoError(t, model.DB.Model(&a).Update("next_check", 1).Error)
				controller.ReconcileSharedRelayReceipts(t.Context())
				require.NoError(t, model.DB.Where("request_id = ?", requestID).Take(&a).Error)
				require.Zero(t, a.NextCheck)
				require.EqualValues(t, i+1, calls.Load())
			}
			require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"X":1}`))
		}
		assert.Equal(t, owner, a.Domain)
		assert.Equal(t, 100, a.Reserved)
		assert.NotContains(t, a.Receipt, "hello")
		if i == 4 {
			assert.Equal(t, model.RelayReview, a.State)
			assert.Contains(t, a.Receipt, `"status":"unknown"`)
		} else {
			assert.Equal(t, model.RelaySettled, a.State)
			assert.Equal(t, 100, a.ActualQuota)
			if owner == domain.Enterprise {
				assert.Contains(t, a.Meter, `"client_ip":"`+clientIP+`"`)
			}
			assert.Contains(t, a.Receipt, `"total_tokens":3000`)
		}
	}
	if owner == domain.Enterprise {
		var wallet model.OrganizationWallet
		require.NoError(t, model.DB.First(&wallet, key.OrganizationID).Error)
		assert.EqualValues(t, 300, wallet.Balance)
		assert.EqualValues(t, 100, wallet.Reserved)
		var period model.MemberUsagePeriod
		require.NoError(t, model.DB.First(&period).Error)
		assert.EqualValues(t, 400, period.Used)
		assert.EqualValues(t, 100, period.Reserved)
	} else {
		var user model.User
		require.NoError(t, model.DB.First(&user, key.UserId).Error)
		assert.EqualValues(t, 200, user.Quota)
		assert.EqualValues(t, 400, user.UsedQuota)
		var logs []model.Log
		require.NoError(t, model.LOG_DB.Where("type=?", model.LogTypeConsume).Find(&logs).Error)
		require.Len(t, logs, 4)
		for _, row := range logs {
			assert.Equal(t, 100, row.Quota)
			assert.Equal(t, clientIP, row.Ip)
			var amounts map[string]any
			require.NoError(t, common.UnmarshalJsonStr(row.Other, &amounts))
			assert.Equal(t, "1", amounts["base_usd"])
			assert.Equal(t, "1", amounts["charged_usd"])
			require.Len(t, amounts["retail_steps"], 1)
		}
		catalog := func(path string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodGet, "/"+prefix+"/v1/models"+path, nil)
			req.Header.Set("Authorization", "Bearer sk-"+key.Key)
			rec := httptest.NewRecorder()
			site.ServeHTTP(rec, req)
			return rec
		}
		// Preview the same published text request that the wallet settled.
		policy := model.CurrentRetailPricing()
		preview, err := policy.Preview(user, map[string]string{"B": "B"}, 2000, 1000, "")
		require.NoError(t, err)
		require.Len(t, preview, 1)
		assert.Equal(t, 1.0, preview[0].Base)
		assert.Equal(t, float64(logs[0].Quota)/common.QuotaPerUnit, preview[0].Final)
		before := catalog("")
		require.Equal(t, 200, before.Code, "%s", before.Body)
		require.Equal(t, 1, strings.Count(before.Body.String(), `"id":"X"`))
		require.Equal(t, 200, catalog("/X").Code)
		require.NoError(t, model.DB.Model(&user).UpdateColumn("setting", `{"permission_groups":["A"]}`).Error)
		assert.NotContains(t, catalog("").Body.String(), `"id":"X"`)
		assert.Equal(t, 404, catalog("/X").Code)
		assert.GreaterOrEqual(t, call(prefix, organizationChat).Code, 400)
		assert.EqualValues(t, 5, calls.Load())
		require.NoError(t, model.DB.First(&user, key.UserId).Error)
		assert.EqualValues(t, 200, user.Quota)
		checkSubscriptionReplay(t, key)
		checkPermissionCatalog(t, key, catalog)
	}
}

func setupSharedSite(t *testing.T, owner string) (string, model.Token) {
	t.Helper()
	require.Contains(t, []string{domain.Retail, domain.Enterprise}, owner)
	domain.Set(owner)
	gin.SetMode(gin.TestMode)
	common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled, common.WalletWriteReceipts = false, false, false, true
	constant.Setup, setting.ModelRequestRateLimitEnabled = true, false
	common.QuotaPerUnit = 100
	common.LogConsumeEnabled = true
	ratio_setting.InitRatioSettings()
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"VIP0":1}`))
	require.NoError(t, i18n.Init())
	service.InitHttpClient()
	t.Setenv("SQL_DSN", testdb.DSN(t))
	t.Setenv("ORG_SQL_DSN", "")
	t.Setenv("LOG_SQL_DSN", "")
	t.Setenv("RETAIL_SITE_PATH", "retail")
	if owner == domain.Enterprise {
		u, err := url.Parse(os.Getenv("TEST_POSTGRES_DSN"))
		require.NoError(t, err)
		require.Equal(t, "/newapi_test", u.Path)
		u.Path = "/organization_users_test"
		t.Setenv("TEST_POSTGRES_DSN", u.String())
		t.Setenv("ORG_SQL_DSN", testdb.DSN(t))
	}
	require.NoError(t, model.CreateDomainDB(owner))
	require.NoError(t, model.InitDomainDB(owner))
	t.Cleanup(func() { require.NoError(t, model.CloseDB()) })
	model.InitOptionMap()
	installChatPolicy(t, owner)
	return installChatPayer(t, owner)
}

func installChatPolicy(t *testing.T, owner string) {
	t.Helper()
	mux := http.NewServeMux()
	require.NoError(t, publication.Register(mux))
	s := publication.Snapshot{Target: owner, Version: 3, ExpiresAt: time.Now().Add(time.Hour).Unix(),
		Channels: []publication.Channel{{ID: 8, Type: constant.ChannelTypeOpenAI, Models: "X", Group: "VIP0"}},
		Options:  []model.Option{{Key: "ModelPrice", Value: `{"X":1}`}}}
	if owner == domain.Retail && os.Getenv("TEST_CHAT_OWNER") != "" {
		s.Catalog = &model.PermissionCatalog{Vendors: []model.Vendor{{Id: 1, Name: "Claude", Status: 1}}, Models: []model.Model{{Id: 1, VendorID: 1, ModelName: "X", Status: 1}}}
		s.Groups = []model.ModelGroupSpec{
			{ModelGroup: model.ModelGroup{ID: 9, Code: "A", Name: "A", Enabled: true, BaseRatio: 1, Version: 1}, GroupScope: model.GroupScope{VendorID: 1, Blacklist: []string{"X"}}, ChannelIDs: []int{8}},
			{ModelGroup: model.ModelGroup{ID: 10, Code: "B", Name: "B", Enabled: true, BaseRatio: 1, Version: 1}, GroupScope: model.GroupScope{VendorID: 1}, Models: []string{"X"}, ChannelIDs: []int{8}},
		}
	}
	if owner == domain.Enterprise {
		s.Channels[0].Variant = model.ChannelVariantDigest(model.Channel{Id: 8, Type: constant.ChannelTypeOpenAI, Models: "X"})
		s.Groups = []model.ModelGroupSpec{{ModelGroup: model.ModelGroup{ID: 9, Code: "standard", Name: "Standard", Enabled: true, BaseRatio: 1, Version: 1}, Models: []string{"X"}, ChannelIDs: []int{8}}}
	}
	if os.Getenv("TEST_SOCKET_OWNER") != "" {
		s.Channels[0].Routing = &publication.Routing{ResponsesWebSocketEnabled: true}
		s.Channels[0].Models = "X,X-live"
		s.Channels = append(s.Channels, publication.Channel{ID: 11, Type: constant.ChannelTypeCPR, Models: "X-cpr", Group: "VIP0", Variant: model.ChannelVariantDigest(model.Channel{Id: 11, Type: constant.ChannelTypeCPR}),
			Routing: &publication.Routing{ResponsesWebSocketEnabled: true, Routes: []publication.Route{{IncomingPath: "/v1/responses"}}}})
		s.Options[0].Value = `{"X":1,"X-cpr":1}`
		s.Options = append(s.Options, model.Option{Key: "ModelRatio", Value: `{"X-live":1}`})
		if owner == domain.Enterprise {
			s.Groups[0].Models = append(s.Groups[0].Models, "X-live", "X-cpr")
			s.Groups[0].ChannelIDs = append(s.Groups[0].ChannelIDs, 11)
		}
	}
	data, err := common.Marshal(s)
	require.NoError(t, err)
	payload, err := common.Marshal(gin.H{"checksum": sharedrelay.Digest(data), "payload": common.RawMessage(data)})
	require.NoError(t, err)
	resp := meshtest.Call(t, mux, domain.Platform, owner, "/configuration/apply", payload)
	require.Equal(t, http.StatusOK, resp.Code, "%s", resp.Body)
}

func installChatPayer(t *testing.T, owner string) (string, model.Token) {
	t.Helper()
	db := model.DB
	key := model.Token{Key: relayTestToken, RemainQuota: 700, ExpiredTime: -1, Status: common.TokenStatusEnabled}
	if owner == domain.Retail {
		site, err := model.SiteByPath(db, "retail")
		require.NoError(t, err)
		user := model.User{Username: "customer", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Group: "VIP0", Quota: 700}
		if os.Getenv("TEST_CHAT_OWNER") != "" {
			user.Setting = `{"permission_groups":["A","B"]}`
			key.Group = "auto"
			require.NoError(t, key.SetAutoGroups([]string{"A", "B"}))
		}
		require.NoError(t, db.Omit("AffCode").Create(&user).Error)
		key.UserId = user.Id
		key.SiteID = site.ID
		require.NoError(t, db.Create(&key).Error)
		return "retail", key
	}
	platform, err := model.SiteByPath(db, "platform")
	require.NoError(t, err)
	var result *model.ProvisionResult
	const password = "initial-test-password1!"
	hs := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		err := db.Transaction(func(tx *gorm.DB) error {
			a, err := model.DelegatedActor(r.Context(), tx, model.Actor{SiteID: platform.ID, UserID: 8, RequestID: "create", Reason: "test"})
			if err != nil {
				return err
			}
			result, err = model.ProvisionOrganization(a, "Acme", "acme", model.AdministratorInput{
				MemberInput: model.MemberInput{Username: "customer", LimitQuota: 700}, InitialPassword: password}, nil)
			return err
		})
		require.NoError(t, err)
		w.WriteHeader(http.StatusNoContent)
	})
	require.Equal(t, http.StatusNoContent, meshtest.Call(t, hs, domain.Platform, owner, "/management/test", []byte("{}")).Code)
	login := model.User{Username: "customer", Password: password}
	activation, err := login.ValidateSitePassword(&result.Site)
	require.NoError(t, err)
	require.NoError(t, model.ActivateMember(&result.Site, activation, "activated-test-password1!"))
	key.Group, key.SiteID, key.UserId, key.OrganizationID, key.MemberID = "standard", result.Site.ID, result.Member.UserID, result.Organization.ID, result.Member.ID
	now := time.Now().Unix()
	contract := model.OrganizationContract{OrganizationID: key.OrganizationID, Version: 1, Mode: "floating", Status: "published", EffectiveAt: now - 60, ExpiresAt: now + 3600}
	require.NoError(t, db.Create(&contract).Error)
	require.NoError(t, db.Create(&model.ContractGroup{ContractID: contract.ID, ModelGroupID: 9, Enabled: true}).Error)
	require.NoError(t, db.Create(&model.OrganizationMemberGroup{OrganizationID: key.OrganizationID, MemberID: key.MemberID, ModelGroupID: 9}).Error)
	require.NoError(t, db.Model(&model.OrganizationWallet{}).Where("organization_id = ?", key.OrganizationID).Update("balance", 700).Error)
	require.NoError(t, db.Create(&key).Error)
	return "acme", key
}

func startChatExecutor(t *testing.T, upstream *httptest.Server, owner string) {
	t.Helper()
	dir := t.TempDir()
	save := func(filename string, body []byte) string {
		path := filepath.Join(dir, filename)
		require.NoError(t, os.WriteFile(path, body, 0600))
		return path
	}
	root := save("upstream.crt", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw}))
	cert, key := meshtest.Identity(t, owner)
	relayCert, relayKey := meshtest.Identity(t, domain.Relay)
	t.Setenv("INTERNAL_CA_FILE", save("root.crt", append(cert, relayCert...)))
	t.Setenv("INTERNAL_CERT_FILE", save("site.crt", cert))
	t.Setenv("INTERNAL_KEY_FILE", save("site.key", key))
	ctx, stop := context.WithCancel(t.Context())
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestPrivateExecutor$")
	cmd.Env = []string{"TEST_PRIVATE_EXECUTOR=" + dir, "SSL_CERT_FILE=" + root,
		"RELAY_UPSTREAM_CHANNEL_8=" + fmt.Sprintf(`{"base_url":%q,"key":"provider-credential"}`, upstream.URL),
		"TEST_BASE_URL=" + upstream.URL, "TEST_CERT=" + save("relay.crt", relayCert), "TEST_KEY=" + save("relay.key", relayKey)}
	if os.Getenv("TEST_SOCKET_OWNER") != "" {
		addCPRSocketFixture(t, cmd, upstream, root, save)
	}
	var output bytes.Buffer
	cmd.Stderr = &output
	cmd.Stdout = &output
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		stop()
		_ = cmd.Wait()
		if t.Failed() {
			t.Log(output.String())
		}
	})
	var address []byte
	require.Eventually(t, func() bool {
		var err error
		address, err = os.ReadFile(filepath.Join(dir, "address"))
		if err != nil || len(address) == 0 {
			return false
		}

		return true
	}, 15*time.Second, 40*time.Millisecond)
	t.Setenv("INTERNAL_RELAY_URL", string(address))
}

// Execute without an origin database or client credentials in the process.
func TestPrivateExecutor(t *testing.T) {
	dir := os.Getenv("TEST_PRIVATE_EXECUTOR")
	if dir == "" {
		t.Skip("spawned by TestSharedRelaySiteCutover")
	}
	domain.Set(domain.Relay)
	common.RedisEnabled, common.MemoryCacheEnabled = false, false
	constant.StreamingTimeout = 30
	constant.StreamScannerMaxBufferMB = 16
	constant.ForceStreamOption = true
	gin.SetMode(gin.ReleaseMode)
	service.InitHttpClient()
	require.NoError(t, i18n.Init())
	ratio_setting.InitRatioSettings()
	mux := http.NewServeMux()
	routes := publication.Snapshot{Target: domain.Relay, Version: 3, ExpiresAt: time.Now().Add(time.Hour).Unix(), Channels: []publication.Channel{
		{ID: 8, Models: "X,X-live", BaseURL: os.Getenv("TEST_BASE_URL"), Type: constant.ChannelTypeOpenAI, CredentialRef: "CHANNEL_8", Execution: &publication.Execution{Setting: new(`{"responses_websocket_enabled":true}`)}},
	}}
	if os.Getenv("CPR_TRANSFER_PROFILES_FILE") != "" {
		routes.Channels = append(routes.Channels, publication.Channel{ID: 11, Type: constant.ChannelTypeCPR, Models: "X-cpr", BaseURL: os.Getenv("TEST_BASE_URL"), CredentialRef: "CHANNEL_11",
			Execution: &publication.Execution{Setting: new(`{"responses_websocket_enabled":true}`), Settings: `{"cpr":{"profile":"test","mode":"private","private_ws":true,"sample_permyriad":10000}}`}})
	}
	require.NoError(t, sharedrelay.Register(t.Context(), mux, dir, func() (*publication.Snapshot, error) { return &routes, nil }))
	certs := x509.NewCertPool()
	roots, err := os.ReadFile(filepath.Join(dir, "root.crt"))
	require.NoError(t, err)
	require.True(t, certs.AppendCertsFromPEM(roots))
	cert, err := tls.LoadX509KeyPair(os.Getenv("TEST_CERT"), os.Getenv("TEST_KEY"))
	require.NoError(t, err)
	executor := httptest.NewUnstartedServer(mesh.Handler(domain.Relay, mux))
	executor.TLS = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: certs}
	executor.StartTLS()
	defer executor.Close()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "address"), []byte(executor.URL), 0600))
	time.Sleep(5 * time.Minute)
}

// A confirmed no-execution release must reverse the hold just once and may
// not credit a period that started after the reservation.
func checkSubscriptionReplay(t *testing.T, owner model.Token) {
	t.Helper()
	db := model.DB
	for _, reset := range []bool{false, true} {
		sub := model.UserSubscription{UserId: owner.UserId, AmountTotal: 700, AmountUsed: 110, Status: "active"}
		if reset {
			sub.LastResetTime = time.Now().Add(time.Hour).Unix()
		}
		require.NoError(t, db.Create(&sub).Error)
		requestID := uuid.NewString()
		rec := model.SubscriptionPreConsumeRecord{RequestId: requestID, UserId: owner.UserId, UserSubscriptionId: sub.Id, PreConsumed: 100, Status: "consumed"}
		require.NoError(t, db.Create(&rec).Error)
		key := model.Token{UserId: owner.UserId, SiteID: owner.SiteID, Key: requestID, Status: common.TokenStatusEnabled, RemainQuota: 600, UsedQuota: 100}
		require.NoError(t, db.Create(&key).Error)
		a := model.SharedRelayAttempt{AttemptID: requestID, RequestID: requestID, PlanID: requestID, SettlementID: requestID, Domain: domain.Retail, SiteID: key.SiteID, UserID: key.UserId, TokenID: key.Id,
			Reserved: 100, FundingSource: "subscription", SubscriptionID: sub.Id, State: model.RelayAwaiting}
		require.NoError(t, db.Create(&a).Error)
		_, err := model.PrepareSharedPosting(requestID, model.RelayDeclined, 0, "")
		require.NoError(t, err)
		for range 2 {
			_, err = model.PostSharedRetail(requestID)
			if reset {
				require.ErrorIs(t, err, model.ErrOrganizationConflict)
			} else {
				require.NoError(t, err)
			}
		}
		require.NoError(t, db.First(&sub, sub.Id).Error)
		require.NoError(t, db.First(&key, key.Id).Error)
		if reset {
			assert.EqualValues(t, 110, sub.AmountUsed)
			assert.Equal(t, 600, key.RemainQuota)
		} else {
			assert.EqualValues(t, 10, sub.AmountUsed)
			assert.Equal(t, 700, key.RemainQuota)
		}
	}
}

// Check the public, account and narrower key views of one published catalog.
// Only the exact public name may grant a price or an exception.
func checkPermissionCatalog(t *testing.T, key model.Token, catalog func(string) *httptest.ResponseRecorder) {
	t.Helper()
	mux := http.NewServeMux()
	require.NoError(t, publication.Register(mux))
	s := publication.Snapshot{Version: 4, Target: domain.Retail, ExpiresAt: time.Now().Add(time.Hour).Unix(),
		Catalog: &model.PermissionCatalog{Vendors: []model.Vendor{{Id: 1, Name: "Claude", Status: 1}, {Id: 2, Name: "Other", Status: 1}},
			Models: []model.Model{{Id: 1, ModelName: "Opus", VendorID: 1, Status: 1}, {Id: 2, ModelName: "Fable", VendorID: 1, Status: 1}, {Id: 3, ModelName: "Alias", VendorID: 1, Status: 1}, {Id: 4, ModelName: "Other", VendorID: 2, Status: 1}}},
		Groups: []model.ModelGroupSpec{
			{ModelGroup: model.ModelGroup{ID: 11, Code: "claude_opus", Name: "Opus", Enabled: true, Version: 1, BaseRatio: 1}, GroupScope: model.GroupScope{VendorID: 1, Whitelist: []string{"Opus", "Alias"}, Public: true}, Models: []string{"Opus", "Alias"}, ChannelIDs: []int{8}},
			{ModelGroup: model.ModelGroup{ID: 12, Code: "claude_fable", Name: "Fable", Enabled: true, Version: 1, BaseRatio: 1}, GroupScope: model.GroupScope{VendorID: 1, Whitelist: []string{"Fable"}}, Models: []string{"Fable"}, ChannelIDs: []int{8}},
		},
		Options:  []model.Option{{Key: "ModelPrice", Value: `{"Opus":0,"Fable":1,"Other":1}`}},
		Channels: []publication.Channel{{ID: 8, Type: constant.ChannelTypeOpenAI, Models: "Opus,Fable,Alias,Other", Group: "VIP0", ModelMapping: `{"Alias":"Opus"}`}},
	}
	apply := func() {
		data, err := common.Marshal(s)
		require.NoError(t, err)
		payload, err := common.Marshal(gin.H{"checksum": sharedrelay.Digest(data), "payload": common.RawMessage(data)})
		require.NoError(t, err)
		resp := meshtest.Call(t, mux, domain.Platform, domain.Retail, "/configuration/apply", payload)
		require.Equal(t, 200, resp.Code, "%s", resp.Body)
	}
	apply()
	db := model.DB
	grant := func(raw string) {
		require.NoError(t, db.Model(&model.User{}).Where("id=?", key.UserId).UpdateColumn("setting", raw).Error)
	}
	require.NoError(t, db.Model(&key).Updates(map[string]any{"group": "claude_opus", "auto_groups": ""}).Error)
	check := func(id int, expected ...string) {
		t.Helper()
		run := func(handler gin.HandlerFunc) []byte {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
			c.Set("id", id)
			handler(c)
			require.Equal(t, 200, rec.Code, "%s", rec.Body)
			return rec.Body.Bytes()
		}
		var pricing struct {
			Data    []model.Pricing
			Vendors []model.PricingVendor
		}
		require.NoError(t, common.Unmarshal(run(controller.GetPricing), &pricing))
		var names []string
		for _, row := range pricing.Data {
			names = append(names, row.ModelName)
		}
		require.ElementsMatch(t, expected, names)
		if len(expected) > 0 {
			require.Len(t, pricing.Vendors, 1)
			assert.Equal(t, "Claude", pricing.Vendors[0].Name)
		} else {
			assert.Empty(t, pricing.Vendors)
		}
		if id != 0 {
			var playground struct{ Data []string }
			require.NoError(t, common.Unmarshal(run(controller.GetUserModels), &playground))
			assert.ElementsMatch(t, expected, playground.Data)
			var dashboard struct{ Data map[int][]string }
			require.NoError(t, common.Unmarshal(run(controller.DashboardListModels), &dashboard))
			assert.ElementsMatch(t, expected, dashboard.Data[constant.ChannelTypeOpenAI])
		}
	}
	check(0, "Opus")
	grant(`{"permission_groups":["claude_opus"]}`)
	check(key.UserId, "Opus")
	grant(`{"permission_groups":["claude_opus","claude_fable"]}`)
	check(key.UserId, "Opus", "Fable")
	rec := catalog("")
	require.Equal(t, 200, rec.Code, "%s", rec.Body)
	assert.Contains(t, rec.Body.String(), `"id":"Opus"`)
	assert.NotContains(t, rec.Body.String(), "Fable")
	assert.Equal(t, 404, catalog("/Fable").Code)
	assert.Equal(t, 404, catalog("/Alias").Code)
	// Open A without granting it to a B-only key. The user level lists
	// and playground see both groups after publication, but not the guest.
	grant(`{"permission_groups":["claude_fable"]}`)
	require.NoError(t, db.Model(&key).UpdateColumn("group", "claude_fable").Error)
	s.Groups[0].RetailDefault = true
	s.Groups[0].Public = false
	check(key.UserId, "Fable")
	s.Version++
	apply()
	check(key.UserId, "Opus", "Fable")
	check(0)
	assert.NotContains(t, catalog("").Body.String(), `"id":"Opus"`)
	assert.Equal(t, 200, catalog("/Fable").Code)
	change := model.RetailChange{IDs: []int{key.UserId}, Action: "exclude", Values: []string{"claude_opus"}}
	require.NoError(t, change.Save())
	check(key.UserId, "Fable")
	for _, open := range []bool{false, true} {
		s.Version++
		s.Groups[0].RetailDefault = open
		apply()
		check(key.UserId, "Fable")
	}
	change.Action = "inherit"
	require.NoError(t, change.Save())
	check(key.UserId, "Opus", "Fable")
	change.Action = "grant"
	require.NoError(t, change.Save())
	s.Version++
	s.Groups[0].RetailDefault = false
	apply()
	check(key.UserId, "Opus", "Fable")
	require.NoError(t, db.Model(&key).UpdateColumn("group", "claude_opus").Error)
	s.Version++
	s.Options[0].Value = `{"Fable":1}`
	apply()
	check(0)
	check(key.UserId, "Fable")
	assert.Equal(t, 404, catalog("/Opus").Code)
	grant(`{"permission_groups":[]}`)
	check(key.UserId)
	assert.Equal(t, 403, catalog("").Code)
}
