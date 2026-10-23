// 真实模型的端到端验收：仅在 ELLO_LIVE_TESTS=1 时运行（make test-live）。
// ELLO_HOME 为 /tmp 下的短路径临时目录，配置复制自 ~/.ello/config.toml，主模型取 ELLO_LIVE_PROFILE。
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { homedir } from 'node:os';
import { join } from 'node:path';
import { afterAll, beforeAll, expect, it } from 'vitest';
import type { ElloClient } from '../src/client.js';
import { connectLocalDaemon, resolveLocalDaemon } from '../src/node/index.js';
import { isAlive, readIdentity } from '../src/node/target.js';
import { toolView } from '../src/tool-view.js';

const LIVE = process.env.ELLO_LIVE_TESTS === '1';
const PROFILE = process.env.ELLO_LIVE_PROFILE ?? 'deepseek-v4.1-flash';

let home: string;
let env: NodeJS.ProcessEnv;
let client: ElloClient | null = null;

beforeAll(() => {
  if (!LIVE) return;
  home = mkdtempSync('/tmp/ello-live-');
  const source = readFileSync(join(process.env.ELLO_HOME || join(homedir(), '.ello'), 'config.toml'), 'utf8');
  const lines = source.split('\n').filter((line) => !line.startsWith('primary_model'));
  writeFileSync(join(home, 'config.toml'), `primary_model = "${PROFILE}"\n${lines.join('\n')}\n`, { mode: 0o600 });
  env = { ...process.env, ELLO_HOME: home };
});

afterAll(async () => {
  if (!LIVE) return;
  await client?.close();
  const identity = readIdentity(resolveLocalDaemon(env));
  if (identity && isAlive(identity.pid)) process.kill(identity.pid, 'SIGKILL');
  rmSync(home, { recursive: true, force: true });
});

it.skipIf(!LIVE)(
  'a real model reads and edits a file through the daemon',
  async () => {
    const work = join(home, 'work');
    const { mkdirSync } = await import('node:fs');
    mkdirSync(work);
    writeFileSync(join(work, 'notes.txt'), 'colour: red\n');
    client = await connectLocalDaemon({ env });
    const { session_id: id } = await client.createSession({ cwd: work });
    await client.submit(id, 'Read notes.txt, then use the edit tool to change "red" to "blue". Reply "done" when finished.', {
      kind: 'follow_up',
    });
    await new Promise<void>((resolve) => {
      const unsubscribe = client!.subscribe(() => {
        if (client!.getSnapshot().sessions[id]?.entries.some((e) => e.kind === 'run')) {
          unsubscribe();
          resolve();
        }
      });
    });
    const state = client.getSnapshot().sessions[id]!;
    expect(state.entries.find((e) => e.kind === 'run')).toMatchObject({ status: 'completed' });
    const views = Object.values(state.tools).map(toolView);
    expect(views.find((v) => v.builtin?.name === 'read')).toBeDefined();
    const edit = views.find((v) => v.builtin?.name === 'edit');
    const output = edit?.builtin?.name === 'edit' ? edit.builtin.output : null;
    expect(JSON.stringify(output?.patch)).toContain('+colour: blue');
    expect(readFileSync(join(work, 'notes.txt'), 'utf8')).toBe('colour: blue\n');
    expect(state.usage.total.prompt_tokens).toBeGreaterThan(0);
  },
  300_000,
);
