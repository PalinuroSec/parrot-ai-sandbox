package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGuardRejectsHostToolsAndLookalikeServers(t *testing.T) {
	const tool = "mcp__plugin_parrot-sandbox_workspace__shell"
	const server = "plugin:parrot-sandbox:workspace"
	for _, c := range []struct {
		event, tool, server, source string
		allowed                     bool
	}{
		{"PreToolUse", tool, server, "plugin", true},
		{"PreToolUse", tool, server, "project", false},
		{"PreToolUse", "Bash", "", "", false},
		{"PreSkillShellCommand", "Bash", "", "", false},
	} {
		input, err := json.Marshal(message{"hook_event_name": c.event, "tool_name": c.tool, "mcp_server": message{"name": c.server, "source": c.source}})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := claudeGuard(bytes.NewReader(input), &out); err != nil {
			t.Fatal(err)
		}
		if c.allowed && strings.TrimSpace(out.String()) != "{}" || !c.allowed && !strings.Contains(out.String(), `"permissionDecision":"deny"`) {
			t.Fatalf("unexpected decision for %+v: %s", c, out.String())
		}
	}
}

func TestPluginRejectsSubstitutedWorkspace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.json")
	t.Setenv("PARROT_BINDING", path)
	// A name (including a Docker option) must never be accepted in place of
	// the immutable ID. No Docker or harness process is needed for this test.
	data := `{"trace_id":"` + strings.Repeat("a", 32) + `","container":"--privileged","scope":"test"}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if err := pluginMain(context.Background(), []string{"plugin-shell", "true"}); err == nil || err.Error() != "invalid workspace identity" {
		t.Fatalf("invalid binding: %v", err)
	}
}
