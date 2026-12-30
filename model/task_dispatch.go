package model

import "github.com/QuantumNous/new-api/internal/domain"

// TaskDispatch records the origin and reservation before a paid submission.
// Interrupted attempts are matched to a relay receipt by their immutable IDs.
type TaskDispatch struct {
	AttemptID            string `gorm:"primaryKey;size:36"`
	RequestID            string `gorm:"index;size:128"`
	TaskID               string `gorm:"index;size:191"`
	SiteID               int
	OrganizationID       int
	MemberID             int
	UserID               int
	TokenID              int
	ChannelID            int
	SubscriptionID       int
	Reserved             int
	Settlement           string
	PlanID               string
	Funding              string
	Group                string
	Model                string
	Plugin               string
	UpstreamTaskID       string
	State                string `gorm:"index:idx_dispatch_pending,priority:1;size:16"`
	NextCheck            int64  `gorm:"index:idx_dispatch_pending,priority:2"`
	ReceiptStatus        string
	EventID              string
	CreatedAt, UpdatedAt int64
}

func init() {
	for _, owner := range []string{domain.Retail, domain.Enterprise} {
		RegisterDomainTables(owner, &TaskDispatch{})
	}
}
