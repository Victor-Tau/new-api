package controller

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/internal/sharedrelay"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
)

const channelOperationPath = "/configuration/channel"

type channelOperation struct {
	Action   string `json:"action"`
	ID       int    `json:"id"`
	Type     int    `json:"type"`
	Variant  string `json:"variant"`
	Model    string `json:"model,omitempty"`
	Endpoint string `json:"endpoint,omitempty"`
	Stream   bool   `json:"stream,omitempty"`
}

type channelOperationResult struct {
	Codex          map[string]any                     `json:"codex,omitempty"`
	Models         []string                           `json:"models,omitempty"`
	CPR            map[string]any                     `json:"cpr,omitempty"`
	CPRPath        string                             `json:"cpr_path,omitempty"`
	CPRBusy        bool                               `json:"cpr_busy,omitempty"`
	CPRUnavailable bool                               `json:"cpr_unavailable,omitempty"`
	Balance        *float64                           `json:"balance,omitempty"`
	RawResponse    string                             `json:"raw_response,omitempty"`
	PluginBalances map[int]model.ChannelBalanceDetail `json:"plugin_balances,omitempty"`
	KeyCount       int                                `json:"key_count,omitempty"`
}

var errChannelOperation = errors.New("channel operation unavailable")

// The public handlers supply only the operation and an existing channel ID.
// A draft can never redirect a published channel's key to another origin.
func requestChannelOperation(ctx context.Context, row *model.Channel, op channelOperation) (channelOperationResult, error) {
	var result channelOperationResult
	op.ID, op.Type, op.Variant = row.Id, row.Type, publication.ExecutionDigest(*row)
	if row.Id <= 0 || op.Variant == "" {
		return result, errChannelOperation
	}
	raw, err := common.Marshal(op)
	if err != nil {
		return result, err
	}
	resp, err := mesh.Do(ctx, domain.Relay, channelOperationPath, raw)
	if err != nil {
		return result, errChannelOperation
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || common.DecodeStrictJSON(io.LimitReader(resp.Body, 4<<20), &result) != nil {
		return result, errChannelOperation
	}
	return result, nil
}

func RegisterChannelOperations(mux *http.ServeMux) {
	mux.Handle("POST "+service.RelayLoginPath, publication.Hold(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var op service.RelayLoginOperation
		if mesh.Peer(r.Context()) != domain.Platform || common.DecodeStrictJSON(http.MaxBytesReader(w, r.Body, 1<<20), &op) != nil || !sharedrelay.ChannelAllowed(op.ID) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		reply, err := service.RunRelayLogin(r.Context(), op)
		body, encodeErr := common.Marshal(reply)
		if err != nil || encodeErr != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(body)
	})))
	mux.Handle("POST "+pluginReadPath, publication.Hold(http.HandlerFunc(servePluginRead)))
	mux.HandleFunc("POST "+channelOperationPath, func(w http.ResponseWriter, r *http.Request) {
		if mesh.Peer(r.Context()) != domain.Platform || domain.Current() != domain.Relay {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var op channelOperation
		if common.DecodeStrictJSON(http.MaxBytesReader(w, r.Body, 4096), &op) != nil || op.ID <= 0 || op.Variant == "" || !sharedrelay.ChannelAllowed(op.ID) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		snapshot, err := publication.Current()
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		for _, c := range snapshot.Channels {
			if c.ID != op.ID || c.Type != op.Type || c.ExecutionDigest() != op.Variant {
				continue
			}
			row, err := publication.ResolveChannel(c)
			if err != nil {
				break
			}
			result, err := runChannelOperation(r.Context(), row, op)
			data, encodeErr := common.Marshal(result)
			if err != nil || encodeErr != nil || len(data) > 4<<20 || containsChannelCredential(row, data) {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(data)
			return
		}
		w.WriteHeader(http.StatusConflict)
	})
}

func containsChannelCredential(row *model.Channel, data []byte) bool {
	for _, key := range row.GetKeys() {
		quoted, err := common.Marshal(key)
		if err != nil || len(quoted) < 3 || strings.Contains(string(data), string(quoted[1:len(quoted)-1])) {
			return true
		}
	}
	return false
}

func runChannelOperation(ctx context.Context, row *model.Channel, op channelOperation) (channelOperationResult, error) {
	var out channelOperationResult
	switch op.Action {
	case "codex-refresh", "codex-usage", "codex-credits", "codex-reset":
		if row.Type != constant.ChannelTypeCodex || row.ChannelInfo.IsMultiKey {
			return out, errChannelOperation
		}
		var err error
		out.Codex, err = runCodexOperation(ctx, row, op.Action)
		return out, err
	case "inventory":
		out.KeyCount = len(row.GetKeys())
		return out, nil
	case "models":
		models, err := fetchChannelUpstreamModelIDs(row)
		out.Models = models
		return out, err
	case "health":
		if row.Type != constant.ChannelTypeCPR {
			return out, errChannelOperation
		}
		out.CPR = cprHealth(ctx, row)
		return out, nil
	case "test":
		if op.Model != "" && !slices.Contains(row.GetModels(), op.Model) {
			return out, errChannelOperation
		}
		test := testChannel(ctx, row, 0, op.Model, op.Endpoint, op.Stream)
		if errors.Is(test.localErr, errCPRTestEndpoint) {
			out.CPRUnavailable = true
			return out, nil
		}
		if test.cprLocalBusy(row) {
			out.CPRBusy = true
			return out, nil
		}
		if test.localErr != nil || test.newAPIError != nil {
			return out, errChannelOperation
		}
		if row.Type == constant.ChannelTypeCPR && test.context != nil {
			out.CPRPath = test.context.GetString("cpr_path")
		}
		return out, nil
	case "balance":
		if row.Type == constant.ChannelTypeTaskPlugin {
			plugin, ok := service.PluginOfChannel(row)
			if !ok || !pluginReportsBalance(plugin) {
				return out, errChannelOperation
			}
			keys := row.GetKeys()
			out.KeyCount = len(keys)
			out.PluginBalances = make(map[int]model.ChannelBalanceDetail)
			for i, key := range keys {
				if status, ok := row.ChannelInfo.MultiKeyStatusList[i]; ok && status != common.ChannelStatusEnabled {
					continue
				}
				keyCtx, cancel := context.WithTimeout(ctx, balanceQueryTimeout)
				balance, err := queryPluginKeyBalance(keyCtx, row, plugin, i, key)
				cancel()
				if err != nil {
					return out, errChannelOperation
				}
				out.PluginBalances[i] = model.ChannelBalanceDetail{BalanceResult: balance}
			}
			return out, nil
		}
		if row.ChannelInfo.IsMultiKey {
			return out, errChannelOperation
		}
		result, err := withBalanceTimeout(func() (channelBalanceResult, error) { return updateChannelBalance(row) })
		if err != nil {
			return out, errChannelOperation
		}
		if result.RawResponse != "" {
			out.RawResponse = common.PublicErrorFieldsJSON(result.RawResponse)
		} else {
			out.Balance = &result.Balance
		}
		return out, nil
	}
	return out, errChannelOperation
}

func platformBalance(row *model.Channel) (channelBalanceResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	response, err := requestChannelOperation(ctx, row, channelOperation{Action: "balance"})
	if err != nil {
		return channelBalanceResult{}, err
	}
	if row.Type == constant.ChannelTypeTaskPlugin {
		if len(response.PluginBalances) == 0 || response.KeyCount <= 0 || response.KeyCount > 65536 {
			return channelBalanceResult{}, errChannelOperation
		}
		copy := *row
		copy.ChannelInfo.IsMultiKey = response.KeyCount > 1
		copy.ChannelInfo.MultiKeySize = response.KeyCount
		detail, err := service.UpdatePluginKeyBalances(&copy, response.PluginBalances)
		if err != nil || detail == nil {
			return channelBalanceResult{}, errChannelOperation
		}
		balance, _ := usdBalance(detail.BalanceResult)
		return channelBalanceResult{Balance: balance, Detail: detail}, nil
	}
	if response.RawResponse != "" {
		return channelBalanceResult{RawResponse: response.RawResponse}, nil
	}
	if response.Balance == nil {
		return channelBalanceResult{}, errChannelOperation
	}
	balance := *response.Balance
	row.UpdateBalance(balance)
	result := channelBalanceResult{Balance: balance}
	result.Detail = recordBuiltinBalance(row, result, nil)
	return result, nil
}
