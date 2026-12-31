package siteapp_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// Match the customer reverse proxy. A separate hostname exercises browser cookie
// isolation and the genuine customer bundle bootstraps against the retail service.
func demoCustomer(t *testing.T, p *process) string {
	t.Helper()
	dist, err := filepath.Abs("../../web/customer-dist")
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(dist, "index.html"))
	upstream, err := url.Parse("http://" + p.public)
	require.NoError(t, err)
	mux := http.NewServeMux()
	mux.Handle("/retail/api/", httputil.NewSingleHostReverseProxy(upstream))
	mux.HandleFunc("/retail/", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filepath.Join(dist, "index.html"))
	})
	mux.Handle("/", http.FileServer(http.Dir(dist)))
	entry := httptest.NewTLSServer(mux)
	t.Cleanup(entry.Close)
	origin := strings.Replace(entry.URL, "127.0.0.1", "localhost", 1)
	for i, value := range p.env {
		if strings.HasPrefix(value, "SESSION_COOKIE_TRUSTED_URL=") {
			p.env[i] = "SESSION_COOKIE_TRUSTED_URL=" + origin
		}
	}
	return origin
}

func demoBrowser(t *testing.T, p, customer *process, db *gorm.DB, stores map[string]string) func(string) {
	t.Helper()
	personal := demoCustomer(t, customer)
	upstream, err := url.Parse("http://" + p.public)
	require.NoError(t, err)
	entry := httptest.NewTLSServer(httputil.NewSingleHostReverseProxy(upstream))
	t.Cleanup(entry.Close)
	previousDB, previousSecret, redis := model.DB, common.SessionSecret, common.RedisEnabled
	model.DB, common.RedisEnabled = db, false
	defer func() { model.DB, common.SessionSecret, common.RedisEnabled = previousDB, previousSecret, redis }()
	for i, value := range p.env {
		if strings.HasPrefix(value, "SESSION_COOKIE_TRUSTED_URL=") {
			p.env[i] = "SESSION_COOKIE_TRUSTED_URL=" + entry.URL
		}
		if secret, ok := strings.CutPrefix(value, "SESSION_SECRET="); ok {
			common.SessionSecret = secret
		}
	}
	site, err := model.SiteByPath(db, "platform")
	require.NoError(t, err)
	admin := model.User{Username: "test-admin", Role: common.RoleRootUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	require.NoError(t, db.Omit("AffCode", "VIPLevel").Create(&admin).Error)
	require.NoError(t, db.Create(&model.TwoFA{UserId: admin.Id, IsEnabled: true}).Error)
	session, err := service.CreateSiteLoginSession(site.Binding(), admin.Id, admin.AuthVersion, "test", "127.0.0.1", "test")
	require.NoError(t, err)
	open := func(name string) *gorm.DB {
		db, err := gorm.Open(postgres.Open(stores[name]))
		require.NoError(t, err)
		pool, err := db.DB()
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, pool.Close()) })
		return db
	}
	retail := open(domain.Retail)
	password := "Aa1" + uuid.NewString()
	hash, err := common.Password2Hash(password)
	require.NoError(t, err)
	for username, settings := range map[string]string{
		"test-retail":  `{"permission_groups":["VIP0"]}`,
		"test-limited": `{"permission_groups":[]}`,
	} {
		customer := model.User{Username: username, Setting: settings, Password: hash, Status: common.UserStatusEnabled, AuthVersion: 1}
		require.NoError(t, retail.Omit("Role", "AffCode").Create(&customer).Error)
	}
	return func(initial string) {
		enterprise := open(domain.Enterprise)
		var member model.OrganizationMember
		require.NoError(t, enterprise.First(&member).Error)
		now := time.Now().Unix()
		contract := model.OrganizationContract{OrganizationID: member.OrganizationID, Version: 1, Mode: "floating", Status: "published", EffectiveAt: now - 60, ExpiresAt: now + 3600}
		require.NoError(t, enterprise.Create(&contract).Error)
		var group model.ModelGroup
		require.NoError(t, enterprise.Where("code = ?", "VIP0").First(&group).Error)
		require.NoError(t, enterprise.Create(&model.ContractGroup{ContractID: contract.ID, ModelGroupID: group.ID, Enabled: true}).Error)
		require.NoError(t, enterprise.Create(&model.OrganizationMemberGroup{OrganizationID: member.OrganizationID, MemberID: member.ID, ModelGroupID: group.ID}).Error)
		script, err := filepath.Abs("../../scripts/demo-browser.mjs")
		require.NoError(t, err)
		input, err := common.Marshal(map[string]string{"origin": entry.URL, "personal": personal, "refresh": session.RefreshToken, "retail": password, "initial": initial, "enterprise": "Bb2" + uuid.NewString()})
		require.NoError(t, err)
		cmd := exec.CommandContext(t.Context(), "node", script)
		cmd.Stdin = bytes.NewReader(input)
		cmd.Env = append(os.Environ(), "NODE_NO_WARNINGS=1")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		t.Log(string(out))
		for _, db := range []*gorm.DB{retail, enterprise} {
			var keys []model.Token
			require.NoError(t, db.Unscoped().Select("name", "group", "remain_quota", "unlimited_quota").Where("name LIKE ?", "[Demo] %").Find(&keys).Error)
			require.Len(t, keys, 1)
			require.Equal(t, "auto", keys[0].Group)
			require.Zero(t, keys[0].RemainQuota)
			require.False(t, keys[0].UnlimitedQuota)
			var count int64
			require.NoError(t, db.Model(&model.Token{}).Where("name LIKE ?", "[Demo] %").Count(&count).Error)
			require.Zero(t, count)
		}
	}
}
