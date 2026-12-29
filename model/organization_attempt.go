package model

import (
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Only the initially authorized variants can be used by retries. A provider
// change invalidates a variant, while a platform price change leaves it intact.
type attemptSnapshot struct {
	InitialGroup int             `json:"initial_group"`
	CrossGroup   bool            `json:"cross_group"`
	Prices       []ContractQuote `json:"prices"`
}

func (charge *OrganizationCharge) PriceForAttempt(candidate OrganizationCandidate) (ContractPrice, error) {
	var snapshot attemptSnapshot
	if charge.ContractID != candidate.Contract.ID || charge.ContractVersion != candidate.Contract.Version ||
		charge.OrganizationID != candidate.Contract.OrganizationID || charge.Model != candidate.Route.Model ||
		common.UnmarshalJsonStr(charge.CandidatesSnapshot, &snapshot) != nil || snapshot.InitialGroup <= 0 ||
		snapshot.InitialGroup != candidate.Group.ID && !(snapshot.CrossGroup && candidate.CrossGroupRetry) {
		return ContractPrice{}, ErrContractPrice
	}
	for _, entry := range snapshot.Prices {
		p := entry.Price
		if entry.ModelGroupID == candidate.Group.ID && p.Model == charge.Model && p.ChannelID == candidate.Route.ChannelID &&
			p.ChannelType == candidate.Route.ChannelType && p.Variant == candidate.Price.Variant && p.Validate() == nil {
			return p, nil
		}
	}
	return ContractPrice{}, ErrContractPrice
}

func validateChargeAttempt(tx *gorm.DB, charge *OrganizationCharge, first bool) error {
	site := Site{ID: charge.SiteID, Kind: SiteOrganization, OrganizationID: &charge.OrganizationID, Status: "active"}
	binding, err := ResolveSiteUser(tx, &site, charge.UserID)
	if err != nil || binding.MemberID != charge.MemberID {
		return ErrSiteMismatch
	}
	candidates, err := OrganizationCandidates(tx, &site, charge.UserID, charge.TokenID, charge.Model, "")
	if err != nil {
		return err
	}
	var selected *OrganizationCandidate
	for i := range candidates {
		c := &candidates[i]
		if c.Contract.ID == charge.ContractID && c.Contract.Version == charge.ContractVersion && c.Group.ID == charge.ModelGroupID && c.Route.ChannelID == charge.ChannelID {
			selected = c
			break
		}
	}
	if selected == nil {
		return ErrSiteMismatch
	}
	if first {
		snapshot := attemptSnapshot{InitialGroup: selected.Group.ID, CrossGroup: selected.CrossGroupRetry}
		for _, candidate := range candidates {
			if snapshot.CrossGroup || candidate.Group.ID == selected.Group.ID {
				snapshot.Prices = append(snapshot.Prices, ContractQuote{ModelGroupID: candidate.Group.ID, Price: candidate.Price})
			}
		}
		data, err := common.Marshal(snapshot)
		if err != nil {
			return err
		}
		charge.CandidatesSnapshot = string(data)
	}
	price, err := charge.PriceForAttempt(*selected)
	if err != nil || price.Revision != charge.Price.Revision {
		return ErrContractPrice
	}
	return nil
}
