package model

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"gorm.io/gorm"
)

func ModifyUserSetting(userId int, modify func(*dto.UserSetting)) error {
	err := DB.Transaction(func(tx *gorm.DB) error {
		var user User
		if err := lockForUpdate(tx).Select("id", "setting").First(&user, userId).Error; err != nil {
			return err
		}
		before := user.GetSetting()
		after := before
		modify(&after)
		if before == after && !strings.Contains(user.Setting, "record_ip_log") && !strings.Contains(user.Setting, "accept_unset_model_ratio_model") {
			return nil
		}
		raw, err := mergeUserSetting(user.Setting, after, before)
		if err != nil {
			return err
		}
		return tx.Model(&user).Update("setting", raw).Error
	})
	if err != nil {
		return err
	}
	return PublishUserAuthCache(userId)
}

// Merge just the changed keys so extensions in stored JSON survive a settings
// update even when they are absent from the current DTO.
func mergeUserSetting(raw string, after, before dto.UserSetting) (string, error) {
	stored := make(map[string]json.RawMessage)
	if raw != "" {
		if err := common.UnmarshalJsonStr(raw, &stored); err != nil {
			return "", err
		}
	}
	if stored == nil {
		stored = make(map[string]json.RawMessage)
	}
	delete(stored, "record_ip_log")
	delete(stored, "accept_unset_model_ratio_model")
	prev, err := userSettingFields(before)
	if err != nil {
		return "", err
	}
	next, err := userSettingFields(after)
	if err != nil {
		return "", err
	}
	for key := range prev {
		if _, ok := next[key]; !ok {
			delete(stored, key)
		}
	}
	for key, value := range next {
		if string(prev[key]) != string(value) {
			stored[key] = value
		}
	}
	data, err := common.Marshal(stored)
	return string(data), err
}

func userSettingFields(setting dto.UserSetting) (map[string]json.RawMessage, error) {
	raw, err := common.Marshal(setting)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	err = common.Unmarshal(raw, &fields)
	return fields, err
}

func withRetiredSettings(db *gorm.DB) *gorm.DB {
	return db.Where(
		"setting LIKE ? OR setting LIKE ?", `%"record_ip_log"%`, `%"accept_unset_model_ratio_model"%`,
	).Where("jsonb_exists_any(NULLIF(setting, '')::jsonb, ARRAY['record_ip_log', 'accept_unset_model_ratio_model'])")
}

// Run under the domain's exclusive writer lock. Only users allows in-place
// changes. JSONB preserves large integers and nested extension data.
func cleanRetiredSettings(db *gorm.DB) error {
	return withRetiredSettings(db.Unscoped().Model(&User{})).
		UpdateColumn("setting", gorm.Expr("(setting::jsonb - 'record_ip_log' - 'accept_unset_model_ratio_model')::text")).Error
}
