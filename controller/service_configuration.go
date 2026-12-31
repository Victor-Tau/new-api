package controller

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/internal/serviceconfig"
	"github.com/QuantumNous/new-api/internal/sharedrelay"
	"github.com/QuantumNous/new-api/internal/update"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const configurationPath = "/configuration/service"

type configCommand struct {
	Service    string                       `json:"service"`
	ChannelID  int                          `json:"channel_id,omitempty"`
	Action     string                       `json:"action"`
	Revision   string                       `json:"revision,omitempty"`
	Credential *publication.CredentialInput `json:"credential,omitempty"`
	Changes    map[string]*string           `json:"changes,omitempty"`
}

type configMessage struct {
	TestModel string               `json:"test_model,omitempty"`
	Command   configCommand        `json:"command"`
	Draft     *publication.Channel `json:"draft,omitempty"`
}

var errConfig = errors.New("service configuration unavailable")

func (in configCommand) valid() bool {
	switch in.Service {
	case domain.Platform, domain.Retail, domain.Enterprise, domain.Relay:
	default:
		return false
	}
	if in.Action != "inspect" && in.Revision == "" {
		return false
	}
	if in.ChannelID == 0 {
		if in.Credential != nil {
			return false
		}
		switch in.Action {
		case "inspect", "save", "discard", "restart":
			return true
		}
	} else if in.ChannelID > 0 && in.Service == domain.Relay && len(in.Changes) == 0 {
		if in.Action == "replace" {
			return in.Credential != nil
		}
		switch in.Action {
		case "inspect", "disable", "resume", "probe", "revoke":
			return in.Credential == nil
		}
	}
	return false
}

func configureLocal(ctx context.Context, msg configMessage) (any, error) {
	in := msg.Command
	if in.Service != domain.Current() || !in.valid() || update.StackHeld() {
		return nil, errConfig
	}
	if in.ChannelID == 0 {
		if msg.Draft != nil {
			return nil, errConfig
		}
		return serviceconfig.Change(in.Action, in.Revision, in.Changes, model.ValidateSiteOverride)
	}
	if msg.Draft == nil || msg.Draft.ID != in.ChannelID {
		return nil, errConfig
	}
	c := *msg.Draft
	action := in.Action
	if action == "probe" {
		action = "inspect"
	}
	state, err := publication.ConfigureChannel(c, action, in.Revision, in.Credential)
	if err != nil {
		return nil, errConfig
	}
	state.LocalBlock = !sharedrelay.LocallyAllowed(c.ID)
	if in.Action == "probe" {
		if state.Revision != in.Revision || !sharedrelay.ChannelAllowed(c.ID) {
			return nil, errConfig
		}
		row, err := publication.ProbeChannel(c, in.Revision)
		if err != nil {
			return nil, errConfig
		}
		// Never return provider data, error text or headers to the operator.
		switch row.Type {
		case constant.ChannelTypeMidjourney, constant.ChannelTypeMidjourneyPlus, constant.ChannelTypeJimeng:
			// These adapters have no inference test. Only check the pinned
			// origin, without a credential, redirects, or response data.
			req, err := http.NewRequestWithContext(ctx, http.MethodHead, row.GetBaseURL(), nil)
			if err != nil {
				return nil, errConfig
			}
			client := *service.GetHttpClient()
			client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			res, err := client.Do(req)
			if err != nil {
				return nil, errConfig
			}
			res.Body.Close()
			return state, nil
		}
		result, err := runChannelOperation(ctx, row, channelOperation{Action: "test", Model: msg.TestModel})
		if err != nil || result.CPRUnavailable || result.CPRBusy {
			return nil, errConfig
		}
	}
	return state, nil
}

func RegisterServiceConfiguration(mux *http.ServeMux) {
	mux.HandleFunc("POST "+configurationPath, func(w http.ResponseWriter, r *http.Request) {
		var msg configMessage
		if mesh.Peer(r.Context()) != domain.Platform || domain.Current() == domain.Platform || common.DecodeStrictJSON(http.MaxBytesReader(w, r.Body, 8<<20), &msg) != nil {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		state, err := configureLocal(r.Context(), msg)
		if err != nil {
			w.WriteHeader(http.StatusConflict)
			return
		}
		data, err := common.Marshal(state)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
		if msg.Command.Action == "restart" {
			_ = serviceconfig.RequestRestart()
		}
	})
}

func sendConfig(ctx context.Context, in configCommand) (any, error) {
	msg := configMessage{Command: in}
	if in.ChannelID > 0 {
		row, err := model.GetChannelById(in.ChannelID, false)
		if err != nil || row == nil {
			return nil, errConfig
		}
		draft := publication.RelayDraft(*row)
		msg.Draft = &draft
		if in.Action == "probe" && row.TestModel != nil {
			msg.TestModel = *row.TestModel
		}
	}
	if in.Service == domain.Platform {
		return configureLocal(ctx, msg)
	}
	raw, err := common.Marshal(msg)
	if err != nil {
		return nil, errConfig
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	resp, err := mesh.Do(ctx, in.Service, configurationPath, raw)
	if err != nil {
		return nil, errConfig
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errConfig
	}
	var out any = &serviceconfig.Status{}
	if in.ChannelID > 0 {
		out = &publication.CredentialState{}
	}
	if common.DecodeStrictJSON(io.LimitReader(resp.Body, 8<<20), out) != nil {
		return nil, errConfig
	}
	return out, nil
}

// ServiceConfiguration is only mounted on the platform. GET has no side
// effects. Each write consumes one session proof over the original JSON.
func ServiceConfiguration(c *gin.Context) {
	site := model.RequestSite(c.Request.Context())
	if _, ok := middleware.GetSessionAuthIdentity(c); !ok || site == nil || site.Kind != model.SitePlatform || domain.Current() != domain.Platform || c.GetInt("role") != common.RoleRootUser || c.GetBool("use_access_token") {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	in := configCommand{}
	if c.Request.Method == http.MethodGet {
		in.Service = c.Query("service")
		in.Action = "inspect"
		if value, ok := c.GetQuery("channel_id"); ok {
			id, err := strconv.Atoi(value)
			if err != nil || id <= 0 {
				c.AbortWithStatus(http.StatusBadRequest)
				return
			}
			in.ChannelID = id
		}
		if !in.valid() {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
	} else {
		raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20))
		if err != nil || common.DecodeStrictJSON(bytes.NewReader(raw), &in) != nil || in.Action == "inspect" || !in.valid() {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		op, err := service.OrganizationOperation(site.ID, 0, in.ChannelID, "service_config", raw)
		if err != nil {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		if middleware.RequireSecurityProof(c, op) == nil {
			return
		}
	}
	if in.Action == "restart" {
		gatewayAdmission.Lock()
		defer gatewayAdmission.Unlock()
		if gatewayManager.Installing() {
			c.AbortWithStatus(http.StatusConflict)
			return
		}
		if stackPlatform() {
			state, err := update.StackRequest(c.Request.Context(), nil)
			if err != nil || !state.GatewaysAvailable() {
				c.AbortWithStatus(http.StatusConflict)
				return
			}
		}
	}
	result, err := sendConfig(c.Request.Context(), in)
	if err != nil {
		if in.Action == "probe" {
			common.ApiErrorMsg(c, "Channel connectivity check failed")
			return
		}
		common.ApiErrorMsg(c, "Check the service, values and revision, then refresh and retry")
		return
	}
	if in.Action != "inspect" {
		recordManageAudit(c, "service.configure", map[string]any{"service": in.Service, "id": in.ChannelID, "operation": in.Action})
	}
	common.ApiSuccess(c, result)
	if in.Action == "restart" && in.Service == domain.Platform {
		_ = serviceconfig.RequestRestart()
	}
}
