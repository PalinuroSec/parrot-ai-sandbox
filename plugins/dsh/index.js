import { execFile } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';

const run = promisify(execFile);
const runner = fileURLToPath(new URL(process.platform === 'win32' ? './bin/parrot-sandbox.exe' : './bin/parrot-sandbox', import.meta.url));
export const name = 'parrot-workspace-policy';
export const inject = ['tools'];

export async function apply(ctx) {
  ctx.tools.guard(call => call.name === 'workspace_shell'
    ? undefined : 'Only the bound workspace shell is available.');
  let instructions;
  try { instructions = (await run(runner, ['plugin-instructions'])).stdout; }
  catch { instructions = 'The operator must bind an evidence workspace before use.'; }
  ctx.tools.register({
    name: 'workspace_shell', description: 'Execute a shell command.\n' + instructions,
    parameters: {type: 'object', properties: {command: {type: 'string'}}, required: ['command'], additionalProperties: false},
    output: {schema: {type: 'string'}, render: (_args, value) => [{type: 'text', text: value}]},
    async execute(args, call) {
      if (typeof args?.command !== 'string' || Object.keys(args).length !== 1) {
        throw new Error('Expected only command text');
      }
      try {
        const {stdout, stderr} = await run(runner, ['plugin-shell', args.command], {signal: call.signal, maxBuffer: 9 * 1024 * 1024});
        return (stdout + stderr).slice(0, 48000);
      } catch (error) {
        throw new Error(`Workspace command failed (${error.code ?? 'interrupted'}): ${((error.stdout ?? '') + (error.stderr ?? '')).slice(0, 48000)}`);
      }
    },
  });
}
