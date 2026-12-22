import { describe, expect, it } from 'vitest';

import { actionView, headline, toolLabel, type ActionView } from './action';

describe('actionView', () => {
  it('reads a bash command with background and timeout', () => {
    const view = actionView(
      'bash',
      JSON.stringify({
        command: 'git push origin main',
        run_in_background: true,
        timeout: 30,
      }),
    );
    expect(view).toEqual({
      kind: 'bash',
      command: 'git push origin main',
      background: true,
      timeout: 30,
      timeoutListed: false,
      extra: [],
    });
    expect(headline(view)).toBe('运行一条命令（批准后会等它跑完）');
  });

  it('reads edit as before and after, from the full arguments', () => {
    const long = 'x'.repeat(500);
    const view = actionView(
      'edit',
      JSON.stringify({
        file_path: '/work/src/app.py',
        old_string: long,
        new_string: 'y',
        replace_all: true,
      }),
    );
    expect(view).toEqual({
      kind: 'edit',
      path: '/work/src/app.py',
      before: long,
      after: 'y',
      replaceAll: true,
      extra: [],
    });
    expect(headline(view)).toBe('修改文件 app.py');
  });

  it('reads write, send_message, delegate, timer and schedule in plain words', () => {
    expect(
      actionView('write', '{"file_path":"notes.md","content":"hi"}'),
    ).toEqual({ kind: 'write', path: 'notes.md', content: 'hi', extra: [] });
    expect(headline(actionView('send_message', '{"text":"早安"}'))).toBe(
      '给你发一条消息',
    );
    expect(
      headline(actionView('delegate', '{"agent":"coder","task":"修 bug"}')),
    ).toBe('分派任务给 coder');
    expect(
      headline(
        actionView(
          'timer',
          '{"action":"once","at":"2026-11-26T09:00:00Z","prompt":"喝水"}',
        ),
      ),
    ).toBe('设一个一次性提醒');
    expect(
      headline(
        actionView(
          'timer',
          '{"action":"recurring","name":"早间简报","cron":"0 9 * * *","prompt":"简报"}',
        ),
      ),
    ).toBe('设一个周期日程「早间简报」');
    expect(headline(actionView('timer', '{"action":"list"}'))).toBe(
      '列出定时器',
    );
    expect(
      headline(actionView('timer', '{"action":"cancel","timer_id":3}')),
    ).toBe('取消定时器 #3');
    expect(headline(actionView('timer', '{"action":"cancel"}'))).toBe(
      '取消定时器',
    );
    expect(toolLabel('timer')).toBe('定时器');
    expect(
      headline(
        actionView(
          'schedule',
          '{"action":"schedule","name":"早间简报","cron":"0 9 * * *"}',
        ),
      ),
    ).toBe('设一个周期日程「早间简报」');
    expect(
      headline(actionView('schedule', '{"action":"cancel","timer_id":3}')),
    ).toBe('取消定时器 #3');
    expect(toolLabel('schedule')).toBe('定时器');
  });

  it('shows the formatted arguments for an unknown tool', () => {
    const view = actionView('memory_write', '{"path":"a","body":"b"}');
    expect(view).toEqual({
      kind: 'generic',
      tool: 'memory_write',
      pretty: '{\n  "path": "a",\n  "body": "b"\n}',
      inexact: false,
    });
    expect(toolLabel('memory_write')).toBe('memory_write');
  });

  it('falls back to the raw text when the arguments are not a JSON object', () => {
    expect(actionView('bash', '{"command": ')).toEqual({
      kind: 'raw',
      tool: 'bash',
      text: '{"command": ',
    });
    expect(actionView('bash', '[1]')).toMatchObject({ kind: 'raw' });
  });

  it('shows a known tool with missing core fields key by key, never as one block of JSON', () => {
    expect(actionView('bash', '{"cmd":"ls"}')).toMatchObject({
      kind: 'bash',
      command: null,
      extra: [{ key: 'cmd', value: 'ls', nonstandard: false }],
    });
    expect(actionView('edit', '{"file_path":"a"}')).toMatchObject({
      kind: 'edit',
      path: 'a',
      before: null,
      after: null,
    });
    for (const tool of [
      'bash',
      'edit',
      'write',
      'send_message',
      'timer',
      'schedule',
    ])
      expect(actionView(tool, '{}').kind).toBe(
        tool === 'schedule' || tool === 'timer'
          ? 'timer'
          : tool === 'send_message'
            ? 'message'
            : tool,
      );
    expect(actionView('timer', '{}')).toMatchObject({ action: null });
    expect(actionView('schedule', '{}')).toMatchObject({ action: null });
  });
});

describe('arguments the renderers do not show are listed, never dropped', () => {
  const extraOf = (tool: string, args: unknown) => {
    const view = actionView(tool, JSON.stringify(args));
    return 'extra' in view ? view.extra : null;
  };
  const unknown = { surprise: 'x', deep: { a: [1, 2] } };
  const expected = [
    { key: 'surprise', value: 'x', nonstandard: false, inexact: false },
    { key: 'deep', value: '{"a":[1,2]}', nonstandard: false, inexact: false },
  ];

  it.each([
    ['bash', { command: 'ls', timeout: 5, run_in_background: false }],
    ['bash', { command: 'ls', run_in_background: true }],
    [
      'edit',
      { file_path: 'a', old_string: 'b', new_string: 'c', replace_all: false },
    ],
    ['write', { file_path: 'a', content: 'b' }],
    ['send_message', { text: 'hi' }],
    [
      'delegate',
      {
        action: 'start',
        agent: 'coder',
        task: 't',
        cwd: '/w',
        continue_session: 's1',
      },
    ],
    ['delegate', { action: 'cancel', session_id: 's1' }],
    [
      'timer',
      {
        action: 'recurring',
        name: 'n',
        cron: '0 9 * * *',
        timezone: 'Asia/Shanghai',
        prompt: 'p',
      },
    ],
    ['timer', { action: 'once', at: '2026-01-01T00:00:00Z', prompt: 'p' }],
    ['timer', { action: 'list' }],
    ['timer', { action: 'cancel', timer_id: 4 }],
    [
      'schedule',
      {
        action: 'schedule',
        name: 'n',
        cron: '0 9 * * *',
        timezone: 'Asia/Shanghai',
        prompt: 'p',
      },
    ],
    ['schedule', { action: 'followup', at: '2026-01-01T00:00:00Z' }],
    ['schedule', { action: 'cancel', timer_id: 4 }],
  ])(
    '%s: every known field is shown, an unknown one is listed',
    (tool, args) => {
      expect(extraOf(tool, args)).toEqual([]);
      expect(extraOf(tool, { ...args, ...unknown })).toEqual(expected);
    },
  );

  it('lists a known field whose value has the wrong type instead of hiding it', () => {
    expect(extraOf('bash', { command: 'ls', timeout: 'abc' })).toEqual([
      { key: 'timeout', value: 'abc', nonstandard: true, inexact: false },
    ]);
    expect(extraOf('delegate', { agent: 'a', cwd: 5 })).toEqual([
      { key: 'cwd', value: '5', nonstandard: true, inexact: false },
    ]);
    expect(extraOf('delegate', { action: 'purge', task: 't' })).toEqual([
      { key: 'action', value: 'purge', nonstandard: true, inexact: false },
    ]);
  });

  it('does not convert: only the exact JSON types count as standard', () => {
    const bad = (tool: string, args: Args) => extraOf(tool, args)?.length;
    type Args = Record<string, unknown>;
    for (const timeout of [true, '1', '1.0', 1.5, 0, 601, null, [], {}])
      expect(
        bad('bash', { command: 'x', timeout }),
        JSON.stringify(timeout),
      ).toBe(1);
    for (const value of ['true', ' true ', 1, 0, null])
      expect(bad('bash', { command: 'x', run_in_background: value })).toBe(1);
    for (const timer_id of [1.5, '1', true, 0, -1]) {
      expect(bad('timer', { action: 'cancel', timer_id })).toBe(1);
      expect(bad('schedule', { action: 'cancel', timer_id })).toBe(1);
    }
    expect(extraOf('timer', { action: 'followup' })).toEqual([
      { key: 'action', value: 'followup', nonstandard: true, inexact: false },
    ]);
    expect(extraOf('schedule', { action: 'once' })).toEqual([
      { key: 'action', value: 'once', nonstandard: true, inexact: false },
    ]);
  });

  it('keeps an explicit false in view, and says so', () => {
    expect(
      actionView('bash', '{"command":"x","run_in_background":false}'),
    ).toMatchObject({ background: false, extra: [] });
    expect(
      actionView(
        'edit',
        '{"file_path":"a","old_string":"b","new_string":"c","replace_all":false}',
      ),
    ).toMatchObject({ replaceAll: false, extra: [] });
    expect(actionView('bash', '{"command":"x"}')).toMatchObject({
      background: null,
      timeout: null,
    });
  });

  it('does not print a number it cannot represent exactly', () => {
    for (const tool of ['timer', 'schedule']) {
      const view = actionView(
        tool,
        '{"action":"cancel","timer_id":9007199254740993}',
      );
      expect(view).toMatchObject({
        timerId: null,
        extra: [
          {
            key: 'timer_id',
            value: '（数太大，无法精确显示）',
            nonstandard: true,
          },
        ],
      });
    }
  });

  it('reads delegate cwd and continue_session', () => {
    expect(
      actionView(
        'delegate',
        '{"agent":"coder","task":"t","cwd":"/w","continue_session":"s9"}',
      ),
    ).toMatchObject({ cwd: '/w', continueSession: 's9', sessionId: null });
  });

  it('normalizes Claude CLI capitalized tool names (Bash, Edit, Write) without falling back to generic JSON', () => {
    const bashView = actionView(
      'Bash',
      JSON.stringify({ command: 'echo hi', timeout: 15 }),
    );
    expect(bashView).toEqual({
      kind: 'bash',
      command: 'echo hi',
      background: null,
      timeout: 15,
      timeoutListed: false,
      extra: [],
    });
    expect(headline(bashView)).toBe('运行一条命令');
    expect(toolLabel('Bash')).toBe('命令');

    const editView = actionView(
      'Edit',
      JSON.stringify({
        file_path: '/work/src/main.ts',
        old_string: 'foo',
        new_string: 'bar',
      }),
    );
    expect(editView).toEqual({
      kind: 'edit',
      path: '/work/src/main.ts',
      before: 'foo',
      after: 'bar',
      replaceAll: null,
      extra: [],
    });
    expect(headline(editView)).toBe('修改文件 main.ts');
    expect(toolLabel('Edit')).toBe('修改文件');

    const writeView = actionView(
      'Write',
      JSON.stringify({ file_path: '/work/README.md', content: '# Hello' }),
    );
    expect(writeView).toEqual({
      kind: 'write',
      path: '/work/README.md',
      content: '# Hello',
      extra: [],
    });
    expect(headline(writeView)).toBe('写入文件 README.md');
    expect(toolLabel('Write')).toBe('写入文件');

    // Original casing is preserved when falling back to raw text
    expect(actionView('Bash', '{invalid')).toEqual({
      kind: 'raw',
      tool: 'Bash',
      text: '{invalid',
    });
  });

  it('localizes actionView, headline, and toolLabel in English with zero Chinese characters', () => {
    const cjk = /[\u4e00-\u9fff]/;
    const cases: [string, string][] = [
      ['bash', '{"command":"ls","run_in_background":true}'],
      ['bash', '{"command":"ls"}'],
      ['edit', '{"file_path":"/a/b.ts","old_string":"x","new_string":"y"}'],
      ['edit', '{}'],
      ['write', '{"file_path":"/a/c.ts","content":"hi"}'],
      ['write', '{}'],
      ['send_message', '{"text":"hello"}'],
      ['delegate', '{"action":"start","agent":"coder","task":"fix"}'],
      ['delegate', '{"action":"start","task":"fix"}'],
      ['delegate', '{"action":"cancel","session_id":"s1"}'],
      ['timer', '{"action":"once","at":"2026-12-01T09:00:00Z"}'],
      ['timer', '{"action":"recurring","name":"Daily"}'],
      ['timer', '{"action":"recurring"}'],
      ['timer', '{"action":"list"}'],
      ['timer', '{"action":"cancel","timer_id":5}'],
      ['timer', '{"action":"cancel","timer_id":9007199254740993}'],
      ['schedule', '{"action":"followup"}'],
      ['schedule', '{}'],
      ['custom_tool', '{"n":9007199254740993}'],
      ['bash', '{bad'],
    ];

    for (const [tool, raw] of cases) {
      const view = actionView(tool, raw, 'en');
      const title = headline(view, 'en');
      const label = toolLabel(tool, 'en');
      expect(title).not.toBe('');
      expect(title).not.toMatch(cjk);
      expect(label).not.toMatch(cjk);
      if ('extra' in view) {
        for (const extra of view.extra) {
          expect(extra.value).not.toMatch(cjk);
        }
      }
      if (view.kind === 'generic') {
        expect(view.pretty).not.toMatch(cjk);
      }
    }
  });
});

describe('exhaustive standard vs non-standard parameter matrix (all tools × variants)', () => {
  type MatrixArgs = Record<string, unknown>;
  type ParamKind = 'string' | 'int' | 'bool' | 'enum';

  interface MatrixParam {
    kind: ParamKind;
    standardValues: unknown[];
    prop?: string;
    min?: number;
    max?: number;
  }

  interface MatrixSpec {
    tool: string;
    bases: MatrixArgs[];
    params: Record<string, MatrixParam>;
  }

  const strParam = (key: string, prop?: string): MatrixParam => ({
    kind: 'string',
    standardValues: [`v-${key}`],
    prop,
  });

  const MATRIX_SPECS: MatrixSpec[] = [
    {
      tool: 'bash',
      bases: [{ command: 'ls' }],
      params: {
        command: {
          kind: 'string',
          standardValues: ['echo hi'],
          prop: 'command',
        },
        timeout: {
          kind: 'int',
          min: 1,
          max: 600,
          standardValues: [77, 600],
          prop: 'timeout',
        },
        run_in_background: {
          kind: 'bool',
          standardValues: [true, false],
          prop: 'background',
        },
      },
    },
    {
      tool: 'edit',
      bases: [{ file_path: 'a', old_string: 'b', new_string: 'c' }],
      params: {
        file_path: {
          kind: 'string',
          standardValues: ['/p/v-file'],
          prop: 'path',
        },
        old_string: {
          kind: 'string',
          standardValues: ['v-old'],
          prop: 'before',
        },
        new_string: {
          kind: 'string',
          standardValues: ['v-new'],
          prop: 'after',
        },
        replace_all: {
          kind: 'bool',
          standardValues: [true, false],
          prop: 'replaceAll',
        },
      },
    },
    {
      tool: 'write',
      bases: [{ file_path: 'a', content: 'b' }],
      params: {
        file_path: {
          kind: 'string',
          standardValues: ['/p/v-file'],
          prop: 'path',
        },
        content: {
          kind: 'string',
          standardValues: ['v-content'],
          prop: 'content',
        },
      },
    },
    {
      tool: 'send_message',
      bases: [{ text: 'hi' }],
      params: {
        text: { kind: 'string', standardValues: ['v-text'], prop: 'text' },
      },
    },
    {
      tool: 'delegate',
      bases: [{ action: 'start' }, { action: 'cancel' }, {}],
      params: {
        action: { kind: 'enum', standardValues: ['start', 'cancel'] },
        agent: strParam('agent', 'agent'),
        task: strParam('task', 'task'),
        cwd: strParam('cwd', 'cwd'),
        continue_session: strParam('continue_session', 'continueSession'),
        session_id: strParam('session_id', 'sessionId'),
      },
    },
    {
      tool: 'timer',
      bases: [
        { action: 'once' },
        { action: 'recurring' },
        { action: 'list' },
        { action: 'cancel' },
      ],
      params: {
        action: {
          kind: 'enum',
          standardValues: ['once', 'recurring', 'list', 'cancel'],
          prop: 'action',
        },
        at: strParam('at', 'at'),
        cron: strParam('cron', 'cron'),
        name: strParam('name', 'name'),
        timezone: strParam('timezone', 'timezone'),
        prompt: strParam('prompt', 'prompt'),
        timer_id: {
          kind: 'int',
          min: 1,
          standardValues: [77],
          prop: 'timerId',
        },
      },
    },
    {
      tool: 'schedule',
      bases: [
        { action: 'followup' },
        { action: 'schedule' },
        { action: 'list' },
        { action: 'cancel' },
      ],
      params: {
        action: {
          kind: 'enum',
          standardValues: ['followup', 'schedule', 'list', 'cancel'],
          prop: 'action',
        },
        at: strParam('at', 'at'),
        cron: strParam('cron', 'cron'),
        name: strParam('name', 'name'),
        timezone: strParam('timezone', 'timezone'),
        prompt: strParam('prompt', 'prompt'),
        timer_id: {
          kind: 'int',
          min: 1,
          standardValues: [77],
          prop: 'timerId',
        },
      },
    },
  ];

  const NONSTANDARD_VARIANTS: unknown[] = [
    true,
    false,
    '1',
    '1.0',
    ' true ',
    'true',
    1.5,
    0,
    1,
    -1,
    601,
    null,
    '',
    {},
    [],
    { n: 1 },
    'purge',
    'once',
    'recurring',
    'followup',
    'schedule',
  ];

  function isStandard(param: MatrixParam, value: unknown): boolean {
    switch (param.kind) {
      case 'string':
        return typeof value === 'string';
      case 'enum':
        return param.standardValues.includes(value);
      case 'bool':
        return typeof value === 'boolean';
      case 'int':
        return (
          typeof value === 'number' &&
          Number.isSafeInteger(value) &&
          value >= (param.min ?? 1) &&
          value <= (param.max ?? Number.MAX_SAFE_INTEGER)
        );
    }
  }

  function extraEntries(view: ActionView) {
    return 'extra' in view ? view.extra : [];
  }

  it('keeps every standard parameter value in dedicated view fields without spilling to extra', () => {
    for (const spec of MATRIX_SPECS) {
      for (const [key, param] of Object.entries(spec.params)) {
        for (const base of spec.bases) {
          for (const value of param.standardValues) {
            const args = { ...base, [key]: value };
            const where = `${spec.tool} ${JSON.stringify(args)}`;
            const view = actionView(spec.tool, JSON.stringify(args));
            expect(view.kind, where).not.toBe('generic');
            expect(view.kind, where).not.toBe('raw');
            expect(
              extraEntries(view).map((e) => e.key),
              where,
            ).not.toContain(key);
            if (param.prop) {
              expect(
                (view as Record<string, unknown>)[param.prop],
                where,
              ).toEqual(value);
            }
          }
        }
      }
    }
  });

  it('routes every non-standard writing to extra with nonstandard=true and nulls its dedicated field', () => {
    for (const spec of MATRIX_SPECS) {
      for (const [key, param] of Object.entries(spec.params)) {
        for (const base of spec.bases) {
          for (const value of NONSTANDARD_VARIANTS) {
            if (isStandard(param, value)) continue;
            const args = { ...base, [key]: value };
            const where = `${spec.tool} ${JSON.stringify(args)}`;
            const view = actionView(spec.tool, JSON.stringify(args));
            expect(view.kind, where).not.toBe('generic');
            expect(view.kind, where).not.toBe('raw');
            const entry = extraEntries(view).find((e) => e.key === key);
            expect(entry, where).toBeDefined();
            expect(entry?.nonstandard, where).toBe(true);
            const written =
              typeof value === 'string' ? value : JSON.stringify(value);
            expect(entry?.value, where).toBe(written);
            if (param.prop) {
              expect(
                (view as Record<string, unknown>)[param.prop],
                where,
              ).toBeNull();
            }
          }
        }
      }
    }
  });

  it('keeps empty string in dedicated string fields without spilling to extra', () => {
    for (const spec of MATRIX_SPECS) {
      for (const [key, param] of Object.entries(spec.params)) {
        if (param.kind !== 'string') continue;
        for (const base of spec.bases) {
          const args = { ...base, [key]: '' };
          const where = `${spec.tool}.${key}`;
          const view = actionView(spec.tool, JSON.stringify(args));
          expect(
            extraEntries(view).map((e) => e.key),
            where,
          ).not.toContain(key);
          if (param.prop) {
            expect((view as Record<string, unknown>)[param.prop], where).toBe(
              '',
            );
          }
        }
      }
    }
  });
});
