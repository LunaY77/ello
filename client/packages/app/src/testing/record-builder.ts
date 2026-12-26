import { createSessionRecord, SEED_BOT_IDS } from './fake-seed';

import type {
  ItemMeta,
  RecordLine,
  ResponseItem,
  RunEndStatus,
  Session,
} from '@/lib/api';

const BASE = Date.parse('2026-11-23T08:00:00.000Z');

/** 组件测试与 story 用的会话记录：按调用顺序生成第 3 版的记录行，时间每行加一秒。 */
export class RecordBuilder {
  readonly #lines: RecordLine[] = [];
  #run = '';
  #runs = 0;
  #response = 0;

  constructor(readonly sessionId = 's-demo') {
    this.#push('session.created', {
      v: 3,
      id: sessionId,
      created_at: this.#at(),
      cwd: '/Users/owner/.ello/workspace',
      agent: 'ello',
      model: null,
      harness: 'native',
    });
  }

  #at(): string {
    return new Date(BASE + this.#lines.length * 1000).toISOString();
  }

  #push<K extends RecordLine['kind']>(
    kind: K,
    data: Extract<RecordLine, { kind: K }>['data'],
  ): this {
    this.#lines.push({ seq: this.#lines.length, kind, data } as RecordLine);
    return this;
  }

  #item(item: ResponseItem, meta: Partial<ItemMeta> = {}): this {
    return this.#push('item', {
      item,
      meta: { at: this.#at(), run_id: this.#run, ...meta },
    });
  }

  runStarted(): this {
    this.#runs += 1;
    this.#run = this.#runs.toString(16).padStart(32, '0');
    return this.#push('run.started', { run_id: this.#run, at: this.#at() });
  }

  runEnded(
    status: RunEndStatus = 'completed',
    error: {
      code: string;
      message: string;
      origin?: 'client' | 'system' | 'upstream';
      retryable?: boolean;
      hint?: string;
      requestId?: string;
      traceId?: string;
      retryAfterSeconds?: number;
    } | null = null,
  ): this {
    return this.#push('run.ended', {
      run_id: this.#run,
      at: this.#at(),
      status,
      usage: null,
      error_code: error?.code ?? null,
      error_message: error?.message ?? null,
      ...(error &&
      (error.origin !== undefined ||
        error.retryable !== undefined ||
        error.hint !== undefined ||
        error.requestId !== undefined ||
        error.traceId !== undefined ||
        error.retryAfterSeconds !== undefined)
        ? {
            error: {
              type: `urn:ello:error:${error.code}`,
              title: error.code,
              detail: error.message,
              code: error.code as never,
              origin: error.origin ?? 'system',
              retryable: error.retryable ?? false,
              ...(error.hint ? { hint: error.hint } : {}),
              ...(error.requestId ? { request_id: error.requestId } : {}),
              ...(error.traceId ? { trace_id: error.traceId } : {}),
              ...(error.retryAfterSeconds
                ? { retry_after_seconds: error.retryAfterSeconds }
                : {}),
            },
          }
        : {}),
      aborted_usage: null,
    });
  }

  /** 用户的一条消息，带 §3.3 的事件头，`meta.event` 与 HTTP API 返回的一样。 */
  owner(
    text: string,
    eventId: number,
    options: { channel?: string; images?: number } = {},
  ): this {
    const channel = options.channel ?? 'app';
    const header = `<event kind="owner.message" channel="${options.channel ?? 'app'}" time="2026-11-23 16:00 +08:00 Mon" reply="expected">`;
    const content = [
      { type: 'input_text' as const, text: `${header}\n${text}\n</event>` },
      ...Array.from({ length: options.images ?? 0 }, (_, index) => ({
        type: 'input_image' as const,
        image_ref: `${this.#lines.length}:${index + 1}`,
      })),
    ];
    return this.#item(
      { type: 'message', role: 'user', content },
      {
        input_id: `event:${eventId}`,
        event: {
          id: eventId,
          kind: 'owner.message',
          source: channel,
          external_id: `client-${eventId}`,
          payload: {
            channel,
            text,
            images: [],
            files: [],
            reply_to: null,
            quoted: null,
            carried: [],
          },
        },
      },
    );
  }

  /**
   * 一条不是用户说的事件：`timer.due`、`delegation.done`……给了 `payload` 时带上 `meta.event`
   * （HTTP API 返回的样子），否则只有文字（App 解析事件头）。
   */
  event(
    kind: string,
    body: string,
    eventId: number,
    payload?: Record<string, unknown>,
  ): this {
    const text = `<event kind="${kind}" channel="system" time="2026-11-23 16:00 +08:00 Mon" reply="not_expected">\n${body}\n</event>`;
    return this.#item(
      {
        type: 'message',
        role: 'user',
        content: [{ type: 'input_text', text }],
      },
      {
        input_id: `event:${eventId}`,
        ...(payload && {
          event: {
            id: eventId,
            kind,
            source: kind.split('.')[0] ?? kind,
            external_id: `${kind}:${eventId}`,
            payload,
          },
        }),
      },
    );
  }

  /** 进程重启后续跑的系统说明。 */
  resume(text: string, runId: string): this {
    return this.#item(
      {
        type: 'message',
        role: 'user',
        content: [{ type: 'input_text', text }],
      },
      { input_id: `resume:${runId}` },
    );
  }

  reasoning(summary: string, encrypted = 'gAAAAB…'): this {
    this.#response += 1;
    return this.#item(
      {
        type: 'reasoning',
        id: `rs_${this.#response}`,
        summary: summary ? [{ type: 'summary_text', text: summary }] : [],
        encrypted_content: encrypted,
      },
      { response_id: `resp_${this.#response}` },
    );
  }

  text(text: string): this {
    this.#response += 1;
    return this.#item(
      {
        type: 'message',
        role: 'assistant',
        content: [{ type: 'output_text', text }],
      },
      { response_id: `resp_${this.#response}`, model: 'demo' },
    );
  }

  /** 同一次模型请求发出的一组调用。 */
  calls(...calls: { id: string; name: string; args: unknown }[]): this {
    this.#response += 1;
    for (const call of calls)
      this.#item(
        {
          type: 'function_call',
          call_id: call.id,
          name: call.name,
          arguments: JSON.stringify(call.args),
        },
        { response_id: `resp_${this.#response}` },
      );
    return this;
  }

  call(id: string, name: string, args: unknown): this {
    return this.calls({ id, name, args });
  }

  result(
    id: string,
    output: string,
    metadata?: unknown,
    outcome: ItemMeta['outcome'] = 'success',
  ): this {
    return this.#item(
      { type: 'function_call_output', call_id: id, output },
      { outcome, ...(metadata === undefined ? {} : { metadata }) },
    );
  }

  compaction(tokensBefore: number): this {
    return this.#push('compaction', {
      summary: '之前的对话摘要',
      first_kept: 0,
      read_files: [],
      modified_files: [],
      tokens_before: tokensBefore,
      usage: null,
    });
  }

  title(title: string): this {
    return this.#push('session.updated', {
      model: null,
      model_settings: null,
      title,
    });
  }

  build(): RecordLine[] {
    return [...this.#lines];
  }
}

/** 一个会话对象；字段按需覆盖（严格 Session 契约）。 */
export function sessionOf(patch: Partial<Session> = {}): Session {
  return createSessionRecord(
    {
      id: 's-demo',
      bot_id: SEED_BOT_IDS.devLead,
      bot_name: 'dev-lead',
      title: '明早提醒我回邮件',
      session_kind: 'project',
      harness_id: 'native',
      created_at: '2026-11-23T08:00:00.000Z',
      updated_at: '2026-11-23T08:00:00.000Z',
      ...patch,
    },
    '2026-11-23T08:00:00.000Z',
  );
}

/** 一段典型的对话：用户提问，Agent 读文件、改文件，然后回答。 */
export function demoRecords(sessionId = 's-demo'): RecordLine[] {
  return new RecordBuilder(sessionId)
    .runStarted()
    .owner('看看 auth.py 里 token 过期是怎么处理的，顺手修掉那个时区问题', 1)
    .reasoning('先读文件，确认过期判断用的是哪个时间。')
    .calls(
      { id: 'c1', name: 'read', args: { file_path: 'src/auth.py' } },
      { id: 'c2', name: 'grep', args: { pattern: 'utcnow' } },
    )
    .result('c1', '…', {
      path: 'src/auth.py',
      start_line: 1,
      num_lines: 42,
      total_lines: 42,
    })
    .result('c2', '…', {
      mode: 'files_with_matches',
      offset: 0,
      paths: ['src/auth.py'],
      total: 1,
    })
    .call('c3', 'edit', {
      file_path: 'src/auth.py',
      old_string: 'datetime.utcnow()',
      new_string: 'datetime.now(UTC)',
    })
    .result('c3', 'ok', {
      path: 'src/auth.py',
      replacements: 1,
      patch: [
        {
          old_start: 18,
          old_lines: 3,
          new_start: 18,
          new_lines: 3,
          lines: [
            ' def expired(token):',
            '-    return token.exp < datetime.utcnow()',
            '+    return token.exp < datetime.now(UTC)',
            ' ',
          ],
        },
      ],
    })
    .text(
      '过期判断用的是 `datetime.utcnow()`，它返回不带时区的时间，和带时区的 `exp` 比较会出错。已改成 `datetime.now(UTC)`。',
    )
    .runEnded()
    .build();
}
