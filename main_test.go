package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestSnapshotRejectsLinksAndDuplicateNames(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input")
	link := filepath.Join(dir, "link")
	output := filepath.Join(dir, "snapshot")
	if err := os.WriteFile(input, []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(input, link); err != nil {
		t.Fatal(err)
	}
	if err := snapshot(link, output); err == nil {
		t.Fatal("followed symlink")
	}
	if err := snapshot(input, output); err != nil {
		t.Fatal(err)
	}
	if err := snapshot(input, output); err == nil {
		t.Fatal("overwrote input with the same basename")
	}
}

// Exercise the real Pi tool dispatch and Docker runtime, without model weights,
// external API calls, or an API key. Opt in with an already installed image.
func TestPiBoundary(t *testing.T) {
	image := os.Getenv("PARROT_TEST_IMAGE")
	if image == "" {
		t.Skip("set PARROT_TEST_IMAGE to a locally installed Parrot image")
	}
	dir := t.TempDir()
	binary := filepath.Join(dir, "parrot-pi")
	t.Setenv("PARROT_PROJECT_HOME", filepath.Join(dir, "projects"))
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	marker := filepath.Join(dir, "host-only")
	if err := os.WriteFile(marker, []byte("host secret"), 0600); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(dir, "sample")
	if err := os.WriteFile(input, []byte("evidence-123"), 0600); err != nil {
		t.Fatal(err)
	}
	type call struct {
		name string
		args map[string]any
		want string
	}
	calls := []call{
		{"bash", map[string]any{"command": "test ! -e '" + marker + "' && test ! -w /evidence/sample && test \"$(ls /sys/class/net)\" = lo && cat /evidence/sample"}, "evidence-123"},
		{"write", map[string]any{"path": "result.txt", "content": "original"}, ""},
		{"edit", map[string]any{"path": "result.txt", "edits": []map[string]string{{"oldText": "original", "newText": "updated"}}}, ""},
		{"read", map[string]any{"path": "result.txt"}, "updated"},
		{"bash", map[string]any{"command": "cat /work/result.txt"}, "updated"},
		{"bash", map[string]any{"command": "sleep 30", "timeout": 1}, ""},
		{"bash", map[string]any{"command": "touch '" + marker + ".fallback'"}, ""},
	}
	turn := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tools    []struct{ Function struct{ Name string } }
			Messages []struct {
				Role    string
				Content json.RawMessage
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			http.Error(w, "invalid", 400)
			return
		}
		var names []string
		for _, tool := range req.Tools {
			names = append(names, tool.Function.Name)
		}
		sort.Strings(names)
		if !slices.Equal(names, []string{"bash", "edit", "read", "write"}) {
			t.Errorf("unexpected tools: %v", names)
		}
		if turn > 0 && turn <= len(calls) {
			last := req.Messages[len(req.Messages)-1]
			if last.Role != "tool" || !strings.Contains(string(last.Content), calls[turn-1].want) {
				t.Errorf("%s result: %s", calls[turn-1].name, last.Content)
			}
		}
		delta := map[string]any{"role": "assistant"}
		reason := "stop"
		if turn < len(calls) {
			c := calls[turn]
			args, _ := json.Marshal(c.args)
			delta["tool_calls"] = []any{map[string]any{"index": 0, "id": fmt.Sprintf("call_%d", turn), "type": "function", "function": map[string]string{"name": c.name, "arguments": string(args)}}}
			reason = "tool_calls"
		} else {
			delta["content"] = "finished"
		}
		turn++
		w.Header().Set("Content-Type", "text/event-stream")
		chunk, _ := json.Marshal(map[string]any{"id": "offline", "object": "chat.completion.chunk", "model": "fixture", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}})
		fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
	}))
	defer server.Close()
	model := filepath.Join(dir, "provider.json")
	config := fmt.Sprintf(`{"providers":{"fixture":{"baseUrl":%q,"api":"openai-completions","apiKey":"test","models":[{"id":"fixture"}]}}}`, server.URL+"/v1")
	if err := os.WriteFile(model, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "-project", "fixture", "-scope", "Inspect supplied sample.", "-audit", filepath.Join(dir, "audit"), "-image", image, "-models", model, "-model", "fixture/fixture", input)
	cmd.Env = append(os.Environ(), "PI_OFFLINE=1")
	out, err := cmd.CombinedOutput()
	server.Close()
	if err != nil || turn != len(calls)+1 {
		t.Fatalf("turns=%d: %v: %s", turn, err, out)
	}
	logs, err := filepath.Glob(filepath.Join(dir, "audit", "*", "*.jsonl"))
	if err != nil || len(logs) < len(calls) {
		t.Fatalf("missing execution records: %v, %v", logs, err)
	}
	if _, err := os.Stat(marker + ".fallback"); !os.IsNotExist(err) {
		t.Fatalf("unexpected host fallback: %v", err)
	}
	var failedAfterTimeout bool
	for _, path := range logs {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(data, []byte(".fallback")) {
			continue
		}
		lines := bytes.Split(bytes.TrimSpace(data), []byte("\n"))
		var end struct{ Event, Value string }
		if err := json.Unmarshal(lines[len(lines)-1], &end); err != nil {
			t.Fatal(err)
		}
		failedAfterTimeout = end.Event == "end" && end.Value != "ok"
	}
	if !failedAfterTimeout {
		t.Fatal("command after cancellation did not fail closed")
	}
	turns, err := filepath.Glob(filepath.Join(dir, "audit", "*", "turn-*.json"))
	if err != nil || len(turns) != turn {
		t.Fatalf("expected %d turn records; found %d: %v", turn, len(turns), err)
	}
}
