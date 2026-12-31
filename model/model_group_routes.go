package model

import (
	"cmp"
	"slices"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
)

type ModelGroupRoute struct {
	Model       string `json:"model"`
	ChannelID   int    `json:"channel_id"`
	ChannelType int    `json:"channel_type"`
	Priority    int64  `json:"priority"`
	Weight      int    `json:"weight"`
}

type groupRouteModel struct {
	Version int64
	Model   string
}

type groupRouteChannel struct {
	ID       int
	Type     int
	Models   string
	Priority int64
	Weight   int
}

type groupRouteEntry struct {
	groupID  int
	models   []groupRouteModel
	channels []groupRouteChannel
	routes   []ModelGroupRoute
}

// Fixed-size slots bound retention across group deletions. A collision only
// causes a cache miss. No subject permissions or credentials enter these slots.
var groupRouteCache [128]atomic.Pointer[groupRouteEntry]

// ModelGroupRoutes reads both allowlists at the same group version. A concurrent
// revision between reads leaves the second query empty and denies this attempt.
// Channel edits do not advance that version, so compare every input on reuse.
func ModelGroupRoutes(db *gorm.DB, groupID int) ([]ModelGroupRoute, error) {
	if groupID <= 0 {
		return []ModelGroupRoute{}, nil
	}
	var models []groupRouteModel
	err := db.Table("model_groups g").Select("g.version, m.model").
		Joins("JOIN model_group_models m ON m.model_group_id = g.id").
		Where("g.id = ? AND g.enabled = ?", groupID, true).
		Order("m.model").Scan(&models).Error
	if err != nil {
		return nil, err
	}
	if len(models) == 0 {
		return []ModelGroupRoute{}, nil
	}
	var channels []groupRouteChannel
	err = db.Table("model_groups g").Select("c.id, c.type, c.models, c.priority, c.weight").
		Joins("JOIN model_group_channels a ON a.model_group_id = g.id").
		Joins("JOIN channels c ON c.id = a.channel_id").
		Where("g.id = ? AND g.version = ? AND g.enabled = ? AND c.status = ?",
			groupID, models[0].Version, true, common.ChannelStatusEnabled).
		Order("c.id").Scan(&channels).Error
	if err != nil {
		return nil, err
	}
	if len(channels) == 0 {
		return []ModelGroupRoute{}, nil
	}
	if _, tx := db.Statement.ConnPool.(gorm.TxCommitter); tx || !common.MemoryCacheEnabled {
		return intersectGroupRoutes(models, channels), nil
	}
	slot := &groupRouteCache[groupID%len(groupRouteCache)]
	if hit := slot.Load(); hit != nil && hit.groupID == groupID && slices.Equal(hit.models, models) && slices.Equal(hit.channels, channels) {
		return slices.Clone(hit.routes), nil
	}
	routes := intersectGroupRoutes(models, channels)
	slot.Store(&groupRouteEntry{groupID: groupID, models: models, channels: channels, routes: slices.Clone(routes)})
	return routes, nil
}

func intersectGroupRoutes(models []groupRouteModel, channels []groupRouteChannel) []ModelGroupRoute {
	// Compare exact public identifiers in Go. Neither legacy channel groups
	// nor upstream aliases can enlarge this set.
	allowed := make(map[string]bool, len(models))
	for _, row := range models {
		if row.Model != "" {
			allowed[row.Model] = true
		}
	}
	routes := []ModelGroupRoute{}
	for _, row := range channels {
		if constant.IsRetiredChannelType(row.Type) {
			continue
		}
		channel := Channel{Models: row.Models}
		for _, name := range channel.GetModels() {
			if allowed[name] {
				routes = append(routes, ModelGroupRoute{
					Model: name, ChannelID: row.ID, ChannelType: row.Type,
					Priority: row.Priority, Weight: row.Weight,
				})
			}
		}
	}
	slices.SortFunc(routes, func(a, b ModelGroupRoute) int {
		return cmp.Or(cmp.Compare(a.Model, b.Model), cmp.Compare(b.Priority, a.Priority), cmp.Compare(a.ChannelID, b.ChannelID))
	})
	return slices.Compact(routes)
}
