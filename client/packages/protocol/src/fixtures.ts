import type { AgentEventMessage, Handshake, RunError, RunResult, RunStart } from './index.js';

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
};
