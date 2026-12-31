// Package update manages signed Linux amd64 application releases in Docker.
package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"golang.org/x/mod/semver"
)

const repository = "Victor-Tau/new-api"
const maxBinary = 512 << 20

var (
	// The release workflow embeds the DER public key, never the signing key.
	PublicKey  string
	Commit     string
	BuildTime  string
	tagPattern = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-(alpha|beta|rc)\.[0-9]+)?$`)
	client     = &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		host := req.URL.Hostname()
		if len(via) > 4 || req.URL.Scheme != "https" || (host != "github.com" && !strings.HasSuffix(host, ".githubusercontent.com")) {
			return errors.New("unexpected release redirect")
		}
		return nil
	}}
)

func ValidTag(tag string) bool {
	return len(tag) <= 64 && tagPattern.MatchString(tag) && semver.IsValid(tag)
}

type Release struct {
	DockerOnly   bool   `json:"docker_only,omitempty"`
	Minimum      string `json:"minimum_version,omitempty"`
	RollbackSafe *bool  `json:"rollback_safe,omitempty"`
	checked      *manifest
	customer     bool
	Tag          string `json:"tag_name"`
	Published    string `json:"published_at"`
	Body         string `json:"body"`
	Draft        bool   `json:"draft"`
	Prerelease   bool   `json:"prerelease"`
	Assets       []struct {
		Name string `json:"name"`
	} `json:"assets,omitempty"`
}

func latest(releases []Release, current string) *Release {
	major := semver.Major(current)
	var best *Release
	for i := range releases {
		r := &releases[i]
		if !ValidTag(r.Tag) || r.Tag == "v0.0.0" || r.Draft || r.Prerelease || semver.Prerelease(r.Tag) != "" {
			continue
		}
		if major != semver.Major(r.Tag) {
			continue
		}
		if best == nil || semver.Compare(r.Tag, best.Tag) > 0 {
			best = r
		}
	}
	return best
}

var downloadPercent atomic.Int64

type progressWriter struct {
	dst           io.Writer
	size, written int64
}

func (p *progressWriter) Write(data []byte) (int, error) {
	n, err := p.dst.Write(data)
	p.written += int64(n)
	if p.size > 0 {
		downloadPercent.Store(min(99, p.written*100/p.size))
	}
	return n, err
}

func get(ctx context.Context, url string, dst io.Writer, limit int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("release request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("release server HTTP %d", resp.StatusCode)
	}
	if limit == maxBinary {
		dst = &progressWriter{dst: dst, size: resp.ContentLength}
	}
	n, err := io.Copy(dst, io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return err
	}
	if n > limit || n == 0 {
		return errors.New("invalid release asset size")
	}
	return nil
}

var catalog struct {
	sync.Mutex
	entries []Release
	expires time.Time
	err     error
}

// Check only advertises complete official releases. Installation bypasses the cache.
func Check(ctx context.Context, fresh bool) (*Release, error) {
	return checkRelease(ctx, common.Version, fresh, false)
}

// CheckStack describes the release for the running platform. The host
// coordinator supplies the observed stack version separately when staging.
func CheckStack(ctx context.Context) (*Release, error) {
	return checkRelease(ctx, common.Version, false, true)
}

func checkRelease(ctx context.Context, current string, fresh, stack bool) (*Release, error) {
	catalog.Lock()
	defer catalog.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if fresh || time.Now().After(catalog.expires) {
		var b strings.Builder
		err := get(ctx, "https://api.github.com/repos/"+repository+"/releases?per_page=100", &b, 8<<20)
		var releases []Release
		if err == nil {
			err = common.UnmarshalJsonStr(b.String(), &releases)
		}
		catalog.err = err
		catalog.expires = time.Now().Add(time.Minute)
		if err == nil {
			catalog.entries = nil
			for _, r := range releases {
				assets := map[string]bool{}
				for _, a := range r.Assets {
					assets[a.Name] = true
				}
				r.Assets = nil
				r.customer = assets[customerAsset(r.Tag)]
				r.DockerOnly = false
				r.Minimum = ""
				r.RollbackSafe = nil
				if assets["release.json"] && assets["release.sig"] && assets["new-api-"+r.Tag] {
					catalog.entries = append(catalog.entries, r)
				}
			}
		}
	}
	if catalog.err != nil {
		return nil, catalog.err
	}
	r := latest(catalog.entries, current)
	if r == nil {
		return nil, nil
	}
	// Only cache the signed policy. Eligibility depends on both the active
	// version and the mode. Installation always fetches its own copy.
	result := *r
	if !fresh && (stack || Enabled()) && semver.Compare(r.Tag, current) > 0 {
		if r.checked == nil {
			m, _, _, err := fetchManifest(ctx, r.Tag)
			if err != nil {
				return nil, err
			}
			r.checked = &m
		}
		m := r.checked
		result.Minimum = m.Minimum
		result.DockerOnly = semver.Compare(current, m.Minimum) < 0 || stack && (!r.customer || !m.stackAssets())
		manual := !stack && m.canRollBackTo(current)
		result.RollbackSafe = &manual
	}
	return &result, nil
}

type manifest struct {
	Version        string `json:"version"`
	Platform       string `json:"platform"`
	SHA256         string `json:"sha256"`
	ImageDigest    string `json:"image_digest,omitempty"`
	CustomerSHA256 string `json:"customer_sha256,omitempty"`
	Minimum        string `json:"minimum_version"`
	Rollback       bool   `json:"rollback_safe"`
	ManualRollback *bool  `json:"manual_rollback_safe,omitempty"`
	Format         int    `json:"format"`
}

// Older format 1 releases used a single flag for both startup recovery
// and manual rollback. New workers enforce the additional signed restriction.
func (m manifest) canRollBackTo(previous string) bool {
	return m.Rollback && (m.ManualRollback == nil || *m.ManualRollback) &&
		semver.Major(previous) == semver.Major(m.Version) &&
		semver.Compare(previous, m.Minimum) >= 0 && semver.Compare(previous, m.Version) < 0
}

func verifyManifest(tag string, body, signature []byte) (manifest, error) {
	var m manifest
	der, err := base64.StdEncoding.DecodeString(PublicKey)
	if err != nil {
		return m, err
	}
	key, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return m, err
	}
	pub, ok := key.(ed25519.PublicKey)
	if !ok || !ed25519.Verify(pub, body, signature) {
		return m, errors.New("invalid release signature")
	}
	if common.Unmarshal(body, &m) != nil || !ValidTag(tag) || m.Version != tag || m.Platform != "linux/amd64" || m.Format != 1 || !ValidTag(m.Minimum) || len(m.SHA256) != 64 {
		return m, errors.New("incompatible release manifest")
	}
	return m, nil
}

func localManifest(dir, tag string) (manifest, error) {
	if !ValidTag(tag) {
		return manifest{}, errors.New("invalid version")
	}
	body, err := readReleaseFile(dir, "release.json", 16384)
	if err != nil {
		return manifest{}, err
	}
	signature, err := readReleaseFile(dir, "release.sig", ed25519.SignatureSize)
	if err != nil {
		return manifest{}, err
	}
	return verifyManifest(tag, body, signature)
}

func readReleaseFile(dir, name string, limit int64) ([]byte, error) {
	f, err := openReleaseFile(dir, name, limit)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit+1))
}

func openReleaseFile(dir, name string, limit int64) (*os.File, error) {
	path := filepath.Join(dir, name)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > limit {
		return nil, errors.New("invalid local release asset")
	}
	return os.Open(path)
}

func verifiedBinary(dir, tag string) (string, error) {
	m, err := localManifest(dir, tag)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "new-api")
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, maxBinary+1))
	if err != nil || n > maxBinary || hex.EncodeToString(h.Sum(nil)) != m.SHA256 {
		return "", errors.New("release checksum mismatch")
	}
	return path, nil
}

func fetchManifest(ctx context.Context, tag string) (manifest, string, string, error) {
	base := "https://github.com/" + repository + "/releases/download/" + tag + "/"
	var body, sig strings.Builder
	if err := get(ctx, base+"release.json", &body, 16384); err != nil {
		return manifest{}, "", "", err
	}
	if err := get(ctx, base+"release.sig", &sig, ed25519.SignatureSize); err != nil {
		return manifest{}, "", "", err
	}
	m, err := verifyManifest(tag, []byte(body.String()), []byte(sig.String()))
	return m, body.String(), sig.String(), err
}

func download(ctx context.Context, tag string) error {
	m, body, sig, err := fetchManifest(ctx, tag)
	if err != nil {
		return err
	}
	if semver.Compare(common.Version, m.Minimum) < 0 {
		return errors.New("intermediate release required")
	}
	dir, err := os.MkdirTemp(root, ".download-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	for name, data := range map[string]string{"release.json": body, "release.sig": sig} {
		if err = os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(filepath.Join(dir, "new-api"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return err
	}
	err = get(ctx, "https://github.com/"+repository+"/releases/download/"+tag+"/new-api-"+tag, f, maxBinary)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if _, err = verifiedBinary(dir, tag); err != nil {
		return err
	}
	dest := filepath.Join(root, tag)
	if existing, verifyErr := verifiedBinary(dest, tag); verifyErr == nil {
		installed, readErr := os.ReadFile(filepath.Join(filepath.Dir(existing), "release.json"))
		if readErr != nil || string(installed) != body {
			return errors.New("release tag changed")
		}
		return nil
	}
	if err = os.RemoveAll(dest); err != nil {
		return err
	}
	return os.Rename(dir, dest)
}
