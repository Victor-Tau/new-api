package jsplugin

import (
	"errors"
	"strings"
)

// PreparedPolicy is one complete release. Keep the live registry unchanged
// while validating plugin-specific prices, routes and request instances.
type PreparedPolicy struct {
	owner    *Registry
	previous *RoutingGeneration
	next     *Registry
}

func (r *Registry) PreparePolicy(enabled bool, disabled []string, plugins []*LoadedPlugin) (*PreparedPolicy, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	previous := r.Generation()
	next := &Registry{
		factory: r.factory, preparer: r.preparer,
		override:        make(map[string]*LoadedPlugin, len(plugins)),
		disabledFactory: make(map[string]struct{}, len(disabled)),
	}
	next.generation.Store(previous)
	next.masterEnabled.Store(enabled)
	for _, key := range disabled {
		if strings.TrimSpace(key) == "" || strings.TrimSpace(key) != key {
			return nil, errors.New("invalid disabled factory key")
		}
		next.disabledFactory[key] = struct{}{}
	}
	for _, plugin := range plugins {
		if plugin == nil || next.override[plugin.Meta.Key] != nil {
			return nil, errors.New("invalid override plugin")
		}
		next.override[plugin.Meta.Key] = plugin
	}
	// A subscriber must never admit a partial set or keep just one of
	// two conflicting overrides from an earlier release.
	generation, rejected, err := next.prepareGeneration(filterDisabledFactory(next.factory, next.disabledFactory), next.override, false, nil)
	if err != nil {
		return nil, err
	}
	if len(rejected) != 0 {
		return nil, errors.New("plugin policy has rejected routes")
	}
	next.generation.Store(generation)
	return &PreparedPolicy{owner: r, previous: previous, next: next}, nil
}

func (p *PreparedPolicy) Generation() *RoutingGeneration {
	return p.next.Generation()
}

// RequestPlugin is independent of the task/provider master switch.
func (p *PreparedPolicy) RequestPlugin(key string) *LoadedPlugin {
	plugin := p.next.override[key]
	if plugin == nil {
		if _, disabled := p.next.disabledFactory[key]; !disabled {
			plugin = p.next.factory[key]
		}
	}
	if plugin == nil || !plugin.Meta.HasTransformPart() {
		return nil
	}
	return plugin
}

// Commit only changes the live generation after successful persistence.
// persist runs with the registry locked and must not mutate the registry.
func (p *PreparedPolicy) Commit(persist func() error) error {
	r := p.owner
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Generation() != p.previous {
		return errors.New("plugin registry changed")
	}
	if err := persist(); err != nil {
		return err
	}
	r.masterEnabled.Store(p.next.Enabled())
	r.disabledFactory, r.override = p.next.disabledFactory, p.next.override
	g := p.Generation()
	r.publishGeneration(g, nil, r.resolveActiveOverrides(g, r.override))
	return nil
}
