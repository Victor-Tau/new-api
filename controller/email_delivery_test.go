package controller

import (
	"encoding/base64"
	"errors"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/internal/testdb"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/system_setting"
	webassets "github.com/QuantumNous/new-api/web"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type emailHTTPTransport func(*http.Request) (*http.Response, error)

func (transport emailHTTPTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func configureEmailDelivery(t *testing.T, options map[string]string) {
	t.Helper()
	common.OptionMapRWMutex.Lock()
	original := common.OptionMap
	common.OptionMap = options
	common.OptionMapRWMutex.Unlock()
	originalTransport := http.DefaultTransport
	originalFrom, originalAccount, originalServer := common.SMTPFrom, common.SMTPAccount, common.SMTPServer
	common.SMTPFrom, common.SMTPAccount, common.SMTPServer = "", "", ""
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = original
		common.OptionMapRWMutex.Unlock()
		http.DefaultTransport = originalTransport
		common.SMTPFrom, common.SMTPAccount, common.SMTPServer = originalFrom, originalAccount, originalServer
	})
}

func TestResendDeliversThroughSelectedProvider(t *testing.T) {
	configureEmailDelivery(t, map[string]string{"EmailProvider": "resend", "ResendApiKey": "test-key", "ResendFrom": "New API <sender@example.com>"})
	calls := 0
	http.DefaultTransport = emailHTTPTransport(func(request *http.Request) (*http.Response, error) {
		calls++
		assert.Equal(t, "https://api.resend.com/emails", request.URL.String())
		assert.Equal(t, http.MethodPost, request.Method)
		assert.Equal(t, "Bearer test-key", request.Header.Get("Authorization"))
		assert.Equal(t, "application/json", request.Header.Get("Content-Type"))
		_, hasDeadline := request.Context().Deadline()
		assert.True(t, hasDeadline, "email delivery must have a bounded wait")
		var body struct {
			From    string   `json:"from"`
			To      []string `json:"to"`
			Subject string   `json:"subject"`
			HTML    string   `json:"html"`
		}
		require.NoError(t, common.DecodeJson(request.Body, &body))
		assert.Equal(t, `"New API" <sender@example.com>`, body.From)
		assert.Equal(t, []string{"one@example.com", "two@example.com"}, body.To)
		assert.Equal(t, "验证码", body.Subject)
		assert.Equal(t, "<p>123456</p>", body.HTML)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"email-test-id"}`)), Header: make(http.Header)}, nil
	})
	require.NoError(t, common.SendEmail("验证码", "one@example.com; two@example.com", "<p>123456</p>"))
	assert.Equal(t, 1, calls, "no SMTP configuration is needed and no duplicate request is made")
}

func TestResendFailuresDoNotRetryFallbackOrExposeSensitiveContent(t *testing.T) {
	for _, status := range []int{302, 400, 401, 403, 429, 500} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			configureEmailDelivery(t, map[string]string{"EmailProvider": "resend", "ResendApiKey": "test-key", "ResendFrom": "sender@example.com"})
			calls := 0
			http.DefaultTransport = emailHTTPTransport(func(request *http.Request) (*http.Response, error) {
				calls++
				return &http.Response{StatusCode: status, Header: http.Header{"Location": []string{"https://untrusted.example/emails"}}, Body: io.NopCloser(strings.NewReader(`{"message":"test-key 123456 reset-token"}`))}, nil
			})
			err := common.SendEmail("verification", "one@example.com", "123456 reset-token")
			require.EqualError(t, err, "Resend email delivery failed (HTTP "+strconv.Itoa(status)+")")
			assert.Equal(t, 1, calls, "do not retry or follow redirects")
		})
	}
}

func TestResendRejectsIncompleteOrInvalidConfigurationBeforeSending(t *testing.T) {
	tests := []struct{ name, key, from, receiver string }{
		{"missing key", "", "sender@example.com", "one@example.com"},
		{"header injection", "key\r\nInjected: value", "sender@example.com", "one@example.com"},
		{"missing sender", "test-key", "", "one@example.com"},
		{"invalid sender", "test-key", "bad-address", "one@example.com"},
		{"invalid recipient", "test-key", "sender@example.com", "bad-address"},
		{"empty recipient", "test-key", "sender@example.com", ""},
		{"too many recipients", "test-key", "sender@example.com", strings.Repeat("one@example.com;", 50) + "two@example.com"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			configureEmailDelivery(t, map[string]string{"EmailProvider": "resend", "ResendApiKey": test.key, "ResendFrom": test.from})
			http.DefaultTransport = emailHTTPTransport(func(*http.Request) (*http.Response, error) {
				t.Fatal("invalid settings must not make a request")
				return nil, errors.New("unexpected request")
			})
			err := common.SendEmail("verification", test.receiver, "123456")
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "123456")
			assert.NotContains(t, err.Error(), "test-key")
		})
	}
}

func TestResendRejectsMalformedSuccessAndSanitizesTransportErrors(t *testing.T) {
	for _, body := range []string{`{}`, `not json`, `{"id":false}`, `{"id":""}`} {
		t.Run(body, func(t *testing.T) {
			configureEmailDelivery(t, map[string]string{"EmailProvider": "resend", "ResendApiKey": "test-key", "ResendFrom": "sender@example.com"})
			http.DefaultTransport = emailHTTPTransport(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
			})
			require.EqualError(t, common.SendEmail("verification", "one@example.com", "123456"), "Invalid Resend delivery response")
		})
	}
	configureEmailDelivery(t, map[string]string{"EmailProvider": "resend", "ResendApiKey": "test-key", "ResendFrom": "sender@example.com"})
	http.DefaultTransport = emailHTTPTransport(func(*http.Request) (*http.Response, error) { return nil, errors.New("test-key 123456 reset-token") })
	require.EqualError(t, common.SendEmail("verification", "one@example.com", "123456"), "Resend request failed")
}

func TestSMTPAndLegacyConfigurationNeverUseResend(t *testing.T) {
	for _, provider := range []string{"", "smtp", "invalid"} {
		t.Run("provider="+provider, func(t *testing.T) {
			configureEmailDelivery(t, map[string]string{"EmailProvider": provider, "ResendApiKey": "test-key", "ResendFrom": "sender@example.com"})
			http.DefaultTransport = emailHTTPTransport(func(*http.Request) (*http.Response, error) {
				t.Fatal("SMTP and unknown providers must not invoke Resend")
				return nil, errors.New("unexpected request")
			})
			require.Error(t, common.SendEmail("verification", "one@example.com", "123456"))
		})
	}
}

func TestEmailOptionsNeverReturnResendCredentials(t *testing.T) {
	configureEmailDelivery(t, map[string]string{"EmailProvider": "resend", "ResendApiKey": "private-email-credential", "ResendFrom": "sender@example.com"})
	response := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(response)
	context.Request = httptest.NewRequest(http.MethodGet, "/api/option/", nil)
	GetOptions(context)
	require.Equal(t, http.StatusOK, response.Code)
	assert.NotContains(t, response.Body.String(), "private-email-credential")
	assert.NotContains(t, response.Body.String(), "ResendApiKey")
	assert.Contains(t, response.Body.String(), "ResendFrom")
	assert.Contains(t, response.Body.String(), `"key":"ResendKeyConfigured","value":"true"`)
}

func TestEmailProviderOptionRejectsInvalidValues(t *testing.T) {
	for _, provider := range []string{"", "both", "SMTP", "smtp,resend"} {
		t.Run(provider, func(t *testing.T) {
			configureEmailDelivery(t, map[string]string{"EmailProvider": "smtp"})
			body, err := common.Marshal(OptionUpdateRequest{Key: "EmailProvider", Value: provider})
			require.NoError(t, err)
			response := httptest.NewRecorder()
			context, _ := gin.CreateTestContext(response)
			context.Request = httptest.NewRequest(http.MethodPut, "/api/option/", strings.NewReader(string(body)))
			UpdateOption(context)
			assert.Contains(t, response.Body.String(), `"success":false`)
			assert.Contains(t, response.Body.String(), `"message_key":"Email sending method must be SMTP or Resend"`)
			assert.Equal(t, "smtp", common.OptionMap["EmailProvider"])
		})
	}
}

func TestEmailProviderCannotActivateIncompleteResend(t *testing.T) {
	for name, settings := range map[string]map[string]string{
		"missing key":    {"ResendFrom": "sender@example.com"},
		"missing sender": {"ResendApiKey": "test-key"},
		"invalid sender": {"ResendApiKey": "test-key", "ResendFrom": "invalid"},
		"invalid key":    {"ResendApiKey": "key\r\nInjected: value", "ResendFrom": "sender@example.com"},
	} {
		t.Run(name, func(t *testing.T) {
			settings["EmailProvider"] = "smtp"
			configureEmailDelivery(t, settings)
			response := httptest.NewRecorder()
			context, _ := gin.CreateTestContext(response)
			context.Request = httptest.NewRequest(http.MethodPut, "/api/option/", strings.NewReader(`{"key":"EmailProvider","value":"resend"}`))
			require.NotPanics(t, func() { UpdateOption(context) }, "invalid activation must fail before accessing storage")
			assert.Contains(t, response.Body.String(), `"success":false`)
			assert.Contains(t, response.Body.String(), `"message_key":"Resend `)
			assert.Equal(t, "smtp", common.OptionMap["EmailProvider"])
			assert.NotContains(t, response.Body.String(), "test-key")
		})
	}
}

func TestResendSettingsChangesKeepActiveDeliveryWorking(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	previousDB, previousRedis := model.DB, common.RedisEnabled
	model.DB, common.RedisEnabled = db, false
	t.Cleanup(func() { model.DB, common.RedisEnabled = previousDB, previousRedis })

	tests := []struct {
		name, provider, key, value string
		saved                      bool
	}{
		{"active sender the parser rejects", "resend", "ResendFrom", "notify..team@example.com", false},
		{"active key cleared", "resend", "ResendApiKey", " ", false},
		{"active sender renamed", "resend", "ResendFrom", `"New API" <notify@example.com>`, true},
		{"inactive sender saved before its key", "smtp", "ResendFrom", "notify@example.com", true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			settings := map[string]string{"EmailProvider": test.provider, "ResendApiKey": "test-key", "ResendFrom": "sender@example.com"}
			if test.provider == "smtp" {
				settings["ResendApiKey"] = ""
			}
			configureEmailDelivery(t, settings)
			before := settings[test.key]
			body, err := common.Marshal(OptionUpdateRequest{Key: test.key, Value: test.value})
			require.NoError(t, err)
			response := httptest.NewRecorder()
			context, _ := gin.CreateTestContext(response)
			context.Request = httptest.NewRequest(http.MethodPut, "/api/option/", strings.NewReader(string(body)))
			UpdateOption(context)
			if test.saved {
				assert.Contains(t, response.Body.String(), `"success":true`)
				assert.Equal(t, test.value, common.OptionMap[test.key])
				return
			}
			assert.Contains(t, response.Body.String(), `"message_key":"Resend `)
			assert.Equal(t, before, common.OptionMap[test.key])
		})
	}
}

func TestEmailKeyStatusIsDerivedAndReadOnly(t *testing.T) {
	configureEmailDelivery(t, map[string]string{"EmailProvider": "smtp", "ResendKeyConfigured": "true"})
	response := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(response)
	context.Request = httptest.NewRequest(http.MethodGet, "/api/option/", nil)
	GetOptions(context)
	assert.Contains(t, response.Body.String(), `"key":"ResendKeyConfigured","value":"false"`)
	assert.NotContains(t, response.Body.String(), `"value":"true"`)

	response = httptest.NewRecorder()
	context, _ = gin.CreateTestContext(response)
	context.Request = httptest.NewRequest(http.MethodPut, "/api/option/", strings.NewReader(`{"key":"ResendKeyConfigured","value":true}`))
	UpdateOption(context)
	assert.Contains(t, response.Body.String(), `"success":false`)
	assert.Contains(t, response.Body.String(), "read-only")
}

func TestRegistrationEmailDomainWhitelist(t *testing.T) {
	setupManageUserTestDB(t)
	configureEmailDelivery(t, map[string]string{
		"EmailProvider": "resend", "ResendApiKey": "test-key", "ResendFrom": "sender@example.com",
	})
	previousWhitelist := common.EmailDomainWhitelist
	previousDomainRestriction, previousAliasRestriction := common.EmailDomainRestrictionEnabled, common.EmailAliasRestrictionEnabled
	previousVerification, previousRegister, previousPasswordRegister := common.EmailVerificationEnabled, common.RegisterEnabled, common.PasswordRegisterEnabled
	t.Cleanup(func() {
		common.EmailDomainWhitelist = previousWhitelist
		common.EmailDomainRestrictionEnabled, common.EmailAliasRestrictionEnabled = previousDomainRestriction, previousAliasRestriction
		common.EmailVerificationEnabled, common.RegisterEnabled, common.PasswordRegisterEnabled = previousVerification, previousRegister, previousPasswordRegister
	})
	common.EmailVerificationEnabled, common.RegisterEnabled, common.PasswordRegisterEnabled = true, true, true
	var sent int
	http.DefaultTransport = emailHTTPTransport(func(*http.Request) (*http.Response, error) {
		sent++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"test"}`)), Header: make(http.Header)}, nil
	})
	router := gin.New()
	router.GET("/api/verification", SendEmailVerification)
	router.POST("/api/user/register", Register)

	for _, tc := range []struct {
		name, rule, email                  string
		allow, blockAlias, disableRestrict bool
	}{
		{name: "plain rule matches its own domain", rule: "edu.cn", email: "user@edu.cn", allow: true},
		{name: "plain rule keeps exact matching", rule: "edu.cn", email: "user@thu.edu.cn"},
		{name: "wildcard matches a subdomain", rule: "@*.edu.cn", email: "USER@THU.EDU.CN", allow: true},
		{name: "wildcard matches nested subdomains and ignores rule casing and spaces", rule: " *.Edu.Cn ", email: "user@mail.thu.edu.cn", allow: true},
		{name: "wildcard excludes the root domain", rule: "@*.edu.cn", email: "user@edu.cn"},
		{name: "wildcard requires a dot boundary", rule: "@*.edu.cn", email: "user@notedu.cn"},
		{name: "wildcard rejects suffix extension", rule: "@*.edu.cn", email: "user@thu.edu.cn.example"},
		{name: "bare star cannot allow arbitrary domains", rule: "@*", email: "user@example.com"},
		{name: "alias restrictions still apply", rule: "@*.edu.cn", email: "user+alias@thu.edu.cn", blockAlias: true},
		{name: "disabled restriction ignores the rules", rule: "@*.edu.cn", email: "user@example.com", allow: true, disableRestrict: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			common.EmailDomainWhitelist = []string{"example.org", tc.rule}
			common.EmailDomainRestrictionEnabled = !tc.disableRestrict
			common.EmailAliasRestrictionEnabled = tc.blockAlias
			defer common.DeleteKey(model.NormalizeEmail(tc.email), common.EmailVerificationPurpose)
			before := sent
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/verification?email="+url.QueryEscape(tc.email), nil))
			require.NoError(t, WaitForAccountEmails(t.Context()))
			require.Equal(t, http.StatusOK, response.Code)
			if tc.allow {
				assert.Contains(t, response.Body.String(), `"success":true`)
				assert.Equal(t, before+1, sent)
				return
			}
			assert.Contains(t, response.Body.String(), `"code":"EMAIL_ADDRESS_REJECTED"`)
			assert.Equal(t, before, sent)
		})
	}

	const email, code = "student@thu.edu.cn", "012345"
	common.RegisterVerificationCodeWithKey(email, code, common.EmailVerificationPurpose)
	t.Cleanup(func() { common.DeleteKey(email, common.EmailVerificationPurpose) })
	register := func(code string) string {
		body, err := common.Marshal(model.User{
			Username: "new-student", Email: email, Password: "test-password-1", VerificationCode: code,
		})
		require.NoError(t, err)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/user/register", strings.NewReader(string(body))))
		require.Equal(t, http.StatusOK, response.Code)
		return response.Body.String()
	}
	common.EmailDomainRestrictionEnabled = true
	common.EmailDomainWhitelist = []string{"edu.cn"}
	assert.Contains(t, register(code), `"code":"EMAIL_ADDRESS_REJECTED"`, "registration must enforce the current policy")
	common.EmailDomainWhitelist = []string{"@*.edu.cn"}
	assert.Contains(t, register("wrong"), "Verification code is incorrect or has expired")
	assert.Contains(t, register(code), `"success":true`)
	assert.False(t, common.VerifyCodeWithKey(email, code, common.EmailVerificationPurpose))
}

func TestAuthEmailTemplatesThroughDelivery(t *testing.T) {
	db := setupManageUserTestDB(t)
	configureEmailDelivery(t, map[string]string{
		"EmailProvider": "resend", "ResendApiKey": "test-key", "ResendFrom": "sender@example.com",
	})
	previousAddress, previousName, previousMinutes := system_setting.ServerAddress, common.SystemName, common.VerificationValidMinutes
	system_setting.ServerAddress, common.SystemName, common.VerificationValidMinutes = "https://dashboard.example.com/", "Site & <Brand>", 7
	previousVerification, previousRegister, previousPasswordRegister := common.EmailVerificationEnabled, common.RegisterEnabled, common.PasswordRegisterEnabled
	common.EmailVerificationEnabled, common.RegisterEnabled, common.PasswordRegisterEnabled = true, true, true
	t.Cleanup(func() {
		system_setting.ServerAddress, common.SystemName, common.VerificationValidMinutes = previousAddress, previousName, previousMinutes
		common.EmailVerificationEnabled, common.RegisterEnabled, common.PasswordRegisterEnabled = previousVerification, previousRegister, previousPasswordRegister
	})

	type sentEmail struct {
		To          []string `json:"to"`
		Subject     string   `json:"subject"`
		HTML        string   `json:"html"`
		Attachments []struct {
			Filename    string `json:"filename"`
			ContentID   string `json:"content_id"`
			ContentType string `json:"content_type"`
			Content     string `json:"content"`
		} `json:"attachments"`
	}
	checkIllustration := func(message sentEmail, filename string) {
		t.Helper()
		require.Len(t, message.Attachments, 1)
		image := message.Attachments[0]
		assert.Equal(t, filename, image.Filename)
		assert.Equal(t, "image/png", image.ContentType)
		require.NotEmpty(t, image.ContentID)
		assert.Contains(t, message.HTML, `src="cid:`+image.ContentID+`"`)
		assert.NotContains(t, message.HTML, "/email-assets/")
		decoded, err := base64.StdEncoding.DecodeString(image.Content)
		require.NoError(t, err)
		asset, err := webassets.EmailIllustration(filename)
		require.NoError(t, err)
		assert.Equal(t, asset, decoded)
	}
	var sent []sentEmail
	rejectDelivery := false
	http.DefaultTransport = emailHTTPTransport(func(request *http.Request) (*http.Response, error) {
		var message sentEmail
		require.NoError(t, common.DecodeJson(request.Body, &message))
		if rejectDelivery {
			return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		}
		sent = append(sent, message)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"test"}`))}, nil
	})
	router := gin.New()
	router.GET("/api/verification", SendEmailVerification)
	router.POST("/api/user/register", Register)
	router.GET("/api/reset_password", SendPasswordResetEmail)
	router.POST("/api/user/reset", ResetPassword)
	requestEmail := func(path, email string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, "https://untrusted.example"+path+"?email="+url.QueryEscape(email), nil)
		request.Header.Set("Accept-Language", "zh-CN")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		require.NoError(t, WaitForAccountEmails(t.Context()))
		assert.Equal(t, http.StatusOK, response.Code)
		assert.Contains(t, response.Body.String(), `"success":true`)
		return response
	}

	const registrationEmail = "register@example.com"
	t.Cleanup(func() { common.DeleteKey(registrationEmail, common.EmailVerificationPurpose) })
	requestEmail("/api/verification", registrationEmail)
	require.Len(t, sent, 1)
	assert.Equal(t, []string{registrationEmail}, sent[0].To)
	assert.Equal(t, "验证你的邮箱 · Site & <Brand>", sent[0].Subject)
	assert.Contains(t, sent[0].HTML, `<html lang="zh-CN">`)
	assert.Contains(t, sent[0].HTML, "欢迎加入 Site &amp; &lt;Brand&gt;")
	assert.Contains(t, sent[0].HTML, "7 分钟内有效")
	checkIllustration(sent[0], "email-register.png")
	assert.NotContains(t, sent[0].HTML, "<svg")
	cells := regexp.MustCompile(`>([A-Z0-9])</td>`).FindAllStringSubmatch(sent[0].HTML, -1)
	require.Len(t, cells, 6)
	var code strings.Builder
	for _, cell := range cells {
		code.WriteString(cell[1])
	}
	issuedCode := code.String()
	assert.Regexp(t, `[A-Z]`, issuedCode)
	assert.Regexp(t, `[0-9]`, issuedCode)
	assert.Contains(t, sent[0].HTML, "你的注册验证码是 "+issuedCode)
	assert.False(t, common.VerifyCodeWithKey(registrationEmail, issuedCode, common.PasswordResetPurpose))
	rejectDelivery = true
	failedResend := httptest.NewRecorder()
	router.ServeHTTP(failedResend, httptest.NewRequest(http.MethodGet, "/api/verification?email="+url.QueryEscape(registrationEmail), nil))
	require.NoError(t, WaitForAccountEmails(t.Context()))
	assert.JSONEq(t, `{"success":true,"message":""}`, failedResend.Body.String())
	assert.False(t, common.VerifyCodeWithKey(registrationEmail, issuedCode, common.EmailVerificationPurpose))
	common.RegisterVerificationCodeWithKey(registrationEmail, issuedCode, common.EmailVerificationPurpose)
	rejectDelivery = false

	register := func(code string) string {
		body, err := common.Marshal(model.User{
			Username: "mail-test-account", Email: registrationEmail, Password: "test-password-1", VerificationCode: code,
		})
		require.NoError(t, err)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/user/register", strings.NewReader(string(body))))
		require.Equal(t, http.StatusOK, response.Code)
		return response.Body.String()
	}
	pastedCode := strings.ToLower(issuedCode[:3]+" ·\u00a0"+issuedCode[3:]) + "\n"
	wrongCode := "A" + issuedCode[1:]
	if wrongCode == issuedCode {
		wrongCode = "B" + issuedCode[1:]
	}
	assert.Contains(t, register(wrongCode), "Verification code is incorrect or has expired")
	assert.Contains(t, register(pastedCode+"!"), "Verification code is incorrect or has expired")
	common.VerificationValidMinutes = 0
	assert.Contains(t, register(pastedCode), "Verification code is incorrect or has expired")
	common.VerificationValidMinutes = 7
	require.Contains(t, register(pastedCode), `"success":true`)
	assert.Contains(t, register(pastedCode), "Verification code is incorrect or has expired")

	const resetEmail = "reset+tag@example.com"
	t.Cleanup(func() { common.DeleteKey(resetEmail, common.PasswordResetPurpose) })
	user := model.User{Username: "reset-user", Email: resetEmail}
	user.SetSetting(dto.UserSetting{Language: "zhTW"})
	require.NoError(t, db.Create(&user).Error)
	known := requestEmail("/api/reset_password", resetEmail)
	unknown := requestEmail("/api/reset_password", "unknown@example.com")
	assert.Equal(t, known.Body.String(), unknown.Body.String())
	require.Len(t, sent, 2)
	assert.Equal(t, []string{resetEmail}, sent[1].To)
	assert.Equal(t, "重置你的密码 · Site & <Brand>", sent[1].Subject)
	assert.Contains(t, sent[1].HTML, `<html lang="zh-CN">`)
	assert.Contains(t, sent[1].HTML, "7 分钟内有效")
	assert.Contains(t, html.UnescapeString(sent[1].HTML), `>reset+tag@example.com</strong>`)
	checkIllustration(sent[1], "email-reset-password.png")
	assert.NotContains(t, sent[1].HTML, "untrusted.example")
	assert.NotContains(t, sent[1].HTML, "<svg")
	href := regexp.MustCompile(`href="([^"]+)"`).FindStringSubmatch(sent[1].HTML)
	require.Len(t, href, 2)
	assert.Equal(t, 2, strings.Count(sent[1].HTML, href[1]), "button and backup URL must match")
	link, err := url.Parse(html.UnescapeString(href[1]))
	require.NoError(t, err)
	assert.Equal(t, "https", link.Scheme)
	assert.Equal(t, "dashboard.example.com", link.Host)
	assert.Equal(t, "/retail/user/reset", link.Path)
	assert.Equal(t, resetEmail, link.Query().Get("email"))
	token := link.Query().Get("token")
	require.NotEmpty(t, token)
	assert.NotContains(t, sent[1].Subject, token)
	body, err := common.Marshal(PasswordResetRequest{Email: resetEmail, Token: token})
	require.NoError(t, err)
	reset := func() string {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/user/reset", strings.NewReader(string(body))))
		return response.Body.String()
	}
	assert.Contains(t, reset(), `"success":true`)
	assert.Contains(t, reset(), `"success":false`, "used reset links must fail")

	system_setting.ServerAddress = "javascript:invalid"
	failed := requestEmail("/api/reset_password", resetEmail)
	assert.Equal(t, unknown.Body.String(), failed.Body.String())
	assert.Len(t, sent, 2, "invalid site URL must prevent sending a reset link")
}

func TestPublicEmailResponsesDoNotWaitForDelivery(t *testing.T) {
	previousAddress := system_setting.ServerAddress
	system_setting.ServerAddress = "https://dashboard.example.com"
	t.Cleanup(func() { system_setting.ServerAddress = previousAddress })
	db := setupManageUserTestDB(t)
	const signup, reset = "new@example.org", "existing@example.org"
	require.NoError(t, db.Create(&model.User{Username: "existing", Email: reset, Status: common.UserStatusEnabled}).Error)
	register, password := common.RegisterEnabled, common.PasswordRegisterEnabled
	verification, login := common.EmailVerificationEnabled, common.PasswordLoginEnabled
	common.RegisterEnabled, common.PasswordRegisterEnabled = true, true
	common.EmailVerificationEnabled, common.PasswordLoginEnabled = true, true
	t.Cleanup(func() {
		common.RegisterEnabled, common.PasswordRegisterEnabled = register, password
		common.EmailVerificationEnabled, common.PasswordLoginEnabled = verification, login
		common.DeleteKey(signup, common.EmailVerificationPurpose)
		common.DeleteKey(reset, common.PasswordResetPurpose)
	})
	configureEmailDelivery(t, map[string]string{"EmailProvider": "resend", "ResendApiKey": "test-key", "ResendFrom": "sender@example.org"})
	engine := gin.New()
	engine.GET("/api/verification", SendEmailVerification)
	engine.GET("/api/reset_password", SendPasswordResetEmail)
	for _, path := range []string{"/api/verification?email=" + signup, "/api/reset_password?email=" + reset} {
		t.Run(path, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				defer close(release)
				var delivering bool
				http.DefaultTransport = emailHTTPTransport(func(req *http.Request) (*http.Response, error) {
					delivering = true
					<-release
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"id":"sent"}`))}, nil
				})
				var result *httptest.ResponseRecorder
				go func() {
					rec := httptest.NewRecorder()
					engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
					result = rec
				}()
				synctest.Wait()
				require.True(t, delivering)
				require.NotNil(t, result, "the handler must return while the provider is still blocked")
				assert.Equal(t, http.StatusOK, result.Code)
				assert.JSONEq(t, `{"success":true,"message":""}`, result.Body.String())
			})
		})
	}
}

func TestRegistrationEmailRequiresSuccessfulLookupAndSingleUseCode(t *testing.T) {
	db := setupManageUserTestDB(t)
	const email = "signup@example.org"
	register, password, verification := common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled
	common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled = true, true, true
	t.Cleanup(func() {
		common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled = register, password, verification
		common.DeleteKey(email, common.EmailVerificationPurpose)
	})
	configureEmailDelivery(t, map[string]string{"EmailProvider": "resend", "ResendApiKey": "test-key", "ResendFrom": "sender@example.org"})
	var code string
	codePattern := regexp.MustCompile(`>([A-Z0-9])</td>`)
	failDelivery := true
	http.DefaultTransport = emailHTTPTransport(func(req *http.Request) (*http.Response, error) {
		var mail struct{ HTML string }
		if err := common.DecodeJson(req.Body, &mail); err != nil {
			return nil, err
		}
		cells := codePattern.FindAllStringSubmatch(mail.HTML, -1)
		if len(cells) != 6 {
			return nil, errors.New("missing verification code")
		}
		var issued strings.Builder
		for _, cell := range cells {
			issued.WriteString(cell[1])
		}
		code = issued.String()
		if failDelivery {
			return nil, errors.New("delivery unavailable")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"id":"test-email"}`))}, nil
	})
	engine := gin.New()
	engine.GET("/api/verification", SendEmailVerification)
	engine.POST("/api/user/register", Register)
	const path = "/api/verification?email=" + email
	const accepted = `{"success":true,"message":""}`

	model.DB = db.Session(&gorm.Session{})
	model.DB.AddError(errors.New("lookup unavailable"))
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	require.NoError(t, WaitForAccountEmails(t.Context()))
	model.DB = db
	assert.JSONEq(t, accepted, rec.Body.String())
	assert.Empty(t, code, "lookup failures must not trigger delivery")

	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	require.NoError(t, WaitForAccountEmails(t.Context()))
	require.NotEmpty(t, code)
	assert.JSONEq(t, accepted, rec.Body.String())
	assert.False(t, common.VerifyCodeWithKey(email, code, common.EmailVerificationPurpose))

	failDelivery = false
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	require.NoError(t, WaitForAccountEmails(t.Context()))
	require.JSONEq(t, accepted, rec.Body.String())
	available := rec
	request := model.User{Username: "signup", Password: "password123", Email: email, VerificationCode: code}
	body, err := common.Marshal(request)
	require.NoError(t, err)
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/user/register", strings.NewReader(string(body))))
	require.Contains(t, rec.Body.String(), "PASSWORD_POLICY_REJECTED")
	assert.NotContains(t, rec.Body.String(), request.Password)
	require.True(t, common.VerifyCodeWithKey(email, code, common.EmailVerificationPurpose))

	request.Password = "Ab123456"
	body, err = common.Marshal(request)
	require.NoError(t, err)
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/user/register", strings.NewReader(string(body))))
	require.Contains(t, rec.Body.String(), `"success":true`)
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/user/register", strings.NewReader(string(body))))
	assert.Contains(t, rec.Body.String(), `"message_key":"Verification code is incorrect or has expired"`)

	// The same request after registration must look identical, without issuing a new code.
	code = ""
	common.RegisterVerificationCodeWithKey(email, "PREV12", common.EmailVerificationPurpose)
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/verification?email=Signup@Example.ORG", nil))
	require.NoError(t, WaitForAccountEmails(t.Context()))
	assert.Equal(t, available.Code, rec.Code)
	assert.Equal(t, available.Header(), rec.Header())
	assert.Equal(t, available.Body.String(), rec.Body.String())
	assert.Empty(t, code)
	assert.True(t, common.VerifyCodeWithKey(email, "PREV12", common.EmailVerificationPurpose))
}

func TestPasswordResetUsesStoredEmailAndSingleUseToken(t *testing.T) {
	require.NoError(t, i18n.Init())
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserSession{}))
	previousDB, previousRedis, previousServerAddress, previousValidMinutes := model.DB, common.RedisEnabled, system_setting.ServerAddress, common.VerificationValidMinutes
	previousLogin := common.PasswordLoginEnabled
	common.PasswordLoginEnabled = true
	model.DB, common.RedisEnabled, system_setting.ServerAddress = db, false, "https://gateway.example"
	t.Cleanup(func() {
		model.DB = previousDB
		common.RedisEnabled = previousRedis
		system_setting.ServerAddress = previousServerAddress
		common.VerificationValidMinutes = previousValidMinutes
		common.PasswordLoginEnabled = previousLogin
		common.DeleteKey("victim+tag@example.com", common.PasswordResetPurpose)
		common.DeleteKey("victim+tag@exámple.com", common.PasswordResetPurpose)
	})

	originalHash, err := common.HashAccountPassword("OriginalPass123!")
	require.NoError(t, err)
	victim := model.User{
		Username:    "victim",
		Password:    originalHash,
		Email:       "Victim+Tag@Example.com",
		AffCode:     "vic1",
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
	}
	require.NoError(t, db.Create(&victim).Error)
	// Also ensure a look-alike email stored alongside does not confuse lookup.
	require.NoError(t, db.Create(&model.User{
		Username: "other",
		Password: originalHash,
		Email:    "victim+tag@exàmple.com",
		AffCode:  "oth1",
		Status:   common.UserStatusEnabled,
	}).Error)

	type deliveredEmail struct {
		To   []string
		HTML string
	}
	var delivered []deliveredEmail
	failDelivery := false
	var replacementCode string
	configureEmailDelivery(t, map[string]string{
		"EmailProvider": "resend",
		"ResendApiKey":  "test-key",
		"ResendFrom":    "sender@example.com",
	})
	http.DefaultTransport = emailHTTPTransport(func(request *http.Request) (*http.Response, error) {
		var body struct {
			To   []string `json:"to"`
			HTML string   `json:"html"`
		}
		if err := common.DecodeJson(request.Body, &body); err != nil {
			return nil, err
		}
		delivered = append(delivered, deliveredEmail{To: body.To, HTML: body.HTML})
		if failDelivery {
			if replacementCode != "" {
				common.RegisterVerificationCodeWithKey(model.NormalizeEmail(victim.Email), replacementCode, common.PasswordResetPurpose)
			}
			return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(strings.NewReader(`{"message":"smtp down"}`)), Header: make(http.Header)}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"id":"email-1"}`)), Header: make(http.Header)}, nil
	})

	resetLinkRe := regexp.MustCompile(`href="(https://gateway\.example/retail/user/reset\?[^"]+)"`)
	resetLink := func(body string) url.Values {
		matches := resetLinkRe.FindStringSubmatch(body)
		require.Len(t, matches, 2)
		link, err := url.Parse(html.UnescapeString(matches[1]))
		require.NoError(t, err)
		return link.Query()
	}

	// 1. Accent look-alike address does not match victim and sends no mail.
	resp := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(resp)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/reset_password?email="+url.QueryEscape("victim+tag@exámple.com"), nil)
	SendPasswordResetEmail(ctx)
	require.NoError(t, WaitForAccountEmails(t.Context()))
	require.Equal(t, http.StatusOK, resp.Code)
	assert.Contains(t, resp.Body.String(), `"success":true`)
	assert.Empty(t, delivered)

	// 2. Preserve the mailbox on file for delivery, but use the normalized key in the URL.
	resp = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(resp)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/reset_password?email="+url.QueryEscape("VICTIM+TAG@EXAMPLE.COM"), nil)
	SendPasswordResetEmail(ctx)
	require.NoError(t, WaitForAccountEmails(t.Context()))
	require.Equal(t, http.StatusOK, resp.Code)
	require.Len(t, delivered, 1)
	assert.Equal(t, []string{victim.Email}, delivered[0].To)
	query := resetLink(delivered[0].HTML)
	assert.Equal(t, "victim+tag@example.com", query.Get("email"))
	token := query.Get("token")
	require.NotEmpty(t, token)

	// Closing password login must also block redemption of a previously issued link.
	common.PasswordLoginEnabled = false
	resp = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(resp)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/reset", strings.NewReader(`{"email":"victim+tag@example.com","token":"`+token+`"}`))
	ResetPassword(ctx)
	require.Contains(t, resp.Body.String(), `"message_key":"Password login has been disabled by administrator"`)
	common.PasswordLoginEnabled = true

	// 3. Redeeming with look-alike email fails even with the real token.
	resp = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(resp)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/reset", strings.NewReader(`{"email":"victim+tag@exámple.com","token":"`+token+`"}`))
	ResetPassword(ctx)
	assert.Contains(t, resp.Body.String(), `"success":false`)

	// 4. Redeeming once with the real email resets the password and rotates auth version.
	resp = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(resp)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/reset", strings.NewReader(`{"email":"Victim+Tag@Example.com","token":"`+token+`"}`))
	ResetPassword(ctx)
	require.Equal(t, http.StatusOK, resp.Code)
	var resetResp struct {
		Success bool   `json:"success"`
		Data    string `json:"data"`
	}
	require.NoError(t, common.Unmarshal(resp.Body.Bytes(), &resetResp))
	require.True(t, resetResp.Success)
	require.NoError(t, common.ValidateNewAccountPassword(resetResp.Data))
	assert.Len(t, resetResp.Data, 24)
	assert.Contains(t, resp.Header().Get("Cache-Control"), "no-store")

	var updated model.User
	require.NoError(t, db.First(&updated, victim.Id).Error)
	assert.True(t, common.ValidatePasswordAndHash(resetResp.Data, updated.Password))
	assert.False(t, common.ValidatePasswordAndHash("OriginalPass123!", updated.Password))
	assert.Equal(t, int64(2), updated.AuthVersion)

	// 5. Replaying the same token is rejected.
	resp = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(resp)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/reset", strings.NewReader(`{"email":"victim+tag@example.com","token":"`+token+`"}`))
	ResetPassword(ctx)
	assert.Contains(t, resp.Body.String(), `"success":false`)

	// 6. Failed delivery revokes the generated token so no undelivered code remains active.
	failDelivery = true
	resp = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(resp)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/reset_password?email="+url.QueryEscape("victim+tag@example.com"), nil)
	SendPasswordResetEmail(ctx)
	require.NoError(t, WaitForAccountEmails(t.Context()))
	require.Len(t, delivered, 2)
	failedToken := resetLink(delivered[1].HTML).Get("token")
	require.NotEmpty(t, failedToken)
	assert.False(t, common.VerifyCodeWithKey("victim+tag@example.com", failedToken, common.PasswordResetPurpose))

	// A late delivery failure must not revoke the code issued by a newer request.
	replacementCode = common.GenerateVerificationCode(0)
	ctx, _ = gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/reset_password?email="+url.QueryEscape(victim.Email), nil)
	SendPasswordResetEmail(ctx)
	require.NoError(t, WaitForAccountEmails(t.Context()))
	require.Len(t, delivered, 3)
	assert.True(t, common.ConsumeCodeWithKey(model.NormalizeEmail(victim.Email), replacementCode, common.PasswordResetPurpose))

	// 7. Expired token is rejected and cleared.
	failDelivery = false
	common.VerificationValidMinutes = 0
	common.RegisterVerificationCodeWithKey("victim+tag@example.com", "expired-token-value", common.PasswordResetPurpose)
	resp = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(resp)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/reset", strings.NewReader(`{"email":"victim+tag@example.com","token":"expired-token-value"}`))
	ResetPassword(ctx)
	assert.Contains(t, resp.Body.String(), `"success":false`)
}
