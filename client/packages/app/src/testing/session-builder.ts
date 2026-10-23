import {
  initialSessionState,
  reduceSession,
  type SessionState,
} from '@ello/client';
import type { SessionEvent, SessionSnapshot } from '@ello/protocol';

const AT = '2026-01-01T00:00:00Z';

/** 一条最小的会话快照。 */
export function snapshot(
  overrides: Partial<SessionSnapshot> = {},
): SessionSnapshot {
  return {
    agent: 'ello',
    cwd: '/workspace/demo',
    interactive: true,
    params: {
      model: 'primary',
      model_settings: { reasoning_effort: null },
      title: '修复登录',
    },
    partial: null,
    queue: [],
    requests: [],
    revision: 0,
    seq: 0,
    session_id: 'a'.repeat(32),
    status: { run_id: null, state: 'idle' },
    usage: {
      context: { tokens: 0, window: null },
      total: {
        cache_read_tokens: 0,
        cache_write_tokens: 0,
        completion_tokens: 0,
        prompt_tokens: 0,
        requests: 0,
        tool_calls: 0,
      },
    },
    ...overrides,
  } as SessionSnapshot;
}

type Body = SessionEvent['body'];

/** 按顺序把事件体折进会话状态（revision 与 seq 自动递增）；与真实通知走同一个 reducer。 */
export class SessionBuilder {
  private state: SessionState;
  private revision = 0;
  private seq = 0;
  private clock = 0;

  constructor(base: Partial<SessionSnapshot> = {}) {
    this.state = initialSessionState(snapshot(base), {
      epoch: 1,
      resync: null,
      at: 0,
    });
  }

  private push(body: Body): this {
    this.clock += 1000;
    this.state = reduceSession(this.state, {
      type: 'event',
      event: {
        session_id: this.state.sessionId,
        revision: ++this.revision,
        body,
      } as SessionEvent,
      at: this.clock,
    });
    return this;
  }

  private record(kind: string, data: unknown): this {
    return this.push({
      type: 'record',
      record: { seq: ++this.seq, kind, data },
    } as Body);
  }

  user(text: string, inputId = `input-${this.seq + 1}`): this {
    return this.record('message', {
      chat: { role: 'user', content: text },
      at: AT,
      input_id: inputId,
    });
  }

  runStarted(runId = 'run-1', at = AT): this {
    this.record('run.started', { run_id: runId, at });
    return this.push({
      type: 'status.changed',
      status: { run_id: runId, state: 'running' },
    } as Body);
  }

  /** 流式增量（content / reasoning_content / tool_calls）。 */
  delta(delta: Record<string, unknown>, runId = 'run-1'): this {
    return this.push({ type: 'model.stream', run_id: runId, delta } as Body);
  }

  assistant(chat: Record<string, unknown>): this {
    return this.record('message', {
      chat: { role: 'assistant', content: null, ...chat },
      at: AT,
    });
  }

  toolCalled(
    id: string,
    name: string,
    args: unknown,
    display: { title: string; summary: string },
    runId = 'run-1',
  ): this {
    return this.push({
      type: 'tool.called',
      run_id: runId,
      call: {
        id,
        type: 'function',
        function: { name, arguments: JSON.stringify(args) },
      },
      display,
    } as Body);
  }

  toolResult(
    id: string,
    content: string,
    metadata: unknown,
    outcome: 'success' | 'failed' | 'retry' = 'success',
    summary: string | null = null,
  ): this {
    const result = {
      chat: { role: 'tool', tool_call_id: id, content },
      at: AT,
      outcome,
      metadata,
    };
    this.push({
      type: 'tool.finished',
      run_id: 'run-1',
      result,
      summary,
    } as Body);
    return this.record('message', result);
  }

  queue(
    items: { id: string; kind: 'steer' | 'follow_up'; content: string }[],
  ): this {
    return this.push({ type: 'queue.changed', queue: items } as Body);
  }

  runEnded(
    status: 'completed' | 'failed' | 'cancelled' = 'completed',
    runId = 'run-1',
    error?: { code: string; message: string },
  ): this {
    this.record('run.ended', {
      run_id: runId,
      at: '2026-01-01T00:00:12Z',
      status,
      usage: {
        requests: 1,
        tool_calls: 0,
        prompt_tokens: 10,
        completion_tokens: 5,
        cache_read_tokens: 0,
        cache_write_tokens: 0,
      },
      ...(error
        ? { error_code: error.code, error_message: error.message }
        : {}),
    });
    return this.push({
      type: 'status.changed',
      status: { run_id: null, state: 'idle' },
    } as Body);
  }

  build(): SessionState {
    return this.state;
  }
}

/** 一轮完整的编辑：用户输入、思考、读文件、编辑（带 diff）、回答。 */
export function editedSession(): SessionState {
  return new SessionBuilder()
    .user('把 greeting.py 里的拼写错误修好')
    .runStarted()
    .assistant({
      reasoning_content: '先读文件，再改 Helo。',
      content: '我先读一下文件。',
      tool_calls: [
        {
          id: 'c1',
          type: 'function',
          function: { name: 'read', arguments: '{"file_path":"greeting.py"}' },
        },
      ],
    })
    .toolCalled(
      'c1',
      'read',
      { file_path: 'greeting.py' },
      { title: 'Read', summary: 'greeting.py' },
    )
    .toolResult(
      'c1',
      '1\tdef greet(name):\n2\t    return "Helo, " + name',
      { path: 'greeting.py', start_line: 1, num_lines: 2, total_lines: 2 },
      'success',
      '2 lines',
    )
    .assistant({
      tool_calls: [
        {
          id: 'c2',
          type: 'function',
          function: {
            name: 'edit',
            arguments:
              '{"file_path":"greeting.py","old_string":"Helo","new_string":"Hello"}',
          },
        },
      ],
    })
    .toolCalled(
      'c2',
      'edit',
      { file_path: 'greeting.py', old_string: 'Helo', new_string: 'Hello' },
      { title: 'Edit', summary: 'greeting.py' },
    )
    .toolResult(
      'c2',
      'Edited greeting.py',
      {
        path: 'greeting.py',
        replacements: 1,
        patch: [
          {
            old_start: 1,
            old_lines: 2,
            new_start: 1,
            new_lines: 2,
            lines: [
              ' def greet(name):',
              '-    return "Helo, " + name',
              '+    return "Hello, " + name',
            ],
          },
        ],
      },
      'success',
      '+1 -1',
    )
    .assistant({ content: '已把 `Helo` 改成 **Hello**。' })
    .runEnded()
    .build();
}

/** 运行中：思考结束、回答流式进行，另有一条追加与一条排队输入。 */
export function streamingSession(): SessionState {
  return (
    new SessionBuilder()
      .user('解释一下 refresh token 的轮换')
      // 活动行的计时从运行开始算起：用当前时间，story 中显示合理的时长。
      .runStarted('run-1', new Date(Date.now() - 4_000).toISOString())
      .delta({
        reasoning_content:
          '用户想知道轮换的目的与时机。先讲为什么，再讲实现要点。',
      })
      .delta({
        content:
          '## 为什么要轮换\n\n每次刷新都换发一个新的 refresh token，旧的立即失效：\n\n- 被盗用的旧 token',
      })
      .queue([
        { id: 'q1', kind: 'steer', content: '顺便说说 reuse detection' },
        { id: 'q2', kind: 'follow_up', content: '最后给一段 Python 示例' },
      ])
      .build()
  );
}
