package controller

import (
	"math"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

type monthlyUserConsumptionRankingEntry struct {
	Rank            int              `json:"rank"`
	UsernameInitial string           `json:"username_initial"`
	UsernameFinal   string           `json:"username_final"`
	Amount          string           `json:"amount"`
	VIPLevel        *int             `json:"vip_level"`
	Pebble          dto.PebbleAvatar `json:"pebble"`
}

func GetMonthlyUserConsumptionRanking(c *gin.Context) {
	// The current calendar month uses Beijing time, independently of the host.
	location := time.FixedZone("Asia/Shanghai", 8*60*60)
	now := time.Now().In(location)
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, location)
	rows, err := model.GetUserConsumptionRanking(c.Request.Context(), start.Unix(), now.Unix()+1, 10)
	if err != nil {
		logger.LogError(c, common.LogText("load monthly user consumption ranking: %v", err))
		common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Database error, please contact the administrator"))
		return
	}

	settings := operation_setting.GetGeneralSetting()
	currency := settings.QuotaDisplayType
	symbol := operation_setting.GetCurrencySymbol()
	switch currency {
	case operation_setting.QuotaDisplayTypeCNY, operation_setting.QuotaDisplayTypeTokens:
	case operation_setting.QuotaDisplayTypeCustom:
		symbol = strings.TrimSpace(symbol)
		if symbol == "" {
			symbol = "¤"
		}
	default:
		currency, symbol = operation_setting.QuotaDisplayTypeUSD, "$"
	}
	quotaPerUnit := common.QuotaPerUnit
	if quotaPerUnit <= 0 || math.IsNaN(quotaPerUnit) || math.IsInf(quotaPerUnit, 0) {
		quotaPerUnit = common.DefaultQuotaPerUnit
	}
	rate := operation_setting.GetUsdToCurrencyRate(operation_setting.USDExchangeRate)
	if rate <= 0 || math.IsNaN(rate) || math.IsInf(rate, 0) {
		rate = 1
	}
	entries := make([]monthlyUserConsumptionRankingEntry, 0, len(rows))
	for i, row := range rows {
		amount := strconv.FormatInt(row.TotalQuota, 10)
		if currency != operation_setting.QuotaDisplayTypeTokens {
			value := float64(row.TotalQuota) / quotaPerUnit * rate
			// Match the dashboard's Number.toFixed(2), including the half-cent
			// rule and the minimum displayed positive amount.
			exact := new(big.Rat).SetFloat64(value)
			if exact == nil {
				logger.LogError(c, common.LogText("invalid currency conversion for the monthly user consumption ranking"))
				common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Unable to load rankings"))
				return
			}
			amount = exact.FloatString(2)
			if amount == "0.00" && value > 0 {
				amount = "0.01"
			}
		}
		_, initialSize := utf8.DecodeRuneInString(row.Username)
		_, finalSize := utf8.DecodeLastRuneInString(row.Username)
		user := model.User{Id: row.UserID, Setting: row.Setting}
		entries = append(entries, monthlyUserConsumptionRankingEntry{
			Rank:            i + 1,
			UsernameInitial: row.Username[:initialSize],
			UsernameFinal:   row.Username[len(row.Username)-finalSize:],
			Amount:          amount,
			VIPLevel:        row.VIPLevel,
			Pebble:          user.ResolvedPebbleAvatar(),
		})
	}
	common.ApiSuccess(c, gin.H{
		"month":           now.Format("2006-01"),
		"timezone":        location.String(),
		"currency":        currency,
		"currency_symbol": symbol,
		"entries":         entries,
	})
}
