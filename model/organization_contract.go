package model

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrContractConflict = errors.New("contract version, interval or preview conflict")

type ContractModelOverride struct {
	ContractID   int      `json:"contract_id,omitempty" gorm:"primaryKey;autoIncrement:false"`
	ModelGroupID int      `json:"model_group_id" gorm:"primaryKey;autoIncrement:false"`
	Model        string   `json:"model" gorm:"size:255;not null"`
	ModelKey     []byte   `json:"-" gorm:"size:32;primaryKey;autoIncrement:false"`
	Enabled      bool     `json:"enabled" gorm:"not null"`
	Ratio        *float64 `json:"ratio,omitempty"`
}

// Revision contains the entire executable quote. Its digest is also checked
// by ContractPrice.Validate before a locked quote may be used.
type PriceRevision struct {
	ID        int
	Digest    string `gorm:"size:64;not null;uniqueIndex"`
	Content   string `gorm:"type:text;not null"`
	CreatedAt int64
}

type ContractPriceItem struct {
	ContractID      int    `gorm:"primaryKey;autoIncrement:false"`
	ModelGroupID    int    `gorm:"primaryKey;autoIncrement:false"`
	Model           string `gorm:"size:255;not null"`
	ModelKey        []byte `gorm:"size:32;primaryKey;autoIncrement:false"`
	ChannelID       int    `gorm:"primaryKey;autoIncrement:false"`
	ChannelType     int    `gorm:"primaryKey;autoIncrement:false"`
	PriceRevisionID int    `gorm:"not null;index"`
}

type ContractDraft struct {
	ExpectedVersion int64                   `json:"expected_version"`
	PreviewHash     string                  `json:"preview_hash,omitempty"`
	Mode            string                  `json:"mode"`
	EffectiveAt     int64                   `json:"effective_at"`
	ExpiresAt       int64                   `json:"expires_at"`
	Groups          []ContractGroup         `json:"groups"`
	Overrides       []ContractModelOverride `json:"overrides"`
}

type ContractQuote struct {
	ModelGroupID int           `json:"model_group_id"`
	Price        ContractPrice `json:"price"`
	SampleQuota  *int          `json:"sample_quota,omitempty"`
}

type ContractPreview struct {
	Contract          OrganizationContract    `json:"contract"`
	PreviewHash       string                  `json:"preview_hash,omitempty"`
	Groups            []ContractGroup         `json:"groups"`
	Overrides         []ContractModelOverride `json:"overrides"`
	Prices            []ContractQuote         `json:"prices"`
	PreviousContract  *OrganizationContract   `json:"previous_contract,omitempty"`
	PreviousPrices    []ContractQuote         `json:"previous_prices,omitempty"`
	PreviousGroups    []ContractGroup         `json:"previous_groups,omitempty"`
	PreviousOverrides []ContractModelOverride `json:"previous_overrides,omitempty"`
}

// Calculate the display example outside the publication transaction and hash.
// A sample that needs task-specific usage must not appear as a free request.
func (view *ContractPreview) addSampleQuotas() {
	params := billingexpr.TokenParams{P: 1000, Len: 1000, C: 1000}
	for _, quotes := range [][]ContractQuote{view.Prices, view.PreviousPrices} {
		for i := range quotes {
			price := quotes[i].Price
			if price.TaskUsageBilling {
				continue
			}
			if result, err := price.Settle(params, billingexpr.RequestInput{}); err == nil && result.Clamp == nil {
				quotes[i].SampleQuota = &result.ActualQuotaAfterGroup
			}
		}
	}
}

type contractModel struct {
	GroupID int
	Model   string
}

type contractVariant struct {
	contractModel
	ChannelID   int
	ChannelType int
}

func contractModelKey(name string) []byte {
	sum := sha256.Sum256([]byte(name))
	return sum[:]
}

func contractDetails(tx *gorm.DB, orgID int, current bool) (*ContractPreview, error) {
	query := tx.Where("organization_id = ? AND status = ?", orgID, "published")
	if current {
		now := time.Now().Unix()
		query = query.Where("effective_at <= ? AND expires_at > ?", now, now)
	}
	view := &ContractPreview{Groups: []ContractGroup{}, Overrides: []ContractModelOverride{}, Prices: []ContractQuote{}}
	if err := query.Order("version DESC").Limit(1).Find(&view.Contract).Error; err != nil {
		return nil, err
	}
	if view.Contract.ID == 0 {
		view.Contract.OrganizationID = orgID
		return view, nil
	}
	if err := tx.Where("contract_id = ?", view.Contract.ID).Order("position, model_group_id").Find(&view.Groups).Error; err != nil {
		return nil, err
	}
	if err := tx.Where("contract_id = ?", view.Contract.ID).Order("model_group_id, model_key").Find(&view.Overrides).Error; err != nil {
		return nil, err
	}
	if err := describeContractPrices(tx, view); err != nil {
		return nil, err
	}
	return view, nil
}

// A retired channel or missing rule can remove a previously available price.
// Omit those routes from the comparison, allowing their contract to be replaced.
func describeContractPrices(tx *gorm.DB, view *ContractPreview) error {
	resolver, err := newContractResolver(tx, view.Contract)
	if errors.Is(err, ErrContractPrice) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, terms := range view.Groups {
		if !terms.Enabled {
			continue
		}
		var group ModelGroup
		err := tx.Where("id = ? AND enabled = ?", terms.ModelGroupID, true).Take(&group).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		routes, err := ModelGroupRoutes(tx, group.ID)
		if err != nil {
			return err
		}
		for _, route := range routes {
			price, err := resolver.resolve(OrganizationCandidate{Group: group, Route: route, Contract: view.Contract, Terms: terms})
			if errors.Is(err, ErrContractPrice) {
				continue
			}
			if err != nil {
				return err
			}
			view.Prices = append(view.Prices, ContractQuote{ModelGroupID: group.ID, Price: price})
		}
	}
	return nil
}

func platformContract(actor Actor, orgID int, current bool) (*ContractPreview, error) {
	if err := requirePlatformActor(actor.db(), actor); err != nil {
		return nil, err
	}
	var org Organization
	if err := actor.db().Select("id").Where("id = ?", orgID).Take(&org).Error; err != nil {
		return nil, err
	}
	view, err := contractDetails(actor.db(), orgID, current)
	if err != nil {
		return nil, err
	}
	view.addSampleQuotas()
	return view, nil
}

func LatestContract(actor Actor, orgID int) (*ContractPreview, error) {
	return platformContract(actor, orgID, false)
}

func CurrentContract(actor Actor, orgID int) (*ContractPreview, error) {
	return platformContract(actor, orgID, true)
}

func validContractRatio(ratio *float64) bool {
	return ratio == nil || *ratio >= 0 && !math.IsNaN(*ratio) && !math.IsInf(*ratio, 0)
}

// Lock group definitions in ID order and cover all named models, including
// currently disabled exceptions. IDs and model names must match exactly.
func contractScope(tx *gorm.DB, draft ContractDraft, publishing bool) (map[int]ModelGroupSpec, map[contractModel]*ContractModelOverride, error) {
	ids := make([]int, 0, len(draft.Groups))
	for _, group := range draft.Groups {
		if group.ContractID != 0 || group.ModelGroupID <= 0 || group.Position < 0 || !validContractRatio(group.Ratio) {
			return nil, nil, ErrOrganizationInput
		}
		ids = append(ids, group.ModelGroupID)
	}
	slices.Sort(ids)
	if len(ids) == 0 || len(slices.Compact(ids)) != len(ids) {
		return nil, nil, ErrOrganizationInput
	}
	var groups []ModelGroup
	query := tx.Where("id IN ?", ids).Order("id")
	if publishing {
		query = lockForUpdate(query)
	}
	if err := query.Find(&groups).Error; err != nil {
		return nil, nil, err
	}
	if len(groups) != len(ids) {
		return nil, nil, ErrOrganizationInput
	}
	specs, err := readGroupSpecs(tx, groups)
	if err != nil {
		return nil, nil, err
	}
	byID := make(map[int]ModelGroupSpec, len(groups))
	for _, spec := range specs {
		byID[spec.ID] = spec
	}
	overrides := make(map[contractModel]*ContractModelOverride, len(draft.Overrides))
	for i := range draft.Overrides {
		o := &draft.Overrides[i]
		key := contractModel{o.ModelGroupID, o.Model}
		if o.ContractID != 0 || overrides[key] != nil || !validContractRatio(o.Ratio) || !slices.Contains(byID[o.ModelGroupID].Models, o.Model) {
			return nil, nil, ErrOrganizationInput
		}
		overrides[key] = o
	}
	return byID, overrides, nil
}

func previewContractPrices(tx *gorm.DB, draft ContractDraft, publishing bool) ([]ContractQuote, error) {
	groups, overrides, err := contractScope(tx, draft, publishing)
	if err != nil {
		return nil, err
	}
	if publishing {
		// Serialize a change in provider variant or pricing options with the
		// final read. No transaction here spans a provider request.
		var ids []int
		for _, group := range groups {
			ids = append(ids, group.ChannelIDs...)
		}
		slices.Sort(ids)
		for batch := range slices.Chunk(slices.Compact(ids), 500) {
			var locked []Channel
			if err := lockForUpdate(tx).Select("id").Where("id IN ?", batch).Order("id").Find(&locked).Error; err != nil {
				return nil, err
			}
		}
		keys := append(slices.Clone(modelPricingOptionKeys), "QuotaPerUnit", "quota_setting.pre_consume_multiplier", operation_setting.ToolPriceOptionKey)
		var options []Option
		if err := lockForUpdate(tx).Select(commonKeyCol).Where(commonKeyCol+" IN ?", keys).Order(commonKeyCol).Find(&options).Error; err != nil {
			return nil, err
		}
	}
	pricing, err := newContractPricing(tx)
	if err != nil {
		return nil, err
	}
	prices := []ContractQuote{}
	for _, terms := range draft.Groups {
		if !terms.Enabled {
			continue
		}
		spec := groups[terms.ModelGroupID]
		if !spec.Enabled {
			return nil, ErrOrganizationInput
		}
		routes, err := ModelGroupRoutes(tx, spec.ID)
		if err != nil {
			return nil, err
		}
		covered := make(map[string]bool)
		for _, route := range routes {
			override := overrides[contractModel{spec.ID, route.Model}]
			if override != nil && !override.Enabled {
				continue
			}
			price, err := pricing.quote(spec.ModelGroup, terms, override, route)
			if err != nil {
				return nil, err
			}
			if err := price.Validate(); err != nil {
				return nil, ErrContractPrice
			}
			covered[route.Model] = true
			prices = append(prices, ContractQuote{ModelGroupID: spec.ID, Price: price})
		}
		if draft.Mode == "locked" {
			for _, model := range spec.Models {
				override := overrides[contractModel{spec.ID, model}]
				if !covered[model] && (override == nil || override.Enabled) {
					return nil, ErrContractPrice
				}
			}
		}
	}
	return prices, nil
}

func PreviewContract(actor Actor, orgID int, draft ContractDraft) (*ContractPreview, error) {
	return reviewContract(actor, orgID, draft, false)
}

func PublishContract(actor Actor, orgID int, draft ContractDraft) (*ContractPreview, error) {
	return reviewContract(actor, orgID, draft, true)
}

// Note: .agents/notes/implemented/architecture/2026-12-29-contract-pricing.md
func reviewContract(actor Actor, orgID int, draft ContractDraft, publishing bool) (*ContractPreview, error) {
	if draft.Mode == "" {
		draft.Mode = "locked"
	}
	if orgID <= 0 || draft.ExpectedVersion < 0 || draft.ExpectedVersion == math.MaxInt64 ||
		draft.Mode != "locked" && draft.Mode != "floating" || draft.EffectiveAt < 0 || draft.ExpiresAt <= draft.EffectiveAt {
		return nil, ErrOrganizationInput
	}
	var view *ContractPreview
	err := actor.db().Transaction(func(tx *gorm.DB) error {
		var org Organization
		query := tx
		if publishing {
			query = lockForUpdate(tx)
		}
		if err := query.First(&org, orgID).Error; err != nil {
			return err
		}
		if err := requirePlatformActor(tx, actor); err != nil {
			return err
		}
		previous, err := contractDetails(tx, orgID, false)
		if err != nil {
			return err
		}
		if previous.Contract.Version != draft.ExpectedVersion {
			return ErrContractConflict
		}
		var overlaps int64
		if err := tx.Model(&OrganizationContract{}).Where(
			"organization_id = ? AND status = ? AND effective_at < ? AND expires_at > ?",
			orgID, "published", draft.ExpiresAt, draft.EffectiveAt).Count(&overlaps).Error; err != nil {
			return err
		}
		if overlaps != 0 {
			return ErrContractConflict
		}
		prices, err := previewContractPrices(tx, draft, publishing)
		if err != nil {
			return err
		}
		view = &ContractPreview{
			Contract: OrganizationContract{OrganizationID: orgID, Version: draft.ExpectedVersion + 1, Mode: draft.Mode,
				EffectiveAt: draft.EffectiveAt, ExpiresAt: draft.ExpiresAt, Status: "preview"},
			Groups: slices.Clone(draft.Groups), Overrides: slices.Clone(draft.Overrides), Prices: prices,
			PreviousGroups: previous.Groups, PreviousOverrides: previous.Overrides,
		}
		if previous.Contract.ID != 0 {
			view.PreviousContract = &previous.Contract
			view.PreviousPrices = previous.Prices
		}
		payload, err := common.Marshal(view)
		if err != nil {
			return err
		}
		view.PreviewHash = fmt.Sprintf("%x", sha256.Sum256(payload))
		if !publishing {
			return nil
		}
		if view.PreviewHash != draft.PreviewHash {
			return ErrContractConflict
		}
		result := tx.Model(&Organization{}).Where("id = ? AND policy_version = ?", orgID, org.PolicyVersion).
			UpdateColumn("policy_version", gorm.Expr("policy_version + 1"))
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrContractConflict
		}
		return writePublishedContract(tx, actor, view)
	})
	if err != nil {
		return nil, err
	}
	view.addSampleQuotas()
	return view, nil
}

func writePublishedContract(tx *gorm.DB, actor Actor, view *ContractPreview) error {
	contract := &view.Contract
	contract.Status = "published"
	if err := tx.Create(contract).Error; err != nil {
		return err
	}
	for i := range view.Groups {
		view.Groups[i].ContractID = contract.ID
	}
	if err := tx.CreateInBatches(&view.Groups, 100).Error; err != nil {
		return err
	}
	for i := range view.Overrides {
		o := &view.Overrides[i]
		o.ContractID = contract.ID
		o.ModelKey = contractModelKey(o.Model)
	}
	if len(view.Overrides) > 0 {
		if err := tx.CreateInBatches(&view.Overrides, 100).Error; err != nil {
			return err
		}
	}
	if contract.Mode == "locked" {
		for _, quote := range view.Prices {
			if err := persistLockedPrice(tx, contract.ID, quote); err != nil {
				return err
			}
		}
	}
	return WriteOrganizationAudit(tx, actor, contract.OrganizationID, contract.ID, "contract.publish",
		strconv.FormatInt(contract.Version-1, 10), strconv.FormatInt(contract.Version, 10))
}

func persistLockedPrice(tx *gorm.DB, contractID int, quote ContractQuote) error {
	price := quote.Price
	content, err := common.Marshal(price)
	if err != nil {
		return err
	}
	revision := PriceRevision{Digest: price.Revision, Content: string(content)}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&revision).Error; err != nil {
		return err
	}
	var saved PriceRevision
	if err := tx.Where("digest = ?", price.Revision).Take(&saved).Error; err != nil {
		return err
	}
	if saved.Content != revision.Content {
		return ErrContractPrice
	}
	return tx.Create(&ContractPriceItem{
		ContractID: contractID, ModelGroupID: quote.ModelGroupID, Model: price.Model, ModelKey: contractModelKey(price.Model),
		ChannelID: price.ChannelID, ChannelType: price.ChannelType, PriceRevisionID: saved.ID,
	}).Error
}

type contractResolver struct {
	contract  OrganizationContract
	pricing   *contractPricing
	overrides map[contractModel]*ContractModelOverride
	locked    map[contractVariant]ContractPrice
}

// A locked contract never reads live prices. Missing, malformed or mismatched
// entries have no executable quote, even when the current price is available.
func newContractResolver(db *gorm.DB, contract OrganizationContract) (*contractResolver, error) {
	if contract.ID <= 0 || contract.OrganizationID <= 0 || contract.Status != "published" {
		return nil, ErrContractPrice
	}
	r := &contractResolver{contract: contract, overrides: make(map[contractModel]*ContractModelOverride)}
	var overrides []ContractModelOverride
	if err := db.Where("contract_id = ?", contract.ID).Find(&overrides).Error; err != nil {
		return nil, err
	}
	for i := range overrides {
		o := &overrides[i]
		r.overrides[contractModel{o.ModelGroupID, o.Model}] = o
	}
	switch contract.Mode {
	case "floating":
		pricing, err := newContractPricing(db)
		if err != nil {
			return nil, err
		}
		r.pricing = pricing
	case "locked":
		var rows []struct {
			ModelGroupID, ChannelID, ChannelType int
			Model, Digest, Content               string
		}
		err := db.Table("contract_price_items i").
			Select("i.model_group_id, i.channel_id, i.channel_type, i.model, r.digest, r.content").
			Joins("JOIN price_revisions r ON r.id = i.price_revision_id").
			Where("i.contract_id = ?", contract.ID).Scan(&rows).Error
		if err != nil {
			return nil, err
		}
		var channels []Channel
		ids := db.Model(&ContractPriceItem{}).Select("channel_id").Where("contract_id = ?", contract.ID)
		if err := db.Select("id", "type", "models", "model_mapping", "setting", "settings", "base_url", "published_variant").
			Where("status = ? AND id IN (?)", common.ChannelStatusEnabled, ids).Find(&channels).Error; err != nil {
			return nil, err
		}
		current := make(map[int]Channel, len(channels))
		for _, channel := range channels {
			current[channel.Id] = channel
		}
		r.locked = make(map[contractVariant]ContractPrice, len(rows))
		for _, row := range rows {
			var price ContractPrice
			if common.UnmarshalJsonStr(row.Content, &price) != nil || price.Revision != row.Digest || price.Model != row.Model ||
				price.ChannelID != row.ChannelID || price.ChannelType != row.ChannelType || price.Validate() != nil ||
				!price.MatchesChannel(current[row.ChannelID]) {
				continue
			}
			key := contractVariant{contractModel{row.ModelGroupID, row.Model}, row.ChannelID, row.ChannelType}
			r.locked[key] = price
		}
	default:
		return nil, ErrContractPrice
	}
	return r, nil
}

func (r *contractResolver) resolve(c OrganizationCandidate) (ContractPrice, error) {
	if c.Contract.ID != r.contract.ID || c.Contract.OrganizationID != r.contract.OrganizationID ||
		c.Contract.Version != r.contract.Version || c.Contract.Mode != r.contract.Mode ||
		!c.Group.Enabled || !c.Terms.Enabled || c.Terms.ContractID != r.contract.ID || c.Terms.ModelGroupID != c.Group.ID {
		return ContractPrice{}, ErrContractPrice
	}
	key := contractModel{c.Group.ID, c.Route.Model}
	override := r.overrides[key]
	if override != nil && !override.Enabled {
		return ContractPrice{}, ErrContractPrice
	}
	if r.pricing != nil {
		return r.pricing.quote(c.Group, c.Terms, override, c.Route)
	}
	price, ok := r.locked[contractVariant{key, c.Route.ChannelID, c.Route.ChannelType}]
	if !ok {
		return ContractPrice{}, ErrContractPrice
	}
	return price, nil
}
