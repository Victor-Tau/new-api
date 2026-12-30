package publication

import (
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/pkg/modelmapping"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// Execution contains only fields consumed by upstream adaptors. Credentials
// and per-key state come from the relay's independent deployment inventory.
type Execution struct {
	Groups            []string              `json:"groups,omitempty"`
	KeyStatus         map[int]int           `json:"key_status,omitempty"`
	Organization      *string               `json:"openai_organization,omitempty"`
	Other             string                `json:"other,omitempty"`
	Setting           *string               `json:"setting,omitempty"`
	Settings          string                `json:"settings,omitempty"`
	ParamOverride     *string               `json:"param_override,omitempty"`
	HeaderOverride    *string               `json:"header_override,omitempty"`
	StatusCodeMapping *string               `json:"status_code_mapping,omitempty"`
	MultiKeyMode      constant.MultiKeyMode `json:"multi_key_mode,omitempty"`
}

// Route is a positive list of site-visible policy. In particular it cannot
// carry an upstream path, auth template, proxy, plugin config or CPR profile.
type Route struct {
	IncomingPath           string   `json:"incoming_path"`
	Converter              string   `json:"converter,omitempty"`
	Models                 []string `json:"models,omitempty"`
	PassThroughBodyEnabled bool     `json:"pass_through_body_enabled,omitempty"`
}

type Routing struct {
	PluginMatches              map[string]string      `json:"plugin_matches,omitempty"`
	RequestPlugins             []string               `json:"request_plugins,omitempty"`
	TaskPluginKey              string                 `json:"task_plugin_key,omitempty"`
	TaskExtendPluginKeys       []string               `json:"task_extend_plugin_keys,omitempty"`
	PluginRoutes               map[string]bool        `json:"plugin_routes,omitempty"`
	Routes                     []Route                `json:"routes,omitempty"`
	RequestTypes               []string               `json:"request_types,omitempty"`
	UAFilterMode               string                 `json:"ua_filter_mode,omitempty"`
	UAKeywords                 []string               `json:"ua_keywords,omitempty"`
	ResponsesWebSocketEnabled  bool                   `json:"responses_websocket_enabled,omitempty"`
	ResponsesWebSocketRequired bool                   `json:"responses_websocket_required,omitempty"`
	PassThroughBodyEnabled     bool                   `json:"pass_through_body_enabled,omitempty"`
	NoChargeEmptyFailure       bool                   `json:"no_charge_empty_failure,omitempty"`
	AllowServiceTier           bool                   `json:"allow_service_tier,omitempty"`
	ForceServiceTier           *dto.ForcedServiceTier `json:"force_service_tier,omitempty"`
	AllowSpeed                 bool                   `json:"allow_speed,omitempty"`
	AllowInferenceGeo          bool                   `json:"allow_inference_geo,omitempty"`
}

func projectChannel(row model.Channel, target string) Channel {
	c := Channel{ID: row.Id, Type: row.Type, Models: row.Models, ModelMapping: row.GetModelMapping()}
	if target == domain.Relay {
		c.CredentialRef = fmt.Sprintf("CHANNEL_%d", row.Id)
		c.BaseURL = row.GetBaseURL()
		c.Execution = &Execution{Groups: row.GetGroups(), Organization: row.OpenAIOrganization, Other: row.Other, Setting: row.Setting, Settings: row.OtherSettings,
			ParamOverride: row.ParamOverride, HeaderOverride: row.HeaderOverride, StatusCodeMapping: row.StatusCodeMapping,
			MultiKeyMode: row.ChannelInfo.MultiKeyMode, KeyStatus: row.ChannelInfo.MultiKeyStatusList}
		return c
	}
	c.Variant = model.ChannelVariantDigest(row)
	c.Group, c.Weight, c.Priority = row.Group, uint(row.GetWeight()), row.GetPriority()
	set, other := row.GetSetting(), row.GetOtherSettings()
	c.Routing = &Routing{
		RequestPlugins: set.RequestPlugins, TaskPluginKey: set.TaskPluginKey, TaskExtendPluginKeys: set.TaskExtendPluginKeys, PluginRoutes: other.PluginRoutes,
		RequestTypes: set.RequestTypes, UAFilterMode: set.UAFilterMode, UAKeywords: set.UAKeywords,
		ResponsesWebSocketEnabled: set.ResponsesWebSocketEnabled, ResponsesWebSocketRequired: set.ResponsesWebSocketRequired,
		PassThroughBodyEnabled: set.PassThroughBodyEnabled, NoChargeEmptyFailure: set.NoChargeEmptyFailure,
		AllowServiceTier: other.AllowServiceTier, ForceServiceTier: other.ForceServiceTier,
		AllowSpeed: other.AllowSpeed, AllowInferenceGeo: other.AllowInferenceGeo,
	}
	if other.AdvancedCustom != nil {
		for _, r := range other.AdvancedCustom.Routes {
			c.Routing.Routes = append(c.Routing.Routes, Route{IncomingPath: r.IncomingPath, Converter: r.Converter, Models: r.Models, PassThroughBodyEnabled: r.PassThroughBodyEnabled})
		}
	}
	return c
}

func (c Channel) siteChannel() model.Channel {
	row := model.Channel{Id: c.ID, PublishedVariant: c.Variant, Type: c.Type, Models: c.Models, ModelMapping: &c.ModelMapping,
		Group: c.Group, Priority: &c.Priority, Weight: &c.Weight, Status: common.ChannelStatusEnabled}
	r := c.Routing
	if r == nil {
		return row
	}
	row.SetSetting(dto.ChannelSettings{
		RequestPlugins: r.RequestPlugins, TaskPluginKey: r.TaskPluginKey, TaskExtendPluginKeys: r.TaskExtendPluginKeys,
		RequestTypes: r.RequestTypes, UAFilterMode: r.UAFilterMode, UAKeywords: r.UAKeywords,
		ResponsesWebSocketEnabled: r.ResponsesWebSocketEnabled, ResponsesWebSocketRequired: r.ResponsesWebSocketRequired,
		PassThroughBodyEnabled: r.PassThroughBodyEnabled, NoChargeEmptyFailure: r.NoChargeEmptyFailure,
	})
	other := dto.ChannelOtherSettings{PluginRoutes: r.PluginRoutes, AllowServiceTier: r.AllowServiceTier, ForceServiceTier: r.ForceServiceTier,
		AllowSpeed: r.AllowSpeed, AllowInferenceGeo: r.AllowInferenceGeo}
	if len(r.Routes) > 0 {
		other.AdvancedCustom = &dto.AdvancedCustomConfig{}
		for _, route := range r.Routes {
			other.AdvancedCustom.Routes = append(other.AdvancedCustom.Routes, dto.AdvancedCustomRoute{
				IncomingPath: route.IncomingPath, Converter: route.Converter, Models: route.Models, PassThroughBodyEnabled: route.PassThroughBodyEnabled,
			})
		}
	}
	// A CPR projection has no origin or profile. Never derive executable
	// routes from this incoming-path-only document.
	data, _ := common.Marshal(struct {
		dto.ChannelOtherSettings
		Matches map[string]string `json:"plugin_matches,omitempty"`
	}{other, r.PluginMatches})
	row.OtherSettings = string(data)
	return row
}

func (c Channel) relayChannel() *model.Channel {
	row := &model.Channel{Id: c.ID, Type: c.Type, Name: fmt.Sprintf("channel-%d", c.ID), Models: c.Models, ModelMapping: &c.ModelMapping,
		Status: common.ChannelStatusEnabled, BaseURL: &c.BaseURL}
	if e := c.Execution; e != nil {
		row.OpenAIOrganization, row.Other, row.Setting, row.OtherSettings = e.Organization, e.Other, e.Setting, e.Settings
		row.ParamOverride, row.HeaderOverride, row.StatusCodeMapping = e.ParamOverride, e.HeaderOverride, e.StatusCodeMapping
		row.Group = strings.Join(e.Groups, ",")
		row.ChannelInfo.MultiKeyMode = e.MultiKeyMode
	}
	return row
}

type credential struct {
	Plugin         string                `json:"plugin,omitempty"`
	LoginSecret    string                `json:"login_secret,omitempty"`
	AllowHTTP      bool                  `json:"allow_http,omitempty"`
	Type           int                   `json:"type"`
	BaseURL        string                `json:"base_url"`
	CPRProfile     string                `json:"cpr_profile"`
	AllowedOrigins []string              `json:"allowed_origins"`
	Key            string                `json:"key"`
	Keys           []string              `json:"keys"`
	MultiKeyMode   constant.MultiKeyMode `json:"multi_key_mode"`
	Disabled       []int                 `json:"disabled"`
}

func validType(kind int) bool {
	_, ok := constant.ChannelTypeNames[kind]
	return ok && kind > 0
}

func validateBaseURL(row *model.Channel) error {
	base := row.GetBaseURL()
	if base == "" {
		switch row.Type {
		case constant.ChannelTypeAws, constant.ChannelTypeVertexAi, constant.ChannelTypeXunfei, constant.ChannelTypeAdvancedCustom:
			return nil
		default:
			return errInvalid
		}
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return errInvalid
	}
	return nil
}

func PrepareChannel(c *model.Channel) error {
	if c == nil || !validType(c.Type) || strings.TrimSpace(c.Group) == "" || strings.TrimSpace(c.Models) == "" || strings.TrimSpace(c.Name) == "" || c.Key != "" {
		return errInvalid
	}
	if c.BaseURL == nil {
		c.BaseURL = new(string)
	}
	if err := validateBaseURL(c); err != nil {
		return err
	}
	for _, name := range c.GetModels() {
		if strings.TrimSpace(name) == "" || len(name) > 255 {
			return errInvalid
		}
	}
	return modelmapping.Validate(c.GetModelMapping())
}

// ResolveChannel never reads a credential from a published document. The
// local inventory separately pins the provider type and actual destination.
func ResolveChannel(c Channel) (*model.Channel, error) {
	if owner := domain.Current(); owner != "" && owner != domain.Relay {
		return nil, errInvalid
	}
	if c.ID <= 0 || c.CredentialRef != fmt.Sprintf("CHANNEL_%d", c.ID) || !validType(c.Type) || c.Routing != nil {
		return nil, errInvalid
	}
	var secret credential
	if common.DecodeStrictJSON(strings.NewReader(os.Getenv("RELAY_UPSTREAM_"+c.CredentialRef)), &secret) != nil {
		return nil, errInvalid
	}
	return resolveCredential(c, secret)
}

func resolveCredential(c Channel, secret credential) (*model.Channel, error) {
	row := c.relayChannel()
	if secret.Type == 0 {
		secret.Type = constant.ChannelTypeOpenAI
	}
	if row.Type != secret.Type || row.GetBaseURL() != secret.BaseURL || strings.HasPrefix(secret.BaseURL, "http://") && !secret.AllowHTTP || validateBaseURL(row) != nil || modelmapping.Validate(c.ModelMapping) != nil || row.ValidateSettings() != nil {
		return nil, errInvalid
	}
	other := row.GetOtherSettings()
	if row.Type == constant.ChannelTypeCPR && (other.CPR == nil || other.CPR.Profile != secret.CPRProfile) {
		return nil, errInvalid
	}
	if other.AdvancedCustom != nil {
		base, _ := url.Parse(secret.BaseURL)
		for _, route := range other.AdvancedCustom.Routes {
			u, err := url.Parse(route.UpstreamPath)
			if err != nil || u.User != nil || u.Host == "" && base.Host == "" {
				return nil, errInvalid
			}
			if u.Scheme == "http" && !secret.AllowHTTP {
				return nil, errInvalid
			}
			if u.Host != "" && (u.Scheme != base.Scheme || u.Host != base.Host) && !slices.Contains(secret.AllowedOrigins, u.Scheme+"://"+u.Host) {
				return nil, errInvalid
			}
		}
	}
	keys := slices.Clone(secret.Keys)
	if secret.LoginSecret != "" {
		loaded, err := loginInventory(row, secret)
		if err != nil {
			return nil, err
		}
		if len(loaded) == 0 {
			return nil, ErrLoginRequired
		}
		keys = loaded
	}
	if secret.Key != "" {
		if len(keys) > 0 {
			return nil, errInvalid
		}
		keys = []string{secret.Key}
	}
	if len(keys) == 0 || len(keys) > 65536 {
		return nil, errInvalid
	}
	if row.Type == constant.ChannelTypeCodex {
		if len(keys) != 1 {
			return nil, errInvalid
		}
		key, err := loadCodexCredential(row, keys[0])
		if err != nil {
			return nil, err
		}
		keys[0] = key
	}
	for _, k := range keys {
		if strings.TrimSpace(k) == "" || row.Type == constant.ChannelTypeOpenAI && strings.ContainsAny(k, " \t\r\n") {
			return nil, errInvalid
		}
	}
	mode := row.ChannelInfo.MultiKeyMode
	if mode == "" {
		mode = secret.MultiKeyMode
	}
	if mode == "" {
		mode = constant.MultiKeyModeRandom
	}
	if mode != constant.MultiKeyModeRandom && mode != constant.MultiKeyModePolling {
		return nil, errInvalid
	}
	status := make(map[int]int)
	if c.Execution != nil {
		for idx, value := range c.Execution.KeyStatus {
			if idx < 0 || idx >= len(keys) || value != common.ChannelStatusManuallyDisabled && value != common.ChannelStatusAutoDisabled {
				return nil, errInvalid
			}
			status[idx] = value
		}
	}
	for _, idx := range secret.Disabled {
		if idx < 0 || idx >= len(keys) {
			return nil, errInvalid
		}
		status[idx] = common.ChannelStatusManuallyDisabled
	}
	for idx, line := range keys {
		if secret.LoginSecret != "" {
			value, _ := jsplugin.ParseCredential(line)
			if value.NeedsLogin {
				status[idx] = common.ChannelStatusAutoDisabled
			}
			continue
		}
		if !strings.HasPrefix(strings.TrimSpace(line), "{") {
			continue
		}
		fresh, disabled, err := loadRelayCredential(row, idx, line)
		if err != nil {
			return nil, err
		}
		keys[idx] = fresh
		if disabled {
			status[idx] = common.ChannelStatusAutoDisabled
		}
	}
	if len(status) == len(keys) && secret.LoginSecret != "" {
		return nil, ErrLoginRequired
	}
	if len(status) == len(keys) {
		return nil, errInvalid
	}
	row.Key = strings.Join(keys, "\n")
	row.Keys = keys
	row.ChannelInfo = model.ChannelInfo{IsMultiKey: len(keys) > 1, MultiKeySize: len(keys), MultiKeyMode: mode, MultiKeyStatusList: status}
	return row, nil
}

// ExecutionDigest excludes operational metadata. Administrative probes are
// allowed only when the submitted draft still matches the active destination.
func ExecutionDigest(row model.Channel) string {
	return projectChannel(row, domain.Relay).ExecutionDigest()
}

func (c Channel) ExecutionDigest() string {
	if c.Execution != nil {
		// Key slots can be disabled in a pending draft. Probes still use the
		// active restrictions and must never accept key material in an RPC.
		execution := *c.Execution
		execution.KeyStatus = nil
		c.Execution = &execution
	}
	raw, err := common.Marshal(c)
	if err != nil {
		return ""
	}
	return checksum(raw)
}

// PluginMatchDigest exposes only equality for a declared read-route selector.
// Opaque per-channel plugin configuration remains confined to the relay.
func PluginMatchDigest(plugin, name, value string) string {
	raw, _ := common.Marshal([]string{plugin, name, value})
	return checksum(raw)
}

func projectReadMatches(row model.Channel, c *Channel, generation *jsplugin.RoutingGeneration) {
	if c.Routing == nil || c.Type != constant.ChannelTypeTaskPlugin {
		return
	}
	plugin, ok := generation.Get(c.Routing.TaskPluginKey)
	if !ok {
		return
	}
	var config map[string]any
	if common.Unmarshal(plugin.ChannelConfigFor(row.GetOtherSettings().PluginConfig), &config) != nil {
		return
	}
	for _, route := range plugin.Meta.Routes {
		name := route.MatchParam
		value, _ := config[name].(string)
		if route.Type == jsplugin.RouteTypeRead && name != "" && value != "" {
			if c.Routing.PluginMatches == nil {
				c.Routing.PluginMatches = make(map[string]string)
			}
			c.Routing.PluginMatches[name] = PluginMatchDigest(plugin.Meta.Key, name, value)
		}
	}
}
