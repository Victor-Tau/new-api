package model

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// The public view uses FINAL so duplicates following an ambiguous insert are
// invisible even before a background merge. Each replay preserves the entire
// ordering key and projects the original posting time.
const organizationClickHouseTable = `CREATE TABLE IF NOT EXISTS organization_consume_events (
 event_id String, organization_id Int64, site_id Int64, member_id Int64,
 user_id Int64, token_id Int64, charge_id String, request_id String,
 created_at Int64, log_type Int32, model_group_id Int64, model_name String,
 contract_id Int64, contract_version Int64, quota Int64,
 prompt_tokens Int64, completion_tokens Int64, other String
) ENGINE = ReplacingMergeTree ORDER BY (organization_id, created_at, member_id, event_id)`

const organizationClickHouseView = `CREATE VIEW IF NOT EXISTS organization_consume_logs
AS SELECT * FROM organization_consume_events FINAL`

type organizationClickHouse struct {
	endpoint string
	ready    bool
}

var errOrganizationClickHouse = errors.New("ClickHouse log request failed")

// Credentials travel only to the configured endpoint. Neither the destination
// URL nor arbitrary database diagnostics belong in task results.
func (c *organizationClickHouse) query(ctx context.Context, statement string, body []byte) (string, error) {
	u, err := url.Parse(c.endpoint)
	if err != nil || u.Hostname() == "" || u.Scheme != "https" && u.Scheme != "http" || u.Fragment != "" || u.RawQuery != "" {
		return "", errOrganizationClickHouse
	}
	auth := u.User
	u.User = nil
	u.RawQuery = url.Values{"query": {statement}, "wait_end_of_query": {"1"}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return "", errOrganizationClickHouse
	}
	if auth != nil {
		password, _ := auth.Password()
		req.SetBasicAuth(auth.Username(), password)
	}
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	client := http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return "", errOrganizationClickHouse
	}
	defer resp.Body.Close()
	result, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil || resp.StatusCode != http.StatusOK || len(result) > 4096 || resp.Header.Get("X-ClickHouse-Exception-Code") != "" {
		return "", errOrganizationClickHouse
	}
	return strings.TrimSpace(string(result)), nil
}

func (c *organizationClickHouse) store(ctx context.Context, rows []Log) error {
	if !c.ready {
		for _, statement := range []string{organizationClickHouseTable, organizationClickHouseView} {
			if result, err := c.query(ctx, statement, nil); err != nil || result != "" {
				return errOrganizationClickHouse
			}
		}
		c.ready = true
	}
	var batch bytes.Buffer
	for _, r := range rows {
		if r.OrganizationEventID == nil {
			return ErrOrganizationOperation
		}
		data, err := common.Marshal(map[string]any{
			"event_id": *r.OrganizationEventID, "organization_id": r.OrganizationID, "site_id": r.SiteID, "member_id": r.MemberID,
			"user_id": r.UserId, "token_id": r.TokenId, "charge_id": r.ChargeID, "request_id": r.RequestId,
			"created_at": r.CreatedAt, "log_type": r.Type, "model_group_id": r.ModelGroupID, "model_name": r.ModelName,
			"contract_id": r.ContractID, "contract_version": r.ContractVersion, "quota": r.Quota,
			"prompt_tokens": r.PromptTokens, "completion_tokens": r.CompletionTokens, "other": r.Other,
		})
		if err != nil {
			return err
		}
		batch.Write(data)
		batch.WriteByte('\n')
	}
	if result, err := c.query(ctx, "INSERT INTO organization_consume_events FORMAT JSONEachRow", batch.Bytes()); err != nil || result != "" {
		return errOrganizationClickHouse
	}
	return nil
}
