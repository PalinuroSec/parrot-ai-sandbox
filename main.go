// parrot-pi launches a managed Pi session or services its guest tool calls.
package main

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

//go:embed pi.ts
var adapter []byte

//go:embed plugins/codex/skills/offline-analysis/SKILL.md
var skill []byte

// Downloadable analysis bundles pin disposable workspaces to the offline
// policy at link time. Preserve the existing local launcher's default.
var disposableNetwork = "host"

func id(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	var err error
	if len(os.Args) == 4 && os.Args[1] == "project-reap" {
		err = reapProject(ctx, os.Args[2], os.Args[3])
	} else if len(os.Args) > 1 && strings.HasPrefix(os.Args[1], "plugin-") {
		err = pluginMain(ctx, os.Args[1:])
	} else if os.Getenv("PARROT_SESSION") != "" {
		err = guest(ctx, os.Args[1:])
	} else {
		err = launch(ctx)
	}
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			os.Exit(exit.ExitCode())
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// remove uses a separate deadline because cleanup must also run after cancellation.
func remove(name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "rm", "-f", name).CombinedOutput()
	if err != nil {
		return fmt.Errorf("remove %s: %v: %s", name, err, out)
	}
	return nil
}

func launch(ctx context.Context) error {
	workspace := flag.Bool("workspace", false, "open an operator-owned workspace for harness plugins instead of launching Pi")
	project := flag.String("project", "", "named project with a persistent /work directory")
	stopProject := flag.String("stop-project", "", "remove the named project's container and preserve its work")
	image := flag.String("image", "docker.parrot.run/parrotsec/core:latest", "trusted, locally installed Parrot image")
	scope := flag.String("scope", "", "authorized offline analysis objective (required)")
	auditRoot := flag.String("audit", "", "parent directory for private session logs (required)")
	models := flag.String("models", "", "trusted Pi models.json (optional, e.g. for local inference)")
	model := flag.String("model", "", "Pi provider/model")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: parrot-pi -scope OBJECTIVE -audit DIRECTORY [options] [evidence-file ...]")
		flag.PrintDefaults()
	}
	flag.Parse()
	if *stopProject != "" {
		if flag.NFlag() != 1 || flag.NArg() != 0 {
			return errors.New("use -stop-project on its own")
		}
		return stopNamedProject(ctx, *stopProject)
	}
	if strings.TrimSpace(*scope) == "" || *auditRoot == "" || *image == "" || strings.HasPrefix(*image, "-") {
		return errors.New("provide -scope, -audit and a valid image reference")
	}
	trace := id(16)
	audit, err := filepath.Abs(filepath.Join(*auditRoot, trace))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(audit), 0700); err != nil {
		return err
	}
	if *project != "" {
		dir, err := projectDir(*project)
		if err != nil {
			return err
		}
		root := filepath.Dir(dir)
		if err := privateDir(root, true); err != nil {
			return err
		}
		root, err = filepath.EvalSymlinks(root)
		if err != nil {
			return err
		}
		for _, p := range []string{filepath.Dir(audit), os.TempDir()} {
			resolved, err := filepath.EvalSymlinks(p)
			if err != nil {
				return err
			}
			if rel, err := filepath.Rel(root, resolved); err != nil || filepath.IsLocal(rel) {
				return errors.New("keep audit and temporary directories outside the managed projects tree")
			}
		}
	}
	if err := os.Mkdir(audit, 0700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "parrot-pi-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	evidence := filepath.Join(tmp, "evidence")
	if err := os.Mkdir(evidence, 0755); err != nil {
		return err
	}
	if err := os.Chmod(evidence, 0755); err != nil {
		return err
	}
	for _, path := range flag.Args() {
		if err := snapshot(path, filepath.Join(evidence, filepath.Base(path))); err != nil {
			return err
		}
	}
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	if !*workspace {
		if err := preparePi(tmp, binary, *models); err != nil {
			return err
		}
	}
	var cid, work string
	var release func()
	if *project == "" {
		cid, err = startContainer(ctx, *image, "parrot-pi-"+trace, evidence, []string{"--network=" + disposableNetwork, "--user=65534:65534", "--tmpfs=/work:rw,nosuid,nodev,size=256m,mode=1777"})
		release = func() {
			if err := remove(cid); err != nil {
				fmt.Fprintln(os.Stderr, err)
			}
		}
	} else {
		cid, work, release, err = openProject(ctx, *project, *image, *scope, evidence)
	}
	if err != nil {
		return err
	}
	defer release()
	if *project != "" {
		if err := os.RemoveAll(evidence); err != nil {
			return err
		}
	}
	resolved, err := exec.CommandContext(ctx, "docker", "inspect", "--format", "{{.Image}}", cid).Output()
	if err != nil {
		return fmt.Errorf("identify running image: %w", err)
	}
	metadata := map[string]string{
		"trace_id": trace, "image": *image, "image_id": strings.TrimSpace(string(resolved)),
		"container": cid, "scope": *scope, "started": time.Now().UTC().Format(time.RFC3339Nano),
	}
	if *project != "" {
		metadata["project"] = *project
		metadata["work"] = work
		fmt.Fprintln(os.Stderr, "Project work:", work)
	}
	manifest, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(audit, "session.json"), manifest, 0600); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "Session audit:", audit)
	if *workspace {
		// Clients with native remote file operations (notably Codex) resolve
		// workspace instructions inside the guest, not in the host plugin.
		if *project == "" {
			seed := exec.CommandContext(ctx, "docker", "exec", "-i", cid, "tee", "/work/AGENTS.md")
			seed.Stdin = strings.NewReader(workspaceInstructions(*scope))
			seed.Stderr = os.Stderr
			if err := seed.Run(); err != nil {
				return fmt.Errorf("initialize workspace instructions: %w", err)
			}
		}
		fmt.Println(filepath.Join(audit, "session.json"))
		if *project != "" {
			err := exec.CommandContext(ctx, "docker", "wait", cid).Run()
			if ctx.Err() == nil {
				return err
			}
			return nil
		}
		<-ctx.Done()
		return nil
	}
	args := []string{
		"--agent-dir", tmp, "--no-session", "--no-approve", "--no-extensions", "--no-skills", "--no-mcp",
		"--no-context-files", "--no-prompt-templates", "--no-builtin-tools",
		"-e", filepath.Join(tmp, "pi.ts"), "--append-system-prompt", filepath.Join(tmp, "instructions.md"),
	}
	if *model != "" {
		args = append(args, "--model", *model)
	}
	pi := exec.CommandContext(ctx, "pi", append(args, "--", "Authorized offline analysis scope: "+*scope)...)
	pi.Dir = tmp
	pi.Env = append(os.Environ(), "PI_CODING_AGENT_DIR="+tmp, "PARROT_SESSION="+trace,
		"PARROT_CONTAINER="+cid, "PARROT_AUDIT="+audit, "PARROT_RUNNER="+binary)
	pi.Stdin, pi.Stdout, pi.Stderr = os.Stdin, os.Stdout, os.Stderr
	return pi.Run()
}

func preparePi(tmp, binary, models string) error {
	settings, err := json.Marshal(map[string]string{"shellPath": binary})
	if err != nil {
		return err
	}
	for path, data := range map[string][]byte{"settings.json": settings, "pi.ts": adapter, "instructions.md": skill} {
		if err := os.WriteFile(filepath.Join(tmp, path), data, 0600); err != nil {
			return err
		}
	}
	if models != "" {
		return snapshot(models, filepath.Join(tmp, "models.json"))
	}
	return nil
}

func startContainer(ctx context.Context, image, name, evidence string, options []string) (string, error) {
	args := []string{"run", "--detach", "--init", "--rm", "--pull=never", "--name", name,
		"--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges",
		"--pids-limit=128", "--cpus=1", "--memory=512m",
		"--tmpfs=/tmp:rw,nosuid,nodev,size=64m,mode=1777", "--mount", "type=bind,source=" + evidence + ",target=/evidence,readonly",
		"--workdir=/work", "--entrypoint=/bin/sleep"}
	args = append(args, options...)
	create := exec.CommandContext(ctx, "docker", append(args, image, "28800")...)
	create.Stderr = os.Stderr
	container, err := create.Output()
	if err != nil {
		return "", fmt.Errorf("start offline workspace: %w", err)
	}
	cid := strings.TrimSpace(string(container))
	if len(cid) != 64 {
		return "", fmt.Errorf("unexpected container ID; inspect %s", name)
	}
	return cid, nil
}

// Copy regular files, never mount an operator's directory, devices or sockets.
func snapshot(src, dst string) error {
	in, err := openInput(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("not a regular file: %s", src)
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Chmod(0444)
	}
	return errors.Join(err, out.Close())
}
