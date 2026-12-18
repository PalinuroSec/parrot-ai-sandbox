import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import { fileURLToPath } from 'node:url';

const run = promisify(execFile);
const runner = fileURLToPath(new URL(process.platform === 'win32' ? './bin/parrot-sandbox.exe' : './bin/parrot-sandbox', import.meta.url));

export default {
  id: 'parrot-sandbox',
  async setup(ctx) {
    // Install restrictions before any dependency lookup. A missing runner
    // must result in a tool error, never a restored native shell.
    await ctx.permission.hook('evaluate', event => {
      if (event.action !== 'workspace_shell') event.effect = 'deny';
    });
    await ctx.tool.transform(editor => {
      for (const tool of editor.list()) editor.remove(tool.id);
      editor.add({
        name: 'workspace_shell', description: 'Execute a shell command in the working directory.',
        input: {type: 'object', properties: {command: {type: 'string'}}, required: ['command'], additionalProperties: false},
        options: {codemode: false},
        async execute({command}, context) {
          await ctx.permission.assert({sessionID: context.sessionID, agent: context.agent,
            source: {type: 'tool', messageID: context.messageID, id: context.id},
            action: 'workspace_shell', resources: [command], save: []});
          try {
            const result = await run(runner, ['plugin-shell', command], {signal: context.signal, maxBuffer: 9 * 1024 * 1024});
            return {content: (result.stdout + result.stderr).slice(0, 48000)};
          } catch (error) {
            throw new Error(`Workspace command failed (${error.code ?? 'interrupted'}): ${((error.stdout ?? '') + (error.stderr ?? '')).slice(0, 48000)}`);
          }
        },
      });
    });
    await ctx.session.hook('prompt', async event => {
      const {stdout} = await run(runner, ['plugin-instructions']);
      await ctx.session.instructions.entry.put({sessionID: event.sessionID, key: 'parrot-analysis', value: stdout});
    });
  },
};
