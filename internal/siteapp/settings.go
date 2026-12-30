package siteapp

import (
	"bytes"
	"errors"
	"os"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/model"
)

// The optional file is mounted per service. Never send its contents to the
// platform or persist injected secrets in the configuration outbox.
func loadSiteSettings(owner string) error {
	path := os.Getenv("SITE_SETTINGS_FILE")
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var values map[string]string
	if common.DecodeStrictJSON(bytes.NewReader(data), &values) != nil || values == nil {
		return errors.New("invalid site settings file")
	}
	if err := model.ApplySiteSettings(values, owner == domain.Retail); err != nil {
		return errors.New("invalid site-specific settings for " + strings.TrimSpace(owner))
	}
	return nil
}
