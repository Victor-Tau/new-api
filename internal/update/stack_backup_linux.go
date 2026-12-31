package update

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func stackSites(paths []string) ([]string, error) {
	install, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	roots := []string{install}
	for _, path := range paths {
		path = filepath.Clean(path)
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || !filepath.IsAbs(path) || resolved != path {
			return nil, errors.New("expected absolute customer directories without symlinks")
		}
		for _, existing := range roots {
			if strings.HasPrefix(path+"/", existing+"/") || strings.HasPrefix(existing+"/", path+"/") {
				return nil, errors.New("overlapping installation or customer directories")
			}
		}
		info, err := os.Lstat(filepath.Join(path, "index.html"))
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return nil, errors.New("missing customer index.html")
		}
		roots = append(roots, path)
	}
	return roots[1:], nil
}

func probeExchange(dest string) error {
	path := filepath.Dir(dest)
	first, err := os.MkdirTemp(path, ".probe-")
	if err != nil {
		return err
	}
	defer os.Remove(first)
	second, err := os.MkdirTemp(path, ".probe-")
	if err != nil {
		return err
	}
	defer os.Remove(second)
	var root, target unix.Stat_t
	if unix.Lstat(dest, &target) != nil || unix.Lstat(path, &root) != nil || root.Dev != target.Dev || target.Mode&unix.S_IFMT != unix.S_IFDIR {
		return errors.New("expected a replaceable directory, not a mount point")
	}
	return unix.Renameat2(unix.AT_FDCWD, first, unix.AT_FDCWD, second, unix.RENAME_EXCHANGE)
}

func copyTree(src, dest string) error {
	info, err := os.Lstat(src)
	if err != nil || !info.IsDir() {
		return errors.New("missing backup directory")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	return exec.CommandContext(ctx, "cp", "-a", "--", src+"/.", dest).Run()
}

// Each exchange is atomic, including on another filesystem. The original
// tree remains available in the private backup until an operator prunes it.
func replaceTree(dest string, populate func(string) error) error {
	info, err := os.Lstat(dest)
	if err != nil || !info.IsDir() {
		return errors.New("expected local installation directory")
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dest), ".stack-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := populate(tmp); err != nil {
		return err
	}
	if err := os.Chmod(tmp, info.Mode().Perm()); err != nil {
		return err
	}
	return unix.Renameat2(unix.AT_FDCWD, tmp, unix.AT_FDCWD, dest, unix.RENAME_EXCHANGE)
}

func installConfig(j *stackJob, next bool) error {
	files := []string{".env", "compose.yaml"}
	for i, name := range files {
		source := name
		if next {
			source = []string{"next.env", "next.yaml"}[i]
		}
		b, err := os.ReadFile(filepath.Join(j.dir(), source))
		if err != nil {
			return err
		}
		if err = durableFile(name, b); err != nil {
			return err
		}
	}
	return nil
}

func (d stackDocker) backup(j *stackJob) error {
	for _, name := range stackDBs {
		file := filepath.Join(j.dir(), name+".dump")
		hash := sha256.New()
		err := writeAsset(file, func(w io.Writer) error {
			return d.compose(2*time.Hour, nil, io.MultiWriter(w, hash), "exec", "-T", name+"-db", "pg_dump", "-U", "postgres", "-Fc", "-d", name+"_db")
		})
		if err != nil {
			return fmt.Errorf("backup %s: %w", name, err)
		}
		if err := durableFile(file+".sha256", []byte(fmt.Sprintf("%x", hash.Sum(nil)))); err != nil {
			return err
		}
		f, err := os.Open(file)
		if err != nil {
			return err
		}
		err = d.compose(2*time.Hour, f, nil, "exec", "-T", name+"-db", "pg_restore", "--exit-on-error", "--file=/dev/null")
		if err = errors.Join(err, f.Close()); err != nil {
			return fmt.Errorf("verify %s dump: %w", name, err)
		}
	}
	if err := copyTree("state", filepath.Join(j.dir(), "state")); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	if err := exec.CommandContext(ctx, "tar", "--exclude=private/platform/stack.sock", "-cf", filepath.Join(j.dir(), "private.tar"), "private").Run(); err != nil {
		return err
	}
	for i, path := range j.Sites {
		if err := copyTree(path, filepath.Join(j.dir(), fmt.Sprintf("site%d", i))); err != nil {
			return err
		}
	}
	if err := d.gateways(j, "snapshot"); err != nil {
		return err
	}
	dir, err := os.Open(j.dir())
	if err != nil {
		return err
	}
	defer dir.Close()
	return unix.Syncfs(int(dir.Fd()))
}

// Restore into a separate database. A transactional rename keeps the failed
// candidate for inspection and makes a second recovery after a crash harmless.
func (d stackDocker) restoreDB(j *stackJob, name string) error {
	db := name + "_db"
	prev := "failed_" + strings.ToLower(j.State.ID)
	next := "restore_" + strings.ToLower(j.State.ID)
	sql := func(stmt string) (string, error) {
		return d.output("exec", "-T", name+"-db", "psql", "-XAtq", "-v", "ON_ERROR_STOP=1", "-U", "postgres", "-d", "postgres", "-c", stmt)
	}
	done, err := sql("SELECT count(*) FROM pg_database WHERE datname='" + prev + "'")
	if err != nil {
		return err
	}
	if done == "1" {
		return nil
	}
	if done != "0" {
		return errors.New("unexpected database recovery state")
	}
	file := filepath.Join(j.dir(), name+".dump")
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	hash := sha256.New()
	want, err := os.ReadFile(file + ".sha256")
	if err != nil {
		return err
	}
	n, err := io.Copy(hash, f)
	if err != nil || n == 0 || fmt.Sprintf("%x", hash.Sum(nil)) != string(want) {
		return errors.New("backup checksum mismatch")
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	// Only the scratch name belongs to this exact uncommitted job.
	if _, err := sql("DROP DATABASE IF EXISTS " + next); err != nil {
		return err
	}
	if _, err := sql("CREATE DATABASE " + next + " TEMPLATE template0"); err != nil {
		return err
	}
	if err := d.compose(2*time.Hour, f, nil, "exec", "-T", name+"-db", "pg_restore", "-U", "postgres", "--exit-on-error", "-d", next); err != nil {
		return err
	}
	_, err = sql("BEGIN; ALTER DATABASE " + db + " RENAME TO " + prev + "; ALTER DATABASE " + next + " RENAME TO " + db + "; COMMIT")
	return err
}

func (d stackDocker) recover(j *stackJob) error {
	if !j.Changed {
		return nil
	}
	if err := d.stop(); err != nil {
		return err
	}
	if j.Gateways {
		if err := d.gateways(j, "restore"); err != nil {
			return err
		}
	}
	if j.Started {
		for _, name := range stackDBs {
			if err := d.restoreDB(j, name); err != nil {
				return fmt.Errorf("restore %s: %w", name, err)
			}
		}
		if err := replaceTree("state", func(dest string) error { return copyTree(filepath.Join(j.dir(), "state"), dest) }); err != nil {
			return err
		}
	}
	for i, path := range j.Sites {
		if _, err := os.Lstat(filepath.Join(j.dir(), fmt.Sprintf("replacing%d", i))); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return err
		}
		if err := replaceTree(path, func(dest string) error { return copyTree(filepath.Join(j.dir(), fmt.Sprintf("site%d", i)), dest) }); err != nil {
			return err
		}
	}
	return installConfig(j, false)
}

func (d stackDocker) restartPrevious(j *stackJob) error {
	if j.Changed {
		if err := d.up(); err != nil {
			return err
		}
	} else if err := d.compose(5*time.Minute, nil, nil, "start", "relay", "retail", "enterprise", "platform"); err != nil {
		return err
	}
	deadline := time.Now().Add(3 * time.Minute)
	for {
		ready := true
		for _, role := range stackRoles {
			port := "3000"
			if role == "relay" {
				port = "8443"
			}
			if _, err := d.output("exec", "-T", role, "/bin/bash", "-c", "exec 3<>/dev/tcp/127.0.0.1/"+port); err != nil {
				ready = false
				break
			}
		}
		if ready {
			break
		}
		if time.Now().After(deadline) {
			return errors.New("previous stack did not become ready")
		}
		time.Sleep(time.Second)
	}
	if version, err := d.version(); err != nil || version != j.State.Active {
		return errors.New("previous stack version mismatch")
	}
	return nil
}
