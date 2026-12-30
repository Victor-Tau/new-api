package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
)

const RelayLoginPath = "/configuration/plugin-login"

type RelayLoginOperation struct {
	Action  string                `json:"action"`
	ID      int                   `json:"id"`
	Variant string                `json:"variant"`
	Plugin  string                `json:"plugin"`
	Index   *int                  `json:"index,omitempty"`
	Add     bool                  `json:"add,omitempty"`
	Login   jsplugin.LoginContext `json:"login"`
	Input   any                   `json:"input,omitempty"`
}

type RelayLoginReply struct {
	Step  jsplugin.LoginStep     `json:"step"`
	Items []PluginCredentialView `json:"items,omitempty"`
	Saved *PluginCredentialView  `json:"saved,omitempty"`
}

func relayLoginRequest(ctx context.Context, op RelayLoginOperation) (RelayLoginReply, error) {
	var reply RelayLoginReply
	body, err := common.Marshal(op)
	if err != nil {
		return reply, err
	}
	resp, err := mesh.Do(ctx, domain.Relay, RelayLoginPath, body)
	if err != nil {
		return reply, ErrPluginCredentialRemoved
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || common.DecodeStrictJSON(io.LimitReader(resp.Body, 1<<20), &reply) != nil || reply.Step.Result != nil || len(reply.Step.Session) > 0 && string(reply.Step.Session) != "null" {
		return reply, ErrPluginCredentialRemoved
	}
	reply.Step.Session = nil
	return reply, nil
}

func PlatformPluginCredentialViews(ctx context.Context, row *model.Channel) ([]PluginCredentialView, error) {
	reply, err := relayLoginRequest(ctx, RelayLoginOperation{Action: "list", ID: row.Id, Variant: publication.ExecutionDigest(*row), Plugin: row.GetSetting().TaskPluginKey})
	return reply.Items, err
}

// The platform retains its short-lived, session-bound flow and validates all
// callback state. Provider sessions, old credentials, and the pending result
// stay on the relay. A done step is committed only after consuming the flow.
func (f *pluginLoginFlow) runRelayLogin(ctx context.Context, login jsplugin.LoginContext, input any) (jsplugin.LoginStep, error) {
	login.Config, login.Session = nil, nil
	op := RelayLoginOperation{Action: "step", ID: f.channel.Id, Variant: publication.ExecutionDigest(*f.channel), Plugin: f.plugin.Meta.Key,
		Index: f.payload.KeyIndex, Add: f.payload.Add, Login: login, Input: input}
	reply, err := relayLoginRequest(ctx, op)
	return reply.Step, err
}

func (f *pluginLoginFlow) commitRelayLogin() (PluginLoginStepView, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	op := RelayLoginOperation{Action: "commit", ID: f.channel.Id, Variant: publication.ExecutionDigest(*f.channel), Plugin: f.plugin.Meta.Key,
		Index: f.payload.KeyIndex, Add: f.payload.Add, Login: jsplugin.LoginContext{State: f.token}}
	if _, err := model.ConsumeAuthFlow(f.token, f.match()); err != nil {
		op.Action = "cancel"
		_, _ = relayLoginRequest(ctx, op)
		return PluginLoginStepView{}, common.NewMessage("Login flow is invalid or has expired")
	}
	reply, err := relayLoginRequest(ctx, op)
	if err != nil || reply.Saved == nil {
		return PluginLoginStepView{}, common.NewMessage("Login flow is invalid or has expired")
	}
	if f.payload.Add || reply.Saved.Index > 0 {
		_, _ = model.UpdateChannelOtherInfo(f.channel.Id, func(row *model.Channel) (map[string]any, error) {
			row.ChannelInfo.IsMultiKey = true
			row.ChannelInfo.MultiKeySize = max(row.ChannelInfo.MultiKeySize, reply.Saved.Index+1)
			return map[string]any{"channel_info": row.ChannelInfo}, nil
		})
	}
	return PluginLoginStepView{Type: jsplugin.LoginStepDone, Credential: reply.Saved}, nil
}

type pendingLogin struct {
	sync.Mutex
	id              int
	plugin, variant string
	index           *int
	add             bool
	state           common.RawMessage
	result          *jsplugin.CredentialResult
	expires         time.Time
}

var pendingLogins sync.Map

// RunRelayLogin serves only authenticated platform operations. Flow state is
// bounded by the authorization lifetime and is never logged or returned.
func RunRelayLogin(ctx context.Context, op RelayLoginOperation) (RelayLoginReply, error) {
	var reply RelayLoginReply
	if domain.Current() != domain.Relay || mesh.Peer(ctx) != domain.Platform || op.ID <= 0 || op.Variant == "" || op.Plugin == "" {
		return reply, ErrPluginCredentialRemoved
	}
	row, err := publication.RelayLoginChannel(op.ID, op.Variant)
	if err != nil {
		if op.Action == "list" {
			row, err = publication.RelayPluginChannel(op.ID)
		}
		if err != nil {
			return reply, ErrPluginCredentialRemoved
		}
	}
	plugin, err := loginPluginOfChannel(row)
	if err != nil || plugin.Meta.Key != op.Plugin {
		return reply, ErrPluginCredentialRemoved
	}
	if op.Action == "list" {
		reply.Items = PluginCredentialViews(row)
		return reply, nil
	}
	token := op.Login.State
	if len(token) < 16 || len(token) > 512 || op.Index != nil && (op.Add || *op.Index < 0 || *op.Index >= len(row.Keys)) {
		return reply, ErrPluginCredentialRemoved
	}
	v, exists := pendingLogins.Load(token)
	if !exists && op.Action == "step" && op.Input == nil {
		pending := &pendingLogin{id: op.ID, variant: op.Variant, plugin: op.Plugin, index: op.Index, add: op.Add, expires: time.Now().Add(PluginLoginFlowTTL)}
		v, exists = pendingLogins.LoadOrStore(token, pending)
		if !exists {
			time.AfterFunc(PluginLoginFlowTTL, func() { pendingLogins.CompareAndDelete(token, pending) })
		}
	}
	pending, ok := v.(*pendingLogin)
	if !ok {
		return reply, ErrPluginCredentialRemoved
	}
	pending.Lock()
	defer pending.Unlock()
	if pending.id != op.ID || pending.variant != op.Variant || pending.plugin != op.Plugin || pending.add != op.Add ||
		(pending.index == nil) != (op.Index == nil) || pending.index != nil && *op.Index != *pending.index || time.Now().After(pending.expires) {
		return reply, ErrPluginCredentialRemoved
	}
	switch op.Action {
	case "step":
		if pending.result != nil {
			return reply, ErrPluginCredentialRemoved
		}
		var previous common.RawMessage
		if op.Index != nil {
			cred, ok := jsplugin.ParseCredential(row.Keys[*op.Index])
			if !ok || cred.Plugin != op.Plugin {
				return reply, ErrPluginCredentialRemoved
			}
			previous = cred.Data
		}
		op.Login.Config = plugin.ChannelConfigFor(row.GetOtherSettings().PluginConfig)
		op.Login.Session = pending.state
		callCtx, cancel := context.WithTimeout(ctx, pluginCredentialHookTimeout)
		defer cancel()
		callCtx = PluginCredentialHookContext(callCtx, plugin, row.GetBaseURL(), row.GetSetting().Proxy)
		step, err := plugin.CallLogin(callCtx, row.GetBaseURL(), op.Login, previous, op.Input)
		if err != nil {
			return reply, errors.New("provider login failed")
		}
		if step.Session != nil {
			pending.state = step.Session
		}
		pending.result = step.Result
		step.Session, step.Result = nil, nil
		reply.Step = step
	case "cancel", "commit":
		if !pendingLogins.CompareAndDelete(token, pending) {
			return reply, ErrPluginCredentialRemoved
		}
		if op.Action == "cancel" {
			return reply, nil
		}
		result := pending.result
		if result == nil {
			return reply, ErrPluginCredentialRemoved
		}
		credential := jsplugin.Credential{Plugin: op.Plugin, Data: result.Credential, Headers: result.Headers, Query: result.Query,
			ExpiresAt: result.ExpiresAt, AccountID: result.AccountID, Label: result.Label}
		pos, err := publication.StoreLogin(op.ID, op.Variant, op.Index, op.Add, credential)
		if err != nil {
			return reply, err
		}
		reply.Saved = &PluginCredentialView{Index: pos, Label: credential.Label, AccountID: credential.AccountID, ExpiresAt: credential.ExpiresAt}
	default:
		return reply, ErrPluginCredentialRemoved
	}
	return reply, nil
}
