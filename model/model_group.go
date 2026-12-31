package model

import (
	"crypto/sha256"
	"errors"
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrModelGroupConflict = errors.New("model group code or version conflict")

type ModelGroup struct {
	ID        int     `json:"id"`
	Code      string  `json:"code" gorm:"size:64;uniqueIndex;not null;<-:create"`
	Name      string  `json:"name" gorm:"size:128;not null"`
	Enabled   bool    `json:"enabled" gorm:"not null"`
	BaseRatio float64 `json:"base_ratio" gorm:"not null"`
	Version   int64   `json:"version" gorm:"not null;default:1"`
}

type ModelGroupModel struct {
	ModelGroupID int    `json:"model_group_id" gorm:"primaryKey;autoIncrement:false"`
	Model        string `json:"model" gorm:"size:255;not null;<-:create"`
	ModelKey     []byte `json:"-" gorm:"size:32;primaryKey;autoIncrement:false;<-:create"`
}

// The binary key preserves case across collations. Routing compares the
// actual model string, never the digest.
func (m *ModelGroupModel) BeforeCreate(_ *gorm.DB) error {
	digest := sha256.Sum256([]byte(m.Model))
	m.ModelKey = digest[:]
	return nil
}

type ModelGroupChannel struct {
	ModelGroupID int `json:"model_group_id" gorm:"primaryKey;autoIncrement:false"`
	ChannelID    int `json:"channel_id" gorm:"primaryKey;autoIncrement:false;index"`
}

type ModelGroupSpec struct {
	GroupScope `gorm:"-"`
	ModelGroup
	Models     []string `json:"models" gorm:"-"`
	ChannelIDs []int    `json:"channel_ids" gorm:"-"`
}

func normalizeModelGroup(spec *ModelGroupSpec) error {
	spec.Code = strings.TrimSpace(spec.Code)
	spec.Name = strings.TrimSpace(spec.Name)
	if spec.ID < 0 || spec.Version < 0 || spec.Version == math.MaxInt64 ||
		!validOrganizationText(spec.Name, 128) || !validOrganizationText(spec.Code, 64) ||
		strings.IndexFunc(spec.Code, unicode.IsSpace) >= 0 || strings.ContainsAny(spec.Code, ",*") ||
		strings.EqualFold(spec.Code, "auto") || spec.BaseRatio < 0 || math.IsNaN(spec.BaseRatio) || math.IsInf(spec.BaseRatio, 0) {
		return ErrOrganizationInput
	}
	spec.Models = append([]string{}, spec.Models...)
	for i, model := range spec.Models {
		model = strings.TrimSpace(model)
		if !validOrganizationText(model, 255) || strings.ContainsAny(model, ",*") {
			return ErrOrganizationInput
		}
		spec.Models[i] = model
	}
	slices.Sort(spec.Models)
	spec.Models = slices.Compact(spec.Models)
	spec.ChannelIDs = append([]int{}, spec.ChannelIDs...)
	slices.Sort(spec.ChannelIDs)
	spec.ChannelIDs = slices.Compact(spec.ChannelIDs)
	if len(spec.ChannelIDs) != 0 && spec.ChannelIDs[0] <= 0 {
		return ErrOrganizationInput
	}
	return nil
}

// Read memberships in bulk, with a stable order for previews and audit diffs.
func readGroupSpecs(db *gorm.DB, groups []ModelGroup) ([]ModelGroupSpec, error) {
	specs := make([]ModelGroupSpec, len(groups))
	byID := make(map[int]*ModelGroupSpec, len(groups))
	ids := make([]int, 0, len(groups))
	for i, group := range groups {
		specs[i] = ModelGroupSpec{ModelGroup: group, Models: []string{}, ChannelIDs: []int{}}
		byID[group.ID] = &specs[i]
		ids = append(ids, group.ID)
	}
	for batch := range slices.Chunk(ids, 500) {
		var models []ModelGroupModel
		if err := db.Where("model_group_id IN ?", batch).Find(&models).Error; err != nil {
			return nil, err
		}
		for _, row := range models {
			spec := byID[row.ModelGroupID]
			spec.Models = append(spec.Models, row.Model)
		}
		var channels []ModelGroupChannel
		if err := db.Where("model_group_id IN ?", batch).Order("channel_id").Find(&channels).Error; err != nil {
			return nil, err
		}
		for _, row := range channels {
			spec := byID[row.ModelGroupID]
			spec.ChannelIDs = append(spec.ChannelIDs, row.ChannelID)
		}
	}
	for i := range specs {
		slices.Sort(specs[i].Models)
	}
	if err := loadScopes(db, specs); err != nil {
		return nil, err
	}
	return specs, nil
}

func ListModelGroups(db *gorm.DB) ([]ModelGroupSpec, error) {
	var groups []ModelGroup
	if err := db.Order("id").Find(&groups).Error; err != nil {
		return nil, err
	}
	specs, err := readGroupSpecs(db, groups)
	if err != nil {
		return nil, err
	}
	// Read-committed databases can expose a new allowlist between statements.
	// A mixed snapshot must never populate the routing cache.
	var current []ModelGroup
	if err := db.Select("id", "version").Order("id").Find(&current).Error; err != nil {
		return nil, err
	}
	if !slices.EqualFunc(groups, current, func(a, b ModelGroup) bool {
		return a.ID == b.ID && a.Version == b.Version
	}) {
		return nil, ErrModelGroupConflict
	}
	return specs, nil
}

func replaceGroupMembers(tx *gorm.DB, spec *ModelGroupSpec) error {
	for batch := range slices.Chunk(spec.ChannelIDs, 500) {
		var found []int
		if err := lockForUpdate(tx.Model(&Channel{})).Where("id IN ?", batch).Order("id").Pluck("id", &found).Error; err != nil {
			return err
		}
		if !slices.Equal(batch, found) {
			return ErrOrganizationInput
		}
	}
	for _, table := range []any{&ModelGroupModel{}, &ModelGroupChannel{}} {
		if err := tx.Where("model_group_id = ?", spec.ID).Delete(table).Error; err != nil {
			return err
		}
	}
	models := make([]ModelGroupModel, len(spec.Models))
	for i, model := range spec.Models {
		models[i] = ModelGroupModel{ModelGroupID: spec.ID, Model: model}
	}
	if len(models) != 0 {
		if err := tx.CreateInBatches(&models, 200).Error; err != nil {
			return err
		}
	}
	channels := make([]ModelGroupChannel, len(spec.ChannelIDs))
	for i, id := range spec.ChannelIDs {
		channels[i] = ModelGroupChannel{ModelGroupID: spec.ID, ChannelID: id}
	}
	if len(channels) != 0 {
		return tx.CreateInBatches(&channels, 200).Error
	}
	return nil
}

func SaveModelGroup(actor Actor, spec ModelGroupSpec) (*ModelGroupSpec, error) {
	if err := normalizeModelGroup(&spec); err != nil {
		return nil, err
	}
	reason := strings.TrimSpace(actor.Reason)
	if !validOrganizationText(reason, 512) || !validOrganizationText(actor.RequestID, 128) {
		return nil, ErrOrganizationInput
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := requirePlatformActor(tx, actor); err != nil {
			return err
		}
		var before []byte
		action := "model_group.create"
		if spec.ID == 0 {
			if spec.Version != 0 {
				return ErrModelGroupConflict
			}
			spec.Version = 1
			result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&spec.ModelGroup)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 || spec.ID == 0 {
				return ErrModelGroupConflict
			}
		} else {
			action = "model_group.update"
			var old ModelGroup
			if err := lockForUpdate(tx).First(&old, spec.ID).Error; err != nil {
				return err
			}
			if old.Version != spec.Version || old.Code != spec.Code {
				return ErrModelGroupConflict
			}
			previous, err := readGroupSpecs(tx, []ModelGroup{old})
			if err != nil {
				return err
			}
			// An inherited vendor list would grant every model on the first
			// edit of a pre-migration group. Require an explicit initial subset.
			if previous[0].VendorID == 0 && spec.VendorID > 0 && len(spec.Whitelist) == 0 {
				return ErrOrganizationInput
			}
			if previous[0].VendorID != 0 && spec.VendorID == 0 {
				return ErrOrganizationInput
			}
			if spec.VendorID != 0 {
				spec.BaseRatio = old.BaseRatio
			}
			before, err = common.Marshal(previous[0])
			if err != nil {
				return err
			}
			spec.Version++
			result := tx.Model(&ModelGroup{}).Where("id = ? AND version = ?", old.ID, old.Version).
				Select("name", "base_ratio", "enabled", "version").Updates(&spec.ModelGroup)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrModelGroupConflict
			}
		}
		if err := saveScope(tx, &spec); err != nil {
			return err
		}
		if err := replaceGroupMembers(tx, &spec); err != nil {
			return err
		}
		after, err := common.Marshal(spec)
		if err != nil {
			return err
		}
		// Model groups are platform-wide. No tenant owns this audit entry.
		return tx.Create(&OrganizationAudit{
			OrganizationID: 0, ActorID: actor.UserID, SiteID: actor.SiteID, TargetID: spec.ID, Action: action,
			BeforeValue: string(before), AfterValue: string(after), RequestID: actor.RequestID,
			Reason: auditCredential.ReplaceAllString(common.MaskSensitiveInfo(reason), "***"),
		}).Error
	})
	if err != nil {
		return nil, err
	}
	return &spec, nil
}
