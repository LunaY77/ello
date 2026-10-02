import type { AgentEventMessage, BuiltinTools, Handshake, RunError, RunResult, RunStart } from './index.js';

/** TypeScript 方向的合同样例；由 codegen 写入 api/fixtures/v1/*.typescript.json，供 Python 解码校验。 */
export const fixtures = {
  handshake: {
    kind: 'handshake', protocol_version: 'v1', server_version: '0.1.0',
    daemon_id: 'typescript-daemon', capabilities: ['agent.run'], ello_home: '/tmp/ello-ts',
  } satisfies Handshake,
  'agent.run.start': {
    kind: 'agent.run.start', run_id: 'typescript-run', agent_name: 'assistant',
  } satisfies RunStart,
  'agent.event': {
    kind: 'agent.event', run_id: 'typescript-run', sequence: 2,
    event: {
      type: 'tool_finished',
      part: {
        part_kind: 'tool-return', tool_name: 'echo', tool_call_id: 'call-1', content: '工具完成',
        metadata: null, timestamp: '2026-01-01T00:00:00Z', outcome: 'success',
      },
      summary: null,
    },
  } satisfies AgentEventMessage,
  'agent.run.result': {
    kind: 'agent.run.result', run_id: 'typescript-run', output: '完成', turns: 2,
    usage: { requests: 2, tool_calls: 1, input_tokens: 120, output_tokens: 30 },
  } satisfies RunResult,
  'agent.run.error': {
    kind: 'agent.run.error', run_id: 'typescript-run', code: 'B2002',
    message: 'Agent already has an active run',
  } satisfies RunError,
  tools: {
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
    task_status: { input: { task_id: 't1' }, output: { task_id: 't1', status: 'running' } },
    task_wait: { input: { task_id: 't1' }, output: { task_id: 't1', status: 'failed', content: null } },
    task_cancel: { input: { task_id: 't1' }, output: { task_id: 't1', status: 'cancel_requested' } },
  } satisfies BuiltinTools,
};
