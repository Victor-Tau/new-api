package controller

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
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
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
)

const pluginReadPath = "/relay/plugin/read"

type pluginReadRequest struct {
	Version   int64             `json:"version"`
	ChannelID int               `json:"channel_id"`
	Group     string            `json:"group"`
	Plugin    string            `json:"plugin"`
	Template  string            `json:"template"`
	Params    map[string]string `json:"params"`
	Query     url.Values        `json:"query"`
	UserAgent string            `json:"user_agent"`
}

var errPluginRead = errors.New("plugin read unavailable")

func remotePluginRead(ctx context.Context, c *gin.Context, row *model.Channel, group string) (int, []byte, error) {
	pin, ok := common.GetContextKeyType[jsplugin.PinnedRoute](c, jsplugin.ContextKeyPinnedRoute)
	current, err := publication.Current()
	if !ok || pin.Plugin == nil || err != nil {
		return 0, nil, errPluginRead
	}
	op := pluginReadRequest{Version: current.Version, ChannelID: row.Id, Group: group, Plugin: pin.Plugin.Meta.Key, Template: pin.Route.Path,
		Params: jsplugin.RouteParams(c.Params, pin.Route), Query: c.Request.URL.Query(), UserAgent: c.Request.UserAgent()}
	data, err := common.Marshal(op)
	if err != nil {
		return 0, nil, err
	}
	resp, err := mesh.Do(ctx, domain.Relay, pluginReadPath, data)
	if err != nil {
		return 0, nil, errPluginRead
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, nil, errPluginRead
	}
	result, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil || len(result) > 1<<20 {
		return 0, nil, errPluginRead
	}
	return resp.StatusCode, result, nil
}

func pluginReadMatch(plugin *jsplugin.LoadedPlugin, raw string, key, value string) bool {
	var other struct {
		Config  common.RawMessage `json:"plugin_config"`
		Matches map[string]string `json:"plugin_matches"`
	}
	if value == "" || raw != "" && common.UnmarshalJsonStr(raw, &other) != nil {
		return false
	}
	if domain.Current() == domain.Retail || domain.Current() == domain.Enterprise {
		return other.Matches[key] == publication.PluginMatchDigest(plugin.Meta.Key, key, value)
	}
	var config map[string]any
	return common.Unmarshal(plugin.ChannelConfigFor(other.Config), &config) == nil && config[key] == value
}

// Recreate the public route exclusively from an active plugin declaration.
// No upstream method, hostname, path, hook name or request header is accepted
// from the site. The plugin's normal build hook derives the vendor path.
func (op pluginReadRequest) build(ctx context.Context, plugin *jsplugin.LoadedPlugin, route jsplugin.Route, row *model.Channel) (string, error) {
	if route.Method != http.MethodGet || route.Type != jsplugin.RouteTypeRead || route.Source != "upstream" || route.Build == "" || route.Path != op.Template ||
		plugin.Meta.Key != op.Plugin || row.Type != constant.ChannelTypeTaskPlugin || row.GetSetting().TaskPluginKey != op.Plugin ||
		!slices.Contains(row.GetGroups(), op.Group) || !row.AllowsRequest(dto.RequestTypeSync, op.UserAgent) {
		return "", errPluginRead
	}
	if name := route.MatchParam; name != "" && !pluginReadMatch(plugin, row.OtherSettings, name, op.Params[name]) {
		return "", errPluginRead
	}
	parts := strings.Split(strings.TrimPrefix(route.Path, "/"), "/")
	count := 0
	for i, part := range parts {
		if !strings.HasPrefix(part, ":") && !strings.HasPrefix(part, "*") {
			continue
		}
		value, ok := op.Params[part[1:]]
		if !ok || value == "" {
			return "", errPluginRead
		}
		if part[0] == '*' {
			value = strings.TrimPrefix(value, "/")
		} else if strings.Contains(value, "/") {
			return "", errPluginRead
		}
		for segment := range strings.SplitSeq(value, "/") {
			if segment == "" || segment == "." || segment == ".." || strings.ContainsAny(segment, "\\%\x00\r\n?#") {
				return "", errPluginRead
			}
		}
		parts[i] = value
		count++
	}
	if count != len(op.Params) {
		return "", errPluginRead
	}
	request := map[string]any{"method": http.MethodGet, "path": "/" + strings.Join(parts, "/"), "params": op.Params, "query": op.Query, "body": map[string]any{"kind": "none"}}
	return plugin.CallBuildReadPath(ctx, route.Build, request)
}

func servePluginRead(w http.ResponseWriter, r *http.Request) {
	peer := mesh.Peer(r.Context())
	if domain.Current() != domain.Relay || peer != domain.Retail && peer != domain.Enterprise || !constant.TaskPluginEnabled {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	var op pluginReadRequest
	s, err := publication.Current()
	if common.DecodeStrictJSON(http.MaxBytesReader(w, r.Body, 128<<10), &op) != nil || err != nil || s.Version != op.Version ||
		op.ChannelID <= 0 || !sharedrelay.ChannelAllowed(op.ChannelID) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	channel, err := publication.RelayPluginChannel(op.ChannelID)
	if err != nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	for _, binding := range jsplugin.DefaultRegistry.Generation().LookupDeclaredRoutes(http.MethodGet, op.Template) {
		path, err := op.build(ctx, binding.Plugin, binding.Route, channel)
		if err != nil {
			continue
		}
		status, raw, err := fetchPluginResource(ctx, binding.Plugin, channel, path)
		if err != nil {
			if status < 400 || status > 599 {
				status = http.StatusBadGateway
			}
			w.WriteHeader(status)
			return
		}
		var document any
		if common.DecodeStrictJSON(bytes.NewReader(raw), &document) != nil || containsChannelCredential(channel, raw) {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_, _ = w.Write(raw)
		return
	}
	w.WriteHeader(http.StatusForbidden)
}

func pluginReadSnapshot(ctx context.Context, candidate *model.Channel) (*model.Channel, error) {
	if domain.Current() != domain.Relay {
		return candidate.PluginReadSnapshot(ctx)
	}
	if !sharedrelay.ChannelAllowed(candidate.Id) {
		return nil, errPluginRead
	}
	return publication.RelayPluginChannel(candidate.Id)
}
