package model

import (
	"bytes"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"golang.org/x/text/unicode/norm"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	SitePlatform        = "platform"
	SiteRetail          = "retail"
	SiteOrganization    = "organization"
	AccountPersonal     = "personal"
	AccountOrganization = "organization"
	MemberPending       = "pending"
	MemberActive        = "active"
	MemberDisabled      = "disabled"
)

var (
	ErrInvalidSitePath  = errors.New("invalid site path")
	ErrSitePathConflict = errors.New("site path unavailable")
)

// PathKey binds bytes on both reads and writes. A string would inherit the
// database collation and could match another tenant's prefix.
type Site struct {
	ID             int     `json:"id"`
	Kind           string  `gorm:"size:24;not null" json:"kind"`
	SystemKey      *string `gorm:"size:24;uniqueIndex" json:"-"`
	PathKey        []byte  `gorm:"size:128;not null;uniqueIndex" json:"-"`
	OrganizationID *int    `gorm:"uniqueIndex" json:"organization_id,omitempty"`
	Status         string  `gorm:"size:16;not null" json:"status"`
	Version        int64   `gorm:"not null;default:1" json:"version"`
}

type Organization struct {
	ID              int
	Name            string `gorm:"size:128;not null"`
	Status          string `gorm:"size:16;not null"`
	AdminMemberID   *int
	BillingTimezone string `gorm:"size:64;not null;default:Asia/Shanghai"`
	MaxConcurrent   int
	RPM             int
	TPM             int
	PolicyVersion   int64 `gorm:"not null;default:1"`
	CreatedAt       int64
}

type OrganizationMember struct {
	ID             int
	OrganizationID int    `gorm:"not null;index"`
	UserID         int    `gorm:"not null;uniqueIndex"`
	Status         string `gorm:"size:16;not null;default:pending"`
	LimitType      string `gorm:"size:16;not null;default:monthly"`
	LimitQuota     int64  `gorm:"not null;default:0"`
	MaxConcurrent  int    `gorm:"not null;default:0"`
	RPM            int    `gorm:"not null;default:0"`
	TPM            int    `gorm:"not null;default:0"`
	Version        int64  `gorm:"not null;default:1"`
	CreatedAt      int64
}

type OrganizationMemberGroup struct {
	OrganizationID int `gorm:"primaryKey;autoIncrement:false"`
	MemberID       int `gorm:"primaryKey;autoIncrement:false"`
	ModelGroupID   int `gorm:"primaryKey;autoIncrement:false"`
}

type OrganizationAudit struct {
	ID             int
	OrganizationID int    `gorm:"not null;index:idx_org_audit_time"`
	ActorID        int    `gorm:"not null"`
	SiteID         int    `gorm:"not null"`
	Action         string `gorm:"not null;size:64"`
	TargetID       int
	BeforeValue    string `gorm:"type:text"`
	AfterValue     string `gorm:"type:text"`
	Reason         string `gorm:"size:512"`
	RequestID      string `gorm:"size:128;index"`
	CreatedAt      int64  `gorm:"index:idx_org_audit_time"`
}

func NormalizeSitePath(raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", ErrInvalidSitePath
	}
	key := norm.NFC.String(raw)
	key = strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, key)
	if key == "" || utf8.RuneCountInString(key) > 32 || key[0] == '-' || key[len(key)-1] == '-' {
		return "", ErrInvalidSitePath
	}
	for _, r := range key {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || unicode.Is(unicode.Han, r)) {
			return "", ErrInvalidSitePath
		}
	}
	return key, nil
}

// Some drivers encode a nil []byte as an empty blob. Require canonical,
// nonempty bytes before insertion even when the column is NOT NULL.
func (s *Site) BeforeCreate(_ *gorm.DB) error {
	key, err := NormalizeSitePath(string(s.PathKey))
	if err != nil || key != string(s.PathKey) {
		return ErrInvalidSitePath
	}
	if s.Kind == SiteOrganization {
		_, err = OrganizationPath(key, nil)
	}
	return err
}

func OrganizationPath(raw string, routes []string) (string, error) {
	key, err := NormalizeSitePath(raw)
	if err != nil {
		return "", err
	}
	switch key {
	case SitePlatform, SiteRetail, "api", "v1", "v1beta", "pg", "mj", "dashboard", "oauth", "assets":
		return "", ErrSitePathConflict
	}
	for _, route := range routes {
		first, _, _ := strings.Cut(strings.TrimPrefix(route, "/"), "/")
		if root, err := NormalizeSitePath(first); err == nil && key == root {
			return "", ErrSitePathConflict
		}
	}
	return key, nil
}

func SiteByPath(db *gorm.DB, key string) (*Site, error) {
	var site Site
	if err := db.Where("path_key = ?", []byte(key)).Take(&site).Error; err != nil {
		return nil, err
	}
	return &site, nil
}

func migrateSites(db *gorm.DB, retailPath string) error {
	if err := db.AutoMigrate(&Site{}, &Organization{}, &OrganizationMember{}, &organizationPrincipal{}, &OrganizationMemberGroup{}, &OrganizationAudit{}, &OrganizationWallet{}, &ModelGroup{}, &ModelGroupModel{}, &ModelGroupChannel{}, &OrganizationContract{}, &ContractGroup{}, &ContractModelOverride{}, &ContractPriceItem{}, &PriceRevision{}, &MemberUsagePeriod{}, &OrganizationCharge{}, &OrganizationLedger{}, &OrganizationLogDelivery{}); err != nil {
		return err
	}
	return registerSystemSites(db, retailPath)
}

func registerSystemSites(db *gorm.DB, retailPath string) error {
	if retailPath == "" {
		retailPath = SiteRetail
	}
	key, err := NormalizeSitePath(retailPath)
	if err != nil {
		return err
	}
	if key != SiteRetail {
		if _, err = OrganizationPath(key, nil); err != nil {
			return err
		}
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		for _, kind := range []string{SitePlatform, SiteRetail} {
			path := kind
			if kind == SiteRetail {
				path = key
			}
			site := Site{Kind: kind, SystemKey: &kind, PathKey: []byte(path), Status: "active"}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&site).Error; err != nil {
				return err
			}
			var existing Site
			if err := tx.Where("system_key = ?", kind).Take(&existing).Error; err != nil {
				return err
			}
			if existing.Kind != kind || existing.OrganizationID != nil || !bytes.Equal(existing.PathKey, site.PathKey) {
				return ErrSitePathConflict
			}
		}
		return nil
	})
	if err == nil {
		common.SetRetailSitePath(key)
	}
	return err
}

// createOrganizationSite reserves the path before the caller inserts the
// initial member and wallet. All writes use the caller's transaction.
func createOrganizationSite(tx *gorm.DB, name, raw string, routes []string) (*Site, error) {
	key, err := OrganizationPath(raw, routes)
	if err != nil {
		return nil, err
	}
	org := Organization{Name: name, Status: "active"}
	if err := tx.Create(&org).Error; err != nil {
		return nil, err
	}
	site := Site{Kind: SiteOrganization, OrganizationID: &org.ID, PathKey: []byte(key), Status: "active"}
	result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&site)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected != 1 || site.ID == 0 {
		return nil, ErrSitePathConflict
	}
	return &site, nil
}
