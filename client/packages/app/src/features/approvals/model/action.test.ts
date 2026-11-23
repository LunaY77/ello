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
    });
    expect(headline(view)).toBe('在后台运行一条命令');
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
    });
    expect(headline(view)).toBe('修改文件 app.py');
  });

  it('reads write, send_message, delegate and schedule in plain words', () => {
    expect(
      actionView('write', '{"file_path":"notes.md","content":"hi"}'),
    ).toEqual({ kind: 'write', path: 'notes.md', content: 'hi' });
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
