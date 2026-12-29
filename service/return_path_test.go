package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/assert"
)

func TestPaymentReturnURLUsesSuppliedDefaultDashboardPath(t *testing.T) {
	previousAddress := system_setting.ServerAddress
	system_setting.ServerAddress = "https://dashboard.example.com/"
	t.Cleanup(func() { system_setting.ServerAddress = previousAddress })

	assert.Equal(t, "https://dashboard.example.com/retail/wallet", PaymentReturnURL("/wallet"))
}

func TestPaymentLinksUseRegisteredSiteOnce(t *testing.T) {
	previousKey := common.RetailSiteKey()
	previousAddress, previousCallback := system_setting.ServerAddress, operation_setting.CustomCallbackAddress
	t.Cleanup(func() {
		common.SetRetailSitePath(previousKey)
		system_setting.ServerAddress, operation_setting.CustomCallbackAddress = previousAddress, previousCallback
	})
	common.SetRetailSitePath("个人")
	system_setting.ServerAddress = "https://retail/gateway/"
	operation_setting.CustomCallbackAddress = "https://hooks.example/%E4%B8%AA%E4%BA%BA/"
	assert.Equal(t, "/%E4%B8%AA%E4%BA%BA/", common.RetailSitePath())
	assert.Equal(t, "https://hooks.example/%E4%B8%AA%E4%BA%BA", GetCallbackAddress())
	assert.Equal(t, "https://retail/gateway/%E4%B8%AA%E4%BA%BA/wallet?x=1", PaymentReturnURL("/wallet?x=1"))
	assert.Equal(t, PaymentReturnURL("/wallet?x=1"), PaymentOverrideURL("https://retail/gateway/wallet?x=1"))
	assert.Equal(t, PaymentReturnURL("/wallet"), PaymentOverrideURL(PaymentReturnURL("/wallet")))
	assert.Equal(t, "https://other.example/wallet", PaymentOverrideURL("https://other.example/wallet"))
	operation_setting.CustomCallbackAddress = ""
	assert.Equal(t, "https://retail/gateway/%E4%B8%AA%E4%BA%BA", GetCallbackAddress())
	assert.Equal(t, GetCallbackAddress()+"/api/waffo/webhook", PaymentOverrideURL("https://retail/gateway/api/waffo/webhook"))
	system_setting.ServerAddress = "https://example.com/?tracking=1"
	assert.Empty(t, GetCallbackAddress())
	assert.Empty(t, PaymentReturnURL("/wallet"))
}
