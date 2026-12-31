package serviceconfig

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/cprtransfer"
	"github.com/QuantumNous/new-api/internal/domain"
)

// The running process never mutates global settings in response to an HTTP
// request. Only the next process reads a candidate. Consume the trial before
// loading the environment, so a failed start falls back on the next launch.
type settings struct {
	Revision string
	Active   map[string]string
	Draft    map[string]string
	Phase    string
}

type Status struct {
	Revision string  `json:"revision"`
	Phase    string  `json:"phase"`
	Fields   []Field `json:"fields"`
}

const fileName = "settings"

var mu sync.Mutex
var running settings
var trial bool

func Start() error {
	var s settings
	if _, err := Load(fileName, &s); err != nil {
		return err
	}
	if s.Active == nil {
		s.Active = map[string]string{}
	}
	if s.Revision == "" {
		s.Revision = common.NewRequestId()
	}
	if s.Phase == "" {
		s.Phase = "active"
	}
	trial = false
	if s.Phase == "restarting" {
		s.Phase = "failed"
		if err := Store(fileName, s); err != nil {
			return err
		}
		trial = true
		s.Active = s.Draft
	}
	fields := catalog(domain.Current())
	for name, value := range s.Active {
		field, ok := fields[name]
		if !ok || !field.valid(value) {
			return errInvalid
		}
		switch {
		case strings.HasPrefix(name, "site."):
		case name == "CPR_TRANSFER_PROFILES":
			if err := cprtransfer.InstallManifest(value); err != nil {
				return errInvalid
			}
		case name == "--log-dir":
			os.Args = append(os.Args, "--log-dir="+value)
		default:
			if err := os.Setenv(name, value); err != nil {
				return err
			}
		}
	}
	running = s
	return nil
}

func SiteOverrides(values map[string]string) {
	for name, value := range running.Active {
		if key, ok := strings.CutPrefix(name, "site."); ok {
			values[key] = value
		}
	}
}

func Ready() error {
	if !trial {
		return nil
	}
	running.Draft = nil
	running.Phase = "active"
	running.Revision = common.NewRequestId()
	if err := Store(fileName, running); err != nil {
		return err
	}
	trial = false
	return nil
}

func describe(s settings, fields map[string]Field) Status {
	out := Status{Revision: s.Revision, Phase: s.Phase}
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		field := fields[key]
		value := os.Getenv(key)
		if name, ok := strings.CutPrefix(key, "site."); ok {
			value = common.OptionMap[name]
		}
		if key == "--log-dir" {
			value = filepath.Base(*common.LogDir)
		}
		if key == "NEW_API_SERVICE" {
			value = domain.Current()
		}
		field.Configured = value != ""
		if !field.Secret {
			field.Value = value
		}
		active, managed := s.Active[key]
		field.Managed = managed
		if key == "CPR_TRANSFER_PROFILES" {
			field.Configured = managed
		}
		if s.Draft != nil {
			next, exists := s.Draft[key]
			field.Pending = exists != managed || next != active
			field.Reset = field.Pending && !exists
			if field.Pending && !field.Secret {
				field.Next = next
			}
		}
		out.Fields = append(out.Fields, field)
	}
	return out
}

// An explicit null removes one override. Omitted fields, including secrets,
// are retained. A revision mismatch rejects the entire request.
func Change(action, revision string, changes map[string]*string, validate func(string, string) error) (Status, error) {
	mu.Lock()
	defer mu.Unlock()
	s := running
	fields := catalog(domain.Current())
	if action == "inspect" {
		return describe(s, fields), nil
	}
	if revision == "" || s.Revision != revision || s.Phase == "restarting" || action != "save" && len(changes) != 0 {
		return Status{}, errInvalid
	}
	switch action {
	case "save":
		if len(changes) == 0 {
			return Status{}, errInvalid
		}
		if s.Draft == nil {
			s.Draft = maps.Clone(s.Active)
		} else {
			s.Draft = maps.Clone(s.Draft)
		}
		for key, value := range changes {
			f, ok := fields[key]
			if !ok || f.Kind == "fixed" {
				return Status{}, errInvalid
			}
			if value == nil {
				delete(s.Draft, key)
				continue
			}
			if !f.valid(*value) {
				return Status{}, errInvalid
			}
			if name, ok := strings.CutPrefix(key, "site."); ok {
				if validate == nil || validate(name, *value) != nil {
					return Status{}, errInvalid
				}
			}
			s.Draft[key] = *value
		}
		s.Phase = "saved"
		if maps.Equal(s.Draft, s.Active) {
			s.Phase = "active"
			s.Draft = nil
		}
	case "discard":
		s.Draft = nil
		s.Phase = "active"
	case "restart":
		if s.Draft == nil {
			return Status{}, errInvalid
		}
		s.Phase = "restarting"
	default:
		return Status{}, errInvalid
	}
	s.Revision = common.NewRequestId()
	if err := Store(fileName, s); err != nil {
		return Status{}, err
	}
	running = s
	return describe(s, fields), nil
}

func Restarting() bool {
	mu.Lock()
	defer mu.Unlock()
	return running.Phase == "restarting"
}

func RequestRestart() error {
	if !Restarting() {
		return errInvalid
	}
	p, err := os.FindProcess(os.Getpid())
	if err != nil {
		return err
	}
	return p.Signal(os.Interrupt)
}

// Preserve the original command, including a positional role removed by main.
var originalArgs = slices.Clone(os.Args)

func Launch(owner string, run func() error) error {
	domain.Set(owner)
	env := os.Environ()
	err := Start()
	if err == nil {
		err = run()
	}
	if trial || Restarting() {
		// In case the candidate failed before Ready, Start already recorded a
		// failure and the original settings will be restored on this invocation.
		if e := reexec(originalArgs, env); e != nil {
			return errors.Join(err, e)
		}
	}
	return err
}

// The offline stack coordinator must see the same active profile generation
// as the platform. Do not consume a pending restart or enable draft values.
func GatewayProfiles() error {
	var s settings
	if _, err := Load(fileName, &s); err != nil {
		return err
	}
	if raw, ok := s.Active["CPR_TRANSFER_PROFILES"]; ok {
		return cprtransfer.InstallManifest(raw)
	}
	return nil
}

// Prevent an ordinary option write from appearing to replace an active
// startup override only to be silently undone at the following restart.
func OwnsSiteOption(key string) bool {
	mu.Lock()
	defer mu.Unlock()
	_, active := running.Active["site."+key]
	return active
}
