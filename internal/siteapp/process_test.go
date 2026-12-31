package siteapp_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/management"
	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/QuantumNous/new-api/internal/meshtest"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/internal/serviceconfig"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

type process struct {
	dir, public, internal string
	env                   []string
	cmd                   *exec.Cmd
	log                   bytes.Buffer
}

func (p *process) stop(t *testing.T) {
	t.Helper()
	if p.cmd == nil {
		return
	}
	_ = p.cmd.Process.Signal(syscall.SIGTERM)
	err := p.cmd.Wait()
	p.cmd = nil
	if err != nil {
		t.Errorf("service in %s stopped with %v\n%s", p.dir, err, p.log.String())
	}
}

func (p *process) status(path string) int {
	client := http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Get("http://" + p.public + path)
	if err != nil {
		return 0
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, res.Body)
	return res.StatusCode
}

// Use real command entry points, separate environments and isolated stores.
// No application database credentials or previous service state are inherited.
func TestDomainProcesses(t *testing.T) {
	testDomainProcesses(t, false)
}

func TestDemoBrowser(t *testing.T) {
	if os.Getenv("TEST_DEMO_BROWSER") != "1" {
		t.Skip("requires platform and customer builds and local Playwright")
	}
	testDomainProcesses(t, true)
}

func testDomainProcesses(t *testing.T, browser bool) {
	bin := os.Getenv("TEST_DOMAIN_BIN_DIR")
	if bin == "" {
		t.Skip("requires the five built domain commands")
	}
	require.True(t, filepath.IsAbs(bin))
	base, err := url.Parse(os.Getenv("TEST_POSTGRES_DSN"))
	require.NoError(t, err)
	require.Equal(t, "/newapi_test", base.Path)
	dsn := func(name string) string {
		base.Path = "/" + name + "_test"
		t.Setenv("TEST_POSTGRES_DSN", base.String())
		return testdb.DSN(t)
	}
	stores := map[string]string{domain.Platform: dsn("platform"), domain.Retail: dsn("retail"), domain.Enterprise: dsn("enterprise")}
	directory := dsn("organization_users")
	platformDB, err := gorm.Open(postgres.Open(stores[domain.Platform]))
	require.NoError(t, err)
	pool, err := platformDB.DB()
	require.NoError(t, err)
	defer pool.Close()
	if domain.Current() == "" {
		domain.Set(domain.Platform)
	}
	ca := filepath.Join(t.TempDir(), "bundle.pem")
	var roots []byte
	var listeners []net.Listener
	address := func() string {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		listeners = append(listeners, l)
		return l.Addr().String()
	}
	services := map[string]*process{}
	previous := os.Getenv("TEST_PREVIOUS_DOMAIN_INIT")
	if previous != "" {
		require.True(t, filepath.IsAbs(previous))
	}
	for _, name := range []string{domain.Platform, domain.Retail, domain.Enterprise, domain.Relay} {
		p := &process{dir: t.TempDir()}
		services[name] = p
		defer p.stop(t)
		cert, key := meshtest.Identity(t, name)
		roots = append(roots, cert...)
		require.NoError(t, os.WriteFile(filepath.Join(p.dir, "cert.pem"), cert, 0600))
		require.NoError(t, os.WriteFile(filepath.Join(p.dir, "key.pem"), key, 0600))
		p.env = []string{"INTERNAL_CA_FILE=" + ca, "INTERNAL_CERT_FILE=" + filepath.Join(p.dir, "cert.pem"), "INTERNAL_KEY_FILE=" + filepath.Join(p.dir, "key.pem")}
		if name != domain.Platform {
			p.internal = address()
			p.env = append(p.env, "INTERNAL_LISTEN="+p.internal)
		}
		if name == domain.Relay {
			p.env = append(p.env, "RELAY_STATE_DIR="+p.dir)
			continue
		}
		p.public = address()
		_, port, err := net.SplitHostPort(p.public)
		require.NoError(t, err)
		p.env = append(p.env, "SQL_DSN="+stores[name], "HOST=127.0.0.1", "PORT="+port,
			"SESSION_COOKIE_SECURE=true", "SESSION_COOKIE_TRUSTED_URL=https://"+name+".example.org", "SESSION_SECRET="+uuid.NewString())
		if name == domain.Enterprise {
			p.env = append(p.env, "ORG_SQL_DSN="+directory)
		}
		initializer := filepath.Join(bin, "domain-init")
		if previous != "" {
			initializer = previous
		}
		init := exec.CommandContext(t.Context(), initializer, name)
		init.Dir, init.Env = p.dir, p.env
		out, err := init.CombinedOutput()
		require.NoError(t, err, "%s", out)
	}
	require.NoError(t, os.WriteFile(ca, roots, 0600))
	for _, l := range listeners {
		require.NoError(t, l.Close())
	}
	platform, retail, enterprise, relay := services[domain.Platform], services[domain.Retail], services[domain.Enterprise], services[domain.Relay]
	for _, name := range []string{domain.Retail, domain.Enterprise, domain.Relay} {
		endpoint := "INTERNAL_" + strings.ToUpper(name) + "_URL=https://" + services[name].internal
		platform.env = append(platform.env, endpoint)
		if name == domain.Relay {
			retail.env = append(retail.env, endpoint)
			enterprise.env = append(enterprise.env, endpoint)
		}
	}
	start := func(name string) {
		p := services[name]
		p.cmd = exec.CommandContext(t.Context(), filepath.Join(bin, name))
		p.cmd.Dir, p.cmd.Env, p.cmd.Stdout, p.cmd.Stderr = p.dir, p.env, &p.log, &p.log
		require.NoError(t, p.cmd.Start())
	}
	ready := func(p *process, path string, code int) {
		require.Eventually(t, func() bool { return p.status(path) == code }, 30*time.Second, 100*time.Millisecond, path)
	}
	var runBrowser func(string)
	if browser {
		runBrowser = demoBrowser(t, platform, retail, platformDB, stores)
	}
	var baseVersion int64
	// Only pre-removal databases contain the retired plugin tables.
	if previous != "" && platformDB.Migrator().HasTable("task_plugins") {
		baseVersion = 7
		seedPreviousRelease(t, services, stores, platformDB, baseVersion)
	}
	verifyMJ := midjourneyFixture(t, platformDB, relay, retail, stores[domain.Retail])
	start(domain.Platform)
	start(domain.Enterprise)
	start(domain.Retail)
	ready(platform, "/platform/api/status", 200)
	ready(retail, "/retail/api/site/bootstrap", 200)
	ready(enterprise, "/retail/api/status", 404)
	require.Equal(t, 200, platform.status("/platform/"))
	require.Equal(t, 200, platform.status("/platform/dashboard/architecture"))
	require.Equal(t, 404, retail.status("/retail/api/data/architecture"))
	require.Equal(t, 404, platform.status("/retail/api/status"))
	require.Equal(t, 404, platform.status("/platform/v1/models"))
	for _, path := range []string{"/retail/", "/retail/missing", "/platform/api/status", "/api/status"} {
		require.Equal(t, 404, retail.status(path))
	}
	// Simulate a platform command after its authorization checks. The
	// enterprise service must commit the profile once and return its own URL.
	for _, v := range platform.env {
		k, value, _ := strings.Cut(v, "=")
		if strings.HasPrefix(k, "INTERNAL_") {
			t.Setenv(k, value)
		}
	}
	site, err := model.SiteByPath(platformDB, "platform")
	require.NoError(t, err)
	op := management.OrganizationUpdate{Action: "create", Name: "Acme", Path: "acme", Admin: model.MemberInput{Username: "customer"}, InitialPassword: "Ab1" + uuid.NewString()}
	body, err := common.Marshal(map[string]any{"AdminID": 1, "SiteID": site.ID, "Permission": authz.OrganizationWrite, "RequestID": "create", "OperationID": "create-once", "Reason": "setup", "Payload": op})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for range 2 {
		res, err := mesh.Do(ctx, domain.Enterprise, "/management/"+management.WriteOrganization, body)
		require.NoError(t, err)
		data, err := io.ReadAll(res.Body)
		res.Body.Close()
		require.NoError(t, err)
		require.Equal(t, 200, res.StatusCode)
		require.Contains(t, string(data), "https://enterprise.example.org/acme/")
		require.NotContains(t, string(data), op.InitialPassword)
	}
	verifySites := func() {
		ready(retail, "/retail/api/status", 200)
		ready(enterprise, "/acme/api/site/bootstrap", 200)
		require.Equal(t, 404, enterprise.status("/acme/"))
		require.Equal(t, 404, enterprise.status("/retail/api/status"))
		require.Equal(t, 404, retail.status("/acme/api/status"))
	}
	verifySites()
	for _, old := range []string{"/platform/task-plugins", "/platform/request-processing", "/platform/oauth/plugin/old/callback", "/platform/api/plugin/task", "/platform/api/task_plugin_options", "/platform/api/request_plugin/instances", "/platform/api/option/model_pricing/issues"} {
		require.Equal(t, http.StatusNotFound, platform.status(old), old)
	}
	for _, route := range []string{"/v1/tasks/old", "/v1/videos/old/content", "/v1/responses/old", "/api/task/old/artifacts", "/old/jobs/id"} {
		require.Equal(t, http.StatusNotFound, retail.status("/retail"+route), route)
		require.Equal(t, http.StatusNotFound, enterprise.status("/acme"+route), route)
	}
	publish := func() {
		draft, err := publication.Inspect(platformDB, 0)
		require.NoError(t, err)
		data, err := common.Marshal(draft)
		require.NoError(t, err)
		require.NotContains(t, string(data), "old-script-marker")
		require.NotContains(t, string(data), "plugins")
		_, err = publication.Publish(platformDB, 1, uuid.NewString(), draft.Approval)
		require.NoError(t, err)
	}
	waitFor := func(version int64, n int64) {
		require.Eventually(t, func() bool {
			var count int64
			return platformDB.Model(&publication.PolicyDelivery{}).Where("version=? AND applied_at > 0", version).Count(&count).Error == nil && count == n
		}, 30*time.Second, 250*time.Millisecond)
	}
	publish()
	waitFor(baseVersion+1, 2)
	verifySites()
	if browser {
		runBrowser(op.InitialPassword)
		return
	}
	start(domain.Relay)
	configureRelay(t, platformDB, previous != "")
	waitFor(baseVersion+1, 3)
	require.FileExists(t, filepath.Join(relay.dir, "policy.json"))
	platform.stop(t)
	for _, p := range []*process{relay, retail, enterprise} {
		p.stop(t)
	}
	for _, name := range []string{domain.Relay, domain.Retail, domain.Enterprise} {
		start(name)
	}
	verifySites()
	// Load an enterprise-only reader's grants at platform startup.
	reader := model.User{Username: "org-reader", Role: common.RoleAdminUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	require.NoError(t, platformDB.Omit("AffCode", "VIPLevel").Create(&reader).Error)
	require.NoError(t, platformDB.Create(&model.TwoFA{UserId: reader.Id, IsEnabled: true}).Error)
	require.NoError(t, authz.Init(platformDB))
	require.NoError(t, authz.SetUserPermissions(reader.Id, authz.PermissionsMap{
		authz.ResourceOrganization: {authz.ActionLogs: true},
		authz.ResourceRetail:       {authz.ActionLogs: false},
		authz.ResourceChannel:      {authz.ActionRead: false},
	}))
	start(domain.Platform)
	ready(platform, "/platform/api/status", 200)
	relay.stop(t)
	verifySites()
	publish()
	waitFor(baseVersion+2, 2)
	start(domain.Relay)
	waitFor(baseVersion+2, 3)
	verifyMJ()
	checkFederatedLogs(t, platform, enterprise, platformDB, stores, site, reader)
}

// Exercise the public handler and both delegated reads. Each database may
// allocate the very same log ID, local user ID and timestamp independently.
func checkFederatedLogs(t *testing.T, p, enterprise *process, platform *gorm.DB, stores map[string]string, site *model.Site, reader model.User) {
	t.Helper()
	previousDB, previousSecret := model.DB, common.SessionSecret
	defer func() { model.DB, common.SessionSecret = previousDB, previousSecret }()
	model.DB = platform
	previousRedis := common.RedisEnabled
	common.RedisEnabled = false
	defer func() { common.RedisEnabled = previousRedis }()
	for _, entry := range p.env {
		if value, ok := strings.CutPrefix(entry, "SESSION_SECRET="); ok {
			common.SessionSecret = value
		}
	}
	admin := model.User{Username: "log-admin", Role: common.RoleRootUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	require.NoError(t, platform.Omit("AffCode", "VIPLevel").Create(&admin).Error)
	require.NoError(t, platform.Create(&model.TwoFA{UserId: admin.Id, IsEnabled: true}).Error)
	session, err := service.CreateSiteLoginSession(site.Binding(), admin.Id, admin.AuthVersion, "test", "127.0.0.1", "test")
	require.NoError(t, err)
	now := time.Now().Unix()
	for _, owner := range []string{domain.Retail, domain.Enterprise} {
		db, err := gorm.Open(postgres.Open(stores[owner]))
		require.NoError(t, err)
		pool, err := db.DB()
		require.NoError(t, err)
		row := model.Log{Id: 7001, SiteID: 2, UserId: 31, CreatedAt: now, Username: "same-name", RequestId: "test-" + owner, Type: model.LogTypeConsume, Quota: 19}
		if owner == domain.Enterprise {
			row.SiteID = 3
			row.OrganizationID = 1
			row.MemberID = 8
		}
		require.NoError(t, db.Create(&row).Error)
		require.NoError(t, pool.Close())
	}
	readAs := func(token, path string, expected int) string {
		req, err := http.NewRequestWithContext(t.Context(), "GET", "http://"+p.public+"/platform/api/"+path, nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		require.Equal(t, expected, res.StatusCode, "%s", b)
		return string(b)
	}
	read := func(path string, expected int) string { return readAs(session.AccessToken, path, expected) }
	get := func(path string) string { return read("log/"+path, http.StatusOK) }
	architecture := func() string { return read("data/architecture", http.StatusOK) }
	var calls struct {
		Data struct {
			Retail, Enterprise struct {
				Management uint64  `json:"from_platform"`
				Relay      *uint64 `json:"to_relay"`
			}
			Configuration uint64 `json:"platform_to_relay"`
		}
	}
	snapshot := architecture()
	require.NoError(t, common.UnmarshalJsonStr(snapshot, &calls))
	require.Positive(t, calls.Data.Retail.Management)
	require.Positive(t, calls.Data.Enterprise.Management)
	require.Positive(t, calls.Data.Configuration)
	require.NotNil(t, calls.Data.Retail.Relay)
	require.Positive(t, *calls.Data.Retail.Relay)
	require.NotNil(t, calls.Data.Enterprise.Relay)
	require.Zero(t, *calls.Data.Enterprise.Relay)
	require.JSONEq(t, snapshot, architecture(), "reading the map must not count itself")
	require.NotContains(t, snapshot, "same-name")
	limited, err := service.CreateSiteLoginSession(site.Binding(), reader.Id, reader.AuthVersion, "test", "127.0.0.1", "test")
	require.NoError(t, err)
	restricted := readAs(limited.AccessToken, "data/architecture", http.StatusOK)
	require.Contains(t, restricted, `"enterprise":`)
	require.NotContains(t, restricted, `"retail":`)
	require.NotContains(t, restricted, `"platform_to_relay":`)
	readAs(limited.AccessToken, "log/?source=retail", http.StatusForbidden)
	all := get("?username=same-name")
	require.Contains(t, all, `"source":"enterprise"`)
	require.Contains(t, all, `"source":"retail"`)
	require.Contains(t, all, `"total":2`)
	require.NotContains(t, get("?username=same-name&organization_id=1"), "test-retail")
	require.Contains(t, get("?username=same-name&page_size=1&p=2"), "test-retail")
	require.Contains(t, get("stat?username=same-name"), `"quota":38`)
	require.Contains(t, get("export?username=same-name"), `"count":2`)

	enterprise.stop(t)
	require.NoError(t, common.UnmarshalJsonStr(architecture(), &calls))
	require.Nil(t, calls.Data.Enterprise.Relay)
	require.NotNil(t, calls.Data.Retail.Relay)
	require.Positive(t, calls.Data.Enterprise.Management)
	partial := get("?username=same-name")
	require.Contains(t, partial, `"unavailable_sources":["enterprise"]`)
	require.Contains(t, partial, `"total":1`)
	require.Contains(t, partial, `"source":"retail"`)
	require.NotContains(t, partial, "test-enterprise")
	read("log/export?username=same-name", http.StatusServiceUnavailable)
	require.Contains(t, get("export?username=same-name&source=retail"), `"count":1`)
}

// Use the public token middleware and the real authenticated mesh. The mock
// provider knows only its own task references and channel credential.
func midjourneyFixture(t *testing.T, platform *gorm.DB, relay, retail *process, dsn string) func() {
	t.Helper()
	var submitted atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Mj-Api-Secret") != "mj-upstream-test" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("wrong Midjourney upstream credentials")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.RequestURI() {
		case "/mj/submit/imagine":
			submitted.Add(1)
			var request dto.MidjourneyRequest
			if common.DecodeJson(r.Body, &request) != nil || request.NotifyHook != "" || request.Prompt == "" {
				t.Error("invalid upstream request")
				w.WriteHeader(400)
				return
			}
			if request.Prompt == "fail" {
				_, _ = io.WriteString(w, `{"code":22,"result":"provider-failure"}`)
				return
			}
			_, _ = io.WriteString(w, `{"code":1,"result":"provider-task"}`)
		case "/mj/task/list-by-condition":
			var request struct {
				IDs []string `json:"ids"`
			}
			if common.DecodeJson(r.Body, &request) != nil || len(request.IDs) != 1 {
				t.Error("wrong Midjourney poll request")
				w.WriteHeader(400)
				return
			}
			switch request.IDs[0] {
			case "provider-task":
				_, _ = io.WriteString(w, `[{"id":"provider-task","status":"SUCCESS","imageUrl":"https://images.example.org/task.png"}]`)
			case "provider-failure":
				_, _ = io.WriteString(w, `[{"id":"provider-failure","status":"FAILURE","failReason":"fixture failure"}]`)
			default:
				t.Error("unknown Midjourney task")
				w.WriteHeader(400)
			}
		case "/mj/task/provider-task/image-seed":
			_, _ = io.WriteString(w, `{"code":1,"result":"1234"}`)
		default:
			t.Error("unknown Midjourney endpoint")
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(upstream.Close)
	if os.Getenv("TEST_PREVIOUS_DOMAIN_INIT") != "" {
		relay.env = append(relay.env, `RELAY_UPSTREAM_CHANNEL_77={"type":2,"allow_http":true,"base_url":"`+upstream.URL+`","key":"old-fixture"}`)
	}
	require.NoError(t, platform.Create(&model.Channel{Id: 77, Type: constant.ChannelTypeMidjourney, Status: common.ChannelStatusEnabled, Name: "mj", BaseURL: &upstream.URL, Group: "VIP0", Models: "mj_imagine"}).Error)
	group := model.ModelGroup{Code: "VIP0", Name: "Midjourney", Enabled: true, BaseRatio: 1}
	require.NoError(t, platform.Create(&group).Error)
	require.NoError(t, platform.Create(&model.ModelGroupModel{ModelGroupID: group.ID, Model: "mj_imagine"}).Error)
	require.NoError(t, platform.Create(&model.ModelGroupChannel{ModelGroupID: group.ID, ChannelID: 77}).Error)
	return func() {
		db, err := gorm.Open(postgres.Open(dsn))
		require.NoError(t, err)
		pool, err := db.DB()
		require.NoError(t, err)
		defer pool.Close()
		site, err := model.SiteByPath(db, "retail")
		require.NoError(t, err)
		const funds = 5000000
		user := model.User{Username: "mj-customer", Setting: `{"permission_groups":["VIP0"]}`, Role: common.RoleCommonUser, Quota: funds, Group: "VIP0"}
		require.NoError(t, db.Omit("AffCode", "Role").Create(&user).Error)
		token := model.Token{UserId: user.Id, SiteID: site.ID, Group: "VIP0", Key: "mjretailfixture", RemainQuota: funds, ModelLimitsEnabled: true, ModelLimits: "mj_imagine"}
		require.NoError(t, db.Create(&token).Error)
		other := model.Token{UserId: user.Id, SiteID: site.ID, Group: "VIP0", Key: "mjsecondfixture", RemainQuota: funds}
		require.NoError(t, db.Create(&other).Error)
		call := func(method, path, body, key string) (int, string) {
			req, err := http.NewRequestWithContext(t.Context(), method, "http://"+retail.public+"/retail/mj/"+path, strings.NewReader(body))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer sk-"+key)
			res, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			defer res.Body.Close()
			data, err := io.ReadAll(res.Body)
			require.NoError(t, err)
			require.NotContains(t, string(data), "mj-upstream-test")
			require.NotContains(t, string(data), "provider-task")
			return res.StatusCode, string(data)
		}
		submit := func(body string) string {
			code, data := call("POST", "submit/imagine", body, token.Key)
			require.Equal(t, 200, code, data)
			var out dto.MidjourneyResponse
			require.NoError(t, common.UnmarshalJsonStr(data, &out))
			require.Equal(t, 1, out.Code, data)
			require.NotEmpty(t, out.Result)
			return out.Result
		}
		first := submit(`{"prompt":"cat","notifyHook":"https://client.example.org"}`)
		second := submit(`{"prompt":"fail"}`)
		var success, failure model.Midjourney
		require.Eventually(t, func() bool {
			return db.Where("mj_id=?", first).Take(&success).Error == nil && db.Where("mj_id=?", second).Take(&failure).Error == nil &&
				success.Status == "SUCCESS" && failure.Posting == model.MJRefunded && !failure.PendingRefundLog
		}, 50*time.Second, 500*time.Millisecond)
		require.Positive(t, success.Quota)
		require.NoError(t, db.First(&user, user.Id).Error)
		require.NoError(t, db.First(&token, token.Id).Error)
		require.Equal(t, funds-success.Quota, user.Quota)
		require.Equal(t, user.Quota, token.RemainQuota)
		require.Equal(t, success.Quota, user.UsedQuota)
		require.EqualValues(t, 2, submitted.Load())
		code, data := call("GET", "task/"+first+"/fetch", "", token.Key)
		require.Equal(t, 200, code, data)
		require.Contains(t, data, "access=")
		require.NotContains(t, data, "images.example.org")
		code, _ = call("GET", "task/"+first+"/fetch", "", other.Key)
		require.GreaterOrEqual(t, code, 400)
		code, data = call("GET", "task/"+first+"/image-seed", "", token.Key)
		require.Equal(t, 200, code, data)
		require.Contains(t, data, "1234")
		code, _ = call("GET", "image/"+first, "", token.Key)
		require.Equal(t, 404, code)
	}
}

// Run the same service and browser checks after a previous release created
// the schemas. Seed inert markers rather than executing any old code.
func seedPreviousRelease(t *testing.T, services map[string]*process, stores map[string]string, platform *gorm.DB, version int64) {
	t.Helper()
	expires := time.Now().Add(time.Hour).Unix()
	require.NoError(t, platform.Create(&publication.PolicyRelease{Version: version, ExpiresAt: expires, RequestID: "older-release"}).Error)
	for name, p := range services {
		p.env = append(p.env, "TASK_PLUGIN_ENABLED=true", "PLUGIN_CONCURRENCY=4")
		if name == domain.Platform {
			require.NoError(t, platform.Exec("INSERT INTO task_plugins (key,api_version,version,source,source_hash,enabled,active,created_at) VALUES (?,1,?,?,?,true,true,1)", "old", "1.0.0", "old-script-marker", "invalid").Error)
			require.NoError(t, platform.Create(&model.Option{Key: "TaskPluginEnabled", Value: "true"}).Error)
			require.NoError(t, platform.Create(&model.Channel{Id: 66, Type: 61, Status: common.ChannelStatusEnabled, Models: "old", Group: "VIP0", Name: "obsolete", Setting: new(`{"task_plugin_key":"old"}`)}).Error)
			continue
		}
		raw, err := common.Marshal(map[string]any{"target": name, "version": version, "expires_at": expires, "plugins": map[string]any{"overrides": []any{map[string]string{"source": "old-script-marker", "key": "old"}}}})
		require.NoError(t, err)
		sum := sha256.Sum256(raw)
		checksum := hex.EncodeToString(sum[:])
		body, err := common.Marshal(map[string]any{"checksum": checksum, "payload": common.RawMessage(raw)})
		require.NoError(t, err)
		require.NoError(t, platform.Create(&publication.PolicyDelivery{Version: version, Target: name, Checksum: checksum, Body: body}).Error)
		if name == domain.Relay {
			require.NoError(t, os.WriteFile(filepath.Join(p.dir, "policy.json"), body, 0600))
			continue
		}
		db, err := gorm.Open(postgres.Open(stores[name]))
		require.NoError(t, err)
		pool, err := db.DB()
		require.NoError(t, err)
		t.Cleanup(func() { _ = pool.Close() })
		require.NoError(t, db.Create(&publication.InstalledPolicy{ID: 1, Body: body}).Error)
		require.NoError(t, db.Exec("INSERT INTO task_dispatches (attempt_id, task_id, state, reserved) VALUES ('unknown','legacy-task','pending',200)").Error)
		t.Cleanup(func() {
			var n int64
			require.NoError(t, db.Table("task_dispatches").Where("attempt_id = 'unknown' AND state='pending' AND reserved=200").Count(&n).Error)
			require.EqualValues(t, 1, n)
		})
	}
}

// The platform has already authorized this command. Exercise the full TLS
// boundary, local custody, a configuration restart and actual user calls.
func configureRelay(t *testing.T, db *gorm.DB, legacy bool) {
	var channel model.Channel
	require.NoError(t, db.First(&channel, 77).Error)
	draft := publication.RelayDraft(channel)
	send := func(cmd map[string]any, channel bool, out any) bool {
		body := map[string]any{"command": cmd}
		if channel {
			body["draft"] = draft
		}
		raw, err := common.Marshal(body)
		require.NoError(t, err)
		resp, err := mesh.Do(t.Context(), domain.Relay, "/configuration/service", raw)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return false
		}
		data, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.NotContains(t, string(data), "mj-upstream-test")
		return common.Unmarshal(data, out) == nil
	}
	var state publication.CredentialState
	inspect := map[string]any{"service": "relay", "channel_id": 77, "action": "inspect"}
	require.Eventually(t, func() bool { return send(inspect, true, &state) }, 20*time.Second, 150*time.Millisecond)
	if legacy {
		require.Equal(t, "environment", state.Source)
	} else {
		require.Equal(t, "missing", state.Source)
	}
	require.True(t, send(map[string]any{"service": "relay", "channel_id": 77, "revision": state.Revision, "action": "replace", "credential": map[string]any{"allow_http": true, "keys": []string{"mj-upstream-test"}}}, true, &state))
	require.Equal(t, "managed", state.Source)
	var settings serviceconfig.Status
	read := map[string]any{"service": "relay", "action": "inspect"}
	require.True(t, send(read, false, &settings))
	require.True(t, send(map[string]any{"service": "relay", "action": "save", "revision": settings.Revision, "changes": map[string]string{"RELAY_TIMEOUT": "47"}}, false, &settings))
	require.Equal(t, "saved", settings.Phase)
	require.True(t, send(map[string]any{"service": "relay", "action": "restart", "revision": settings.Revision}, false, &settings))
	require.Eventually(t, func() bool {
		if !send(read, false, &settings) || settings.Phase != "active" {
			return false
		}
		for _, field := range settings.Fields {
			if field.Name == "RELAY_TIMEOUT" {
				return field.Managed && field.Value == "47"
			}
		}
		return false
	}, 25*time.Second, 200*time.Millisecond)
	require.True(t, send(inspect, true, &state))
	require.Equal(t, 1, state.Count)
}
