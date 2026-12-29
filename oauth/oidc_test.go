package oauth

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOIDCProvider_GetName(t *testing.T) {
	settings := system_setting.GetOIDCSettings()
	originalDisplayName := settings.DisplayName
	defer func() { settings.DisplayName = originalDisplayName }()

	p := &OIDCProvider{}

	settings.DisplayName = ""
	assert.Equal(t, "OIDC", p.GetName())

	settings.DisplayName = "  Acme SSO  "
	assert.Equal(t, "Acme SSO", p.GetName())
}

func TestRetailOAuthRedirectURIUsesPublicSite(t *testing.T) {
	previousAddress, previousKey := system_setting.ServerAddress, common.RetailSiteKey()
	t.Cleanup(func() {
		system_setting.ServerAddress = previousAddress
		common.SetRetailSitePath(previousKey)
	})
	system_setting.ServerAddress = "https://gateway.example/app/"
	redirect, err := retailOAuthRedirectURI("linuxdo")
	require.NoError(t, err)
	assert.Equal(t, "https://gateway.example/app/retail/oauth/linuxdo", redirect)
	common.SetRetailSitePath("个人")
	redirect, err = retailOAuthRedirectURI("custom")
	require.NoError(t, err)
	assert.Equal(t, "https://gateway.example/app/%E4%B8%AA%E4%BA%BA/oauth/custom", redirect)
	for _, invalid := range []string{"//example.com", "https://user@example.com", "https://example.com/#fragment"} {
		system_setting.ServerAddress = invalid
		_, err = retailOAuthRedirectURI("oidc")
		assert.Error(t, err)
	}
}

func TestRetailOAuthExchangeIgnoresRequestHost(t *testing.T) {
	previousAddress := system_setting.ServerAddress
	system_setting.ServerAddress = "https://public.example/"
	t.Cleanup(func() { system_setting.ServerAddress = previousAddress })
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "https://public.example/retail/oauth/linuxdo", r.PostFormValue("redirect_uri"))
		_, _ = w.Write([]byte(`{"access_token":"test-token"}`))
	}))
	t.Cleanup(upstream.Close)
	t.Setenv("LINUX_DO_TOKEN_ENDPOINT", upstream.URL)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodGet, "https://untrusted.example/retail/api/oauth/linuxdo", nil)
	token, err := (&LinuxDOProvider{}).ExchangeToken(t.Context(), "test-code", ctx)
	require.NoError(t, err)
	require.NotNil(t, token)
	assert.Equal(t, "test-token", token.AccessToken)
}
