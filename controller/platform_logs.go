package controller

import (
	"cmp"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/management"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

// Note: .agents/notes/implemented/architecture/2026-12-30-platform-request-logs.md
type logWindow struct {
	Items    []*model.Log `json:"items"`
	Total    int64        `json:"total"`
	Snapshot int          `json:"snapshot"`
}

// Only registered on the private management listener. The origin applies the
// viewer's visibility before encoding anything for the platform.
func readLogWindow(c *gin.Context) {
	numbers := map[string]int{}
	for _, k := range []string{"log_limit", "log_offset", "log_snapshot", "log_before_time", "log_before_id"} {
		n, err := strconv.Atoi(c.DefaultQuery(k, "0"))
		if err != nil || n < 0 {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		numbers[k] = n
	}
	rows, total, high, err := model.LogWindow(c.Request.Context(), logFilterFromQuery(c, true), numbers["log_snapshot"], numbers["log_offset"], numbers["log_limit"], int64(numbers["log_before_time"]), numbers["log_before_id"])
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if c.GetInt("role") == common.RoleRootUser {
		model.FormatRootLogs(rows)
	} else {
		model.FormatAdminLogs(rows)
	}
	common.ApiSuccess(c, logWindow{rows, total, high})
}

type logOrigin struct {
	name    string
	read    func(url.Values) (int, []byte)
	initial logWindow
	stat    model.Stat
	failure int
}

func (o *logOrigin) load(offset, limit int, before *model.Log) (logWindow, int) {
	query := url.Values{"log_limit": {strconv.Itoa(limit)}, "log_offset": {strconv.Itoa(offset)}, "log_snapshot": {strconv.Itoa(o.initial.Snapshot)}, "log_before_time": nil, "log_before_id": nil}
	if before != nil {
		query.Set("log_before_time", strconv.FormatInt(before.CreatedAt, 10))
		query.Set("log_before_id", strconv.Itoa(before.Id))
	}
	status, data := o.read(query)
	var body struct {
		Success bool
		Data    logWindow
	}
	if status != http.StatusOK {
		return logWindow{}, status
	}
	if common.Unmarshal(data, &body) != nil || !body.Success || body.Data.Total < 0 || len(body.Data.Items) > limit || body.Data.Snapshot < 0 ||
		o.initial.Snapshot > 0 && body.Data.Snapshot != o.initial.Snapshot {
		return logWindow{}, http.StatusBadGateway
	}
	for _, row := range body.Data.Items {
		if row == nil || row.Id <= 0 || row.Id > body.Data.Snapshot {
			return logWindow{}, http.StatusBadGateway
		}
		row.Source = o.name
	}
	return body.Data, 0
}

func compareLog(a, b *model.Log) int {
	return cmp.Or(cmp.Compare(b.CreatedAt, a.CreatedAt), cmp.Compare(a.Source, b.Source), cmp.Compare(b.Id, a.Id))
}

// Partition the two independently sorted indexes at the requested global
// offset. A deep page never downloads all preceding rows to the platform.
// Pin each source at its own maximum id for the duration of the operation.
func logPage(origins []*logOrigin, offset, limit int) ([]*model.Log, error) {
	out := make([]*model.Log, 0, limit)
	var total int64
	for _, o := range origins {
		total += o.initial.Total
	}
	if int64(offset) >= total {
		return out, nil
	}
	skip := [2]int{offset, 0}
	if len(origins) == 2 && offset > 0 {
		a, b := origins[0], origins[1]
		low, high := max(0, offset-int(b.initial.Total)), min(offset, int(a.initial.Total))
		for low < high {
			i := (low + high) / 2
			j := offset - i
			left, e1 := a.load(i, 1, nil)
			right, e2 := b.load(j-1, 1, nil)
			if e1 != 0 || e2 != 0 || len(left.Items) != 1 || len(right.Items) != 1 {
				return nil, model.ErrDatabase
			}
			if compareLog(left.Items[0], right.Items[0]) < 0 {
				low = i + 1
			} else {
				high = i
			}
		}
		skip = [2]int{low, offset - low}
	}
	for i, o := range origins {
		if int64(skip[i]) >= o.initial.Total {
			continue
		}
		page := o.initial
		if skip[i] != 0 {
			var status int
			page, status = o.load(skip[i], limit, nil)
			if status != 0 {
				return nil, model.ErrDatabase
			}
		}
		out = append(out, page.Items...)
	}
	slices.SortFunc(out, compareLog)
	return out[:min(len(out), limit)], nil
}

func permittedLogOrigins(source string, retail, enterprise bool) []string {
	var sources []string
	if retail && (source == "" || source == "all" || source == domain.Retail) {
		sources = append(sources, domain.Retail)
	}
	if enterprise && (source == "" || source == "all" || source == domain.Enterprise) {
		sources = append(sources, domain.Enterprise)
	}
	return sources
}

func servePlatformLogs(c *gin.Context, action string) {
	c.Abort()
	c.Header("Cache-Control", "private, no-store")
	id, role := c.GetInt("id"), c.GetInt("role")
	source := c.Query("source")
	for _, k := range []string{"organization_id", "site_id", "user_id"} {
		if v, ok := c.GetQuery(k); ok {
			n, err := strconv.Atoi(v)
			if err != nil || n <= 0 {
				c.Status(400)
				return
			}
			if k == "organization_id" {
				if source == domain.Retail {
					c.Status(400)
					return
				}
				source = domain.Enterprise
			}
		}
	}
	if source != "" && source != "all" && source != domain.Retail && source != domain.Enterprise {
		c.Status(400)
		return
	}
	names := permittedLogOrigins(source, authz.Can(id, role, authz.RetailLogs), authz.Can(id, role, authz.OrganizationLogs))
	if len(names) == 0 {
		c.Status(http.StatusForbidden)
		return
	}
	page := common.GetPageQuery(c)
	if page.Page <= 0 || page.PageSize < 1 || page.Page > int(^uint(0)>>1)/page.PageSize {
		c.Status(400)
		return
	}
	limit := page.PageSize
	var start int64
	if action == "ExportAllLogs" {
		filter := logFilterFromQuery(c, true)
		var err error
		start, err = limitLogTimeRange(filter.StartTimestamp, filter.EndTimestamp)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		release, ok := service.AcquireLogExportLock(id)
		if !ok {
			common.ApiErrorT(c, "Another log export is running. Try again after it finishes.")
			return
		}
		defer release()
		limit = 100
	}
	origins := make([]*logOrigin, 0, 2)
	var wg sync.WaitGroup
	for _, name := range names {
		prefix := "Retail."
		if name == domain.Enterprise {
			prefix = "Org."
		}
		copyCtx := c.Copy()
		o := &logOrigin{name: name, read: func(q url.Values) (int, []byte) {
			if start != 0 {
				q.Set("start_timestamp", strconv.FormatInt(start, 10))
			}
			return management.RunRead(copyCtx, prefix+action, q)
		}}
		origins = append(origins, o)
		wg.Go(func() {
			if action == "LogStats" {
				status, data := o.read(url.Values{})
				var result struct {
					Success bool
					Data    model.Stat
				}
				if status != http.StatusOK {
					o.failure = status
					return
				}
				if common.Unmarshal(data, &result) != nil || !result.Success {
					o.failure = http.StatusBadGateway
					return
				}
				o.stat = result.Data
				return
			}
			o.initial, o.failure = o.load(0, limit, nil)
			if action == "ExportAllLogs" && o.failure == 0 && model.FillLogChannelNames(o.initial.Items) != nil {
				o.failure = http.StatusServiceUnavailable
			}
		})
	}
	wg.Wait()
	missing := []string{}
	var stat model.Stat
	var total int64
	for _, o := range origins {
		if o.failure != 0 {
			if o.failure < 500 {
				c.Status(o.failure)
				return
			}
			missing = append(missing, o.name)
			continue
		}
		total += o.initial.Total
		stat.Quota += o.stat.Quota
		stat.Rpm += o.stat.Rpm
		stat.Tpm += o.stat.Tpm
	}
	origins = slices.DeleteFunc(origins, func(o *logOrigin) bool { return o.failure != 0 })
	if len(origins) == 0 || action == "ExportAllLogs" && len(missing) > 0 {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	switch action {
	case "LogStats":
		common.ApiSuccess(c, gin.H{"quota": stat.Quota, "rpm": stat.Rpm, "tpm": stat.Tpm, "unavailable_sources": missing})
	case "ExportAllLogs":
		exportPlatformLogs(c, origins)
	default:
		rows, err := logPage(origins, page.GetStartIdx(), limit)
		if err != nil || model.FillLogChannelNames(rows) != nil {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		common.ApiSuccess(c, gin.H{"page": page.Page, "page_size": limit, "items": logsForResponse(rows), "total": total, "unavailable_sources": missing})
	}
}

// Both inputs are read in bounded, independently authorized batches. A lost
// source or revoked grant never produces a successful partial export.
func exportPlatformLogs(c *gin.Context, origins []*logOrigin) {
	c.Header("Content-Type", "application/x-ndjson; charset=utf-8")
	c.Header("X-Accel-Buffering", "no")
	count := 0
	for {
		var next *logOrigin
		for _, o := range origins {
			if len(o.initial.Items) > 0 && (next == nil || compareLog(o.initial.Items[0], next.initial.Items[0]) < 0) {
				next = o
			}
		}
		if next == nil {
			break
		}
		row := next.initial.Items[0]
		if err := writeLogLine(c, row); err != nil {
			return
		}
		next.initial.Items = next.initial.Items[1:]
		count++
		if len(next.initial.Items) == 0 && next.initial.Total > 0 {
			batch, failed := next.load(0, 100, row)
			if failed != 0 || model.FillLogChannelNames(batch.Items) != nil {
				common.ApiErrorT(c, "Failed to export logs")
				return
			}
			next.initial.Items = batch.Items
		}
	}
	common.ApiSuccess(c, gin.H{"count": count})
}

func writeLogLine(c *gin.Context, row *model.Log) error {
	data, err := common.Marshal(logForResponse(row))
	if err != nil {
		return err
	}
	_, err = c.Writer.Write(append(data, '\n'))
	return err
}
