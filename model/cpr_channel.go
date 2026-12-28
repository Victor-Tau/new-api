package model

import (
	"errors"
	"reflect"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/cprtransfer"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"gorm.io/gorm"
)

var ErrCPRChannelSettings = errors.New("Invalid CPR channel settings")
var ErrCPRProfile = errors.New("Check the CPR profile, private addresses and TLS files")
var ErrCPRCache = errors.New("Enable short-term caching in Rust gateways before enabling channel caching")
var ErrCPRCapability = errors.New("Enable the selected transport features in Rust gateways first")

// Read-only. Never repair malformed credentials or routing settings during
// selection. The dialer independently resolves the profile at dispatch.
func (channel *Channel) effectiveCPRSettings() (dto.ChannelOtherSettings, error) {
	var params dto.ChannelSettings
	var other dto.ChannelOtherSettings
	if channel.Type != constant.ChannelTypeCPR ||
		(channel.Setting != nil && *channel.Setting != "" && common.UnmarshalJsonStr(*channel.Setting, &params) != nil) ||
		common.UnmarshalJsonStr(channel.OtherSettings, &other) != nil || other.CPR.Validate() != nil ||
		params.TLSInsecureSkipVerify || common.TLSInsecureSkipVerify || params.Proxy != "" ||
		(params.HTTPProtocol != "" && params.HTTPProtocol != dto.HTTPProtocolAuto) ||
		params.HTTP2ConnectionShards < 0 || params.HTTP2ConnectionShards > 1 ||
		(params.ResponsesWebSocketRequired && !params.ResponsesWebSocketEnabled) ||
		params.TaskPluginKey != "" || len(params.TaskExtendPluginKeys) > 0 ||
		len(other.PluginConfig) != 0 || len(other.PluginRoutes) != 0 ||
		other.ValidateToolLossPolicy() != nil || other.ForceServiceTier.Validate() != nil {
		return dto.ChannelOtherSettings{}, ErrCPRChannelSettings
	}
	if err := params.ValidateRequestFilters(); err != nil {
		return dto.ChannelOtherSettings{}, err
	}
	if channel.HeaderOverride != nil && strings.TrimSpace(*channel.HeaderOverride) != "" {
		var headers map[string]any
		if common.UnmarshalJsonStr(*channel.HeaderOverride, &headers) != nil || len(headers) != 0 {
			return dto.ChannelOtherSettings{}, ErrCPRChannelSettings
		}
	}
	// Body patches are supported. Header operations in parameter overrides
	// would otherwise bypass the prohibition on stored credential overrides.
	if channel.ParamOverride != nil && strings.TrimSpace(*channel.ParamOverride) != "" {
		var patch struct {
			Operations []struct {
				Mode string `json:"mode"`
			} `json:"operations"`
		}
		if common.UnmarshalJsonStr(*channel.ParamOverride, &patch) != nil {
			return dto.ChannelOtherSettings{}, ErrCPRChannelSettings
		}
		for _, operation := range patch.Operations {
			switch strings.ToLower(strings.TrimSpace(operation.Mode)) {
			case "set_header", "delete_header", "move_header", "copy_header", "pass_headers":
				return dto.ChannelOtherSettings{}, ErrCPRChannelSettings
			}
		}
	}
	cfg, err := common.CPRRoutes(channel.GetBaseURL(), other.CPR, other.AdvancedCustom)
	if err != nil {
		return dto.ChannelOtherSettings{}, ErrCPRChannelSettings
	}
	other.AdvancedCustom = cfg
	return other, nil
}

func (channel *Channel) CPRProfile() (*cprtransfer.Profile, error) {
	other, err := channel.effectiveCPRSettings()
	if err != nil {
		return nil, err
	}
	p, err := cprtransfer.Resolve(other.CPR.Profile, channel.GetBaseURL())
	if errors.Is(err, cprtransfer.ErrUnknownProfile) || errors.Is(err, cprtransfer.ErrOrigin) {
		return nil, err
	}
	if err != nil {
		return nil, ErrCPRProfile
	}
	return p, nil
}

// Validate the effective row, including fields a partial edit left unchanged.
// GORM skips nil pointers and zero strings during struct updates.
func (channel *Channel) MergedCPREdit(previous *Channel) Channel {
	next := *channel
	if next.Type == 0 {
		next.Type = previous.Type
	}
	if next.BaseURL == nil {
		next.BaseURL = previous.BaseURL
	}
	if next.Setting == nil {
		next.Setting = previous.Setting
	}
	if next.ParamOverride == nil {
		next.ParamOverride = previous.ParamOverride
	}
	if next.HeaderOverride == nil {
		next.HeaderOverride = previous.HeaderOverride
	}
	if next.OtherSettings == "" {
		next.OtherSettings = previous.OtherSettings
	}
	return next
}

func (channel *Channel) validateCPREdit(previous *Channel, key string) error {
	next := channel.MergedCPREdit(previous)
	if err := next.ValidateSettings(); err != nil {
		return err
	}
	// A change of target must replace every key, including all multi-key
	// slots. A stored key is never used for previewing a different origin.
	changed := previous.Type != next.Type || previous.GetBaseURL() != next.GetBaseURL()
	if !changed {
		old := previous.GetOtherSettings().CPR
		fresh := next.GetOtherSettings().CPR
		changed = old == nil || fresh == nil || old.Profile != fresh.Profile
	}
	if changed {
		if strings.TrimSpace(key) == "" {
			return errors.New("Changing the CPR target requires a new key")
		}
		oldKeys := previous.GetKeys()
		for k := range strings.SplitSeq(key, "\n") {
			if slices.Contains(oldKeys, strings.TrimSpace(k)) {
				return errors.New("Changing the CPR target requires a new key")
			}
		}
	}
	return nil
}

// A target change and its replacement key must become visible together. A
// stale edit must not restore an earlier profile or move a newer credential.
func (channel *Channel) UpdateCPR(previous *Channel, key string) error {
	err := DB.Transaction(func(tx *gorm.DB) error {
		var stored Channel
		if err := lockForUpdate(tx).First(&stored, channel.Id).Error; err != nil {
			return err
		}
		if stored.Type != previous.Type || stored.Key != previous.Key ||
			stored.GetBaseURL() != previous.GetBaseURL() || stored.OtherSettings != previous.OtherSettings ||
			!reflect.DeepEqual(stored.Setting, previous.Setting) || !reflect.DeepEqual(stored.HeaderOverride, previous.HeaderOverride) ||
			!reflect.DeepEqual(stored.ChannelInfo, previous.ChannelInfo) || !reflect.DeepEqual(stored.ParamOverride, previous.ParamOverride) {
			return ErrChannelKeyChanged
		}
		if err := channel.validateCPREdit(&stored, key); err != nil {
			return err
		}
		channel.Key = key
		if channel.ChannelInfo.IsMultiKey {
			channel.Keys = nil
			channel.ChannelInfo.MultiKeySize = len(channel.GetKeys())
			for index := range channel.ChannelInfo.MultiKeyStatusList {
				if index >= channel.ChannelInfo.MultiKeySize {
					delete(channel.ChannelInfo.MultiKeyStatusList, index)
				}
			}
		}
		if err := tx.Model(&stored).Updates(channel).Error; err != nil {
			return err
		}
		if err := tx.First(channel, channel.Id).Error; err != nil {
			return err
		}
		return channel.UpdateAbilities(tx)
	})
	if err == nil {
		cprtransfer.Invalidate(channel.Id)
	}
	return err
}

// Discovery can take several seconds. A concurrent channel edit must not let
// its old result restore a cache policy or recreate stale group permissions.
func (channel *Channel) UpdateCPRModels(previousModels string, settings dto.ChannelOtherSettings) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		var current Channel
		if err := lockForUpdate(tx).First(&current, channel.Id).Error; err != nil {
			return err
		}
		if current.Type != constant.ChannelTypeCPR || current.Key != channel.Key ||
			current.GetBaseURL() != channel.GetBaseURL() || current.OtherSettings != channel.OtherSettings ||
			current.Models != previousModels || !reflect.DeepEqual(current.ModelMapping, channel.ModelMapping) {
			return ErrChannelKeyChanged
		}
		current.SetOtherSettings(settings)
		if err := current.ValidateSettings(); err != nil {
			return err
		}
		updates := map[string]any{"settings": current.OtherSettings}
		if current.Models != channel.Models {
			updates["models"] = channel.Models
			current.Models = channel.Models
		}
		if err := tx.Model(&current).Updates(updates).Error; err != nil {
			return err
		}
		if previousModels != channel.Models {
			if err := current.UpdateAbilities(tx); err != nil {
				return err
			}
		}
		channel.OtherSettings = current.OtherSettings
		return nil
	})
}

// Avoid persisting derived URLs or turning a default-only channel into an
// explicit set of overrides during model refreshes.
func (channel *Channel) storedCPRRoutes(settings dto.ChannelOtherSettings) *dto.AdvancedCustomConfig {
	if settings.AdvancedCustom == nil {
		return nil
	}
	origin := channel.GetBaseURL()
	defaults, err := common.BuildCPRConfig(origin, settings.CPR)
	if err == nil && reflect.DeepEqual(settings.AdvancedCustom.Routes, defaults.Routes) {
		return nil
	}
	cfg := &dto.AdvancedCustomConfig{Routes: slices.Clone(settings.AdvancedCustom.Routes)}
	for i := range cfg.Routes {
		r := &cfg.Routes[i]
		if strings.HasPrefix(r.UpstreamPath, origin+"/") {
			r.UpstreamPath = strings.TrimPrefix(r.UpstreamPath, origin)
		}
		r.CPRTransport = false
	}
	return cfg
}
