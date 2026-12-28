package common

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// BuildCPRConfig supplies the native routes for channels without overrides.
func BuildCPRConfig(origin string, opts *dto.CPRChannelConfig) (*dto.AdvancedCustomConfig, error) {
	return CPRRoutes(origin, opts, nil)
}

var cprPath = regexp.MustCompile(`^/[A-Za-z0-9_./:~-]+$`)

func IsCPRPath(path string) bool {
	if !cprPath.MatchString(path) || strings.Contains(path, "//") {
		return false
	}
	for s := range strings.SplitSeq(path, "/") {
		if s == "." || s == ".." {
			return false
		}
	}
	return true
}

// CPRRoutes allows model filters, converters and fixed paths. The deployment
// profile always supplies the authority and the channel supplies the key.
func CPRRoutes(origin string, opts *dto.CPRChannelConfig, custom *dto.AdvancedCustomConfig) (*dto.AdvancedCustomConfig, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		origin != "https://"+u.Host || strings.ContainsAny(origin, "{}?#") || opts == nil {
		return nil, fmt.Errorf("invalid CPR origin")
	}
	cfg := &dto.AdvancedCustomConfig{}
	if custom == nil {
		for _, path := range []string{"/v1/responses", "/v1/chat/completions", "/v1/alpha/search", dto.AdvancedCustomModelListPath} {
			cfg.Routes = append(cfg.Routes, dto.AdvancedCustomRoute{IncomingPath: path, UpstreamPath: path, Converter: "none"})
		}
	} else {
		cfg.Routes = append(cfg.Routes, custom.Routes...)
	}
	if len(cfg.Routes) == 1 && cfg.Routes[0].IncomingPath == dto.AdvancedCustomModelListPath {
		return nil, fmt.Errorf("CPR requires a relay route")
	}
	for i := range cfg.Routes {
		r := &cfg.Routes[i]
		switch r.IncomingPath {
		case "/v1/responses", "/v1/chat/completions", "/v1/alpha/search", dto.AdvancedCustomModelListPath,
			"/v1/responses/compact", "/v1/embeddings", "/v1/images/generations", "/v1/messages", "/v1/completions", "/v1/rerank",
			"/v1beta/models/{model}:generateContent", "/v1beta/models/{model}:embedContent", "/v1beta/models/{model}:batchEmbedContents",
			"/v1/tools/search", "/v1/tools/fetch":
		default:
			return nil, fmt.Errorf("invalid CPR endpoint")
		}
		path := r.UpstreamPath
		if strings.HasPrefix(path, origin+"/") {
			path = path[len(origin):]
		}
		if !IsCPRPath(path) {
			return nil, fmt.Errorf("invalid CPR path")
		}
		auth := dto.AdvancedCustomRouteAuth{Type: dto.AdvancedCustomAuthTypeHeader, Name: "Authorization", Value: "Bearer {api_key}"}
		if r.Auth != nil && *r.Auth != auth {
			return nil, fmt.Errorf("invalid CPR authentication")
		}
		r.Auth = &auth
		r.UpstreamPath = origin + path
		// CPRTransport on a shared route has a stricter meaning than the
		// mandatory protected dispatch of every type-65 route.
		r.CPRTransport = r.IsNative() && r.IncomingPath == path && (path == "/v1/responses" || path == "/v1/chat/completions" || path == "/v1/alpha/search")
		if r.SupportsCPRZstd() && (opts.DirectZstd == nil || *opts.DirectZstd) {
			cfg.CPRZstd = true
		}
	}
	return cfg, cfg.Validate()
}

// GetAdvancedCustomPreset returns fresh defaults.
func GetAdvancedCustomPreset(channelType int) *dto.AdvancedCustomConfig {
	if channelType != constant.ChannelTypeVLLM && channelType != constant.ChannelTypeSGLang {
		return nil
	}
	config := &dto.AdvancedCustomConfig{}
	for _, path := range []string{"/v1/chat/completions", "/v1/completions", "/v1/responses", "/v1/embeddings", "/v1/messages", dto.AdvancedCustomModelListPath} {
		config.Routes = append(config.Routes, dto.AdvancedCustomRoute{
			IncomingPath: path, UpstreamPath: path, Converter: "none",
			Auth: &dto.AdvancedCustomRouteAuth{Type: dto.AdvancedCustomAuthTypeHeader, Name: "Authorization", Value: "Bearer {api_key}"},
		})
	}
	if channelType == constant.ChannelTypeSGLang {
		for _, path := range []string{"/v1/rerank", "/rerank"} {
			config.Routes = append(config.Routes, dto.AdvancedCustomRoute{
				IncomingPath: path, UpstreamPath: "/v1/rerank", Converter: dto.AdvancedCustomConverterSGLangRerank,
			})
		}
	}
	return config
}
