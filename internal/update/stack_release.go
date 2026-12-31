package update

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

const (
	customerArchive = "customer.tar.gz"
	maxCustomer     = 128 << 20
	maxExpanded     = 512 << 20
	maxEntries      = 20000
)

var (
	sha256Pattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
	errCustomer   = errors.New("invalid customer archive")
)

func customerAsset(tag string) string { return "new-api-customer-" + tag + ".tar.gz" }

// Format 1 remains usable by the single-worker supervisor. The stack
// coordinator additionally requires all three signed digests.
func (m manifest) stackAssets() bool {
	image, ok := strings.CutPrefix(m.ImageDigest, "sha256:")
	return m.Rollback && ok && sha256Pattern.MatchString(image) &&
		sha256Pattern.MatchString(m.SHA256) && sha256Pattern.MatchString(m.CustomerSHA256)
}

func (m manifest) stackImage(active string) (string, error) {
	if !ValidTag(active) || !isUpgrade(active, m.Version) || !m.stackAssets() {
		return "", errors.New("incompatible stack release")
	}
	if semver.Compare(active, m.Minimum) < 0 {
		return "", errors.New("intermediate release required")
	}
	return "ghcr.io/victor-tau/new-api@" + m.ImageDigest, nil
}

// The caller owns the empty staging directory and any partial downloads.
// The updater executable can be older than all four running containers.
func stageStack(ctx context.Context, active, target, dir string) (string, error) {
	if !ValidTag(active) || !isUpgrade(active, target) {
		return "", errors.New("invalid stack update target")
	}
	if err := emptyDirectory(dir); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	r, err := checkRelease(ctx, active, true, true)
	if err != nil {
		return "", err
	}
	if r == nil || r.Tag != target || !r.customer {
		return "", errors.New("stack release unavailable or changed")
	}
	m, body, signature, err := fetchManifest(ctx, target)
	if err != nil {
		return "", err
	}
	if _, err := m.stackImage(active); err != nil {
		return "", err
	}
	for name, value := range map[string]string{"release.json": body, "release.sig": signature} {
		if err := writeAsset(filepath.Join(dir, name), func(dst io.Writer) error {
			_, err := io.WriteString(dst, value)
			return err
		}); err != nil {
			return "", err
		}
	}
	url := "https://github.com/" + repository + "/releases/download/" + target + "/" + customerAsset(target)
	if err := writeAsset(filepath.Join(dir, customerArchive), func(dst io.Writer) error {
		return get(ctx, url, dst, maxCustomer)
	}); err != nil {
		return "", err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return "", err
	}
	defer parent.Close()
	if err := parent.Sync(); err != nil {
		return "", err
	}
	return verifyStack(active, target, dir)
}

func writeAsset(path string, write func(io.Writer) error) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if err = write(f); err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

// Recheck the original signed bytes and customer package locally even if
// the host restarted between staging and activation.
func verifyStack(active, target, dir string) (string, error) {
	m, err := localManifest(dir, target)
	if err != nil {
		return "", err
	}
	image, err := m.stackImage(active)
	if err != nil {
		return "", err
	}
	f, err := openReleaseFile(dir, customerArchive, maxCustomer)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, maxCustomer+1))
	if err != nil || n > maxCustomer || hex.EncodeToString(h.Sum(nil)) != m.CustomerSHA256 {
		return "", errors.New("customer package checksum mismatch")
	}
	return image, nil
}

func emptyDirectory(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(dir) || !info.IsDir() {
		return errors.New("invalid update directory")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return errors.New("update directory is not empty")
	}
	return nil
}

// Extract a verified package into a new unpublished directory. Do not
// install the example proxy configuration or trust any archive permissions.
func extractCustomer(dir, dest string) error {
	if err := emptyDirectory(dest); err != nil {
		return err
	}
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := openReleaseFile(dir, customerArchive, maxCustomer)
	if err != nil {
		return err
	}
	defer f.Close()
	input := bufio.NewReader(f)
	gz, err := gzip.NewReader(input)
	if err != nil {
		return err
	}
	defer gz.Close()
	gz.Multistream(false)
	payload := &io.LimitedReader{R: gz, N: maxExpanded + 1}
	tr := tar.NewReader(payload)
	seen := make(map[string]bool)
	var total int64
	var index bool
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := h.Name
		switch h.Typeflag {
		case tar.TypeDir:
			name = strings.TrimSuffix(name, "/")
		case tar.TypeReg:
		default:
			return errCustomer
		}
		if !fs.ValidPath(name) || strings.Contains(name, "\\") || len(name) > 1024 ||
			len(seen) >= maxEntries || seen[name] || h.Size < 0 || h.Size > maxExpanded-total {
			return errCustomer
		}
		seen[name] = true
		total += h.Size
		if name == "customer-site.conf.example" && h.Typeflag == tar.TypeReg ||
			name == "customer-dist" && h.Typeflag == tar.TypeDir {
			continue
		}
		rel, ok := strings.CutPrefix(name, "customer-dist/")
		if !ok {
			return errCustomer
		}
		if h.Typeflag == tar.TypeDir {
			if err := root.MkdirAll(rel, 0755); err != nil {
				return err
			}
			continue
		}
		if err := root.MkdirAll(filepath.Dir(rel), 0755); err != nil {
			return err
		}
		out, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if err != nil {
			return err
		}
		_, copyErr := io.CopyN(out, tr, h.Size)
		if err := errors.Join(copyErr, out.Close()); err != nil {
			return err
		}
		if rel == "index.html" && h.Size > 0 {
			index = true
		}
	}
	// Read through the gzip checksum. Only zero padding may follow the tar
	// end marker, and a second gzip stream is never part of the package.
	tail, err := io.ReadAll(io.LimitReader(payload, 1<<20))
	if err != nil || !index || payload.N == 0 || len(tail) == 1<<20 || len(bytes.Trim(tail, "\x00")) != 0 {
		return errCustomer
	}
	if _, err := input.Peek(1); err != io.EOF {
		return errCustomer
	}
	// A private updater umask must not make the public assets unreadable
	// by the static server. Keep the caller's staging root private.
	return fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || name == "." {
			return err
		}
		if d.IsDir() {
			return root.Chmod(name, 0755)
		}
		return root.Chmod(name, 0644)
	})
}
