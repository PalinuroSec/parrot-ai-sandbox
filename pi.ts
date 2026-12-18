import { spawn } from "node:child_process";
import { randomBytes } from "node:crypto";
import { writeFile } from "node:fs/promises";
import { parse, posix, relative, resolve, sep } from "node:path";
import {
  createBashTool, createEditTool, createReadTool, createWriteTool,
  type BashOperations, type ExtensionAPI,
} from "@earendil-works/pi-coding-agent";

// Pi resolves relative file names against its controller cwd. Translate that
// prefix only; all resulting paths are operands inside the guest.
function guestPath(path: string): string {
  const cwd = process.cwd();
  if (path === cwd || path.startsWith(cwd + sep)) return posix.resolve("/work", relative(cwd, path).split(sep).join("/"));
  return sep === "\\" ? posix.resolve("/", path.slice(parse(path).root.length).split(sep).join("/")) : path;
}

function run(argv: string[], data: (chunk: Buffer) => void, options: {
  input?: string; signal?: AbortSignal; timeout?: number; errors?: (chunk: Buffer) => void;
} = {}): Promise<number> {
  return new Promise((ok, fail) => {
    options.signal?.throwIfAborted();
    const child = spawn(process.env.PARROT_RUNNER!, argv, { stdio: "pipe" });
    const abort = () => { child.kill("SIGTERM"); };
    options.signal?.addEventListener("abort", abort, { once: true });
    const timer = options.timeout ? setTimeout(abort, options.timeout * 1000) : undefined;
    child.stdout.on("data", data);
    child.stderr.on("data", options.errors ?? data);
    child.stdin.on("error", (e: NodeJS.ErrnoException) => { if (e.code !== "EPIPE") fail(e); });
    child.stdin.end(options.input);
    child.on("error", fail);
    child.on("close", code => {
      clearTimeout(timer);
      options.signal?.removeEventListener("abort", abort);
      if (options.signal?.aborted || child.killed) fail(new Error("Command cancelled or timed out"));
      else ok(code ?? 1);
    });
  });
}

async function file(argv: string[], input?: string): Promise<Buffer> {
  const output: Buffer[] = [], errors: Buffer[] = [];
  const code = await run(["guest", ...argv], b => output.push(b), { input, errors: b => errors.push(b) });
  if (code !== 0) throw new Error(Buffer.concat(errors).toString() || `File operation exited ${code}`);
  return Buffer.concat(output);
}

export default function parrot(pi: ExtensionAPI) {
  if (!process.env.PARROT_RUNNER) throw new Error("Launch with parrot-pi");
  const bash: BashOperations = {
    exec: async (command, _cwd, { onData, timeout, signal }) => ({
      exitCode: await run(["-c", command], onData, { timeout, signal }),
    }),
  };
  const read = {
    readFile: (path: string) => file(["cat", "--", guestPath(path)]),
    access: async (path: string) => { await file(["test", "-r", guestPath(path)]); },
    detectImageMimeType: async () => null,
  };
  const write = {
    writeFile: async (path: string, text: string) => {
      await file(["sh", "-c", 'cat > "$1"', "sh", guestPath(path)], text);
    },
    mkdir: async (path: string) => { await file(["mkdir", "-p", "--", guestPath(path)]); },
  };
  const cwd = process.cwd();
  pi.registerTool(createReadTool(cwd, { operations: read }));
  pi.registerTool(createWriteTool(cwd, { operations: write }));
  pi.registerTool(createEditTool(cwd, { operations: { ...read, ...write } }));
  pi.registerTool(createBashTool(cwd, { operations: bash }));
  pi.on("user_bash", () => ({ operations: bash }));
  pi.on("before_agent_start", event => ({
    systemPrompt: event.systemPrompt.replace(`Current working directory: ${cwd}`, "Current working directory: /work"),
  }));
  // Retain visible stage reports and provider-reported usage, excluding private
  // reasoning blocks. Tool output is recorded independently by the Go runner.
  pi.on("turn_end", async event => {
    const message = event.message;
    if (message.role !== "assistant") return;
    const span = randomBytes(8).toString("hex");
    const record = {
      time: new Date().toISOString(), trace_id: process.env.PARROT_SESSION,
      span_id: span, event: "turn_end", provider: message.provider, model: message.model,
      usage: message.usage, text: message.content.filter(b => b.type === "text").map(b => b.text),
    };
    await writeFile(resolve(process.env.PARROT_AUDIT!, `turn-${span}.json`), JSON.stringify(record),
      { flag: "wx", mode: 0o600 });
  });
}
