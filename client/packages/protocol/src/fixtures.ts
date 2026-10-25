import type { BuiltinTools, MethodName, Params } from './index.js';

/** TypeScript 方向的请求样例：codegen 写入 api/fixtures/v1/typescript/methods/，Python 的 contract 测试按方法表校验。 */
export const requests = {
  handshake: request('handshake', { protocol_version: 1 }),
  'session.create': request('session.create', { cwd: '/workspace' }),
  'session.list': request('session.list', { cwd: '/workspace', limit: 20 }),
  'session.subscribe': request('session.subscribe', { session_id: 'session-1' }),
  'session.unsubscribe': request('session.unsubscribe', { session_id: 'session-1' }),
  'session.read': request('session.read', { session_id: 'session-1', before: 12, limit: 100 }),
  'session.input': request('session.input', {
    session_id: 'session-1',
    input_id: 'input-1',
    kind: 'follow_up',
    content: [
      { type: 'text', text: '看看这张图' },
      { type: 'image_url', image_url: { url: 'data:image/png;base64,iVBORw0KGgo=' } },
    ],
  }),
  'session.interrupt': request('session.interrupt', { session_id: 'session-1', run_id: 'run-1' }),
  'session.respond': request('session.respond', {
    session_id: 'session-1',
    request_id: 'call-1',
    response: { answers: [['PostgreSQL (Recommended)'], ['users, orders']] },
  }),
  'session.update': request('session.update', { session_id: 'session-1', model_settings: { reasoning_effort: 'low' } }),
  'session.compact': request('session.compact', { session_id: 'session-1', instructions: 'Keep the test names' }),
  'session.fork': request('session.fork', { session_id: 'session-1', before: 3 }),
  'session.export': request('session.export', { session_id: 'session-1', format: 'jsonl' }),
  'session.delete': request('session.delete', { session_id: 'session-1' }),
  'shell.run': request('shell.run', { session_id: 'session-1', command: 'git status', timeout: 30 }),
  'fs.search': request('fs.search', { cwd: '/workspace', query: '../li' }),
  'model.list': request('model.list', { cwd: '/workspace' }),
  'skill.list': request('skill.list', {}),
  'server.info': request('server.info', {}),
  'server.shutdown': request('server.shutdown', { mode: 'drain' }),
} satisfies { [M in MethodName]: { method: M; params: Params<M> } };

function request<M extends MethodName>(method: M, params: Params<M>) {
  return { jsonrpc: '2.0' as const, id: 1, method, params };
}

/** 每个内置工具的一组 input/output；codegen 写入 api/fixtures/v1/typescript/tools.json。 */
export const tools = {
  read: { input: { file_path: 'a.ts' }, output: { path: 'a.ts', start_line: 1, num_lines: 3, total_lines: 3, media_type: null, size: 6 } },
  write: { input: { file_path: 'a.ts', content: 'x\n' }, output: { path: 'a.ts', created: true, num_lines: 1, patch: null } },
  edit: {
    input: { file_path: 'a.ts', old_string: 'a', new_string: 'b' },
    output: { path: 'a.ts', replacements: 1, patch: [{ old_start: 1, old_lines: 1, new_start: 1, new_lines: 1, lines: ['-a', '+b'] }] },
  },
  glob: { input: { pattern: '*.ts' }, output: { paths: ['a.ts'], total: 1 } },
  grep: {
    input: { pattern: 'b', output_mode: 'count' },
    output: { mode: 'count', counts: [{ path: 'a.ts', count: 1 }], total: 1, total_matches: 1, offset: 0, warning: null },
  },
  bash: { input: { command: 'ls' }, output: { stdout: 'a.ts\n', stderr: '', exit_code: 0 } },
  bash_output: {
    input: { task_id: 't1', stdin: 'y\n', timeout: 5 },
    output: { task_id: 't1', output: 'ready\n', exit_code: null },
  },
  skill: { input: { skill: 'review' }, output: { level: 'user' } },
  memory_read: {
    input: {},
    output: {
      kind: 'list',
      topics: [
        { name: 'commit-prefix', description: 'Commit messages start with [mem]', type: 'feedback', project: null, revision: '3f2a9c1b7d4e', updated_at: '2026-10-25T00:00:00Z' },
      ],
      problems: [],
    },
  },
  memory_write: {
    input: { name: 'commit-prefix', description: 'Commit messages start with [mem]', type: 'feedback', body: '[mem]' },
    output: { name: 'commit-prefix', operation: 'created', revision: '3f2a9c1b7d4e', unchanged: false },
  },
  memory_delete: {
    input: { name: 'commit-prefix', expected_revision: '3f2a9c1b7d4e' },
    output: { name: 'commit-prefix', operation: 'deleted', revision: null },
  },
  task_status: { input: { task_id: 't1' }, output: { task_id: 't1', status: 'running' } },
  task_wait: { input: { task_id: 't1' }, output: { task_id: 't1', status: 'failed', content: null } },
  task_cancel: { input: { task_id: 't1' }, output: { task_id: 't1', status: 'cancel_requested' } },
  request_user_input: {
    input: {
      questions: [
        { header: '数据库', question: '迁移到哪个数据库？', options: [{ label: 'PostgreSQL' }, { label: 'SQLite' }] },
        { header: 'Scope', question: 'Which tables?', options: [], multi_select: false },
      ],
    },
    output: { answers: [['PostgreSQL'], ['users, orders']] },
  },
} satisfies BuiltinTools;
