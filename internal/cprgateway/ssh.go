package cprgateway

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/cprtransfer"
)

//go:embed remote.sh
var remoteScript string

const (
	MaxJobDuration = 8 * time.Minute
	maxOutput      = 16384
)

var (
	ErrSSH     = errors.New("Gateway SSH connection failed")
	ErrTimeout = errors.New("Gateway operation timed out")
	ErrStatus  = errors.New("Gateway status unavailable")
)

type Metrics struct {
	DeltaTransfers uint64  `json:"delta_transfers"`
	FullTransfers  uint64  `json:"full_transfers"`
	CacheHits      uint64  `json:"cache_hits"`
	SavedBytes     uint64  `json:"saved_bytes"`
	RawBytes       *uint64 `json:"raw_bytes,omitempty"`
	WireBytes      *uint64 `json:"wire_bytes,omitempty"`
	Exchanges      uint64  `json:"exchanges"`
	OriginPosts    uint64  `json:"origin_posts"`
	Misses         uint64  `json:"misses"`
	Failures       uint64  `json:"failures"`
	Transactions   uint64  `json:"transactions"`
	Snapshots      uint64  `json:"snapshots"`
	SnapshotBytes  uint64  `json:"snapshot_bytes"`
	ActiveUploads  uint64  `json:"active_uploads"`
	ActiveWS       uint64  `json:"active_ws"`
}

type Event struct {
	At    int64  `json:"at"`
	Event string `json:"event"`
}

type Status struct {
	HasTransferMetrics bool                           `json:"has_transfer_metrics"`
	Epoch              string                         `json:"-"`
	Transport          *cprtransfer.TransportSettings `json:"transport,omitempty"`
	TransportStatus    string                         `json:"transport_status,omitempty"`
	State              string                         `json:"state"`
	SHA256             string                         `json:"sha256"`
	Version            string                         `json:"version"`
	Metrics            *Metrics                       `json:"metrics,omitempty"`
	Logs               []Event                        `json:"logs"`
}

func (h Host) command(ctx context.Context, operation string) *exec.Cmd {
	// OpenSSH sends a single command to the remote shell. Only compile-time
	// operations may appear there, and the entire payload travels over stdin.
	switch operation {
	case "deploy", "update", "status", "configure", "clear", "stack-snapshot", "stack-apply", "stack-restore":
	default:
		return nil
	}
	command := "/bin/bash -c '" + strings.ReplaceAll(remoteScript, "'", "'\"'\"'") + "' -- " + operation
	cmd := exec.CommandContext(ctx, "/usr/bin/ssh",
		"-F", "/dev/null", "-T", "-oBatchMode=yes", "-oStrictHostKeyChecking=yes",
		"-oUserKnownHostsFile="+configDir+"/known_hosts", "-oGlobalKnownHostsFile=/dev/null",
		"-oUpdateHostKeys=no", "-oPreferredAuthentications=publickey", "-oIdentitiesOnly=yes",
		"-oIdentityAgent=none", "-oPasswordAuthentication=no", "-oKbdInteractiveAuthentication=no",
		"-oForwardAgent=no", "-oClearAllForwardings=yes", "-oConnectTimeout=6", "-oConnectionAttempts=1",
		"-oServerAliveInterval=10", "-oServerAliveCountMax=2", "-oLogLevel=ERROR",
		"-i", h.key, "-p", h.port, "-l", h.user, "--", h.name, command)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	cmd.WaitDelay = time.Second
	return cmd
}

func HasSSH() bool {
	fi, err := os.Stat("/usr/bin/ssh")
	return err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0111 != 0
}

type boundedOutput struct{ b bytes.Buffer }

func (w *boundedOutput) Write(p []byte) (int, error) {
	if len(p) > maxOutput-w.b.Len() {
		return 0, ErrStatus
	}
	return w.b.Write(p)
}

func (h Host) run(ctx context.Context, operation string, stdin io.Reader) (string, error) {
	cmd := h.command(ctx, operation)
	if cmd == nil || h.name == "" || h.key == "" || h.user == "" {
		return "", ErrSSH
	}
	var out boundedOutput
	cmd.Stdout = &out
	cmd.Stdin = stdin
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ErrTimeout
		}
		return "", ErrSSH
	}
	return out.b.String(), nil
}

func (h Host) Probe(ctx context.Context) (Status, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	text, err := h.run(ctx, "status", nil)
	if err != nil {
		return Status{}, err
	}
	return parseStatus(text)
}

func parseStatus(data string) (Status, error) {
	status := Status{Logs: []Event{}}
	for line := range strings.SplitSeq(data, "\n") {
		field, value, _ := strings.Cut(line, " ")
		switch field {
		case "STATE":
			if status.State != "" {
				return Status{}, ErrStatus
			}
			status.State = "unknown"
			if slices.Contains([]string{"active", "inactive", "failed", "missing"}, value) {
				status.State = value
			}
		case "EPOCH":
			if len(value) == 32 {
				status.Epoch = value
			}
		case "SHA":
			if digestPattern.MatchString(value) {
				status.SHA256 = value
			}
		case "VERSION":
			if len(value) <= 64 && versionPattern.MatchString(value) {
				status.Version = value
			}
		case "METRICS":
			mainPID, rest, _ := strings.Cut(value, " ")
			pid, raw, _ := strings.Cut(rest, " ")
			n, err := strconv.ParseUint(pid, 10, 32)
			var m Metrics
			var values map[string]*uint64
			if err == nil && n != 0 && mainPID == pid && status.State == "active" && common.UnmarshalJsonStr(raw, &values) == nil &&
				(len(values) == 9 || len(values) == 13 || len(values) == 15) && common.UnmarshalJsonStr(raw, &m) == nil {
				complete := true
				names := []string{"exchanges", "origin_posts", "misses", "failures", "transactions", "snapshots", "snapshot_bytes", "active_uploads", "active_ws"}
				if len(values) >= 13 {
					names = append(names, "delta_transfers", "full_transfers", "cache_hits", "saved_bytes")
				}
				if len(values) == 15 {
					names = append(names, "raw_bytes", "wire_bytes")
				}
				for _, name := range names {
					if values[name] == nil {
						complete = false
						break
					}
				}
				if complete {
					status.Metrics = &m
					status.HasTransferMetrics = len(values) >= 13
				}
			}
		case "EVENT":
			raw, event, _ := strings.Cut(value, " ")
			at, err := strconv.ParseInt(raw, 10, 64)
			if err == nil && at > 0 && at <= 999999999999 && slices.Contains([]string{"ready", "draining", "stopped", "cache_cleared", "deploy", "update", "configure", "success", "rolled_back", "rollback_failed", "failed"}, event) {
				status.Logs = append(status.Logs, Event{At: at, Event: event})
			}
		}
	}
	if status.State == "" {
		return Status{}, ErrStatus
	}
	if len(status.Logs) > 80 {
		status.Logs = status.Logs[len(status.Logs)-80:]
	}
	slices.Reverse(status.Logs)
	return status, nil
}

func (h Host) Install(ctx context.Context, action Action) string {
	if (action.Action != "deploy" && action.Action != "update") || Digest() == "" || action.SHA256 != Digest() {
		return "preflight_failed"
	}
	ctx, cancel := context.WithTimeout(ctx, MaxJobDuration)
	defer cancel()
	stdin := io.MultiReader(strings.NewReader(Digest()+"\n"+common.Version+"\n"), bytes.NewReader(binary))
	return h.apply(ctx, action.Action, stdin)
}

func (h Host) UpdateTransport(ctx context.Context, a Action) string {
	ctx, cancel := context.WithTimeout(ctx, MaxJobDuration)
	defer cancel()
	p, err := cprtransfer.ResolveGateway(a.Alias)
	if err != nil {
		return "preflight_failed"
	}
	if a.Action == "clear" {
		_, epoch, _, err := p.RemoteTransport(ctx)
		if err != nil {
			return "preflight_failed"
		}
		return h.apply(ctx, "clear", strings.NewReader(epoch+"\n"))
	}
	if a.Action != "configure" || a.Transport == nil || !digestPattern.MatchString(a.SHA256) {
		return "preflight_failed"
	}
	data, err := common.Marshal(a.Transport)
	if err != nil {
		return "preflight_failed"
	}
	return p.Sync(ctx, *a.Transport, func(epoch string) string {
		return h.apply(ctx, "configure", io.MultiReader(strings.NewReader(epoch+"\n"+a.SHA256+"\n"), bytes.NewReader(data)))
	})
}

func (h Host) apply(ctx context.Context, operation string, stdin io.Reader) string {
	out, err := h.run(ctx, operation, stdin)
	switch {
	case errors.Is(err, ErrTimeout):
		return "timeout"
	case err != nil:
		return "ssh_failed"
	}
	result := strings.TrimPrefix(strings.TrimSpace(out), "RESULT ")
	if slices.Contains([]string{"success", "busy", "preflight_failed", "rolled_back", "rollback_failed", "failed"}, result) {
		return result
	}
	return "failed"
}
