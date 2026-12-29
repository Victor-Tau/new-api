package service

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

func GetCallbackAddress() string {
	base := operation_setting.CustomCallbackAddress
	if base == "" {
		base = system_setting.ServerAddress
	}
	return strings.TrimSuffix(common.RetailSiteURL(base, ""), "/")
}
