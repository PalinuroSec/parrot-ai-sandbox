package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Binding selection is operator input, never a tool argument. Use the immutable
// container ID; a new container with the old name is not the selected workspace.
func bindPlugin() (string, error) {
	path := os.Getenv("PARROT_BINDING")
	if !filepath.IsAbs(path) {
		return "", errors.New("PARROT_BINDING must identify an operator-selected session.json")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var b struct {
		Trace            string `json:"trace_id"`
		Container, Scope string
	}
	if err := json.Unmarshal(data, &b); err != nil {
		return "", err
	}
	trace, traceErr := hex.DecodeString(b.Trace)
	cid, cidErr := hex.DecodeString(b.Container)
	if traceErr != nil || cidErr != nil || len(trace) != 16 || len(cid) != 32 {
		return "", errors.New("invalid workspace identity")
	}
	for k, v := range map[string]string{"PARROT_SESSION": b.Trace, "PARROT_CONTAINER": b.Container, "PARROT_AUDIT": filepath.Dir(path)} {
		if err := os.Setenv(k, v); err != nil {
			return "", err
		}
	}
	return b.Scope, nil
}

func workspaceInstructions(scope string) string {
	return "Authorized offline analysis scope: " + scope + "\n\n" + string(skill)
}

func pluginMain(ctx context.Context, args []string) error {
	if args[0] == "plugin-guard" {
		return claudeGuard(os.Stdin, os.Stdout)
	}
	scope, err := bindPlugin()
	if err != nil {
		return err
	}
	switch {
	case args[0] == "plugin-shell" && len(args) == 2:
		return runGuest(ctx, []string{"-c", args[1]}, nil, os.Stdout, os.Stderr)
	case args[0] == "plugin-instructions" && len(args) == 1:
		_, err := fmt.Println(workspaceInstructions(scope))
		return err
	case args[0] == "plugin-mcp" && len(args) == 1:
		return serveMCP(ctx, workspaceInstructions(scope))
	case args[0] == "plugin-codex-executor" && len(args) == 1:
		return guest(ctx, []string{"guest", "codex-exec-server", "--listen", "stdio"})
	default:
		return errors.New("unknown plugin operation")
	}
}
