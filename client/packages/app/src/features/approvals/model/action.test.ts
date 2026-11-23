import { describe, expect, it } from 'vitest';

import { actionView, headline, toolLabel } from './action';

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

  it('reads write, send_message, delegate and schedule in plain words', () => {
    expect(
      actionView('write', '{"file_path":"notes.md","content":"hi"}'),
    ).toEqual({ kind: 'write', path: 'notes.md', content: 'hi', extra: [] });
    expect(headline(actionView('send_message', '{"text":"早安"}'))).toBe(
      '给你发一条消息',
    );
    expect(
      headline(actionView('delegate', '{"agent":"coder","task":"修 bug"}')),
    ).toBe('委派任务给 coder');
    expect(
      headline(
        actionView(
          'schedule',
          '{"action":"schedule","name":"早间简报","cron":"0 9 * * *"}',
        ),
      ),
    ).toBe('设一个日程「早间简报」');
    expect(
      headline(actionView('schedule', '{"action":"cancel","timer_id":3}')),
    ).toBe('取消定时器 #3');
  });

  it('shows the formatted arguments for an unknown tool', () => {
    const view = actionView('memory_write', '{"path":"a","body":"b"}');
    expect(view).toEqual({
      kind: 'generic',
      tool: 'memory_write',
      pretty: '{\n  "path": "a",\n  "body": "b"\n}',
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

  it('does not pretend a known tool with missing fields is understood', () => {
    expect(actionView('bash', '{"cmd":"ls"}')).toMatchObject({
      kind: 'generic',
    });
    expect(actionView('edit', '{"file_path":"a"}')).toMatchObject({
      kind: 'generic',
    });
  });
});

describe('arguments the renderers do not show are listed, never dropped', () => {
  const extraOf = (tool: string, args: unknown) => {
    const view = actionView(tool, JSON.stringify(args));
    return 'extra' in view ? view.extra : null;
  };
  const unknown = { surprise: 'x', deep: { a: [1, 2] } };
  const expected = [
    { key: 'surprise', value: 'x' },
    { key: 'deep', value: '{"a":[1,2]}' },
  ];

  it.each([
    ['bash', { command: 'ls', timeout: 5, run_in_background: false }],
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
      { key: 'timeout', value: 'abc' },
    ]);
    expect(extraOf('delegate', { agent: 'a', cwd: 5 })).toEqual([
      { key: 'cwd', value: '5' },
    ]);
    expect(extraOf('delegate', { action: 'purge', task: 't' })).toEqual([
      { key: 'action', value: 'purge' },
    ]);
  });

  it('reads delegate cwd and continue_session', () => {
    expect(
      actionView(
        'delegate',
        '{"agent":"coder","task":"t","cwd":"/w","continue_session":"s9"}',
      ),
    ).toMatchObject({ cwd: '/w', continueSession: 's9', sessionId: null });
  });
});
