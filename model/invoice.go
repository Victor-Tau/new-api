package model

import (
	"database/sql"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	InvoicePending        = "pending"
	InvoiceIssued         = "issued"
	InvoiceRejected       = "rejected"
	InvoiceWithdrawn      = "withdrawn"
	invoiceMinimumOption  = "InvoiceMinimumCNY"
	defaultInvoiceMinimum = "500"
)

var (
	invoiceMinimumPattern = regexp.MustCompile(`^[0-9]{1,10}(\.[0-9]{1,2})?$`)
	invoiceTaxIDPattern   = regexp.MustCompile(`^[A-Za-z0-9]{15,20}$`)
	invoiceNumberPattern  = regexp.MustCompile(`^([0-9]{8}|[0-9]{20})$`)
	errInvoiceState       = common.NewMessage("Invoice request unavailable or already processed")
	errInvoiceVersion     = common.NewMessage("Your invoice balance changed. Review the new balance and submit again.")
	errInvoiceAmount      = common.NewMessage("The amount is below the invoice minimum or exceeds the available balance")
	errInvoiceCoverage    = common.NewMessage("Verified payments no longer cover all issued and pending invoices")
	errInvoiceDuplicate   = common.NewMessage("This invoice number is already in use")
)

type Invoice struct {
	ID            int    `json:"id"`
	UserID        int    `json:"user_id" gorm:"not null;index:idx_invoice_account_status,priority:1"`
	AmountCents   int64  `json:"amount_cents" gorm:"not null;check:amount_cents > 0"`
	TitleType     string `json:"title_type" gorm:"not null"`
	Title         string `json:"title" gorm:"not null"`
	TaxID         string `json:"tax_id"`
	Email         string `json:"email"`
	Status        string `json:"status" gorm:"not null;index;index:idx_invoice_account_status,priority:2;check:status IN ('pending','issued','rejected','withdrawn')"`
	CreatedAt     int64  `json:"created_at"`
	ReviewedAt    int64  `json:"reviewed_at"`
	ReviewerID    int    `json:"reviewer_id"`
	Reason        string `json:"reason"`
	InvoiceNumber string `json:"invoice_number" gorm:"uniqueIndex:idx_invoice_number,where:invoice_number <> ''"`
	HasPDF        bool   `json:"has_pdf" gorm:"not null"`
	DownloadedAt  int64  `json:"-"`
	ConfirmedAt   int64  `json:"confirmed_at"`
}

// Keep file bytes out of record queries and enforce one immutable file per request.
type InvoiceFile struct {
	InvoiceID int    `gorm:"primaryKey;autoIncrement:false"`
	PDF       []byte `gorm:"type:bytea;not null;check:octet_length(pdf) BETWEEN 1 AND 5242880" json:"-"`
}

type InvoiceBalance struct {
	PaidCents      int64  `json:"paid_cents"`
	IssuedCents    int64  `json:"issued_cents"`
	PendingCents   int64  `json:"pending_cents"`
	AvailableCents int64  `json:"available_cents"`
	MinimumCents   int64  `json:"minimum_cents"`
	Version        string `json:"version"`
}

func parseInvoiceMinimum(raw string) (int64, error) {
	if invoiceMinimumPattern.MatchString(raw) {
		if amount, err := decimal.NewFromString(raw); err == nil && amount.IsPositive() {
			return amount.Shift(2).IntPart(), nil
		}
	}
	return 0, common.NewMessage("Enter a positive invoice minimum in CNY with up to two decimal places")
}

// Note: .agents/notes/implemented/feature/2026-12-29-invoice-reservations.md
func invoiceBalance(tx *gorm.DB, userID int) (InvoiceBalance, error) {
	var b InvoiceBalance
	common.OptionMapRWMutex.RLock()
	raw, set := common.OptionMap[invoiceMinimumOption]
	common.OptionMapRWMutex.RUnlock()
	if !set {
		raw = defaultInvoiceMinimum
	}
	var err error
	b.MinimumCents, err = parseInvoiceMinimum(raw)
	if err != nil {
		return b, err
	}
	b.PaidCents, err = invoicePayments(tx, userID)
	if err != nil {
		return b, err
	}

	var latestID int
	err = tx.Model(&Invoice{}).Where("user_id = ?", userID).
		Select(`COALESCE(MAX(id), 0),
			COALESCE(SUM(CASE WHEN status = ? THEN amount_cents ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = ? THEN amount_cents ELSE 0 END), 0)`, InvoiceIssued, InvoicePending).
		Row().Scan(&latestID, &b.IssuedCents, &b.PendingCents)
	if err != nil {
		return b, err
	}
	for _, cents := range []int64{b.PaidCents, b.PendingCents, b.IssuedCents} {
		if cents < 0 || cents > common.MaxWalletQuota {
			return b, errors.New("invoice totals outside safe integer range")
		}
	}
	b.AvailableCents = max(0, b.unreserved())
	// Include closed requests so withdrawing a request cannot make an old
	// form valid again even when the amounts return to their previous values.
	b.Version = fmt.Sprintf("%d/%d/%d/%d/%d/%d", userID, latestID, b.PaidCents, b.IssuedCents, b.PendingCents, b.MinimumCents)
	return b, nil
}

func (b InvoiceBalance) unreserved() int64 {
	return b.PaidCents - b.IssuedCents - b.PendingCents
}

func GetInvoiceBalance(userID int) (InvoiceBalance, error) {
	// Read payments and reservations from the same snapshot without
	// blocking checkout or a finance review.
	var balance InvoiceBalance
	err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		balance, err = invoiceBalance(tx, userID)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return balance, err
}

type InvoiceApplication struct {
	AmountCents int64  `json:"amount_cents"`
	TitleType   string `json:"title_type"`
	Title       string `json:"title"`
	TaxID       string `json:"tax_id"`
	Email       string `json:"email"`
	Version     string `json:"version"`
}

func (a *InvoiceApplication) validate() error {
	a.Title = strings.TrimSpace(a.Title)
	a.Email = strings.TrimSpace(a.Email)
	a.TaxID = strings.TrimSpace(a.TaxID)
	if a.TitleType != "individual" && a.TitleType != "company" && a.TitleType != "organization" ||
		a.Title == "" || utf8.RuneCountInString(a.Title) > 200 || strings.IndexFunc(a.Title, unicode.IsControl) >= 0 {
		return common.NewMessage("Enter a valid invoice title and title type")
	}
	if (a.TitleType == "company" || a.TaxID != "") && !invoiceTaxIDPattern.MatchString(a.TaxID) {
		return common.NewMessage("Enter a tax ID with 15 to 20 letters or digits")
	}
	a.TaxID = strings.ToUpper(a.TaxID)
	if a.Email != "" {
		address, err := mail.ParseAddress(a.Email)
		if err != nil || address.Address != a.Email || len(a.Email) > 254 {
			return common.NewMessage("Enter a valid email address")
		}
	}
	return nil
}

// Serialize reservations and financial reviews with Stripe receipt writes.
// Never debit or credit the wallet for invoice operations.
func withInvoiceAccount(userID int, fn func(*gorm.DB) error) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).Select("id").Where("id = ?", userID).Take(&User{}).Error; err != nil {
			return err
		}
		return fn(tx)
	})
}

func ApplyInvoice(userID int, a InvoiceApplication) error {
	if err := a.validate(); err != nil {
		return err
	}
	return withInvoiceAccount(userID, func(tx *gorm.DB) error {
		b, err := invoiceBalance(tx, userID)
		if err != nil {
			return err
		}
		if a.Version != b.Version {
			return errInvoiceVersion
		}
		if a.AmountCents < b.MinimumCents || a.AmountCents > b.AvailableCents {
			return errInvoiceAmount
		}
		return tx.Create(&Invoice{
			UserID: userID, AmountCents: a.AmountCents, TitleType: a.TitleType, Title: a.Title,
			TaxID: a.TaxID, Email: a.Email, Status: InvoicePending,
		}).Error
	})
}

func invoiceTransition(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errInvoiceState
	}
	return nil
}

func WithdrawInvoice(userID, id int) error {
	return invoiceTransition(DB.Model(&Invoice{}).
		Where("id = ? AND user_id = ? AND status = ?", id, userID, InvoicePending).
		Update("status", InvoiceWithdrawn))
}

func RejectInvoice(reviewerID, id int, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" || utf8.RuneCountInString(reason) > 500 || strings.ContainsRune(reason, 0) {
		return common.NewMessage("Enter a reason for returning the invoice request (up to 500 characters)")
	}
	return invoiceTransition(DB.Model(&Invoice{}).Where("id = ? AND status = ?", id, InvoicePending).
		Updates(map[string]any{"status": InvoiceRejected, "reason": reason, "reviewer_id": reviewerID, "reviewed_at": common.GetTimestamp()}))
}

func IssueInvoice(reviewerID, id int, number string, pdf []byte) error {
	number = strings.TrimSpace(number)
	if number != "" && !invoiceNumberPattern.MatchString(number) {
		return common.NewMessage("Invoice numbers must contain 8 or 20 digits")
	}
	var request Invoice
	if err := DB.Select("user_id").Where("id = ? AND status = ?", id, InvoicePending).Take(&request).Error; err != nil {
		return err
	}
	return withInvoiceAccount(request.UserID, func(tx *gorm.DB) error {
		// Lock this request before recomputing so a simultaneous withdrawal
		// or rejection cannot release its reservation during the review.
		if err := lockForUpdate(tx).Where("id = ? AND status = ?", id, InvoicePending).Take(&request).Error; err != nil {
			return err
		}
		b, err := invoiceBalance(tx, request.UserID)
		if err != nil {
			return err
		}
		if b.unreserved() < 0 {
			return errInvoiceCoverage
		}
		err = tx.Model(&request).Updates(map[string]any{
			"status": InvoiceIssued, "reviewer_id": reviewerID, "reviewed_at": common.GetTimestamp(),
			"invoice_number": number, "has_pdf": pdf != nil,
		}).Error
		if pg, ok := errors.AsType[*pgconn.PgError](err); ok && pg.Code == "23505" && pg.ConstraintName == "idx_invoice_number" {
			return errInvoiceDuplicate
		}
		// SQLite reports the unique column rather than the index name.
		if tx.Dialector.Name() == "sqlite" {
			var cause interface {
				error
				Code() int
			}
			if errors.As(err, &cause) && cause.Code() == 2067 && strings.Contains(cause.Error(), "UNIQUE constraint failed: invoices.invoice_number (") {
				return errInvoiceDuplicate
			}
		}
		if err != nil || pdf == nil {
			return err
		}
		return tx.Create(&InvoiceFile{InvoiceID: id, PDF: pdf}).Error
	})
}

func AttachInvoicePDF(id int, pdf []byte) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		err := invoiceTransition(tx.Model(&Invoice{}).Where("id = ? AND status = ? AND NOT has_pdf", id, InvoiceIssued).Update("has_pdf", true))
		if err != nil {
			return err
		}
		return tx.Create(&InvoiceFile{InvoiceID: id, PDF: pdf}).Error
	})
}

func DownloadInvoicePDF(userID, id int) ([]byte, error) {
	var file InvoiceFile
	err := DB.Transaction(func(tx *gorm.DB) error {
		owned := tx.Model(&Invoice{}).Select("id").Where("id = ? AND user_id = ? AND status = ? AND has_pdf", id, userID, InvoiceIssued)
		if err := tx.Where("invoice_id IN (?)", owned).Take(&file).Error; err != nil {
			return err
		}
		return tx.Model(&Invoice{}).Where("id = ? AND downloaded_at = 0", id).Update("downloaded_at", common.GetTimestamp()).Error
	})
	if err != nil {
		return nil, err
	}
	return file.PDF, nil
}

func ConfirmInvoicePDF(userID, id int) error {
	return invoiceTransition(DB.Model(&Invoice{}).
		Where("id = ? AND user_id = ? AND status = ? AND has_pdf AND downloaded_at > 0", id, userID, InvoiceIssued).
		Update("confirmed_at", gorm.Expr("CASE WHEN confirmed_at = 0 THEN ? ELSE confirmed_at END", common.GetTimestamp())))
}

func unconfirmedInvoices(db *gorm.DB) *gorm.DB {
	return db.Where("status = ? AND has_pdf AND confirmed_at = 0", InvoiceIssued)
}

type InvoiceCounts struct {
	Pending     int64 `json:"pending"`
	Unconfirmed int64 `json:"unconfirmed"`
}

func GetInvoiceCounts(userID int, admin bool) (InvoiceCounts, error) {
	var counts InvoiceCounts
	err := unconfirmedInvoices(DB.Model(&Invoice{}).Where("user_id = ?", userID)).Count(&counts.Unconfirmed).Error
	if err == nil && admin {
		err = DB.Model(&Invoice{}).Where("status = ?", InvoicePending).Count(&counts.Pending).Error
	}
	return counts, err
}

func ListInvoices(userID int, admin bool, status string, page *common.PageInfo) error {
	db := DB.Model(&Invoice{})
	if !admin {
		db = db.Where("user_id = ?", userID)
	}
	switch status {
	case "":
	case InvoiceIssued, InvoicePending, InvoiceRejected, InvoiceWithdrawn:
		db = db.Where("status = ?", status)
	case "unconfirmed":
		db = unconfirmedInvoices(db)
	default:
		return common.NewMessage("Invalid parameters")
	}
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return err
	}
	var records []Invoice
	if err := db.Order("id DESC").Offset(page.GetStartIdx()).Limit(page.GetPageSize()).Find(&records).Error; err != nil {
		return err
	}
	page.SetTotal(int(total))
	page.SetItems(records)
	return nil
}
