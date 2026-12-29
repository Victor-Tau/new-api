package router

import (
	"bytes"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestInvoiceRoutesAndFiles(t *testing.T) {
	setupRelayRouterTestDB(t)
	oldOptions := common.OptionMap
	common.OptionMap = map[string]string{}
	t.Cleanup(func() { common.OptionMap = oldOptions })
	require.NoError(t, model.DB.AutoMigrate(&model.Invoice{}, &model.InvoiceFile{}, &model.TopUp{}, &model.UserSession{}, &model.AuditLog{}, &model.UserAccessToken{}))
	engine := gin.New()
	SetApiRouter(engine)
	login := func(name string, role int) (int, string) {
		t.Helper()
		u := model.User{Username: name, AffCode: name, Role: role, Group: "default", Status: common.UserStatusEnabled, AuthVersion: 1}
		require.NoError(t, model.DB.Create(&u).Error)
		require.NoError(t, model.PublishUserAuthCache(u.Id))
		session, err := service.CreateLoginSession(u.Id, "password", "127.0.0.1", "test")
		require.NoError(t, err)
		return u.Id, session.AccessToken
	}
	id, owner := login("applicant", common.RoleCommonUser)
	_, other := login("other", common.RoleCommonUser)
	_, admin := login("finance", common.RoleAdminUser)
	require.NoError(t, model.DB.Create(&model.TopUp{UserId: id, TradeNo: "charge", Status: common.TopUpStatusSuccess,
		PaymentMethod: model.PaymentMethodStripe, PaymentProvider: model.PaymentProviderStripe, StripePaidCents: new(int64(200000)), StripePaymentIntent: new("pi_paid")}).Error)
	send := func(token, method, path, contentType string, data []byte) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/"+path, bytes.NewReader(data))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		req.Header.Set("Content-Type", contentType)
		res := httptest.NewRecorder()
		engine.ServeHTTP(res, req)
		assert.Contains(t, res.Header().Get("Cache-Control"), "no-store")
		return res
	}
	api := func(token, method, path, body string, success bool) gjson.Result {
		t.Helper()
		res := send(token, method, path, "application/json", []byte(body))
		require.Equal(t, http.StatusOK, res.Code)
		reply := gjson.ParseBytes(res.Body.Bytes())
		require.True(t, reply.Get("success").Exists())
		require.Equal(t, success, reply.Get("success").Bool(), reply.Get("message").String())
		return reply.Get("data")
	}
	upload := func(path string, success bool, files ...[]byte) {
		t.Helper()
		var buf bytes.Buffer
		writer := multipart.NewWriter(&buf)
		for _, pdf := range files {
			part, err := writer.CreateFormFile("pdf", "发票.pdf")
			require.NoError(t, err)
			_, err = part.Write(pdf)
			require.NoError(t, err)
		}
		require.NoError(t, writer.Close())
		res := send(admin, "POST", path, writer.FormDataContentType(), buf.Bytes())
		require.Equal(t, http.StatusOK, res.Code)
		require.Equal(t, success, gjson.GetBytes(res.Body.Bytes(), "success").Bool(), res.Body.String())
	}
	assert.Equal(t, 401, send("", "GET", "invoices", "", nil).Code)
	suffix, err := common.GenerateRandomCharsKey(43)
	require.NoError(t, err)
	pat := model.AccessTokenPrefix + suffix
	access := model.UserAccessToken{Name: "billing", TokenHash: model.AccessTokenFingerprint(pat), TokenHint: model.AccessTokenHint(pat)}
	require.NoError(t, access.SetScopes([]string{"wallet:read", "wallet:write"}))
	require.NoError(t, model.CreateUserAccessToken(id, &access, service.AccessTokenMaxPerUser))
	assert.Equal(t, 403, send(pat, "GET", "invoices", "", nil).Code)
	assert.Equal(t, 403, send(owner, "GET", "invoice-management", "", nil).Code)
	assert.Equal(t, 403, send(owner, "POST", "invoice-management/1/issue", "", nil).Code)
	create := func() string {
		t.Helper()
		version := api(owner, "GET", "invoices/balance", "", true).Get("version").String()
		require.NotEmpty(t, version)
		api(owner, "POST", "invoices", fmt.Sprintf(`{"amount_cents":50000,"title_type":"individual","title":"Lee","version":%q,"user_id":99,"status":"issued"}`, version), true)
		record := api(admin, "GET", "invoice-management?status=pending", "", true).Get("items.0")
		require.EqualValues(t, id, record.Get("user_id").Int())
		return strconv.FormatInt(record.Get("id").Int(), 10)
	}
	request := create()
	personal := "invoices/" + request
	finance := "invoice-management/" + request
	assert.Zero(t, api(other, "GET", "invoices", "", true).Get("total").Int())
	assert.Zero(t, api(owner, "GET", "invoices/counts", "", true).Get("pending").Int())
	assert.EqualValues(t, 1, api(admin, "GET", "invoices/counts", "", true).Get("pending").Int())
	api(other, "POST", personal+"/withdraw", "", false)
	pdf := []byte("%PDF-1.7\n%%EOF\n")
	upload(finance+"/pdf", false, pdf)
	upload(finance+"/issue", false, []byte("not a pdf"))
	upload(finance+"/issue", false, pdf, pdf)
	full := append([]byte("%PDF-1.7\n"), bytes.Repeat([]byte(" "), 5<<20-14)...)
	full = append(full, []byte("%%EOF")...)
	upload(finance+"/issue", false, append(full, '\n'))
	upload(finance+"/issue", true, full)
	upload(finance+"/pdf", false, pdf)
	api(admin, "GET", personal+"/pdf", "", false)
	api(other, "GET", personal+"/pdf", "", false)
	assert.Equal(t, 403, send(pat, "GET", personal+"/pdf", "", nil).Code)
	api(owner, "POST", personal+"/confirm", "", false)
	res := send(owner, "GET", personal+"/pdf", "", nil)
	require.Equal(t, "application/pdf", res.Header().Get("Content-Type"))
	assert.Contains(t, res.Header().Get("Content-Disposition"), "attachment")
	assert.True(t, bytes.Equal(full, res.Body.Bytes()))
	api(other, "POST", personal+"/confirm", "", false)
	assert.EqualValues(t, 1, api(owner, "GET", "invoices/counts", "", true).Get("unconfirmed").Int())
	api(owner, "POST", personal+"/confirm", "", true)
	api(owner, "POST", personal+"/confirm", "", true)
	assert.Zero(t, api(owner, "GET", "invoices/counts", "", true).Get("unconfirmed").Int())

	later := "invoice-management/" + create()
	upload(later+"/issue", true)
	assert.Zero(t, api(owner, "GET", "invoices?status=unconfirmed", "", true).Get("total").Int())
	upload(later+"/pdf", true, pdf)
	upload(later+"/pdf", false, pdf)
	assert.EqualValues(t, 1, api(owner, "GET", "invoices?status=unconfirmed", "", true).Get("total").Int())
}
