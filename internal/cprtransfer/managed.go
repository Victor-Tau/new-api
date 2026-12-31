package cprtransfer

import (
	"crypto/tls"
	"crypto/x509"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// A managed bundle supplies PEM contents, never paths on the service host.
// Full replacement makes removal explicit and prevents fallback to old keys.
type managedProfile struct {
	config
	CAPEM   string `json:"ca_pem"`
	CertPEM string `json:"cert_pem"`
	KeyPEM  string `json:"key_pem"`
}

type managedManifest struct {
	Profiles map[string]managedProfile `json:"profiles"`
}

var aliasName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$")

// Set only during startup, before the first request or background refresh.
var installed *managedManifest

func parseManaged(raw string) (*managedManifest, error) {
	var m managedManifest
	if len(raw) > 512<<10 || common.DecodeStrictJSON(strings.NewReader(raw), &m) != nil || m.Profiles == nil {
		return nil, ErrProfile
	}
	for name, p := range m.Profiles {
		if !aliasName.MatchString(name) || p.CA != "" || p.Cert != "" || p.Key != "" || p.Origin == p.Transfer || p.MaxRawMiB != nil && !validRawMiB(*p.MaxRawMiB) {
			return nil, ErrProfile
		}
		pool := x509.NewCertPool()
		pair, err := tls.X509KeyPair([]byte(p.CertPEM), []byte(p.KeyPEM))
		if err != nil || !pool.AppendCertsFromPEM([]byte(p.CAPEM)) {
			return nil, ErrProfile
		}
		if _, err = target(p.Origin, p.OriginDial, pool, nil); err != nil {
			return nil, ErrProfile
		}
		if _, err = target(p.Transfer, p.TransferDial, pool, []tls.Certificate{pair}); err != nil {
			return nil, ErrProfile
		}
	}
	return &m, nil
}

func ValidManifest(raw string) bool { _, err := parseManaged(raw); return err == nil }

func InstallManifest(raw string) error {
	m, err := parseManaged(raw)
	if err == nil {
		installed = m
	}
	return err
}

func ManagedProfile(name string) (present, managed bool) {
	if installed == nil {
		return false, false
	}
	_, ok := installed.Profiles[name]
	return ok, true
}
