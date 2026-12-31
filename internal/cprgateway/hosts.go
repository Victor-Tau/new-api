// Package cprgateway manages only the fixed cpr-transfer user service.
package cprgateway

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"io"
	"net/netip"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/cprtransfer"
)

const configDir = "/etc/new-api/cpr-ssh"

var (
	aliasPattern   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
	userPattern    = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_-]{0,31}$`)
	dnsPattern     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]{0,252}$`)
	digestPattern  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	versionPattern = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+([-+][a-zA-Z0-9.-]+)?$`)
	packageDigest  = executableDigest(binary)
)

func executableDigest(data []byte) string {
	f, err := elf.NewFile(bytes.NewReader(data))
	if err != nil || f.Machine != elf.EM_X86_64 || f.Class != elf.ELFCLASS64 || (f.Type != elf.ET_EXEC && f.Type != elf.ET_DYN) {
		return ""
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func Digest() string {
	if len(common.Version) > 64 || !versionPattern.MatchString(common.Version) {
		return ""
	}
	return packageDigest
}

type Action struct {
	Transport   *cprtransfer.TransportSettings `json:"transport,omitempty"`
	Action      string                         `json:"action"`
	Alias       string                         `json:"alias"`
	Replacement string                         `json:"replacement"`
	SHA256      string                         `json:"sha256"`
}

// Bind verification to every setting, including explicit false values.
func ParseAction(payload []byte) (Action, bool) {
	var fields map[string]common.RawMessage
	var a Action
	if common.Unmarshal(payload, &fields) != nil || common.Unmarshal(payload, &a) != nil || !aliasPattern.MatchString(a.Alias) {
		return Action{}, false
	}
	for _, k := range []string{"action", "alias", "replacement", "sha256"} {
		if len(fields[k]) == 0 || fields[k][0] != '"' {
			return Action{}, false
		}
	}
	if a.Action == "configure" {
		var settings map[string]common.RawMessage
		if len(fields) != 5 || a.Transport == nil || !a.Transport.Valid() || a.Replacement != "" || !digestPattern.MatchString(a.SHA256) ||
			common.Unmarshal(fields["transport"], &settings) != nil || len(settings) != 8 {
			return Action{}, false
		}
		for _, field := range []string{"allow_cache", "max_raw_mib", "max_cache_mib", "ttl_seconds", "multi_copy", "moved_images", "chat", "private_ws"} {
			if len(settings[field]) == 0 || string(settings[field]) == "null" {
				return Action{}, false
			}
		}
		return a, true
	}
	if len(fields) != 4 {
		return Action{}, false
	}
	switch a.Action {
	case "add", "remove", "clear":
		return a, a.Replacement == "" && a.SHA256 == ""
	case "edit":
		return a, aliasPattern.MatchString(a.Replacement) && a.Alias != a.Replacement && a.SHA256 == ""
	case "deploy", "update":
		return a, a.Replacement == "" && digestPattern.MatchString(a.SHA256)
	}
	return Action{}, false
}

// Host is built only from the read-only deployment inventory. Never let an
// HTTP parameter become an ssh destination, option, command, or path.
type Host struct {
	name, user, port, key string
}

type Hosts map[string]Host

func (hosts Hosts) Names() []string {
	names := make([]string, 0, len(hosts))
	for name := range hosts {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func Inventory() Hosts {
	f, err := os.Open(configDir + "/config")
	if err != nil {
		return nil
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil || len(data) > 65536 {
		return nil
	}
	return parseHosts(data)
}

// Accept a deliberately small subset of OpenSSH config. In particular no
// wildcards, Include, Match, ProxyCommand, local commands or expansions.
func parseHosts(data []byte) Hosts {
	hosts := Hosts{}
	var alias string
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line, _, _ := strings.Cut(scanner.Text(), "#")
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 2 {
			return nil
		}
		key, val := strings.ToLower(fields[0]), fields[1]
		if key == "host" {
			if _, duplicate := hosts[val]; duplicate || !aliasPattern.MatchString(val) {
				return nil
			}
			alias = val
			hosts[alias] = Host{}
			continue
		}
		h, ok := hosts[alias]
		if !ok {
			return nil
		}
		switch key {
		case "hostname":
			ip, err := netip.ParseAddr(val)
			if h.name != "" || !(dnsPattern.MatchString(val) || (err == nil && ip.Zone() == "")) {
				return nil
			}
			h.name = val
		case "user":
			if h.user != "" || val == "root" || !userPattern.MatchString(val) {
				return nil
			}
			h.user = val
		case "identityfile":
			if h.key != "" || !aliasPattern.MatchString(filepath.Base(val)) || val != configDir+"/"+filepath.Base(val) {
				return nil
			}
			h.key = val
		case "port":
			n, err := strconv.ParseUint(val, 10, 16)
			if h.port != "" || err != nil || n == 0 {
				return nil
			}
			h.port = strconv.Itoa(int(n))
		default:
			return nil
		}
		hosts[alias] = h
	}
	if scanner.Err() != nil {
		return nil
	}
	for k, h := range hosts {
		if h.name == "" || h.key == "" || h.user == "" {
			return nil
		}
		if h.port == "" {
			h.port = "22"
			hosts[k] = h
		}
	}
	return hosts
}

// Prepared reports only local prerequisites. Remote checks still require a
// registered alias. Do not establish connections while listing the inventory.
func (hosts Hosts) Prepared() []string {
	ready := []string{}
	if !HasSSH() || !readable(configDir+"/known_hosts") {
		return ready
	}
	if _, err := user.LookupId(strconv.Itoa(os.Getuid())); err != nil {
		return ready
	}
	if _, managed := cprtransfer.ManagedProfile(""); managed {
		for _, name := range hosts.Names() {
			if ok, _ := cprtransfer.ManagedProfile(name); ok && readable(hosts[name].key) {
				ready = append(ready, name)
			}
		}
		return ready
	}
	return hosts.preparedProfiles(os.Getenv("CPR_TRANSFER_PROFILES_FILE"))
}

func (hosts Hosts) preparedProfiles(path string) []string {
	ready := []string{}
	file, err := os.Open(path)
	if err != nil {
		return ready
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	var manifest struct {
		Profiles map[string]struct {
			CA   string `json:"ca_file"`
			Cert string `json:"cert_file"`
			Key  string `json:"key_file"`
		} `json:"profiles"`
	}
	if err != nil || len(data) > 1<<20 || common.Unmarshal(data, &manifest) != nil {
		return ready
	}
	for _, name := range hosts.Names() {
		p, ok := manifest.Profiles[name]
		if ok && readable(hosts[name].key) && readable(p.CA) && readable(p.Cert) && readable(p.Key) {
			ready = append(ready, name)
		}
	}
	return ready
}

func readable(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return false
	}
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	file.Close()
	return true
}
