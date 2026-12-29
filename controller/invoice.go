package controller

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func invoiceResponse(c *gin.Context, data any, err error) {
	if err == nil {
		common.ApiSuccess(c, data)
	} else if msg, ok := errors.AsType[*common.Message](err); ok {
		common.ApiError(c, msg)
	} else if errors.Is(err, gorm.ErrRecordNotFound) {
		common.ApiErrorT(c, "Invoice request unavailable or already processed")
	} else {
		common.ApiErrorT(c, "Unable to process the invoice request. Please try again later.")
	}
}

func GetInvoiceBalance(c *gin.Context) {
	id := c.GetInt("id")
	if err := reconcileStripeInvoicePayments(c.Request.Context(), id); err != nil {
		invoiceResponse(c, nil, err)
		return
	}
	data, err := model.GetInvoiceBalance(id)
	invoiceResponse(c, data, err)
}

func GetInvoiceCounts(c *gin.Context) {
	counts, err := model.GetInvoiceCounts(c.GetInt("id"), c.GetInt("role") >= common.RoleAdminUser)
	invoiceResponse(c, counts, err)
}

func ListInvoices(c *gin.Context)      { listInvoices(c, false) }
func AdminListInvoices(c *gin.Context) { listInvoices(c, true) }

func listInvoices(c *gin.Context, admin bool) {
	page := common.GetPageQuery(c)
	if page.Page < 1 || page.Page > 1<<31-1 || page.PageSize < 1 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	err := model.ListInvoices(c.GetInt("id"), admin, c.Query("status"), page)
	invoiceResponse(c, page, err)
}

func ApplyInvoice(c *gin.Context) {
	var application model.InvoiceApplication
	if common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10), &application) != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	invoiceResponse(c, nil, model.ApplyInvoice(c.GetInt("id"), application))
}

func invoiceID(c *gin.Context) (int, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id < 1 {
		common.ApiErrorT(c, "Invalid parameters")
		return 0, false
	}
	return id, true
}

func WithdrawInvoice(c *gin.Context) {
	if id, ok := invoiceID(c); ok {
		invoiceResponse(c, nil, model.WithdrawInvoice(c.GetInt("id"), id))
	}
}

func RejectInvoice(c *gin.Context) {
	id, ok := invoiceID(c)
	if !ok {
		return
	}
	var request struct {
		Reason string `json:"reason"`
	}
	if common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10), &request) != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	invoiceResponse(c, nil, model.RejectInvoice(c.GetInt("id"), id, request.Reason))
}

const maxInvoicePDF = 5 << 20

var errInvoicePDF = common.NewMessage("Attach one PDF file no larger than 5 MiB")

// Stream exactly one optional file and one optional number, with a hard
// limit on the entire body as well as each part. Never use client filenames
// as storage paths or let malformed uploads silently issue without a PDF.
func readInvoiceForm(c *gin.Context, issue bool) (string, []byte, error) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxInvoicePDF+(16<<10))
	reader, err := c.Request.MultipartReader()
	if err != nil {
		return "", nil, errInvoicePDF
	}
	var pdf []byte
	var number string
	hasNumber := false
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", nil, errInvoicePDF
		}
		switch part.FormName() {
		case "invoice_number":
			if !issue || hasNumber || part.FileName() != "" {
				return "", nil, common.NewMessage("Invalid parameters")
			}
			val, err := io.ReadAll(io.LimitReader(part, 65))
			if err != nil || len(val) > 64 {
				return "", nil, common.NewMessage("Invoice numbers must contain 8 or 20 digits")
			}
			number, hasNumber = string(val), true
		case "pdf":
			if pdf != nil || !strings.EqualFold(filepath.Ext(part.FileName()), ".pdf") {
				return "", nil, errInvoicePDF
			}
			pdf, err = io.ReadAll(io.LimitReader(part, maxInvoicePDF+1))
			if err != nil || len(pdf) > maxInvoicePDF || http.DetectContentType(pdf) != "application/pdf" ||
				!bytes.HasSuffix(bytes.TrimRight(pdf, " \t\r\n"), []byte("%%EOF")) {
				return "", nil, errInvoicePDF
			}
		default:
			return "", nil, errInvoicePDF
		}
	}
	if !issue && pdf == nil {
		return "", nil, errInvoicePDF
	}
	return number, pdf, nil
}

func IssueInvoice(c *gin.Context) {
	id, ok := invoiceID(c)
	if !ok {
		return
	}
	number, pdf, err := readInvoiceForm(c, true)
	if err == nil {
		err = model.IssueInvoice(c.GetInt("id"), id, number, pdf)
	}
	invoiceResponse(c, nil, err)
}

func AttachInvoicePDF(c *gin.Context) {
	id, ok := invoiceID(c)
	if !ok {
		return
	}
	_, pdf, err := readInvoiceForm(c, false)
	if err == nil {
		err = model.AttachInvoicePDF(id, pdf)
	}
	invoiceResponse(c, nil, err)
}

func DownloadInvoicePDF(c *gin.Context) {
	id, ok := invoiceID(c)
	if !ok {
		return
	}
	pdf, err := model.DownloadInvoicePDF(c.GetInt("id"), id)
	if err != nil {
		invoiceResponse(c, nil, err)
		return
	}
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="invoice-%d.pdf"`, id))
	c.Data(http.StatusOK, "application/pdf", pdf)
}

func ConfirmInvoicePDF(c *gin.Context) {
	if id, ok := invoiceID(c); ok {
		invoiceResponse(c, nil, model.ConfirmInvoicePDF(c.GetInt("id"), id))
	}
}
