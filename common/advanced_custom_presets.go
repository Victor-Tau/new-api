package common

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// BuildCPRConfig derives native, immutable destinations from the approved
// origin. Only the management client may send a GET to the model list.
func BuildCPRConfig(origin string, opts *dto.CPRChannelConfig) (*dto.AdvancedCustomConfig, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		origin != "https://"+u.Host || strings.ContainsAny(origin, "{}?#") || opts == nil {
		return nil, fmt.Errorf("invalid CPR origin")
	}
	cfg := &dto.AdvancedCustomConfig{CPRZstd: opts.DirectZstd == nil || *opts.DirectZstd}
	for _, path := range []string{"/v1/responses", "/v1/chat/completions", dto.AdvancedCustomModelListPath} {
		cfg.Routes = append(cfg.Routes, dto.AdvancedCustomRoute{
			IncomingPath: path, UpstreamPath: origin + path, Converter: "none",
			CPRTransport: path != dto.AdvancedCustomModelListPath,
			Auth:         &dto.AdvancedCustomRouteAuth{Type: dto.AdvancedCustomAuthTypeHeader, Name: "Authorization", Value: "Bearer {api_key}"},
		})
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
