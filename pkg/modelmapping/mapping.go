package modelmapping

import (
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/reasoning"
)

func Parse(raw string) (map[string]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "{}" {
		return nil, nil
	}
	var mapping map[string]string
	if err := common.UnmarshalJsonStr(raw, &mapping); err != nil {
		return nil, errors.New("unmarshal_model_mapping_failed")
	}
	return mapping, nil
}

func Resolve(mapping map[string]string, model string) (string, error) {
	if len(mapping) == 0 {
		return model, nil
	}
	visited := map[string]bool{model: true}
	for {
		target := mapping[model]
		if target == "" {
			target = mapping[reasoning.BaseModelName(model)]
		}
		if target == "" || target == model {
			return model, nil
		}
		if visited[target] {
			return "", errors.New("model_mapping_contains_cycle")
		}
		visited[target] = true
		model = target
	}
}

func Validate(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var entries map[string]*string
	if err := common.UnmarshalJsonStr(raw, &entries); err != nil || entries == nil {
		return common.NewMessage("Model mapping must be a JSON object with string values")
	}
	mapping := make(map[string]string, len(entries))
	models := slices.Sorted(maps.Keys(entries))
	for _, model := range models {
		target := entries[model]
		if target == nil {
			return common.NewMessage("Model mapping must be a JSON object with string values")
		}
		if model == "" || model != strings.TrimSpace(model) || *target == "" || *target != strings.TrimSpace(*target) {
			return common.NewMessage("Model mapping names must be non-empty and trimmed")
		}
		mapping[model] = *target
	}
	for _, model := range models {
		if _, err := Resolve(mapping, model); err != nil {
			return common.NewMessage("Model mapping contains a cycle starting at {{model}}", map[string]any{"model": model})
		}
	}
	return nil
}
