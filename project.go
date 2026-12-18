package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const projectLabel = "org.parrotsec.sandbox.project"
const policyLabel = "org.parrotsec.sandbox.policy"
const idleGrace = time.Minute

var projectName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,62}$`)

func projectDir(name string) (string, error) {
	if !projectName.MatchString(name) || !filepath.IsLocal(name) {
		return "", errors.New("project name must be 1–63 letters, digits, underscores or hyphens, beginning with a letter or digit")
	}
	base := os.Getenv("XDG_DATA_HOME")
	if root := os.Getenv("PARROT_PROJECT_HOME"); root != "" {
		if !filepath.IsAbs(root) || strings.ContainsAny(root, ",\"\n") {
			return "", errors.New("PARROT_PROJECT_HOME must be an absolute bind-mount-compatible path")
		}
		return filepath.Join(root, name), nil
	}
	if base == "" {
		if runtime.GOOS == "windows" {
			base = os.Getenv("LocalAppData")
		}
	}
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".local", "share")
	}
	if !filepath.IsAbs(base) || strings.ContainsAny(base, ",\"\n") {
		return "", errors.New("unsupported XDG_DATA_HOME for a bind mount")
	}
	return filepath.Join(base, "parrot-sandbox", "projects", name), nil
}

// The global engine may be shared by multiple users. Scope the deterministic
// name and ownership label to this operator and their private project tree.
func engineName(dir string) string {
	return fmt.Sprintf("parrot-project-%x", sha256.Sum256([]byte(fmt.Sprintf("%d:%s", os.Getuid(), dir))))
}

func privateDir(dir string, create bool) error {
	if create {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || !privateDirectory(dir, info) {
		return fmt.Errorf("expected an operator-owned private directory: %s", dir)
	}
	return nil
}

// Only adopt a directory we created. In particular -stop-project must not
// delete an unrelated run/ under an existing directory of the same name.
func lockProject(dir string, create bool) (*os.File, error) {
	root := filepath.Dir(dir)
	if err := privateDir(root, create); err != nil {
		return nil, err
	}
	lock, err := lockFile(filepath.Join(root, "."+filepath.Base(dir)+".lock"), lockExclusive)
	if err != nil {
		return nil, err
	}
	marker := filepath.Join(dir, "identity")
	if create {
		err = os.Mkdir(dir, 0700)
		if err == nil {
			err = os.WriteFile(marker, []byte(engineName(dir)), 0600)
		} else if os.IsExist(err) {
			err = nil
		}
	}
	if err == nil {
		var identity []byte
		identity, err = os.ReadFile(marker)
		if err == nil && string(identity) != engineName(dir) {
			err = errors.New("project identity mismatch")
		}
	}
	if err == nil {
		err = privateDir(dir, false)
	}
	if err != nil {
		lock.Close()
		return nil, fmt.Errorf("not a managed project %s: %w", dir, err)
	}
	return lock, nil
}

func dockerText(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", args...)
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", fmt.Errorf("docker %s: %w: %s", args[0], err, exit.Stderr)
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func currentProject(ctx context.Context, dir string) (string, error) {
	cid, err := dockerText(ctx, "ps", "-a", "--no-trunc", "--filter", "label="+projectLabel+"="+engineName(dir), "--format", "{{.ID}}")
	if err != nil || cid == "" {
		return "", err
	}
	decoded, err := hex.DecodeString(cid)
	if err != nil || len(decoded) != 32 {
		return "", errors.New("ambiguous or invalid container identity for project")
	}
	return cid, nil
}

func projectPolicy(image, scope, evidence string) (string, error) {
	entries, err := os.ReadDir(evidence)
	if err != nil {
		return "", err
	}
	// ReadDir sorts names. JSON framing keeps path/content boundaries unambiguous.
	h := sha256.New()
	enc := json.NewEncoder(h)
	enc.Encode([]string{"offline-work-v1", image, scope})
	for _, entry := range entries {
		f, err := os.Open(filepath.Join(evidence, entry.Name()))
		if err != nil {
			return "", err
		}
		digest := sha256.New()
		_, err = io.Copy(digest, f)
		f.Close()
		if err != nil {
			return "", err
		}
		enc.Encode([]string{entry.Name(), hex.EncodeToString(digest.Sum(nil))})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// run/ is private runtime state (never guest-writable); work/ is operator data
// and is never removed. The transaction lock is outside both directories.
func openProject(ctx context.Context, name, image, scope, evidence string) (string, string, func(), error) {
	dir, err := projectDir(name)
	if err != nil {
		return "", "", nil, err
	}
	lock, err := lockProject(dir, true)
	if err != nil {
		return "", "", nil, err
	}
	defer lock.Close()
	imageID, err := dockerText(ctx, "image", "inspect", "--format", "{{.Id}}", image)
	if err != nil {
		return "", "", nil, err
	}
	policy, err := projectPolicy(imageID, scope, evidence)
	if err != nil {
		return "", "", nil, err
	}
	cid, err := currentProject(ctx, dir)
	if err != nil {
		return "", "", nil, err
	}
	work := filepath.Join(dir, "work")
	created := cid == ""
	if cid != "" {
		actual, err := dockerText(ctx, "inspect", "--format", `{{.State.Running}} {{index .Config.Labels "`+policyLabel+`"}}`, cid)
		if err != nil {
			return "", "", nil, err
		}
		if actual != "true "+policy {
			return "", "", nil, errors.New("project container differs in scope, image, evidence or policy; stop it explicitly before changing these")
		}
	} else {
		cid, err = createProject(ctx, dir, imageID, scope, evidence, policy)
		if err != nil {
			return "", "", nil, err
		}
	}
	if err := ensureReaper(dir, cid); err != nil {
		if created {
			err = errors.Join(err, remove(cid))
		}
		return "", "", nil, err
	}
	lease, err := lockFile(coordPath(dir, cid, "users"), lockShared)
	if err != nil {
		return "", "", nil, err
	}
	// Mark BOTH ends of short attachments, even if they fall entirely between
	// reaper checks. Use the open file, never the path of a newer generation.
	if _, err := lease.WriteAt([]byte{1}, 0); err != nil {
		lease.Close()
		return "", "", nil, err
	}
	return cid, work, func() { lease.WriteAt([]byte{1}, 0); lease.Close() }, nil
}

func createProject(ctx context.Context, dir, imageID, scope, evidence, policy string) (string, error) {
	work := filepath.Join(dir, "work")
	if err := os.Mkdir(work, 0700); err != nil && !os.IsExist(err) {
		return "", err
	}
	info, err := os.Lstat(work)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || !safeWorkDir(work, info) {
		return "", fmt.Errorf("expected a dedicated, non-world-writable directory: %s", work)
	}
	runtime := filepath.Join(dir, "run")
	if err := os.RemoveAll(runtime); err != nil {
		return "", err
	}
	snapshotDir := filepath.Join(runtime, "evidence")
	if err := os.MkdirAll(snapshotDir, 0755); err != nil {
		return "", err
	}
	if err := os.Chmod(snapshotDir, 0755); err != nil {
		return "", err
	}
	entries, err := os.ReadDir(evidence)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if err := snapshot(filepath.Join(evidence, entry.Name()), filepath.Join(snapshotDir, entry.Name())); err != nil {
			return "", err
		}
	}
	guide := filepath.Join(runtime, "AGENTS.md")
	if err := os.WriteFile(guide, []byte(workspaceInstructions(scope)), 0444); err != nil {
		return "", err
	}
	if err := os.Chmod(guide, 0444); err != nil {
		return "", err
	}
	uid, gid := os.Getuid(), os.Getgid()
	if uid < 0 {
		uid, gid = 65534, 65534
	} // Linux guest on a Windows host.
	if uid == 0 {
		uid, gid = 65534, 65534
		if err := os.Chown(work, uid, gid); err != nil {
			return "", err
		}
	}
	options := []string{"--network=none", "--user=" + strconv.Itoa(uid) + ":" + strconv.Itoa(gid),
		"--label", projectLabel + "=" + engineName(dir), "--label", policyLabel + "=" + policy,
		"--mount", "type=bind,source=" + work + ",target=/work",
		"--mount", "type=bind,source=" + guide + ",target=/AGENTS.md,readonly"}
	// Podman's keep-id maps the operator to a non-root identity on rootless
	// engines. Docker does not implement that flag; the write probe below is
	// authoritative on engines with other UID mappings.
	if rootless, _ := dockerText(ctx, "info", "--format", "{{.Host.Security.Rootless}}"); rootless == "true" {
		options = append(options, "--userns=keep-id")
	}
	cid, err := startContainer(ctx, imageID, engineName(dir), snapshotDir, options)
	if err != nil {
		return "", err
	}
	if _, err = dockerText(ctx, "exec", cid, "sh", "-ec", `f=$(mktemp /work/.parrot-check.XXXXXXXX); rm -- "$f"`); err != nil {
		return "", errors.Join(fmt.Errorf("project /work is not writable by the mapped UID: %w", err), remove(cid))
	}
	return cid, nil
}

// Unix can pass a flock to the child; Windows claims its lock on startup.
// A later attach recovers if the previous reaper was killed.
func ensureReaper(dir, cid string) error {
	watch, err := lockFile(coordPath(dir, cid, "watch"), lockTryExclusive)
	if errors.Is(err, errLockBusy) {
		return nil
	}
	if err != nil {
		return err
	}
	defer watch.Close()
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	reaper := exec.Command(binary, "project-reap", filepath.Base(dir), cid)
	configureReaper(reaper, watch)
	if err = reaper.Start(); err != nil {
		return err
	}
	return reaper.Process.Release()
}

func stopNamedProject(ctx context.Context, name string) error {
	dir, err := projectDir(name)
	if err != nil {
		return err
	}
	lock, err := lockProject(dir, false)
	if err != nil {
		return err
	}
	defer lock.Close()
	cid, err := currentProject(ctx, dir)
	if err != nil {
		return err
	}
	if cid != "" {
		if err := remove(cid); err != nil {
			return err
		}
	}
	return cleanRuntime(dir, cid)
}

func coordPath(dir, cid, kind string) string {
	if runtime.GOOS == "windows" {
		// NTFS can keep an unlinked file pending until the last handle closes.
		// A replacement generation must be able to create its own lease at once.
		return filepath.Join(dir, "."+cid+"."+kind)
	}
	return filepath.Join(dir, "run", kind)
}

func cleanRuntime(dir, cid string) error {
	if runtime.GOOS == "windows" && cid != "" {
		for _, kind := range []string{"users", "watch"} {
			if err := os.Remove(coordPath(dir, cid, kind)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return os.RemoveAll(filepath.Join(dir, "run"))
}

func reapProject(ctx context.Context, name, cid string) error {
	decoded, err := hex.DecodeString(cid)
	if err != nil || len(decoded) != 32 {
		return errors.New("invalid reaper container ID")
	}
	dir, err := projectDir(name)
	if err != nil {
		return err
	}
	release, err := claimWatch(ctx, dir, cid)
	if errors.Is(err, errLockBusy) {
		return nil
	}
	if err != nil {
		return err
	}
	defer release()
	ticker := time.NewTicker(idleGrace)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			done, err := reapIfIdle(ctx, dir, cid)
			if err != nil || done {
				return err
			}
		}
	}
}

func reapIfIdle(ctx context.Context, dir, cid string) (bool, error) {
	lock, err := lockProject(dir, false)
	if err != nil {
		return false, err
	}
	defer lock.Close()
	current, err := currentProject(ctx, dir)
	if err != nil {
		return false, err
	}
	if current == "" {
		return true, cleanRuntime(dir, cid)
	}
	if current != cid {
		return true, nil
	}
	lease, err := lockFile(coordPath(dir, cid, "users"), lockTryExclusive)
	if errors.Is(err, errLockBusy) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer lease.Close()
	info, err := lease.Stat()
	if err != nil {
		return false, err
	}
	if time.Since(info.ModTime()) < idleGrace {
		return false, nil
	}
	if err := remove(cid); err != nil {
		return false, err
	}
	return true, cleanRuntime(dir, cid)
}
