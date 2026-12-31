package cprgateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/cprtransfer"
)

const stackLimit = 1 << 20

type stackGateway struct {
	Alias    string `json:"alias"`
	Host     string `json:"host_sha256"`
	Missing  bool   `json:"missing,omitempty"`
	Version  string `json:"version,omitempty"`
	Digest   string `json:"sha256,omitempty"`
	Unit     string `json:"unit_sha256,omitempty"`
	Ticket   string `json:"ticket,omitempty"`
	Manifest string `json:"manifest_sha256,omitempty"`
}

type stackSnapshot struct {
	Version  string         `json:"version"`
	Digest   string         `json:"sha256"`
	Gateways []stackGateway `json:"gateways"`
	Checksum string         `json:"checksum,omitempty"`
}

// StackGateways is an offline coordinator command. Its inventory and package
// come from the platform container, never from a management request.
// Note: .agents/notes/implemented/architecture/2026-12-31-stack-update.md
func StackGateways(ctx context.Context, operation string, input io.Reader, output io.Writer) error {
	s := stackRunner{
		version: common.Version, digest: Digest(), image: binary,
		inventory: Inventory, run: Host.run, verify: verifyGatewayEpoch, retry: 2 * time.Second,
	}
	return s.execute(ctx, operation, input, output)
}

type stackRunner struct {
	version, digest string
	image           []byte
	inventory       func() Hosts
	run             func(Host, context.Context, string, io.Reader) (string, error)
	verify          func(context.Context, string, string) error
	retry           time.Duration
}

func verifyGatewayEpoch(ctx context.Context, alias, epoch string) error {
	p, err := cprtransfer.ResolveGateway(alias)
	if err != nil {
		return ErrStatus
	}
	_, observed, _, err := p.RemoteTransport(ctx)
	if err != nil || observed != epoch {
		return ErrStatus
	}
	return nil
}

func stackHash(data []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func (s stackSnapshot) checksum() string {
	s.Checksum = ""
	data, err := common.Marshal(s)
	if err != nil {
		return ""
	}
	return stackHash(data)
}

func (h Host) identity() string {
	return stackHash([]byte(h.name + "\x00" + h.port + "\x00" + h.user))
}

func validID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil && strings.ToLower(id) == id
}

func (g stackGateway) valid() bool {
	if !digestPattern.MatchString(g.Host) {
		return false
	}
	if g.Missing {
		return g.Ticket == "" && g.Manifest == "" && g.Digest == "" && g.Unit == "" && g.Version == ""
	}
	return validID(g.Ticket) && digestPattern.MatchString(g.Manifest) && digestPattern.MatchString(g.Digest) &&
		digestPattern.MatchString(g.Unit) && len(g.Version) <= 64 && versionPattern.MatchString(g.Version)
}

func (s stackRunner) execute(ctx context.Context, op string, in io.Reader, out io.Writer) error {
	data, err := io.ReadAll(io.LimitReader(in, stackLimit+1))
	if err != nil || len(data) > stackLimit {
		return ErrStatus
	}
	snap := stackSnapshot{Version: s.version, Digest: s.digest}
	switch op {
	case "snapshot":
		var aliases []string
		if common.DecodeStrictJSON(bytes.NewReader(data), &aliases) != nil || aliases == nil {
			return ErrStatus
		}
		slices.Sort(aliases)
		snap.Gateways = make([]stackGateway, len(aliases))
		for i, alias := range aliases {
			snap.Gateways[i].Alias = alias
		}
	case "apply", "restore":
		snap = stackSnapshot{}
		if common.DecodeStrictJSON(bytes.NewReader(data), &snap) != nil || snap.Gateways == nil ||
			snap.Version != s.version || snap.Digest != s.digest || snap.Checksum == "" || snap.Checksum != snap.checksum() {
			return ErrStatus
		}
	default:
		return ErrStatus
	}
	var hosts Hosts
	if len(snap.Gateways) != 0 {
		hosts = s.inventory()
	}
	seen, destinations := map[string]bool{}, map[string]bool{}
	for _, g := range snap.Gateways {
		if !aliasPattern.MatchString(g.Alias) || seen[g.Alias] || op != "snapshot" && !g.valid() {
			return ErrStatus
		}
		seen[g.Alias] = true
		// Reject duplicate registrations and changed targets before the
		// first mutation. Recovery must still visit all unaffected targets.
		if op != "restore" {
			h, ok := hosts[g.Alias]
			id := h.identity()
			if !ok || destinations[id] || op == "apply" && id != g.Host {
				return fmt.Errorf("%s gateway %s: %w", op, g.Alias, ErrSSH)
			}
			destinations[id] = true
		}
	}
	if op == "restore" {
		slices.Reverse(snap.Gateways)
	}
	var failures []error
	for i := range snap.Gateways {
		if ctx.Err() != nil {
			return errors.Join(append(failures, ctx.Err())...)
		}
		g := &snap.Gateways[i]
		if g.Missing && op == "restore" {
			continue
		}
		host, ok := hosts[g.Alias]
		id := host.identity()
		switch {
		case !ok || op != "snapshot" && g.Host != id:
			err = ErrSSH
		case g.Missing:
			var status Status
			status, err = s.probe(ctx, host)
			if err == nil && status.State != "missing" {
				err = ErrStatus
			}
		case !digestPattern.MatchString(s.digest) || len(s.version) > 64 || !versionPattern.MatchString(s.version):
			err = ErrStatus
		case op == "snapshot":
			g.Host = id
			err = s.snapshot(ctx, host, g)
		default:
			err = s.change(ctx, host, op, *g)
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("%s gateway %s: %w", op, g.Alias, err))
			if op != "restore" {
				return failures[0]
			}
		}
	}
	if op != "snapshot" {
		return errors.Join(failures...)
	}
	snap.Checksum = snap.checksum()
	data, err = common.Marshal(snap)
	if err != nil || len(data) > stackLimit || snap.Checksum == "" {
		return ErrStatus
	}
	n, err := out.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}

func (s stackRunner) snapshot(ctx context.Context, h Host, g *stackGateway) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var id [16]byte
	rand.Read(id[:])
	ticket := hex.EncodeToString(id[:])
	request := s.digest + "\n" + s.version + "\n" + ticket + "\n"
	reply, err := s.run(h, ctx, "stack-snapshot", strings.NewReader(request))
	if err != nil {
		return err
	}
	if strings.TrimSpace(reply) == "RESULT missing" {
		g.Missing = true
		return nil
	}
	fields := strings.Fields(reply)
	if len(fields) != 7 || fields[0] != "RESULT" || fields[1] != "saved" || !validID(fields[5]) {
		return ErrStatus
	}
	g.Version, g.Digest, g.Unit, g.Ticket, g.Manifest = fields[2], fields[3], fields[4], ticket, fields[6]
	if !g.valid() {
		return ErrStatus
	}
	return s.verify(ctx, g.Alias, fields[5])
}

func (s stackRunner) change(ctx context.Context, h Host, op string, g stackGateway) error {
	limit := MaxJobDuration
	want, version, digest := "RESULT success", s.version, s.digest
	if op == "restore" {
		// A timed-out SSH process may have left the user manager activating
		// the candidate. Allow that job to finish before restoring the slot.
		limit += MaxJobDuration
		want, version, digest = "RESULT rolled_back", g.Version, g.Digest
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	retried := false
	for {
		var input io.Reader = strings.NewReader(s.digest + "\n" + s.version + "\n" + g.Ticket + "\n" + g.Manifest + "\n")
		if op == "apply" {
			input = io.MultiReader(input, bytes.NewReader(s.image))
		}
		runCtx, stop := context.WithTimeout(ctx, MaxJobDuration)
		reply, err := s.run(h, runCtx, "stack-"+op, input)
		stop()
		// Replay only a fenced restore after losing the SSH reply. Applying
		// a candidate with an ambiguous outcome must instead trigger recovery.
		if op == "restore" && !retried && (errors.Is(err, ErrTimeout) || errors.Is(err, ErrSSH)) {
			retried = true
		} else if err != nil {
			return err
		} else if strings.TrimSpace(reply) != "RESULT busy" {
			if strings.TrimSpace(reply) != want {
				return ErrStatus
			}
			break
		}
		select {
		case <-ctx.Done():
			return ErrTimeout
		case <-time.After(s.retry):
		}
	}
	status, err := s.probe(ctx, h)
	if err != nil {
		return err
	}
	if status.State != "active" || status.Version != version || status.SHA256 != digest ||
		status.Metrics == nil || !validID(status.Epoch) {
		return ErrStatus
	}
	return s.verify(ctx, g.Alias, status.Epoch)
}

func (s stackRunner) probe(ctx context.Context, h Host) (Status, error) {
	probeCtx, stop := context.WithTimeout(ctx, 12*time.Second)
	defer stop()
	reply, err := s.run(h, probeCtx, "status", nil)
	if err != nil {
		return Status{}, err
	}
	return parseStatus(reply)
}
