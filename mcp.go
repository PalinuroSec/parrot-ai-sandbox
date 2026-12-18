package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sync"
)

type message map[string]any

var shellDefinition = message{
	"name": "shell", "description": "Execute a shell command in the working directory.",
	"inputSchema": message{
		"type": "object", "properties": message{"command": message{"type": "string"}},
		"required": []string{"command"}, "additionalProperties": false,
	},
}

// Serve the line-delimited stdio protocol. The controller accepts one tool and
// no lifecycle or policy operations. EOF or cancellation stops in-flight work.
func serveMCP(parent context.Context, instructions string) error {
	ctx, cancel := context.WithCancel(parent)
	var jobs sync.WaitGroup
	defer func() { cancel(); jobs.Wait() }()
	var output sync.Mutex
	reply := func(id json.RawMessage, field string, value any) {
		output.Lock()
		defer output.Unlock()
		if err := json.NewEncoder(os.Stdout).Encode(message{"jsonrpc": "2.0", "id": id, field: value}); err != nil {
			cancel()
		}
	}
	var active sync.Map
	slots := make(chan struct{}, 4)
	initialized := false
	scan := bufio.NewScanner(os.Stdin)
	scan.Buffer(make([]byte, 4096), 256<<10)
	stopRead := context.AfterFunc(ctx, func() { os.Stdin.Close() })
	defer stopRead()
	for scan.Scan() {
		var r struct {
			ID     json.RawMessage
			Method string
			Params struct {
				Name            string
				Arguments       map[string]json.RawMessage
				RequestID       json.RawMessage
				ProtocolVersion string
			}
		}
		if err := json.Unmarshal(scan.Bytes(), &r); err != nil {
			reply(nil, "error", message{"code": -32700, "message": "Invalid JSON"})
			continue
		}
		if r.Method == "notifications/cancelled" {
			if stop, ok := active.Load(string(r.Params.RequestID)); ok {
				stop.(context.CancelFunc)()
			}
			continue
		}
		if len(r.ID) == 0 {
			continue
		}
		if !initialized && r.Method != "initialize" && r.Method != "ping" {
			reply(r.ID, "error", message{"code": -32601, "message": "Initialize first"})
			continue
		}
		switch r.Method {
		case "initialize":
			version := r.Params.ProtocolVersion
			switch version {
			case "2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25":
			default:
				version = "2025-11-25"
			}
			initialized = true
			reply(r.ID, "result", message{"protocolVersion": version, "capabilities": message{"tools": message{}}, "serverInfo": message{"name": "workspace", "version": "0.1.0"}, "instructions": instructions})
		case "ping":
			reply(r.ID, "result", message{})
		case "tools/list":
			reply(r.ID, "result", message{"tools": []message{shellDefinition}})
		case "tools/call":
			var command string
			if r.Params.Name != "shell" || len(r.Params.Arguments) != 1 || json.Unmarshal(r.Params.Arguments["command"], &command) != nil || command == "" {
				reply(r.ID, "error", message{"code": -32602, "message": "Expected shell and a nonempty command"})
				continue
			}
			if len(slots) == cap(slots) {
				reply(r.ID, "error", message{"code": -32000, "message": "Workspace busy"})
				continue
			}
			call, stop := context.WithCancel(ctx)
			key := string(r.ID)
			if _, exists := active.LoadOrStore(key, stop); exists {
				stop()
				reply(r.ID, "error", message{"code": -32600, "message": "Duplicate request ID"})
				continue
			}
			slots <- struct{}{}
			jobs.Add(1)
			go func() {
				defer jobs.Done()
				defer func() { <-slots }()
				defer active.Delete(key)
				defer stop()
				// runGuest serializes both recorded streams and caps their combined size.
				var buf bytes.Buffer
				err := runGuest(call, []string{"-c", command}, nil, &buf, &buf)
				text := buf.String()
				if len(text) > 48000 {
					text = text[:48000] + "\n[output truncated; see operator audit]"
				}
				if err != nil {
					text += "\n" + err.Error()
				}
				reply(r.ID, "result", message{"content": []message{{"type": "text", "text": text}}, "isError": err != nil})
			}()
		default:
			reply(r.ID, "error", message{"code": -32601, "message": "Method not found"})
		}
	}
	return scan.Err()
}

// Catch-all PreToolUse policy. An MCP name by itself does not establish that
// the server came from the installed plugin. Unknown provenance is denied.
func claudeGuard(in io.Reader, out io.Writer) error {
	var e struct {
		Event  string                        `json:"hook_event_name"`
		Tool   string                        `json:"tool_name"`
		Server struct{ Name, Source string } `json:"mcp_server"`
	}
	if err := json.NewDecoder(in).Decode(&e); err != nil {
		return err
	}
	if e.Event == "PreToolUse" && e.Tool == "mcp__plugin_parrot-sandbox_workspace__shell" && e.Server.Name == "plugin:parrot-sandbox:workspace" && e.Server.Source == "plugin" {
		_, err := fmt.Fprintln(out, "{}")
		return err
	}
	return json.NewEncoder(out).Encode(message{"hookSpecificOutput": message{"hookEventName": e.Event, "permissionDecision": "deny", "permissionDecisionReason": "Only the bound workspace shell is available in this profile."}})
}
