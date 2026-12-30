package publication

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	_ "github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"
	"gorm.io/gorm"
)

// Only executable overrides travel. The source digest and manifest identity
// are both checked. No disabled versions, icons or operator remarks are sent.
// Note: .agents/notes/implemented/architecture/2026-12-30-plugin-publication.md
type Override struct {
	Key        string `json:"key"`
	Version    string `json:"version"`
	APIVersion int    `json:"api_version"`
	SourceHash string `json:"source_hash"`
	Source     string `json:"source,omitempty"`
}

type PluginPolicy struct {
	Disabled        bool                             `json:"disabled,omitempty"`
	DisabledFactory []string                         `json:"disabled_factory,omitempty"`
	Overrides       []Override                       `json:"overrides,omitempty"`
	Instances       request_plugin_setting.Instances `json:"instances,omitempty"`
}

func readPlugins(tx *gorm.DB) (PluginPolicy, error) {
	p := PluginPolicy{Disabled: !constant.TaskPluginEnabled}
	var opts []model.Option
	if err := tx.Where("key IN ?", []string{"TaskPluginEnabled", setting.TaskPluginDisabledFactoryKeysKey, request_plugin_setting.InstancesOption}).Find(&opts).Error; err != nil {
		return p, err
	}
	for _, option := range opts {
		switch option.Key {
		case "TaskPluginEnabled":
			enabled, err := strconv.ParseBool(option.Value)
			if err != nil {
				return p, errInvalid
			}
			p.Disabled = !enabled
		case setting.TaskPluginDisabledFactoryKeysKey:
			if common.UnmarshalJsonStr(option.Value, &p.DisabledFactory) != nil {
				return p, errInvalid
			}
		case request_plugin_setting.InstancesOption:
			if common.UnmarshalJsonStr(option.Value, &p.Instances) != nil {
				return p, errInvalid
			}
		}
	}
	var rows []model.TaskPlugin
	if err := tx.Select("key", "version", "api_version", "source_hash", "source").Where("active AND enabled").Order("key").Find(&rows).Error; err != nil {
		return p, err
	}
	for _, row := range rows {
		p.Overrides = append(p.Overrides, Override{row.Key, row.Version, row.APIVersion, row.SourceHash, string(row.Source)})
	}
	return p, nil
}

func (p PluginPolicy) compile() (*jsplugin.PreparedPolicy, error) {
	plugins := make([]*jsplugin.LoadedPlugin, 0, len(p.Overrides))
	for _, item := range p.Overrides {
		if !jsplugin.ValidPluginKey(item.Key) || item.Version == "" || item.APIVersion != jsplugin.APIVersion1 || checksum([]byte(item.Source)) != item.SourceHash {
			return nil, errInvalid
		}
		plugin, err := jsplugin.CompilePlugin(item.Source, jsplugin.Options{Key: item.Key, Version: item.Version})
		if err != nil || plugin.Meta.Key != item.Key || plugin.Meta.Version != item.Version || plugin.Meta.APIVersion != item.APIVersion {
			return nil, fmt.Errorf("invalid plugin %s", item.Key)
		}
		plugins = append(plugins, plugin)
	}
	return jsplugin.DefaultRegistry.PreparePolicy(!p.Disabled, p.DisabledFactory, plugins)
}

func appliesTo(target string, plugin *jsplugin.LoadedPlugin) bool {
	return slices.ContainsFunc(plugin.TransformHooks(), func(hook string) bool {
		switch hook {
		case "ingress":
			// Initial scope runs on the site. Newly bound instances run
			// late on the worker after group and channel selection.
			return true
		case jsplugin.ReplyHook, jsplugin.ReportHook:
			return target != domain.Relay
		default:
			return target == domain.Relay
		}
	})
}

// Instances of a removed or disabled plugin stay in the editor, not the
// execution policy. The relay never invokes the customer site's reply or
// report hooks, so it doesn't need those instances' service credentials.
func (p PluginPolicy) project(target string, policy *jsplugin.PreparedPolicy) PluginPolicy {
	instances := p.Instances
	p.Instances = nil
	for _, i := range instances {
		plugin := policy.RequestPlugin(i.Plugin)
		if i.Enabled && plugin != nil && appliesTo(target, plugin) {
			p.Instances = append(p.Instances, i)
		}
	}
	return p
}

func (p PluginPolicy) validate(target string, policy *jsplugin.PreparedPolicy) error {
	seen := map[string]bool{}
	for _, i := range p.Instances {
		plugin := policy.RequestPlugin(i.Plugin)
		if i.ID == "" || seen[i.ID] || !i.Enabled || plugin == nil || !appliesTo(target, plugin) {
			return errInvalid
		}
		seen[i.ID] = true
		if _, err := plugin.ValidateConfig(i.Config); err != nil {
			return fmt.Errorf("invalid request plugin configuration for %s", i.Plugin)
		}
	}
	return nil
}
