package model

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A settlement or refund in organization_ledger is the durable source event.
// Failures and acknowledgements belong to a sink, never to the charge. An
// interrupted run can repeat an insert before seeing its acknowledgement.
type OrganizationLogDelivery struct {
	LedgerID    int    `gorm:"primaryKey;autoIncrement:false"`
	Sink        string `gorm:"size:16;primaryKey"`
	Attempts    int64  `gorm:"not null"`
	RetryAfter  int64  `gorm:"not null"`
	DeliveredAt int64  `gorm:"not null"`
}

type organizationLogSource struct {
	LedgerID, OrganizationID, MemberID, TokenID                                            int
	SiteID, UserID, ModelGroupID, ChannelID, ContractID                                    int
	ContractVersion, CreatedAt, Amount, Charged, Refunded                                  int64
	Kind, OperationID, ChargeID, RequestID, Period, Model, GroupCode, PriceSnapshot, Usage string
}

const organizationLogBatchSize = 100

// Read the two primary tables in one statement. Never join a log database,
// fetch credentials or copy the request body, task metadata or operator reason.
func pendingOrganizationLogs(ctx context.Context, sink string, now int64) ([]organizationLogSource, error) {
	var rows []organizationLogSource
	err := DB.WithContext(ctx).Table("organization_ledger l").
		Select("l.id AS ledger_id,l.organization_id,l.operation_id,l.charge_id,l.request_id,l.kind,l.period,l.member_id,l.token_id,l.created_at,l.amount,"+
			"c.site_id,c.user_id,c.model_group_id,c.channel_id,c.contract_id,c.contract_version,c.model,c.price_snapshot,c.usage,c.charged,c.refunded,g.code AS group_code").
		Joins("LEFT JOIN organization_log_deliveries d ON d.ledger_id=l.id AND d.sink=?", sink).
		Joins("LEFT JOIN organization_charges c ON c.organization_id=l.organization_id AND c.charge_id=l.charge_id AND c.member_id=l.member_id AND c.token_id=l.token_id AND c.period=l.period").
		Joins("LEFT JOIN model_groups g ON g.id=c.model_group_id").
		Where("l.kind IN ? AND (d.ledger_id IS NULL OR (d.delivered_at=0 AND d.retry_after<=?))", []string{OrgSettle, OrgRefund}, now).
		Order("l.id").Limit(organizationLogBatchSize).Scan(&rows).Error
	return rows, err
}

// Realtime segments are part of the final settled amount. A refund has its
// own positive amount and no new token usage. Both keep the original period.
func (r organizationLogSource) project() (Log, error) {
	if r.OrganizationID <= 0 || r.SiteID <= 0 || r.UserID <= 0 || r.MemberID <= 0 || r.ContractID <= 0 || r.ContractVersion <= 0 ||
		r.ModelGroupID <= 0 || r.OperationID == "" || r.ChargeID == "" || r.Amount < 0 || r.Amount > common.MaxQuota ||
		(r.Kind != OrgSettle || r.Amount != r.Charged) && (r.Kind != OrgRefund || r.Amount == 0 || r.Amount > r.Refunded) {
		return Log{}, ErrOrganizationOperation
	}
	var price ContractPrice
	if common.UnmarshalJsonStr(r.PriceSnapshot, &price) != nil || price.Validate() != nil || price.Model != r.Model || price.ChannelID != r.ChannelID {
		return Log{}, ErrContractPrice
	}
	eventID := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d:%s", r.OrganizationID, r.OperationID))))
	requestID := r.RequestID
	if requestID == "" || len(requestID) > 64 {
		requestID = eventID
	}
	row := Log{OrganizationEventID: &eventID, OrganizationID: r.OrganizationID, SiteID: r.SiteID, MemberID: r.MemberID, UserId: r.UserID, TokenId: r.TokenID,
		ContractID: r.ContractID, ContractVersion: r.ContractVersion, ChargeID: r.ChargeID, ModelGroupID: r.ModelGroupID, Group: r.GroupCode, ChannelId: r.ChannelID,
		ModelName: r.Model, CreatedAt: r.CreatedAt, Type: LogTypeConsume, Quota: int(r.Amount), RequestId: requestID}
	other := NewLogOther()
	other.MergePublic(map[string]any{"billing_source": "organization", "billing_mode": price.BillingMode, "billing_period": r.Period,
		"group_ratio": price.Ratio, "ratio_source": price.RatioSource, "price_revision": price.Revision})
	unit := decimal.NewFromFloat(price.QuotaPerUnit)
	other.SetPublic("charged_usd", decimal.NewFromInt(r.Amount).Div(unit).String())
	if r.Kind == OrgRefund {
		row.Type = LogTypeRefund
	} else if r.Usage != "" {
		var usage struct {
			ClientIP   string   `json:"client_ip"`
			BaseQuota  *float64 `json:"base_quota"`
			Prompt     int      `json:"prompt_tokens"`
			Completion int      `json:"completion_tokens"`
			Cache      int      `json:"cache_tokens"`
			Writes     int      `json:"cache_creation_tokens"`
			Images     int      `json:"image_count"`
			Segments   int      `json:"segments"`
			IsStream   bool     `json:"is_stream"`
			Admin      struct {
				Saturation *struct {
					Op       string                `json:"op"`
					Kind     common.QuotaClampKind `json:"kind"`
					Original common.RawMessage     `json:"original"`
					Clamped  int                   `json:"clamped"`
				} `json:"quota_saturation"`
			} `json:"admin_info"`
		}
		if common.UnmarshalJsonStr(r.Usage, &usage) != nil || usage.Prompt < 0 || usage.Completion < 0 || usage.Cache < 0 || usage.Writes < 0 {
			return Log{}, ErrOrganizationOperation
		}
		if usage.BaseQuota != nil && *usage.BaseQuota >= 0 {
			other.SetPublic("base_usd", decimal.NewFromFloat(*usage.BaseQuota).Div(unit).String())
		}
		row.Ip = usage.ClientIP
		row.PromptTokens, row.CompletionTokens = usage.Prompt, usage.Completion
		row.IsStream = usage.IsStream || usage.Segments > 0
		other.SetPublic("cache_tokens", usage.Cache)
		other.SetPublic("cache_write_tokens", usage.Writes)
		if usage.Images > 0 {
			other.SetPublic("image_count", usage.Images)
		}
		if usage.Admin.Saturation != nil {
			other.SetAdmin("quota_saturation", usage.Admin.Saturation)
		}
	}
	row.Other = other.JSONString()
	return row, nil
}

func acknowledgeOrganizationLogs(ctx context.Context, ids []int, sink string, now int64, success bool) error {
	if len(ids) == 0 {
		return nil
	}
	records := make([]OrganizationLogDelivery, len(ids))
	for i, id := range ids {
		records[i] = OrganizationLogDelivery{LedgerID: id, Sink: sink}
	}
	changes := map[string]any{"attempts": gorm.Expr("attempts + 1"), "retry_after": now + 60}
	if success {
		changes["delivered_at"] = now
		changes["retry_after"] = 0
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&records).Error; err != nil {
			return err
		}
		// Concurrent retries must never mark a delivered event as pending.
		return tx.Model(&OrganizationLogDelivery{}).Where("sink=? AND ledger_id IN ? AND delivered_at=0", sink, ids).UpdateColumns(changes).Error
	})
}

// Keep names only on the owner. Resolve exactly the committed revisions in
// a batch. Failure leaves the ledger outbox pending, never a personal lookup.
func enrichOrganizationLogs(ctx context.Context, rows []Log) error {
	if organizationDB == nil || len(rows) == 0 {
		return nil
	}
	ids := make([]int, len(rows))
	for i := range rows {
		ids[i] = rows[i].UserId
	}
	var principals []organizationPrincipal
	if err := DB.WithContext(ctx).Unscoped().Select("id", "organization_id", "revision").Where("id IN ?", ids).Find(&principals).Error; err != nil {
		return err
	}
	revisions := make([]string, len(principals))
	committed := make(map[int]organizationPrincipal, len(principals))
	for i, p := range principals {
		revisions[i] = p.Revision
		committed[p.ID] = p
	}
	var profiles []organizationUser
	if err := organizationDB.WithContext(ctx).Select("user_id", "organization_id", "revision", "username").Where("revision IN ?", revisions).Find(&profiles).Error; err != nil {
		return err
	}
	names := make(map[int]string, len(profiles))
	for _, p := range profiles {
		owner, ok := committed[p.UserID]
		if !ok || owner.OrganizationID != p.OrganizationID || owner.Revision != p.Revision {
			return ErrSiteMismatch
		}
		names[p.UserID] = p.Username
	}
	for i, row := range rows {
		if owner, ok := committed[row.UserId]; ok {
			if owner.OrganizationID != row.OrganizationID || names[row.UserId] == "" {
				return ErrSiteMismatch
			}
			rows[i].Username = names[row.UserId]
		}
	}
	return nil
}

func storeOrganizationLogs(ctx context.Context, rows []Log) error {
	if err := enrichOrganizationLogs(ctx, rows); err != nil {
		return err
	}
	if LOG_DB == nil {
		return errors.New("log store unavailable")
	}
	return LOG_DB.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "organization_event_id"}}, DoNothing: true,
	}).Create(&rows).Error
}

func replayOrganizationLogSink(ctx context.Context, sink string, write func(context.Context, []Log) error) (int, error) {
	now := time.Now().Unix()
	sent := 0
	var failure error
	// Bound the work of a single scheduler pass. Each iteration materializes
	// only a small projection, with no open primary transaction during I/O.
	for range 16 {
		batch, err := pendingOrganizationLogs(ctx, sink, now)
		if err != nil {
			return sent, err
		}
		var rows []Log
		var ids, bad []int
		for _, event := range batch {
			row, err := event.project()
			if err != nil {
				bad = append(bad, event.LedgerID)
				failure = err
				continue
			}
			rows = append(rows, row)
			ids = append(ids, event.LedgerID)
		}
		if err := acknowledgeOrganizationLogs(ctx, bad, sink, now, false); err != nil {
			return sent, err
		}
		if len(ids) > 0 {
			writeErr := write(ctx, rows)
			if err := acknowledgeOrganizationLogs(ctx, ids, sink, now, writeErr == nil); err != nil {
				return sent, err
			}
			if writeErr != nil {
				return sent, writeErr
			}
			sent += len(ids)
		}
		if len(batch) < organizationLogBatchSize {
			break
		}
	}
	return sent, failure
}

// ReplayOrganizationLogs can run after a restart or a lost acknowledgement.
// The SQL log database and the optional ClickHouse mirror advance independently.
func ReplayOrganizationLogs(ctx context.Context) (int, error) {
	sent, err := replayOrganizationLogSink(ctx, "sql", storeOrganizationLogs)
	if err != nil {
		err = errors.New("organization SQL log delivery failed")
	}
	if endpoint := os.Getenv("ORGANIZATION_CLICKHOUSE_URL"); endpoint != "" {
		mirror := &organizationClickHouse{endpoint: endpoint}
		n, mirrorErr := replayOrganizationLogSink(ctx, "clickhouse", mirror.store)
		sent += n
		if mirrorErr != nil {
			err = errors.Join(err, errors.New("organization ClickHouse log delivery failed"))
		}
	}
	return sent, err
}
