package service

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/cprgateway"
	"github.com/QuantumNous/new-api/internal/cprtransfer"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrGatewayBusy    = common.NewMessage("Gateway operation in progress")
	ErrGatewayUnknown = common.NewMessage("Gateway not found")
	ErrGatewayAlias   = common.NewMessage("SSH alias unavailable")
	ErrGatewayExists  = common.NewMessage("Gateway already exists")
	ErrGatewayPackage = common.NewMessage("Gateway package unavailable")
)

type GatewayInventory struct {
	Version   string             `json:"version"`
	SHA256    string             `json:"sha256"`
	Available bool               `json:"available"`
	Aliases   []string           `json:"aliases"`
	Prepared  []string           `json:"prepared"`
	Gateways  []model.CPRGateway `json:"gateways"`
}

// The release supports a single application instance. A second lock on the
// host protects its user service across application restarts and aliases.
type GatewayManager struct {
	mu          sync.Mutex
	installing  string
	probes      map[string]bool
	Inventory   func() cprgateway.Hosts
	ProbeHost   func(cprgateway.Host, context.Context) (cprgateway.Status, error)
	InstallHost func(cprgateway.Host, context.Context, cprgateway.Action) string
}

func NewGatewayManager() *GatewayManager {
	return &GatewayManager{Inventory: cprgateway.Inventory, ProbeHost: cprgateway.Host.Probe, InstallHost: cprgateway.Host.Install, probes: make(map[string]bool)}
}

func (m *GatewayManager) Installing() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.installing != ""
}

func (m *GatewayManager) List(ctx context.Context) (GatewayInventory, error) {
	digest := cprgateway.Digest()
	hosts := m.Inventory()
	result := GatewayInventory{Version: common.Version, SHA256: digest, Available: digest != "" && cprgateway.HasSSH(), Aliases: hosts.Names(), Prepared: hosts.Prepared(), Gateways: []model.CPRGateway{}}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := model.DB.WithContext(ctx).Order("alias").Find(&result.Gateways).Error; err != nil {
		return GatewayInventory{}, err
	}
	for i := range result.Gateways {
		g := &result.Gateways[i]
		g.Busy = g.Alias == m.installing
		if !g.Busy && g.LastResult == "running" {
			// The application may have restarted before receiving the result.
			// Never replay a job or report success without confirmation.
			g.LastResult = "timeout"
		}
	}
	return result, nil
}

func gatewayRecord(db *gorm.DB, alias string) error {
	var row model.CPRGateway
	err := db.Where("alias = ?", alias).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrGatewayUnknown
	}
	return err
}

func (m *GatewayManager) Probe(ctx context.Context, alias string) (cprgateway.Status, error) {
	h, ok := m.Inventory()[alias]
	if !ok {
		return cprgateway.Status{}, ErrGatewayAlias
	}
	m.mu.Lock()
	if m.installing == alias || m.probes[alias] || len(m.probes) >= 4 {
		m.mu.Unlock()
		return cprgateway.Status{}, ErrGatewayBusy
	}
	m.probes[alias] = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.probes, alias)
		m.mu.Unlock()
	}()
	if err := gatewayRecord(model.DB.WithContext(ctx), alias); err != nil {
		return cprgateway.Status{}, err
	}
	status, err := m.ProbeHost(h, ctx)
	if err != nil || status.State != "active" {
		return status, err
	}
	profile, err := cprtransfer.ResolveGateway(alias)
	if err != nil {
		status.TransportStatus = "invalid_profile"
		return status, nil
	}
	remote, epoch, hasPolicy, err := profile.RemoteTransport(ctx)
	switch {
	case err != nil:
		status.TransportStatus = "unavailable"
	case remote == nil:
		status.TransportStatus = "upgrade"
	case status.Epoch != epoch:
		status.TransportStatus = "alias_mismatch"
		return status, nil
	case !profile.MatchesTransport(remote, hasPolicy):
		status.TransportStatus = "out_of_sync"
	default:
		status.TransportStatus = "ready"
	}
	if err == nil {
		status.Transport = remote
	}
	return status, nil
}

// Manage returns true only for an asynchronous deployment accepted by this
// process. Removing a registration never stops or deletes the remote service.
func (m *GatewayManager) Manage(ctx context.Context, a cprgateway.Action, actor int) (bool, error) {
	hosts := m.Inventory()
	m.mu.Lock()
	defer m.mu.Unlock()
	if a.Alias == m.installing || m.probes[a.Alias] || (a.Replacement != "" && (a.Replacement == m.installing || m.probes[a.Replacement])) {
		return false, ErrGatewayBusy
	}
	db := model.DB.WithContext(ctx)
	if a.Action != "add" {
		if err := gatewayRecord(db, a.Alias); err != nil {
			return false, err
		}
	}
	switch a.Action {
	case "remove":
		return false, db.Where("alias = ?", a.Alias).Delete(&model.CPRGateway{}).Error
	case "add", "edit":
		next := a.Alias
		if a.Action == "edit" {
			next = a.Replacement
		}
		if _, ok := hosts[next]; !ok {
			return false, ErrGatewayAlias
		}
		err := db.Transaction(func(tx *gorm.DB) error {
			insert := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.CPRGateway{Alias: next})
			if insert.Error != nil {
				return insert.Error
			}
			if insert.RowsAffected != 1 {
				return ErrGatewayExists
			}
			if a.Action == "edit" {
				return tx.Where("alias = ?", a.Alias).Delete(&model.CPRGateway{}).Error
			}
			return nil
		})
		return false, err
	case "deploy", "update", "clear", "configure":
		if m.installing != "" {
			return false, ErrGatewayBusy
		}
		h, ok := hosts[a.Alias]
		if !ok {
			return false, ErrGatewayAlias
		}
		installing := a.Action == "deploy" || a.Action == "update"
		if !cprgateway.HasSSH() || (installing && (a.SHA256 == "" || a.SHA256 != cprgateway.Digest())) {
			return false, ErrGatewayPackage
		}
		result := db.Model(&model.CPRGateway{}).Where("alias = ?", a.Alias).Updates(map[string]any{"last_action": a.Action, "last_result": "running", "last_at": time.Now().Unix()})
		if result.Error != nil {
			return false, result.Error
		}
		if result.RowsAffected != 1 {
			return false, ErrGatewayUnknown
		}
		m.installing = a.Alias
		go m.install(model.DB, h, a, actor)
		return true, nil
	default:
		return false, common.NewMessage("Invalid gateway request")
	}
}

func (m *GatewayManager) install(db *gorm.DB, h cprgateway.Host, a cprgateway.Action, actor int) {
	var result string
	if a.Action == "configure" || a.Action == "clear" {
		result = updateGatewayTransport(db, h, a)
	} else {
		result = m.InstallHost(h, context.Background(), a)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	saved := db.WithContext(ctx).Model(&model.CPRGateway{}).Where("alias = ?", a.Alias).Updates(map[string]any{"last_result": result, "last_at": time.Now().Unix()})
	model.RecordAuditLog(nil, model.AuditLog{
		UserId: actor, ActorRole: common.RoleRootUser, Category: model.AuditCategoryOperation,
		Action: "cpr.gateway." + a.Action + ".completed", Success: result == "success",
		Other: model.AuditOther{RootInfo: model.AuditFields{"alias": a.Alias, "result": result, "saved": saved.Error == nil && saved.RowsAffected == 1}},
	})
	m.mu.Lock()
	m.installing = ""
	m.mu.Unlock()
}

// Discard indexes for this profile only. Invalidate also revokes leases held by
// in-flight readers, preventing a late response from restoring an old base.
func updateGatewayTransport(db *gorm.DB, h cprgateway.Host, a cprgateway.Action) string {
	ctx, cancel := context.WithTimeout(context.Background(), cprgateway.MaxJobDuration)
	defer cancel()
	var channels []model.Channel
	if err := db.WithContext(ctx).Select("id", "settings").Where("type = ?", constant.ChannelTypeCPR).Find(&channels).Error; err != nil {
		return "preflight_failed"
	}
	result := h.UpdateTransport(ctx, a)
	for _, ch := range channels {
		var settings struct {
			CPR *struct {
				Profile string `json:"profile"`
			} `json:"cpr"`
		}
		if common.UnmarshalJsonStr(ch.OtherSettings, &settings) == nil && settings.CPR != nil && settings.CPR.Profile == a.Alias {
			cprtransfer.Invalidate(ch.Id)
		}
	}
	return result
}
