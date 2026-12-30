package management

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	retailPluginUsage     = "Retail.PluginUsage"
	enterprisePluginUsage = "Org.PluginUsage"
)

func init() {
	policies[retailPluginUsage] = policy{domain.Retail, authz.TaskPluginBind, false}
	policies[enterprisePluginUsage] = policy{domain.Enterprise, authz.TaskPluginBind, false}
}

func pluginCounts(tx *gorm.DB, cmd command) (map[string]int64, error) {
	if cmd.Role != common.RoleRootUser || cmd.Target != 0 {
		return nil, model.ErrSiteMismatch
	}
	var rows []struct {
		Platform string
		Total    int64
	}
	if err := tx.Model(&model.Task{}).Select("platform, COUNT(*) AS total").
		Where("status NOT IN ?", []model.TaskStatus{model.TaskStatusSuccess, model.TaskStatusFailure}).
		Group("platform").Scan(&rows).Error; err != nil {
		return nil, err
	}
	counts := make(map[string]int64, len(rows))
	for _, row := range rows {
		counts[row.Platform] = row.Total
	}
	return counts, nil
}

// PluginUsage obtains each site's counts once per root operation. Neither
// customer IDs nor individual task details leave the site's database. A
// missing site cannot be treated as zero when disabling an active plugin.
func PluginUsage(c *gin.Context, key string) ([]model.TaskPluginChannelRef, int64, error) {
	if domain.Current() == "" {
		return model.GetTaskPluginUsage(key)
	}
	if domain.Current() != domain.Platform || c.GetInt("role") != common.RoleRootUser {
		return nil, 0, model.ErrSiteMismatch
	}
	channels, err := model.GetTaskPluginChannels(key)
	if err != nil {
		return nil, 0, err
	}
	const cache = "platform_task_plugin_counts"
	if counts, ok := c.Get(cache); ok {
		return channels, counts.(map[string]int64)[key], nil
	}
	totals := map[string]int64{}
	for _, action := range []string{retailPluginUsage, enterprisePluginUsage} {
		var counts map[string]int64
		code, data := sendRequest(c, action, 0, "", "", nil, false)
		if code != http.StatusOK || common.Unmarshal(data, &counts) != nil || counts == nil {
			return nil, 0, model.ErrDatabase
		}
		for plugin, n := range counts {
			if n < 0 || n > common.MaxQuota {
				return nil, 0, model.ErrDatabase
			}
			totals[plugin] += n
		}
	}
	c.Set(cache, totals)
	return channels, totals[key], nil
}
