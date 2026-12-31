package publication

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

type PolicyRelease struct {
	Version   int64  `gorm:"primaryKey;autoIncrement:false" json:"version"`
	Checksum  string `json:"checksum"`
	ExpiresAt int64  `json:"expires_at"`
	ActorID   int    `json:"actor_id"`
	RequestID string `json:"request_id"`
}
type PolicyDelivery struct {
	Version   int64  `gorm:"primaryKey;autoIncrement:false" json:"version"`
	Target    string `gorm:"primaryKey" json:"target"`
	Checksum  string `json:"checksum"`
	Body      []byte `json:"-"`
	Attempts  int    `json:"attempts"`
	Status    int    `json:"status"`
	AppliedAt int64  `json:"applied_at"`
}

func init() { model.RegisterDomainTables(domain.Platform, &PolicyRelease{}, &PolicyDelivery{}) }

type Approval struct {
	ExpectedVersion int64  `json:"expected_version"`
	Checksum        string `json:"checksum"`
	RollbackTo      int64  `json:"rollback_to,omitempty"`
}
type Preview struct {
	Approval
	Active   PolicyRelease    `json:"latest"`
	Delivery []PolicyDelivery `json:"delivery"`
	Draft    []Snapshot       `json:"draft"`
}

var ErrConflict = errors.New("policy changed")
var subscribers = []string{domain.Relay, domain.Retail, domain.Enterprise}

func draft(tx *gorm.DB) ([]Snapshot, error) {
	var rows []model.Channel
	if err := tx.Omit("key").Where("status = ?", common.ChannelStatusEnabled).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	groups, err := model.ListModelGroups(tx)
	if err != nil {
		return nil, err
	}
	catalog, err := model.ReadPermissionCatalog(tx)
	if err != nil {
		return nil, err
	}
	supported := map[int]bool{}
	for _, row := range rows {
		if err := PrepareChannel(&row); err != nil {
			return nil, fmt.Errorf("channel %d: %w", row.Id, err)
		}
		if err := row.ValidateSettings(); err != nil {
			return nil, fmt.Errorf("channel %d: %w", row.Id, err)
		}
		supported[row.Id] = true
	}
	enabledModels := catalog.EnabledChannelModels(rows)
	for i := range groups {
		groups[i].Models = slices.DeleteFunc(groups[i].Models, func(name string) bool { return !enabledModels[name] })
		groups[i].ChannelIDs = slices.DeleteFunc(groups[i].ChannelIDs, func(id int) bool { return !supported[id] })
	}
	var result []Snapshot
	for _, target := range subscribers {
		s := Snapshot{Target: target}
		if target != domain.Relay {
			s.Catalog = catalog
			s.Groups = groups
			s.Options, err = model.PublishedOptions(tx, target == domain.Retail)
			if err != nil {
				return nil, err
			}
		}
		for _, row := range rows {
			c := projectChannel(row, target)
			s.Channels = append(s.Channels, c)
		}
		result = append(result, s)
	}
	return result, nil
}

func preview(tx *gorm.DB, rollback int64) (Preview, error) {
	var p Preview
	if err := tx.Order("version DESC").Limit(1).Find(&p.Active).Error; err != nil {
		return p, err
	}
	p.ExpectedVersion = p.Active.Version
	if err := tx.Omit("body").Where("version = ?", p.ExpectedVersion).Order("target").Find(&p.Delivery).Error; err != nil {
		return p, err
	}
	p.RollbackTo = rollback
	if rollback == 0 {
		var err error
		p.Draft, err = draft(tx)
		if err != nil {
			return p, err
		}
	} else {
		if rollback < 1 || rollback >= p.ExpectedVersion {
			return p, ErrConflict
		}
		for _, target := range subscribers {
			var row PolicyDelivery
			if err := tx.Where("version = ? AND target = ?", rollback, target).Take(&row).Error; err != nil {
				return p, err
			}
			var s Snapshot
			var e envelope
			if common.Unmarshal(row.Body, &e) != nil || checksum(e.Payload) != row.Checksum || common.DecodeStrictJSON(bytes.NewReader(e.Payload), &s) != nil || s.validate(target) != nil || s.Target != target || s.Version != rollback {
				return p, errInvalid
			}
			s.Version, s.ExpiresAt = 0, 0
			p.Draft = append(p.Draft, s)
		}
	}
	raw, err := common.Marshal(p.Draft)
	if err != nil {
		return p, err
	}
	p.Checksum = checksum(raw)
	return p, nil
}

func Inspect(db *gorm.DB, rollback int64) (p Preview, err error) {
	err = db.Transaction(func(tx *gorm.DB) error {
		var e error
		p, e = preview(tx, rollback)
		// Bind approval to the complete draft but never display configured
		// proxy credentials, headers or provider configuration in a preview.
		for _, snapshot := range p.Draft {
			for i := range snapshot.Channels {
				snapshot.Channels[i].Execution = nil
			}
		}
		return e
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return
}

func Publish(db *gorm.DB, actor int, requestID string, input Approval) (PolicyRelease, error) {
	var release PolicyRelease
	if actor <= 0 || requestID == "" || domain.Current() != domain.Platform {
		return release, errInvalid
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		p, err := preview(tx, input.RollbackTo)
		if err != nil {
			return err
		}
		if p.Approval != input {
			return ErrConflict
		}
		release = PolicyRelease{Version: p.ExpectedVersion + 1, ExpiresAt: time.Now().Add(24 * time.Hour).Unix(), Checksum: p.Checksum, ActorID: actor, RequestID: requestID}
		if err := tx.Create(&release).Error; err != nil {
			return err
		}
		for _, s := range p.Draft {
			s.Version, s.ExpiresAt = release.Version, release.ExpiresAt
			if err := s.validate(s.Target); err != nil {
				return err
			}
			payload, err := common.Marshal(s)
			if err != nil {
				return err
			}
			e := envelope{checksum(payload), payload}
			b, err := common.Marshal(e)
			if err != nil || len(b) > 32<<20 {
				return errInvalid
			}
			delivery := PolicyDelivery{Version: s.Version, Target: s.Target, Checksum: e.Checksum, Body: b}
			if err := tx.Create(&delivery).Error; err != nil {
				return err
			}
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	return release, err
}

func deliver(ctx context.Context, d PolicyDelivery) int {
	// Never forward a queued release from an incompatible installation.
	var e envelope
	var s Snapshot
	if common.DecodeStrictJSON(bytes.NewReader(d.Body), &e) != nil || e.Checksum != d.Checksum || checksum(e.Payload) != d.Checksum ||
		common.DecodeStrictJSON(bytes.NewReader(e.Payload), &s) != nil || s.Version != d.Version || s.Target != d.Target {
		return http.StatusConflict
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := mesh.Do(ctx, d.Target, "/configuration/apply", d.Body)
	if err != nil {
		return http.StatusServiceUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode
	}
	var ack Receipt
	if common.DecodeJsonBody(io.LimitReader(resp.Body, 4096), &ack) != nil || ack.Version != d.Version || ack.Checksum != d.Checksum {
		return http.StatusBadGateway
	}
	return http.StatusOK
}

func dispatch(ctx context.Context) error {
	db := model.DB.WithContext(ctx)
	var pending []PolicyDelivery
	latest := db.Model(&PolicyRelease{}).Select("MAX(version)").Where("expires_at > ?", time.Now().Unix())
	if err := db.Where("version = (?) AND applied_at = 0", latest).Find(&pending).Error; err != nil {
		return err
	}
	var wg sync.WaitGroup
	failures := make(chan error, len(pending))
	for _, d := range pending {
		wg.Go(func() {
			code := deliver(ctx, d)
			updates := map[string]any{"attempts": gorm.Expr("attempts + 1"), "status": code}
			if code == http.StatusOK {
				updates["applied_at"] = time.Now().Unix()
			}
			if err := db.Model(&d).Updates(updates).Error; err != nil {
				failures <- err
			}
		})
	}
	wg.Wait()
	close(failures)
	return <-failures
}

// Retry only the newest complete version. Receivers reject stale deliveries
// and return the same acknowledgement if the previous response was lost.
func Run(ctx context.Context) error {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		if err := dispatch(ctx); err != nil && ctx.Err() == nil {
			common.SysError(common.LogText("configuration delivery failed: %s", err.Error()))
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}
