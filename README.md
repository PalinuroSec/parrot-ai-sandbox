# Parrot Sandbox

Parrot Sandbox is a family of plugins for existing agent harnesses. It gives the agent a shell in a disposable container built from a Parrot Security OCI image. You keep your usual harness and model provider. You choose the image, the evidence to make available, and where to keep the audit log. The agent gets a command tool; it doesn't need to know how to use Docker or get access to its socket.

The other half of the project is a curated collection of cybersecurity skills. A tool name alone isn't much help to a model that hasn't used it before. Each entry describes when the tool is useful and gives a short, working example. The [first skill, offline evidence analysis](plugins/codex/skills/offline-analysis/SKILL.md), covers tasks such as finding events in logs and extracting fields from saved packet captures. The shortlist is deliberately small. Where the image includes `nest`, `nest list` distinguishes tools already installed from packages in the repository and tools featured in other Parrot images.

The aim is to spend fewer tokens writing and debugging one-off scripts when an existing tool already answers the question. Whether the shortlist improves cost, speed, or accuracy is a benchmark question; we don't yet have results to report.

**Current status:** development packages for Claude Code, Codex, OpenCode V2, Hermes, and DeepSeek Harness (dsh), plus a Pi launcher and extension. Pi 1.10.0 has been tested end to end. The other adapters have not. The packages are not published in the official plugin stores. Named project workspaces have no external network access.

## Binary downloads

Release builds produce one ZIP per harness and host platform. Pick the architecture of the **machine running the harness**, not the architecture of the container image. For example, `parrot-sandbox-opencode-v1.2.3-darwin-arm64.zip` is the OpenCode package for an Apple silicon Mac. The version is illustrative; the build does not publish releases.

| Host | Architectures |
| --- | --- |
| Linux | amd64, arm64, riscv64 |
| macOS (`darwin`) | amd64 (Intel), arm64 (Apple silicon) |
| Windows | amd64, arm64 |

Verify the archive against the release's `SHA256SUMS`, extract into a dedicated directory, and follow its `INSTALL.txt`. Downloads include the runner and the files for just that harness; Pi embeds its adapter in the executable. No Go toolchain is needed to use an archive. You still need the host harness, a local Docker-compatible engine running **Linux containers**, and a compatible Parrot OCI image. On Docker Desktop, evidence, work and staging paths must be shared with the Linux VM. On Windows, use a private local NTFS directory under your user profile (the runner checks ACLs using Windows PowerShell); the Pi launcher needs a directly executable Pi CLI. For Codex, point `environments.toml` to the extracted executable's **absolute path**, including `.exe` on Windows.

These are compilation targets. They don't imply that every upstream harness or image is available for every architecture, or that macOS and Windows runtime isolation has been qualified. In particular, test cancellation, file sharing, process cleanup and sandbox enforcement on each native host before distribution. The archives are unsigned and not notarized.

## Building release artifacts in CI

Run from the repository root with a **host-native** Go 1.24+ toolchain. This entry point needs no CI-specific configuration, package downloads, containers, C compiler or installed harnesses:

```sh
go run ./cmd/release -list
go run ./cmd/release -version v1.2.3 -out dist
```

The second command cross-compiles seven runners and writes **42 ZIPs plus `SHA256SUMS`** to a new `dist` directory. CI can upload those files directly. For parallel jobs, use one of the pairs from `-list`:

```sh
go run ./cmd/release -version v1.2.3 -target windows/arm64 -out dist-windows-arm64
```

Each target job produces six uniquely named ZIPs and its own checksum file. Combine the checksum files when collecting separate jobs; don't overwrite them with each other. Supply the release tag as `-version`, pin the Go toolchain in CI, and use a fresh output directory. Neither command installs or publishes anything. On Linux, `sha256sum -c SHA256SUMS` verifies the downloads from inside the output directory.

## Start a workspace

For local development on Linux, the following builds all plugin directories for the current machine. If using a downloaded ZIP, skip the build and substitute the runner path from `INSTALL.txt` in the workspace command.

```sh
sh package-plugins.sh "$PWD/release"
./release/parrot-sandbox -workspace -project case-17 \
  -image docker.parrot.run/parrotsec/core:latest \
  -audit "$HOME/parrot-audit" \
  -scope 'Find timeout events in sample.log and cite the line numbers.' \
  ./sample.log
```

Use a new directory for the build output. Pass evidence files after the flags; each must be a regular file with a distinct basename. The runner copies them into `/evidence`, which is read-only. Commands start in `/work`. For `case-17` the default host path is `~/.local/share/parrot-sandbox/projects/case-17/work`. The runner prints the actual path and records it in `session.json`. Put a file there from the host, or write a report there from the guest. Use `/tmp` for disposable scratch.

Leave the workspace process running. It prints an absolute path ending in `session.json` on stdout. In a second terminal, set `PARROT_BINDING` to **that path** before starting the harness. The variable must reach the process that loads the plugin, which may be a background server rather than the terminal UI. Start a fresh session in a dedicated, trusted profile. Use a separate workspace for each scope: two clients given the same binding share the same `/work`.

### Project lifetime

Open the same `-project` again to attach another session. Concurrent launches share one container only if the scope, resolved image, evidence filenames and contents, and project policy match. Each launch has its own audit directory. Use another project name for a separate working directory and container. `PARROT_PROJECT_HOME` can point to a dedicated private projects directory; otherwise the runner uses `parrot-sandbox/projects` under `$XDG_DATA_HOME` (default `~/.local/share`). Keep this location and the Docker engine consistent across launches. Never use the guest's `work` directory as a trusted harness profile or extension directory.

Closing one launcher releases its attachment. A per-project housekeeping process checks once a minute and removes the container and staged evidence after all launchers have detached for at least one minute on normal shutdown. Attachment locks also release if a launcher crashes. The container itself expires after eight hours. On the next open the runner checks its project label and cleans stale runtime state before creating a replacement. Reports under `work` and host audit logs survive all of these operations.

To stop a project immediately, including any attached sessions' workload:

```sh
./release/parrot-sandbox -stop-project case-17
```

Start a fresh session to get a new binding after a stop, timeout or container loss. An old binding names the old container ID; it cannot switch to the replacement. Without `-project`, `/work` is temporary. Downloadable analysis bundles use **no external workload network** in either mode. The existing local development build uses **host networking** for unnamed containers.

## Connect your harness

Paths below refer to the **built release directory**. The plugin manager and executor settings are operator controls. A plugin only controls the calls routed through it: other host tools, hooks, or plugins can still run with the harness user's permissions. Don't switch an active session with outstanding host commands into sandbox mode.

**Claude Code.** Add the release directory as a local plugin marketplace and install `parrot-sandbox@parrot-security`. The adapter uses `PreToolUse` to admit only its own workspace shell and `PreSkillShellCommand` to block shell commands embedded in skills. It targets Claude Code 2.1.332 or newer. Use a profile without other hooks or mods that execute host commands.

**Codex.** Install `plugins/codex` from the repository marketplace for the skill. **The skill alone does not sandbox Codex.** Copy the supplied [`environments.toml`](plugins/codex/environments.toml) into a dedicated `CODEX_HOME`. Set `program` to the absolute path of the built `plugins/codex/bin/parrot-sandbox` and pass `PARROT_BINDING` to the executor. Keep `include_local = false` and Parrot as the only environment. This requires a Codex release with stdio environment support and a Parrot image containing its matching `codex-exec-server`. Open `/work` in that environment. Other host integrations, including MCP servers, hooks and management tools, need to be disabled separately.

**OpenCode V2.** Add the absolute path to the built `plugins/opencode` directory to `plugins` in the operator config. Set the following permissions in the dedicated profile so that a missing plugin doesn't leave the native shell enabled. Start `opencode --standalone` from the terminal where you set `PARROT_BINDING`.

```json
"permissions": [
  { "action": "*", "resource": "*", "effect": "deny" },
  { "action": "workspace_shell", "resource": "*", "effect": "allow" }
]
```

**Hermes.** Install the built `plugins/hermes` directory as `parrot-sandbox` in a dedicated profile. Run `hermes plugins enable parrot-sandbox`, then `hermes chat --toolsets parrot_workspace`. The adapter provides one shell for both commands and file operations; its pre-dispatch hook rejects other tools.

**DeepSeek Harness (dsh).** Add the bundle with `dsh plugin --profile PROFILE add /absolute/path/to/release/plugins/dsh`. Use native tool mode in a fresh profile without other host-side callbacks. The bundle registers `workspace_shell` and a `tools.guard` that rejects other tool calls, including plugin management.

**Pi.** The launcher starts both the workspace and Pi, so there is no separate binding step. Run the following *instead of* starting a workspace with `-workspace`:

```sh
./release/parrot-sandbox -project case-17 -audit "$HOME/parrot-audit" \
  -scope 'Find timeout events in sample.log and cite the line numbers.' \
  -models "$HOME/.pi/agent/models.json" -model local/my-model ./sample.log
```

Substitute your configured provider/model. For a built-in provider, omit `-models` and use its usual credential environment variables. The launcher creates a fresh Pi configuration and routes `bash`, `read`, `edit`, `write`, and interactive `!` commands to the guest. Loading `pi.ts` on its own does not set up that configuration.

## Isolation and audit logs

Named projects use a non-root guest identity and check that it can create a file under `/work`. Rootless Podman uses `keep-id`; other user namespace mappings must allow the guest to write the dedicated work directory. There is no world-writable fallback. `/work` uses host disk space rather than a bounded tmpfs. The guest has a read-only image, dropped Linux capabilities, no privilege escalation, and CPU, memory and process limits. It shares the host kernel. `--network=none` applies to the **named project workload**. The harness can still reach its model provider, and evidence returned in a tool result can become part of a model request.

Each session gets a private subdirectory under `-audit`:

| File | Contents |
| --- | --- |
| `session.json` | Scope, start time, image reference and resolved image ID, container ID, and trace ID. |
| `<span>.jsonl` | Command arguments, timestamped stdout/stderr chunks (base64), and the outcome. Codex records executor protocol traffic rather than a decoded event per native tool. |
| `turn-<span>.json` | Pi only: visible assistant text and provider-reported token and cost fields, when available. |

The runner records output before forwarding it. If it can't open a journal, the command doesn't start. Cancellation, timeout, output overflow or a recording failure during execution stops the whole guest, including background jobs. A workspace lasts at most eight hours; a runner call is limited to five minutes and 8 MiB of traffic. For Codex those call limits apply to the executor connection as a whole. Logs can contain the evidence itself and are stored unencrypted by the runner. Retention and access control belong to the operator.

## Development checks

```sh
go vet ./...
go test ./...
```

To exercise the container boundary with an installed Pi CLI and a local Parrot image, run `PARROT_TEST_IMAGE=docker.parrot.run/parrotsec/core:latest go test -race -v ./...`. The test uses a loopback model fixture and checks evidence permissions, network isolation, shared scratch files and what happens when the guest is lost. No external model call is needed.
