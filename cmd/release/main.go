// Command release cross-compiles the runner and assembles self-contained
// harness downloads. Run from the repository root with a native Go toolchain.
package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

var targets = []string{"darwin/amd64", "darwin/arm64", "linux/amd64", "linux/arm64", "linux/riscv64", "windows/amd64", "windows/arm64"}

// Only these files are published. Never sweep a developer checkout for files
// (e.g. configuration, local binaries or Python caches).
type bundle struct {
	name    string
	files   []string
	install string
}

var bundles = []bundle{
	{"claude", []string{".claude-plugin/marketplace.json", "plugins/claude/.claude-plugin/plugin.json", "plugins/claude/.mcp.json", "plugins/claude/hooks/hooks.json"}, "Add the extracted directory as a local Claude Code marketplace, then install parrot-sandbox@parrot-security."},
	{"codex", []string{".agents/plugins/marketplace.json", "plugins/codex/.codex-plugin/plugin.json", "plugins/codex/environments.toml", "plugins/codex/skills/offline-analysis/SKILL.md"}, "Register this directory as a local Codex marketplace. Copy plugins/codex/environments.toml into a dedicated CODEX_HOME and replace program with the absolute runner path. The skill alone does not configure the executor; see README.md."},
	{"dsh", []string{"plugins/dsh/package.json", "plugins/dsh/cordis.patch.yml", "plugins/dsh/index.js"}, "Add the extracted plugins/dsh directory with dsh plugin --profile PROFILE add ABSOLUTE_DIRECTORY."},
	{"hermes", []string{"plugins/hermes/plugin.yaml", "plugins/hermes/__init__.py"}, "Copy plugins/hermes (including bin) to the dedicated Hermes profile's plugins/parrot-sandbox directory. Enable parrot-sandbox and select only the parrot_workspace toolset."},
	{"opencode", []string{"plugins/opencode/package.json", "plugins/opencode/index.js"}, "Add the absolute extracted plugins/opencode directory to the operator's OpenCode V2 plugins configuration. Apply the dedicated permission rules in README.md."},
	{"pi", nil, "Start Pi through the runner; its adapter and skill are embedded. Pass -project NAME -scope OBJECTIVE -audit DIRECTORY and your Pi model settings."},
}

func main() {
	version := flag.String("version", "", "release identifier used in filenames (required)")
	target := flag.String("target", "all", "all or one GOOS/GOARCH pair")
	out := flag.String("out", "dist", "new output directory")
	list := flag.Bool("list", false, "print supported targets, one per line")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "unexpected positional arguments")
		os.Exit(2)
	}
	if *list {
		fmt.Println(strings.Join(targets, "\n"))
		return
	}
	if err := build(*version, *target, *out); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func build(version, target, out string) error {
	if !regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,79}$`).MatchString(version) {
		return errors.New("supply a filename-safe -version")
	}
	selected := targets
	if target != "all" {
		if !slices.Contains(targets, target) {
			return fmt.Errorf("unsupported target %q", target)
		}
		selected = []string{target}
	}
	if _, err := os.Lstat(out); err == nil {
		return fmt.Errorf("output already exists: %s", out)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	parent := filepath.Dir(out)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(parent, ".parrot-release-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	var sums strings.Builder
	for _, pair := range selected {
		goos, arch, _ := strings.Cut(pair, "/")
		fmt.Fprintln(os.Stderr, "Building", pair)
		name := "parrot-sandbox"
		if goos == "windows" {
			name += ".exe"
		}
		binary := filepath.Join(stage, name)
		cmd := exec.Command("go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-ldflags=-s -w -X main.disposableNetwork=none", "-o", binary, ".")
		cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+arch, "CGO_ENABLED=0", "GOPROXY=off", "GOTOOLCHAIN=local", "GOWORK=off", "GOFLAGS=")
		cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
		if err := cmd.Run(); err != nil {
			return err
		}
		data, err := os.ReadFile(binary)
		if err != nil {
			return err
		}
		if err := os.Remove(binary); err != nil {
			return err
		}
		for _, b := range bundles {
			filename := fmt.Sprintf("parrot-sandbox-%s-%s-%s-%s.zip", b.name, version, goos, arch)
			sum, err := writeZip(filepath.Join(stage, filename), b, name, data)
			if err != nil {
				return fmt.Errorf("%s: %w", filename, err)
			}
			fmt.Fprintf(&sums, "%x  %s\n", sum, filename)
		}
	}
	if err := os.WriteFile(filepath.Join(stage, "SHA256SUMS"), []byte(sums.String()), 0644); err != nil {
		return err
	}
	return os.Rename(stage, out)
}

func writeZip(path string, b bundle, binary string, data []byte) ([]byte, error) {
	// Identical inputs produce identical ZIP metadata on every build host.
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	add := func(name string, mode os.FileMode, contents []byte) error {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)}
		h.SetMode(mode)
		w, err := z.CreateHeader(h)
		if err != nil {
			return err
		}
		_, err = w.Write(contents)
		return err
	}
	runner := binary
	if b.name != "pi" {
		runner = "plugins/" + b.name + "/bin/" + binary
	}
	if err := add(runner, 0755, data); err != nil {
		return nil, err
	}
	for _, name := range append([]string{"README.md"}, b.files...) {
		contents, err := os.ReadFile(filepath.FromSlash(name))
		if err != nil {
			return nil, err
		}
		if binary == "parrot-sandbox.exe" && (name == "plugins/claude/hooks/hooks.json" || name == "plugins/claude/.mcp.json") {
			contents = bytes.ReplaceAll(contents, []byte(`/bin/parrot-sandbox"`), []byte(`/bin/parrot-sandbox.exe"`))
		}
		if err := add(name, 0644, contents); err != nil {
			return nil, err
		}
	}
	guide := "Extract this archive into a dedicated directory and keep its layout intact.\nRunner: " + runner + "\n\n" + b.install + "\n"
	command := "./" + runner
	if binary == "parrot-sandbox.exe" {
		command = strings.ReplaceAll(command, "/", `\`)
	}
	if b.name != "pi" {
		command += " -workspace"
	}
	guide += "\nFrom the extracted directory, using your own audit directory, scope and input file:\n  " + command + ` -project case-17 -audit audit -scope "Review sample.log for timeout events." sample.log` + "\n"
	if b.name != "pi" {
		guide += "\nKeep the workspace process running. Set PARROT_BINDING to its session.json path in the environment of the process that loads the plugin. See README.md for the required harness settings.\n"
	}
	if err := add("INSTALL.txt", 0644, []byte(guide)); err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, buf.Bytes(), 0644); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(buf.Bytes())
	return sum[:], nil
}
