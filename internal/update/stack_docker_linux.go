package update

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
)

var (
	stackRoles = []string{"platform", "retail", "enterprise", "relay"}
	stackDBs   = []string{"platform", "retail", "enterprise", "profiles"}
)

type stackDocker struct {
	run func(context.Context, io.Reader, io.Writer, ...string) error
}

func runStackCommand(ctx context.Context, in io.Reader, out io.Writer, args ...string) error {
	cmd := exec.CommandContext(ctx, "docker", args...)
	// Do not let the service manager's environment override the installation.
	cmd.Env = []string{"HOME=" + os.Getenv("HOME"), "PATH=" + os.Getenv("PATH")}
	cmd.Stdin, cmd.Stdout = in, out
	cmd.WaitDelay = 2 * time.Second
	return cmd.Run()
}

func (d stackDocker) compose(timeout time.Duration, in io.Reader, out io.Writer, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := []string{"compose", "--env-file", ".env", "-f", "compose.yaml"}
	if err := d.run(ctx, in, out, append(cmd, args...)...); err != nil {
		return fmt.Errorf("compose %s: %w", args[0], err)
	}
	return nil
}

func (d stackDocker) output(args ...string) (string, error) {
	var buf bytes.Buffer
	err := d.compose(30*time.Second, nil, &buf, args...)
	return strings.TrimSpace(buf.String()), err
}

func (d stackDocker) version() (string, error) {
	var v string
	for _, role := range stackRoles {
		got, err := d.output("exec", "-T", role, "/new-api", "--version")
		if err != nil || !ValidTag(got) || v != "" && v != got {
			return "", fmt.Errorf("cannot confirm running version of %s", role)
		}
		v = got
	}
	return v, nil
}

func (d stackDocker) pull(ctx context.Context, image, version string) error {
	if err := d.run(ctx, nil, nil, "pull", "--platform", "linux/amd64", image); err != nil {
		return fmt.Errorf("pull image: %w", err)
	}
	var out bytes.Buffer
	err := d.run(ctx, nil, &out, "run", "--rm", "--network", "none", "--pull", "never", "--entrypoint", "/new-api", image, "--version")
	if err != nil || strings.TrimSpace(out.String()) != version {
		return errors.New("image version mismatch")
	}
	return nil
}

type composeService struct {
	Image       string
	User        string
	Entrypoint  []string
	Environment map[string]string
	Volumes     []struct {
		Type, Source, Target string
		ReadOnly             bool `json:"read_only"`
	}
}

func (s composeService) bind(target, src string, ro bool) bool {
	for _, m := range s.Volumes {
		if m.Target == target && m.Type == "bind" && filepath.Clean(m.Source) == src && m.ReadOnly == ro {
			return true
		}
	}
	return false
}

// In existing installations the host operator can own the Compose files
// while all containers use a dedicated UID. The only files shared with that
// account are in its role-specific, read-only identity mounts.
func identityUID(role string) (int, error) {
	info, err := os.Lstat(filepath.Join("private", role))
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return -1, fmt.Errorf("expected private identity directory for %s", role)
	}
	uid := int(info.Sys().(*syscall.Stat_t).Uid)
	if os.Geteuid() != 0 && uid != os.Geteuid() {
		return -1, fmt.Errorf("cannot manage identity files for %s", role)
	}
	return uid, nil
}

func shareWithRole(role, name string) error {
	uid, err := identityUID(role)
	if err != nil || uid == os.Geteuid() {
		return err
	}
	return os.Lchown(name, uid, -1)
}

func (d stackDocker) configuration() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	config, err := d.output("config", "--format", "json")
	var spec struct{ Services map[string]composeService }
	if err != nil || common.UnmarshalJsonStr(config, &spec) != nil {
		return "", errors.New("cannot resolve Compose configuration")
	}
	image := spec.Services["platform"].Image
	for _, role := range stackRoles {
		uid, err := identityUID(role)
		if err != nil {
			return "", err
		}
		s := spec.Services[role]
		env := s.Environment
		if image == "" || s.Image != image || !slices.Equal(s.Entrypoint, []string{"/new-api"}) ||
			s.User != spec.Services["platform"].User || strings.Split(s.User, ":")[0] != strconv.Itoa(uid) ||
			!s.bind("/run/new-api", filepath.Join(dir, "private", role), true) || !s.bind("/data", filepath.Join(dir, "state", role), false) ||
			env["NEW_API_SERVICE"] != role || env["LOG_SQL_DSN"] != "" ||
			role != "relay" && !stackDSN(env["SQL_DSN"], role) ||
			role == "enterprise" && !stackDSN(env["ORG_SQL_DSN"], "profiles") {
			return "", fmt.Errorf("unsupported Compose configuration for %s", role)
		}
	}
	for _, name := range stackDBs {
		if spec.Services[name+"-db"].Environment["POSTGRES_DB"] != name+"_db" {
			return "", fmt.Errorf("missing managed database for %s", name)
		}
	}
	return image, nil
}

func stackDSN(value, name string) bool {
	return strings.HasPrefix(value, "postgresql://new_api_runtime:") &&
		strings.HasSuffix(value, "@"+name+"-db:5432/"+name+"_db?sslmode=disable")
}

// An offline installation can use a mutable tag. If someone has retagged it
// since startup, recreating the old Compose file would start a different image.
func (d stackDocker) checkRunningImage(old string) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var expected, actual bytes.Buffer
	if err := d.run(ctx, nil, &expected, "image", "inspect", "--format", "{{.Id}}", old); err != nil {
		return errors.New("previous image is not available locally")
	}
	ids, err := d.output(append([]string{"ps", "--quiet"}, stackRoles...)...)
	if err != nil || len(strings.Fields(ids)) != 4 {
		return errors.New("expected exactly four application containers")
	}
	if err := d.run(ctx, nil, &actual, append([]string{"container", "inspect", "--format", "{{.Image}}"}, strings.Fields(ids)...)...); err != nil {
		return errors.New("cannot identify running images")
	}
	images := strings.Fields(actual.String())
	if len(images) != 4 {
		return errors.New("cannot identify four running images")
	}
	for _, image := range images {
		if image != strings.TrimSpace(expected.String()) {
			return errors.New("running image does not match the configured rollback image")
		}
	}
	return nil
}

func (d stackDocker) preflight(j *stackJob) error {
	customer, err := filepath.Abs(filepath.Join(j.dir(), "customer"))
	if err != nil {
		return err
	}
	if err := os.Mkdir(customer, 0755); err != nil {
		return err
	}
	if err := extractCustomer(j.dir(), customer); err != nil {
		return err
	}
	// Recheck the actual program before draining. An image may have been
	// pruned between the two independently authorized admin actions.
	m, err := localManifest(j.dir(), j.State.Pending)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var checksum bytes.Buffer
	if err := d.run(ctx, nil, &checksum, "run", "--rm", "--network", "none", "--pull", "never", "--entrypoint", "sha256sum", j.Image, "/new-api"); err != nil || strings.TrimSpace(checksum.String()) != m.SHA256+"  /new-api" {
		return errors.New("staged application checksum mismatch or missing image")
	}
	v, err := d.version()
	if err != nil || v != j.State.Active {
		return errors.New("running stack changed")
	}
	old, err := d.configuration()
	if err != nil {
		return err
	}
	if err := d.checkRunningImage(old); err != nil {
		return err
	}
	if _, err = stackSites(j.Sites); err != nil {
		return err
	}
	for _, dir := range append(slices.Clone(j.Sites), "state") {
		if err := probeExchange(dir); err != nil {
			return err
		}
	}
	for _, role := range stackRoles {
		if _, err := os.Lstat(holdName(role)); !os.IsNotExist(err) {
			return errors.New("maintenance already active")
		}
	}
	// Preserve all deployment-specific options. Both official pinned manifests
	// and the variable-based template use a single x-image anchor.
	env, err := os.ReadFile(".env")
	if err != nil {
		return err
	}
	compose, err := os.ReadFile("compose.yaml")
	if err != nil {
		return err
	}
	for file, data := range map[string][]byte{".env": env, "compose.yaml": compose} {
		if err := durableFile(filepath.Join(j.dir(), file), data); err != nil {
			return err
		}
	}
	line := regexp.MustCompile("(?m)^NEW_API_IMAGE=[^\\r\\n]+$")
	if len(line.FindAll(env, -1)) != 1 {
		return errors.New("expected a single NEW_API_IMAGE")
	}
	env = line.ReplaceAllLiteral(env, []byte("NEW_API_IMAGE="+j.Image))
	image := regexp.MustCompile(`(?m)^  image: [^\r\n]+$`)
	n := 0
	compose = image.ReplaceAllFunc(compose, func(b []byte) []byte {
		if string(b) == "  image: "+old || bytes.HasPrefix(b, []byte("  image: ${NEW_API_IMAGE")) {
			n++
			return []byte("  image: " + j.Image)
		}
		return b
	})
	if n != 1 {
		return errors.New("cannot identify shared application image")
	}
	if err := durableFile(filepath.Join(j.dir(), "next.env"), env); err != nil {
		return err
	}
	if err := durableFile(filepath.Join(j.dir(), "next.yaml"), compose); err != nil {
		return err
	}
	override := []byte("services:\n  platform:\n    image: " + j.Image + "\n")
	return durableFile(filepath.Join(j.dir(), "gateway.yaml"), override)
}

func (d stackDocker) stop() error {
	// Allow customer requests to drain before stopping the shared relay.
	if err := d.compose(5*time.Minute, nil, nil, "stop", "platform", "retail", "enterprise"); err != nil {
		return err
	}
	return d.compose(5*time.Minute, nil, nil, "stop", "relay")
}

func (d stackDocker) up() error {
	return d.compose(5*time.Minute, nil, nil, append([]string{"up", "-d", "--no-deps", "--pull", "never", "--force-recreate"}, stackRoles...)...)
}

func holdName(role string) string { return filepath.Join("private", role, "stack-hold") }

func releaseStack(id string) error {
	for _, role := range []string{"relay", "enterprise", "retail", "platform"} {
		name := holdName(role)
		data, err := os.ReadFile(name)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || string(data) != id {
			return fmt.Errorf("unexpected maintenance marker on %s", role)
		}
		if err := os.Remove(name); err != nil {
			return err
		}
		if err := syncDir(filepath.Dir(name)); err != nil {
			return err
		}
	}
	return nil
}

func (d stackDocker) switchVersion(j *stackJob) error {
	for _, role := range stackRoles {
		if err := durableFile(holdName(role), []byte(j.State.ID)); err != nil {
			return err
		}
		if err := shareWithRole(role, holdName(role)); err != nil {
			return err
		}
	}
	if err := installConfig(j, true); err != nil {
		return err
	}
	if image, err := d.configuration(); err != nil || image != j.Image {
		return errors.New("candidate Compose image mismatch")
	}
	for i, site := range j.Sites {
		if err := durableFile(filepath.Join(j.dir(), fmt.Sprintf("replacing%d", i)), nil); err != nil {
			return err
		}
		if err := replaceTree(site, func(dir string) error { return copyTree(filepath.Join(j.dir(), "customer"), dir) }); err != nil {
			return fmt.Errorf("install customer site %d: %w", i, err)
		}
	}
	return nil
}

func (d stackDocker) ready(j *stackJob) error {
	if err := d.up(); err != nil {
		return err
	}
	deadline := time.Now().Add(3 * time.Minute)
	for {
		all := true
		for _, role := range stackRoles {
			v, err := d.output("exec", "-T", role, "/new-api", "--stack-ready")
			if err != nil {
				all = false
				break
			}
			if v != j.State.ID+" "+role+" "+j.State.Pending {
				return fmt.Errorf("invalid %s readiness", role)
			}
		}
		if all {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("timed out waiting for all four services")
		}
		time.Sleep(time.Second)
	}
}

func (d stackDocker) gateways(j *stackJob, op string) error {
	file := filepath.Join(j.dir(), "gateways.json")
	var in []byte
	var err error
	if op == "snapshot" {
		aliases, e := d.output("exec", "-T", "platform-db", "psql", "-XAtq", "-v", "ON_ERROR_STOP=1", "-U", "postgres", "-d", "platform_db", "-c", "SELECT coalesce(json_agg(alias ORDER BY alias),'[]') FROM cpr_gateways")
		if e != nil || !common.Valid([]byte(aliases)) {
			return errors.New("cannot read registered gateways")
		}
		in = []byte(aliases)
	} else if in, err = os.ReadFile(file); err != nil {
		return err
	}
	// Run the same pinned helper for all three operations, including recovery.
	// A job name prevents another invocation racing an orphaned SSH operation.
	var out bytes.Buffer
	err = d.compose(24*time.Hour, bytes.NewReader(in), &out, "-f", filepath.Join(j.dir(), "gateway.yaml"), "run", "--name", "new-api-gw-"+j.State.ID, "--pull", "never", "--rm", "--no-deps", "-T", "platform", "--stack-gateways", op)
	if err != nil {
		return fmt.Errorf("private gateway %s: %w", op, err)
	}
	if op == "snapshot" {
		if out.Len() > 1<<20 || !common.Valid(out.Bytes()) {
			return errors.New("invalid gateway snapshot")
		}
		return durableFile(file, out.Bytes())
	}
	return nil
}
