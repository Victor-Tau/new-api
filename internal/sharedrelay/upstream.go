package sharedrelay

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/internal/publication"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/modelmapping"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

type upstream struct {
	BaseURL string `json:"base_url"`
	Key     string `json:"key"`
	Model   string `json:"-"`
}

// The deployment binds each key to one exact destination independently of
// what the platform publishes. Client URLs, proxies and redirects are never
// used for the upstream request.
func credential(channel publication.Channel) (*upstream, error) {
	ref := "CHANNEL_" + strconv.Itoa(channel.ID)
	if channel.ID <= 0 || channel.Type != constant.ChannelTypeOpenAI || channel.CredentialRef != ref {
		return nil, errInvalid
	}
	row, err := publication.ResolveChannel(channel)
	if err != nil {
		return nil, errInvalid
	}
	key, _, keyErr := row.GetNextEnabledKey()
	if keyErr != nil {
		return nil, errInvalid
	}
	base := row.GetBaseURL()
	target := upstream{BaseURL: base, Key: key}
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errInvalid
	}
	return &target, nil
}

func ValidateRoute(channel publication.Channel) error {
	if constant.IsRetiredChannelType(channel.Type) {
		return errInvalid
	}
	_, err := publication.ResolveChannel(channel)
	return err
}

func executionChannel(snapshot *publication.Snapshot, c Candidate) (*model.Channel, error) {
	if snapshot == nil || snapshot.Version != c.PolicyVersion || c.PolicyVersion <= 0 || !ChannelAllowed(c.ChannelID) {
		return nil, errInvalid
	}
	for _, ch := range snapshot.Channels {
		if ch.ID != c.ChannelID {
			continue
		}
		models := strings.Split(ch.Models, ",")
		if constant.IsRetiredChannelType(ch.Type) || !slices.Contains(models, c.Model) && !slices.Contains(models, ratio_setting.RoutingMatchModelName(c.Model)) {
			return nil, errInvalid
		}
		return publication.ResolveChannel(ch)
	}
	return nil, errInvalid
}

// This operator-controlled list survives platform downtime and configuration
// rollback. Read it at both admission points so an outstanding plan cannot
// override a local revocation. An unusable configured list blocks new calls.
func ChannelAllowed(id int) bool {
	return publication.ChannelEnabled(id) && LocallyAllowed(id)
}

func LocallyAllowed(id int) bool {
	path := os.Getenv("RELAY_DISABLED_CHANNELS_FILE")
	if path == "" {
		return true
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	const limit = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	var disabled []int
	if err != nil || len(raw) > limit || common.DecodeStrictJSON(bytes.NewReader(raw), &disabled) != nil || disabled == nil {
		return false
	}
	for _, channel := range disabled {
		if channel <= 0 || channel == id {
			return false
		}
	}
	return true
}

func resolve(snapshot *publication.Snapshot, c Candidate) (*upstream, error) {
	if snapshot == nil || c.PolicyVersion <= 0 || snapshot.Version != c.PolicyVersion || !ChannelAllowed(c.ChannelID) {
		return nil, errInvalid
	}
	for _, channel := range snapshot.Channels {
		if channel.ID != c.ChannelID || !slices.Contains(strings.Split(channel.Models, ","), c.Model) {
			continue
		}
		target, err := credential(channel)
		if err != nil {
			return nil, err
		}
		mapping, err := modelmapping.Parse(channel.ModelMapping)
		if err != nil {
			return nil, errInvalid
		}
		target.Model, err = modelmapping.Resolve(mapping, c.Model)
		if err != nil || target.Model == "" {
			return nil, errInvalid
		}
		return target, nil
	}
	return nil, errInvalid
}

func (s *server) forward(ctx context.Context, plan Plan, body []byte, send func([]byte)) (string, *Usage) {
	var request dto.GeneralOpenAIRequest
	if common.Unmarshal(body, &request) != nil || request.Model != plan.Model || (request.Stream != nil && *request.Stream) != plan.Stream {
		return Declined, nil
	}
	// Resolve again at execution. An emergency disable, price version change,
	// expired policy or key rotation between plan and execution fails closed.
	snapshot, err := s.current()
	if err != nil || snapshot == nil || snapshot.ExpiresAt <= s.now().Unix() {
		return Declined, nil
	}
	target, err := resolve(snapshot, plan.Candidate)
	if err != nil {
		return Declined, nil
	}
	request.Model = target.Model
	raw, err := EncodeChat(request)
	if err != nil || ctx.Err() != nil {
		return Declined, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(target.BaseURL, "/")+"/v1/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return Declined, nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+target.Key)
	resp, err := s.client.Do(req)
	if err != nil {
		return Unknown, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Unknown, nil
	}
	if plan.Stream {
		return readStream(resp.Body, send)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(data) > maxResponse {
		return Unknown, nil
	}
	var answer chatResponse
	if common.Unmarshal(data, &answer) != nil || answer.Error != nil || len(answer.Choices) == 0 || !answer.Usage.valid() {
		return Unknown, nil
	}
	send(data)
	return Completed, answer.Usage
}

type chatResponse struct {
	Error   any                 `json:"error"`
	Choices []common.RawMessage `json:"choices"`
	Usage   *Usage              `json:"usage"`
}

// Require a complete OpenAI event stream and a single unambiguous usage
// report. Once a chunk has been delivered there is no transparent retry.
func readStream(body io.Reader, send func([]byte)) (string, *Usage) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(nil, maxResponse)
	var usage *Usage
	hasOutput := false
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 || line[0] == ':' {
			continue
		}
		payload, ok := bytes.CutPrefix(line, []byte("data:"))
		if !ok {
			return Unknown, nil
		}
		payload = bytes.TrimSpace(payload)
		if bytes.Equal(payload, []byte("[DONE]")) {
			if !hasOutput || !usage.valid() {
				return Unknown, nil
			}
			return Completed, usage
		}
		var event chatResponse
		if common.Unmarshal(payload, &event) != nil || event.Error != nil || usage != nil {
			return Unknown, nil
		}
		if event.Usage != nil {
			if !event.Usage.valid() {
				return Unknown, nil
			}
			usage = event.Usage
		}
		if len(event.Choices) > 0 {
			hasOutput = true
		}
		send(payload)
	}
	return Unknown, nil
}
