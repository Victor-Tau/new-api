package management

import (
	"bytes"
	"context"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/mesh"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm/clause"
)

// Endpoint binds a named command to one existing admin handler at startup.
// Neither the browser nor the private request supplies a URL, method, bearer,
// session or handler name. The public router still performs its usual checks.
// Note: .agents/notes/implemented/architecture/2026-12-30-management-commands.md
type Endpoint struct {
	Method, Route, Filters  string
	Handler                 gin.HandlerFunc
	Root, Multipart, Stream bool
	Check                   func(gin.Params, []byte) (int, *service.VerificationOperation, error)
}

type registeredEndpoint struct {
	Endpoint
	serveHTTP func() http.Handler
}

var endpoints = map[string]registeredEndpoint{}

func Declare(action, owner string, grant authz.Permission, e Endpoint) {
	if _, exists := policies[action]; exists || e.Handler == nil || owner != domain.Retail && owner != domain.Enterprise {
		panic("invalid management endpoint")
	}
	policies[action] = policy{owner, grant, e.Method != http.MethodGet}
	// A private dispatcher has only this operation. Even an incorrectly
	// constructed target path cannot select a different handler.
	endpoints[action] = registeredEndpoint{e, sync.OnceValue(func() http.Handler {
		engine := gin.New()
		engine.RedirectTrailingSlash = false
		engine.RedirectFixedPath = false
		engine.Handle(e.Method, e.Route, func(c *gin.Context) {
			auth := c.Request.Context().Value(originKey{}).(origin)
			c.Set("id", auth.admin)
			c.Set("role", auth.role)
			c.Set("username", "platform#"+strconv.Itoa(auth.admin))
			c.Set(common.RequestIdKey, auth.request)
			e.Handler(c)
		})
		return engine
	})}
}

type originKey struct{}
type origin struct {
	admin, role int
	request     string
	proof       *model.AuthFlowAuthorization
}

type arguments struct {
	Params       gin.Params
	Filters      url.Values
	Input        []byte
	Boundary     string
	IP           string
	Verification string
}

// Validate both the action's selectors and the expected proof context on the
// two sides independently. Never accept a proof token from the private wire.
func (e Endpoint) inspect(args arguments) (string, int, *service.VerificationOperation, error) {
	bad := model.ErrOrganizationInput
	route := e.Route
	if len(args.Params) != strings.Count(route, ":") || int64(len(args.Input)) > e.bodyLimit() ||
		len(args.Filters.Encode()) > 32<<10 || (e.Method == http.MethodGet && len(args.Input) > 0) {
		return "", 0, nil, bad
	}
	target := 0
	for _, p := range args.Params {
		if !validText(p.Value, 128) || strings.ContainsAny(p.Value, ":?#/%\\") || p.Value == "." || p.Value == ".." ||
			!strings.Contains(route+"/", "/:"+p.Key+"/") || strings.ContainsAny(p.Key, "/:") || !validText(p.Key, 30) {
			return "", 0, nil, bad
		}
		if p.Key == "id" || p.Key == "provider_id" {
			id, err := strconv.Atoi(p.Value)
			if err != nil || id <= 0 {
				return "", 0, nil, bad
			}
			if p.Key == "id" {
				target = id
			}
		}
		route = strings.Replace(route, "/:"+p.Key, "/"+p.Value, 1)
	}
	if strings.ContainsRune(route, ':') {
		return "", 0, nil, bad
	}
	for k := range args.Filters {
		if strings.ContainsAny(k, " \t\r\n") || !strings.Contains(" "+e.Filters+" ", " "+k+" ") {
			return "", 0, nil, bad
		}
	}
	if e.Multipart {
		if !validText(args.Boundary, 70) || mime.FormatMediaType("multipart/form-data", map[string]string{"boundary": args.Boundary}) == "" {
			return "", 0, nil, bad
		}
	} else if args.Boundary != "" || len(args.Input) > 0 && !common.Valid(args.Input) {
		return "", 0, nil, bad
	}
	var proof *service.VerificationOperation
	if e.Check != nil {
		id, op, err := e.Check(args.Params, args.Input)
		if err != nil {
			return "", 0, nil, err
		}
		if target != 0 && target != id {
			return "", 0, nil, bad
		}
		target, proof = id, op
	}
	return route, target, proof, nil
}

func (e Endpoint) bodyLimit() int64 {
	if e.Multipart {
		return 5<<20 + 16<<10
	}
	return 2 << 20
}

// Run executes the operation after the browser-facing route authenticated
// the operator. It returns the original JSON and status, including errors.
func Run(c *gin.Context, action string) (int, []byte) {
	return executeEndpoint(c, action, nil, false)
}

// RunRead is for aggregating independent pages. Gin's Copy omits FullPath and
// detaches its ResponseWriter. Inspect the matched URL path and raw query,
// without touching the writer, cached query values or the shared request.
func RunRead(c *gin.Context, action string, filters url.Values) (int, []byte) {
	return executeEndpoint(c, action, filters, true)
}

func executeEndpoint(c *gin.Context, action string, filters url.Values, detached bool) (int, []byte) {
	e, ok := endpoints[action]
	p := policies[action]
	role := c.GetInt("role")
	if !ok || c.Request.Method != e.Method ||
		!detached && c.FullPath() != e.Route || detached && (p.write || e.Stream || e.Check != nil || c.Request.URL.Path != e.Route) ||
		e.Root && role != common.RoleRootUser || !authz.Can(c.GetInt("id"), role, p.grant) {
		return http.StatusForbidden, nil
	}
	args := arguments{Params: c.Params, Filters: make(url.Values), IP: c.ClientIP()}
	query := c.Request.URL.Query()
	for key, items := range filters {
		query[key] = items
	}
	for _, key := range strings.Fields(e.Filters) {
		if values, present := query[key]; present && len(values) > 0 {
			args.Filters[key] = values
		}
	}
	if p.write {
		var err error
		args.Input, err = io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, e.bodyLimit()))
		if err != nil {
			return http.StatusRequestEntityTooLarge, nil
		}
		if e.Multipart {
			media, params, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
			if err != nil || media != "multipart/form-data" {
				return http.StatusBadRequest, nil
			}
			args.Boundary = params["boundary"]
		}
	}
	_, target, op, err := e.inspect(args)
	if err != nil {
		return errorStatus(err), nil
	}
	if op != nil {
		proof := middleware.RequireSecurityProof(c, *op)
		if proof == nil {
			return http.StatusForbidden, nil
		}
		args.Verification = proof.Method
	}
	return sendRequest(c, action, target, common.GetStringIfEmpty(c.GetHeader("X-Operation-Reason"), action), "", args, !detached)
}

func Respond(c *gin.Context, action string) {
	status, body := Run(c, action)
	c.Abort()
	if c.Writer.Written() {
		return
	}
	if len(body) == 0 {
		c.Status(status)
		return
	}
	c.Data(status, "application/json; charset=utf-8", body)
}

func (e Endpoint) dispatch(c *gin.Context, owner, action string, body []byte) (int, []byte) {
	resp, err := mesh.Do(c.Request.Context(), owner, "/management/"+action, body)
	if err != nil {
		return http.StatusServiceUnavailable, nil
	}
	defer resp.Body.Close()
	if e.Stream && resp.StatusCode == http.StatusOK && strings.HasPrefix(resp.Header.Get("Content-Type"), "application/x-ndjson") {
		c.Header("Content-Type", "application/x-ndjson; charset=utf-8")
		c.Header("X-Accel-Buffering", "no")
		if _, err := io.Copy(c.Writer, resp.Body); err != nil {
			return http.StatusBadGateway, nil
		}
		return http.StatusOK, nil
	}
	const limit = 32 << 20
	out, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(out) > limit || len(out) > 0 && !common.Valid(out) {
		return http.StatusBadGateway, nil
	}
	return resp.StatusCode, out
}

func (e registeredEndpoint) serve(w http.ResponseWriter, r *http.Request, action string, p policy, cmd command) {
	var args arguments
	if cmd.decode(&args) != nil || cmd.Role != common.RoleAdminUser && cmd.Role != common.RoleRootUser || e.Root && cmd.Role != common.RoleRootUser {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	route, target, op, err := e.inspect(args)
	if err != nil || target != cmd.Target || (op == nil) != (args.Verification == "") {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	auth := origin{admin: cmd.AdminID, role: cmd.Role, request: cmd.RequestID}
	if op != nil {
		binding, err := service.BindVerificationOperation(*op)
		if err != nil || args.Verification != service.VerificationMethodTwoFA && args.Verification != service.VerificationMethodPasskey && args.Verification != service.VerificationMethodPassword {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		auth.proof = &model.AuthFlowAuthorization{Scope: op.Scope, ContextHash: binding.ContextHash, Method: args.Verification}
	}
	ctx := context.WithValue(r.Context(), originKey{}, auth)
	db := model.DB.WithContext(ctx)
	if _, err := model.DelegatedActor(ctx, db, model.Actor{UserID: cmd.AdminID, SiteID: cmd.SiteID, RequestID: cmd.RequestID, Reason: cmd.Reason}); err != nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	req, err := http.NewRequestWithContext(ctx, e.Method, route, bytes.NewReader(args.Input))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	req.URL.RawQuery = args.Filters.Encode()
	req.RequestURI = req.URL.RequestURI()
	req.Header.Set("Content-Type", "application/json")
	if e.Multipart {
		req.Header.Set("Content-Type", mime.FormatMediaType("multipart/form-data", map[string]string{"boundary": args.Boundary}))
	}
	if ip := net.ParseIP(args.IP); ip != nil {
		req.RemoteAddr = net.JoinHostPort(ip.String(), "0")
	}
	// These handlers own transactions and cache invalidation. Reserve the
	// operation before any side effect. A crash before completion leaves a
	// pending receipt; an ambiguous operation is never automatically rerun.
	args.IP, args.Verification = "", ""
	raw, err := common.Marshal([]any{action, cmd.SiteID, cmd.AdminID, cmd.Role, cmd.Target, cmd.Reason, args})
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	row := ManagementReceipt{OperationID: cmd.OperationID, RequestID: cmd.RequestID, Action: action, AdminID: cmd.AdminID, Target: target, Reason: model.ManagementReason(cmd.Reason), Fingerprint: common.GenerateHMAC(string(raw))}
	result := db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "operation_id"}}, DoNothing: true}).Create(&row)
	if result.Error != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if result.RowsAffected == 0 {
		var old ManagementReceipt
		if db.Where("operation_id = ?", cmd.OperationID).Take(&old).Error != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if old.Fingerprint != row.Fingerprint {
			common.SysError(common.LogText("Conflicting management operation for request %s", cmd.RequestID))
			w.WriteHeader(http.StatusConflict)
			return
		}
		if p.write {
			if len(old.Reply) == 0 {
				w.WriteHeader(http.StatusConflict)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(old.Reply)
			return
		}
	}
	if !p.write {
		e.serveHTTP().ServeHTTP(w, req)
		return
	}
	response := &reply{header: make(http.Header), status: http.StatusOK}
	e.serveHTTP().ServeHTTP(response, req)
	// Never duplicate full credentials, payment data or generated redemption
	// codes in operation receipts. A duplicate returns the committed outcome.
	var outcome struct {
		Success bool `json:"success"`
	}
	if response.status == http.StatusOK && common.Unmarshal(response.Bytes(), &outcome) == nil {
		out, _ := common.Marshal(outcome)
		if db.Model(&row).UpdateColumn("reply", out).Error != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(response.status)
	_, _ = w.Write(response.Bytes())
}

type reply struct {
	bytes.Buffer
	header http.Header
	status int
}

func (r *reply) Header() http.Header    { return r.header }
func (r *reply) WriteHeader(status int) { r.status = status }

// AdminProof only accepts the exact scope and selector checked by the
// platform. The originating session and reusable credentials never leave it.
func AdminProof(c *gin.Context, op service.VerificationOperation) (*model.AuthFlowAuthorization, bool) {
	origin, ok := c.Request.Context().Value(originKey{}).(origin)
	if !ok {
		return nil, false
	}
	binding, err := service.BindVerificationOperation(op)
	if mesh.Peer(c.Request.Context()) != domain.Platform || err != nil || origin.proof == nil || origin.proof.Scope != op.Scope || origin.proof.ContextHash != binding.ContextHash {
		c.AbortWithStatus(http.StatusForbidden)
		return nil, true
	}
	return origin.proof, true
}
