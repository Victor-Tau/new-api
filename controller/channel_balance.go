package controller

import (
	"fmt"
	"math"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
)

const balanceQueryTimeout = 30 * time.Second

// balanceUpdateConcurrency is how many channels an update of all balances
// queries at once.
const balanceUpdateConcurrency = 4

// maxBalanceErrorRunes bounds the failure message a balance detail keeps.
const maxBalanceErrorRunes = 512

// emptyBalance reports a definite balance that is used up: a finite amount of zero or less.
func emptyBalance(amount float64) bool {
	return !math.IsNaN(amount) && !math.IsInf(amount, 0) && amount <= 0
}

// recordBuiltinBalance stores the detail of a built-in balance query, whose
// function already wrote the USD balance: the amount in USD, or the failure
// once the channel has a detail. A channel type without a balance query thus
// keeps no detail.
func recordBuiltinBalance(channel *model.Channel, result channelBalanceResult, err error) *model.ChannelBalanceDetail {
	if err == nil && result.RawResponse != "" {
		return nil
	}
	detail, updateErr := model.UpdateChannelBalanceDetail(channel.Id, func(stored *model.ChannelBalanceDetail) (*model.ChannelBalanceDetail, *float64) {
		if err == nil {
			balance := result.Balance
			return &model.ChannelBalanceDetail{Amount: &balance, Currency: "USD"}, nil
		}
		if stored == nil {
			return nil, nil
		}
		stored.Error = balanceErrorText(err, channel.Key)
		return stored, nil
	})
	if updateErr != nil {
		common.SysError(common.LogText("failed to store balance detail: channel_id=%d, error=%v", channel.Id, updateErr))
	}
	return detail
}

func balanceErrorText(err error, key string) string {
	message := sanitizeFetchModelsError(err, key).Error()
	if runes := []rune(message); len(runes) > maxBalanceErrorRunes {
		message = string(runes[:maxBalanceErrorRunes]) + "..."
	}
	return message
}

// updateBalanceInRun queries one enabled channel in an update of all
// balances. Only an explicit empty balance triggers automatic disabling.
func updateBalanceInRun(channel *model.Channel) {
	if domain.Current() == domain.Platform {
		_, _ = platformBalance(channel)
		return
	}
	if channel.ChannelInfo.IsMultiKey || channel.HasRetiredBindings() {
		return // built-in multi-key channels have no balance query
	}
	result, err := withBalanceTimeout(func() (channelBalanceResult, error) {
		return updateChannelBalance(channel)
	})
	if err == nil && result.RawResponse == "" && emptyBalance(result.Balance) {
		service.DisableChannel(*types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, "", channel.GetAutoBan()), "Insufficient balance")
	}
}

// withBalanceTimeout waits for a built-in balance query at most
// balanceQueryTimeout. A built-in query takes no context; one that ends later
// still writes its balance, as it always did.
func withBalanceTimeout(query func() (channelBalanceResult, error)) (channelBalanceResult, error) {
	type outcome struct {
		result channelBalanceResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := query()
		done <- outcome{result: result, err: err}
	}()
	timer := time.NewTimer(balanceQueryTimeout)
	defer timer.Stop()
	select {
	case finished := <-done:
		return finished.result, finished.err
	case <-timer.C:
		return channelBalanceResult{}, fmt.Errorf("balance query timed out after %s", balanceQueryTimeout)
	}
}
