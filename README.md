# Parrot sandbox for agent harnesses

A Linux launcher and Pi extension for scoped, offline evidence analysis. Pi exposes its usual `bash`, `read`, `edit` and `write` tools. The extension sends their operations to a single disposable Parrot container. Interactive `!` and `!!` commands use the same runner. The model never needs a Docker command. Pi, model authentication and audit storage stay on the host.

## Plugin packages (development builds)

`plugins/` contains adapters for Claude Code, Codex, OpenCode V2, Hermes and DeepSeek Harness (dsh). The installed harness and the Go runner stay on the operator's system. Only the workload runs in Parrot. These are unpublished development packages, not verified public-store listings. The new adapters have not passed end-to-end harness qualification.

Build self-contained plugin directories for the current Linux architecture with `sh package-plugins.sh /absolute/path/to/new-release-dir`. The output contains repository marketplace metadata where supported and a copy of the first-party Go executable in each plugin. Building does not install plugins or fetch dependencies. Official catalog submission, approval and signing are separate release steps.

**Bind an analysis workspace before starting the harness.** From the release directory run:

```sh
./parrot-sandbox -workspace -audit "$HOME/parrot-audit" \
  -scope 'Summarize timeout events in the supplied log.' ./sample.log
```

In the environment of the host harness **process that loads plugins**, set `PARROT_BINDING` to the absolute `session.json` path printed on stdout. Leave the workspace process running. Use a fresh harness session and a dedicated trusted profile; do not hot-enable these plugins in a session with outstanding host tool calls. The binding is shared by all clients given that path; allocate one workspace per scope. The model never supplies a binding, image, mount, Docker option or on/off switch. Closing the workspace removes the container. Disabling the plugin is a separate operator action: stop the protected session first. Ordinary harness sessions without the plugin retain their usual permissions.

| Harness | Installation and execution path |
| --- | --- |
| Claude Code | Add the **built release directory** as a local plugin marketplace, then install `parrot-sandbox@parrot-security`. Requires the documented `PreSkillShellCommand`, command-hook exec form, `onFailure: block`, and MCP provenance support (2.1.332 or newer). All model tool calls are denied except the plugin's own provenance-checked workspace shell. Skill-injected shell commands are independently denied. Use a trusted profile without other hooks/mods that run host commands on tool or lifecycle events. |
| OpenCode V2 | Add the **absolute built `plugins/opencode` directory** to `plugins` in the operator config. Set top-level `permissions` to `[{"action":"*","resource":"*","effect":"deny"},{"action":"workspace_shell","resource":"*","effect":"allow"}]` in the dedicated profile. This independent deny policy matters if the plugin isn't loaded. Run a fresh `opencode --standalone` so the server inherits the binding. The plugin replaces the model tool list and attaches scoped instructions. |
| Hermes | Install the built `plugins/hermes` as the `parrot-sandbox` plugin in a dedicated Hermes profile. Enable it with `hermes plugins enable parrot-sandbox`, and start `hermes chat --toolsets parrot_workspace`. Its pre-dispatch hook rejects other tools, including model-callable management tools. The sole tool uses the guest shell for command and file operations. |
| dsh | Use `dsh plugin --profile PROFILE add /absolute/built/plugins/dsh` to add the bundle to a fresh trusted profile. Its global `tools.guard` denies all tool dispatch except `workspace_shell`, including the plugin manager. Use native tool mode and a trusted profile without additional host-side plugin callbacks. |
| Codex | The repository marketplace registers `plugins/codex` and its shared skill. **Installing this skill does not sandbox Codex.** In a dedicated `CODEX_HOME`, install the supplied `plugins/codex/environments.toml`; set its `program` to the absolute built `bin/parrot-sandbox`, and provide the binding in the executor process environment (or the entry's `env` table). `include_local = false` and a single Parrot default remove the local execution environment. Use a release that supports stdio environments and a trusted Parrot image containing its matching `codex-exec-server`. Open `/work` in that environment, select the offline-analysis skill, and provide the authorized objective. Disable other host integrations, MCP, hooks and management capabilities independently. The store plugin cannot impose these operator settings. |

**Limits of the guarantee.** The runner constrains its calls; it cannot constrain a harness that ignores a plugin, runs a different agent configuration, or retains another host execution path. A plugin that fails to load cannot block the host's built-ins. Activation, plugin failures/reloads, subagents, model-callable management and alternate tools must be qualified on each supported harness version before advertising enforced mode. No new adapter has been certified for use on the sensitive host. If the requirement is *public-store installation alone guarantees isolation*, the Codex package in particular does **not** meet it.

The non-Pi shell adapters use a single shell tool, including for filesystem work. They share the host runner journals but do not yet export native turn/token events. Codex uses native filesystem and process operations over its guest executor transport; its journal records request/response **protocol bytes** rather than a decoded record per native tool. The current five-minute and 8 MiB runner limits apply to that entire transport connection. The workspace network policy is unchanged.

## Run Pi

Requires Go 1.24+, Pi (tested with 1.10.0), a local Docker-compatible engine and a trusted, already installed Parrot image. No Go module downloads or npm install are required. Launch through this executable rather than loading `pi.ts` into an ordinary Pi session: the launcher owns tool selection, settings and container lifecycle.

```sh
go build -o parrot-pi .
./parrot-pi -audit "$HOME/parrot-audit" \
  -scope 'Summarize timeout events in the supplied log and cite line numbers.' \
  -models "$HOME/.pi/agent/models.json" -model local/my-model \
  ./sample.log
```

Substitute your configured provider/model. For a built-in provider, omit `-models` and supply credentials to Pi through its normal environment variables. `-image` selects a local trusted image; use a digest for repeatable runs. Pass regular evidence files after the flags. Their basenames must be unique. The launcher copies them into a read-only `/evidence` snapshot. `/work` is writable and ephemeral. Keep the final report or required excerpts before closing Pi.

The operator supplies the scope at launch. `SKILL.md` is then included directly as guidance: the small tool shortlist is present on the first turn even on models that never request skills. Tool availability comes from the chosen image. The offline profile has no apt downloads. Pi runs in a fresh settings directory, with automatic extension, MCP, skill and project-context loading disabled. A trusted `models.json` is the only optional configuration import.

## Execution and audit boundary

The guest runs as UID 65534 with no external network interface, a read-only image, dropped capabilities, no privilege escalation, fixed memory/CPU/process limits and bounded scratch space. It receives neither host environment variables nor a Docker socket from the launcher. Each shell starts in `/work`; files persist between tool calls. Use a trusted local engine and trusted image; the container shares the host kernel. Pi itself and human-operated client features are outside the workload boundary. Model requests, including returned evidence, go to the configured provider.

The `-audit` directory receives one private subdirectory per session:

- `session.json`: scope, start time, image reference, resolved image ID, container ID and trace ID.
- `<span>.jsonl`: requested argument vector, timestamped stdout/stderr chunks (base64 for binary fidelity), and terminal outcome. The runner syncs records before forwarding the corresponding output. These are execution-stream records, not a trace of every descendant process or file write.
- `turn-<span>.json`: visible assistant text and Pi's provider-reported token and cost fields when available. Model-reported stage summaries are distinct from runner-observed execution records.

Sessions have an eight-hour maximum lifetime. Each runner call has a five-minute deadline and an 8 MiB combined output limit. Cancellation, timeout, output overflow or a recording failure during execution tears down the whole guest, including background jobs; start a new session to continue. If a call cannot open its journal, it does not start. Logs contain evidence in plaintext, outside the guest; access, retention and deletion are the operator's responsibility. The JSON format uses trace/span IDs; it is not an OTLP exporter or a compliance certification. This offline profile does not capture packets.

## Verify

```sh
go vet ./...
go test ./...
PARROT_TEST_IMAGE=docker.parrot.run/parrotsec/core:latest go test -race -v ./...
```

The opt-in integration test runs the real Pi CLI and container engine with a loopback model-protocol fixture. It checks the exposed tools, immutable evidence, network isolation, shared scratch files, cancellation, failure after container loss and audit records. It makes no external model requests. These tests establish execution behavior, not a token-efficiency improvement.
