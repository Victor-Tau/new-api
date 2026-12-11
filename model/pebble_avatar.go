package model

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"gorm.io/gorm"
)

const (
	pebbleTraitCount   = 4
	pebbleEyeCount     = 5
	pebblePaletteCount = 6
)

func defaultPebbleAvatar(userID int) dto.PebbleAvatar {
	// Match the 32-bit integer mix and part order in the Pebble client.
	hash := uint32(userID) ^ 0x9e3779b9
	hash = (hash ^ (hash >> 16)) * 0x85ebca6b
	hash = (hash ^ (hash >> 13)) * 0xc2b2ae35
	hash ^= hash >> 16
	return dto.PebbleAvatar{
		Trait:   int(hash % pebbleTraitCount),
		Eyes:    int(hash / pebbleTraitCount % pebbleEyeCount),
		Palette: int(hash / (pebbleTraitCount * pebbleEyeCount) % pebblePaletteCount),
		Blush:   true,
	}
}

func (user *User) storeDefaultPebbleAvatar(tx *gorm.DB) error {
	var settings map[string]json.RawMessage
	if user.Setting != "" {
		if err := common.UnmarshalJsonStr(user.Setting, &settings); err != nil {
			return err
		}
	}
	if settings == nil {
		settings = make(map[string]json.RawMessage)
	}
	avatar, err := common.Marshal(defaultPebbleAvatar(user.Id))
	if err != nil {
		return err
	}
	settings["pebble_default"] = avatar
	raw, err := common.Marshal(settings)
	if err != nil {
		return err
	}
	if err := tx.Model(user).UpdateColumn("setting", string(raw)).Error; err != nil {
		return err
	}
	user.Setting = string(raw)
	return nil
}

func (user *User) ResolvedPebbleAvatar() dto.PebbleAvatar {
	avatar := defaultPebbleAvatar(user.Id)
	var settings struct {
		Default *dto.PebbleAvatar `json:"pebble_default"`
		Custom  *dto.PebbleAvatar `json:"pebble"`
	}
	if user.Setting == "" {
		return avatar
	}
	if err := common.UnmarshalJsonStr(user.Setting, &settings); err != nil {
		return avatar
	}
	if settings.Default != nil {
		avatar = *settings.Default
	}
	if custom := settings.Custom; custom != nil {
		if custom.Trait >= 0 && custom.Trait < pebbleTraitCount {
			avatar.Trait = custom.Trait
		}
		if custom.Eyes >= 0 && custom.Eyes < pebbleEyeCount {
			avatar.Eyes = custom.Eyes
		}
		if custom.Palette >= 0 && custom.Palette < pebblePaletteCount {
			avatar.Palette = custom.Palette
		}
		avatar.Blush = custom.Blush
	}
	return avatar
}
