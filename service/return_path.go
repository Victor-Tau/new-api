package service

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

func PaymentReturnURL(suffix string) string {
	return common.RetailSiteURL(system_setting.ServerAddress, suffix)
}

// PaymentOverrideURL migrates the dashboard and webhook routes in existing
// settings. An explicit third-party return destination remains unchanged.
func PaymentOverrideURL(raw string) string {
	for _, base := range []string{system_setting.ServerAddress, operation_setting.CustomCallbackAddress} {
		route, ok := strings.CutPrefix(raw, strings.TrimRight(base, "/")+"/")
		if base == "" || !ok {
			continue
		}
		path, _, _ := strings.Cut(route, "?")
		path, _, _ = strings.Cut(path, "#")
		switch path {
		case "wallet", "usage-logs", "api/waffo/webhook":
			return common.RetailSiteURL(base, route)
		}
	}
	return raw
}
