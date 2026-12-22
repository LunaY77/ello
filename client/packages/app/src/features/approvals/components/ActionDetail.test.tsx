import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import { actionView, headline, type ActionView } from '../model/action';

import { ActionDetail } from './ActionDetail';

import type { Locale } from '@/lib/i18n';
import { getPrefsActions } from '@/store/prefs';
import { renderWithProviders } from '@/testing/RenderWithProviders';

type Args = Record<string, unknown>;

function renderCard(tool: string, args: Args, locale: Locale = 'zh-CN') {
  getPrefsActions().setLocale(locale);
  const view = actionView(tool, JSON.stringify(args), locale);
  const { container, unmount } = renderWithProviders(
    <div>
      <p>{headline(view, locale)}</p>
      <ActionDetail view={view} />
    </div>,
  );
  const text = container.textContent;
  const extrasLabel = locale === 'en' ? 'Other arguments' : '其他参数';
  const extras =
    container.querySelector(`[aria-label="${extrasLabel}"]`)?.textContent ?? '';
  unmount();
  return { view, text, extras };
}

const NOTE = '这个值的写法不标准，服务可能按自己的规则理解，也可能拒绝';

function extraKeys(view: ActionView): string[] {
  return 'extra' in view ? view.extra.map((item) => item.key) : [];
}

describe('ActionDetail UI rendering', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
  });

  afterEach(() => {
    getPrefsActions().setLocale('zh-CN');
  });
  it('renders bash, edit, write, and send_message standard cards cleanly', () => {
    const bash = renderCard('bash', {
      command: 'echo hi',
      timeout: 77,
      run_in_background: true,
    });
    expect(bash.view.kind).toBe('bash');
    expect(bash.text).toContain('echo hi');
    expect(bash.text).toContain('超时 77 秒');
    expect(bash.text).toContain('批准后会改为等它跑完');
    expect(extraKeys(bash.view)).toEqual([]);

    const edit = renderCard('edit', {
      file_path: '/p/v-file',
      old_string: 'v-old',
      new_string: 'v-new',
      replace_all: true,
    });
    expect(edit.view.kind).toBe('edit');
    expect(edit.text).toContain('/p/v-file');
    expect(edit.text).toContain('v-old');
    expect(edit.text).toContain('v-new');
    expect(edit.text).toContain('替换文件里的每一处');

    const write = renderCard('write', {
      file_path: '/p/out.txt',
      content: 'v-content',
    });
    expect(write.text).toContain('/p/out.txt');
    expect(write.text).toContain('v-content');

    const msg = renderCard('send_message', { text: 'v-text' });
    expect(msg.text).toContain('v-text');
  });

  it('renders delegate, timer, and schedule cards across actions', () => {
    const start = renderCard('delegate', {
      action: 'start',
      agent: 'coder',
      task: '修 bug',
      cwd: '/w',
      continue_session: 's1',
    });
    expect(start.text).toContain('开始任务');
    expect(start.text).toContain('coder');
    expect(start.text).toContain('/w');
    expect(start.text).toContain('s1');

    const cancel = renderCard('delegate', {
      action: 'cancel',
      session_id: 's-child',
    });
    expect(cancel.text).toContain('取消任务');
    expect(cancel.text).toContain('s-child');

    const timer = renderCard('timer', {
      action: 'recurring',
      name: '早报',
      cron: '0 9 * * *',
      timezone: 'Asia/Shanghai',
      prompt: '汇总',
    });
    expect(timer.text).toContain('设一个周期日程');
    expect(timer.text).toContain('0 9 * * *');

    const scheduleCancel = renderCard('schedule', {
      action: 'cancel',
      timer_id: 77,
    });
    expect(scheduleCancel.text).toContain('取消定时器');
    expect(scheduleCancel.text).toContain('#77');
  });

  it('renders generic JSON and raw fallback cards for unknown or malformed inputs', () => {
    const generic = renderWithProviders(
      <ActionDetail view={actionView('memory_write', '{"path":"a"}')} />,
    );
    expect(generic.container.textContent).toContain('"path": "a"');
    generic.unmount();

    const raw = renderWithProviders(
      <ActionDetail view={actionView('bash', '{"command": ')} />,
    );
    expect(raw.container.textContent).toContain('{"command": ');
    raw.unmount();
  });

  it('lists representative non-standard values in 其他参数 with the warning note and suppresses dedicated text', () => {
    const badInt = renderCard('bash', { command: 'ls', timeout: '77' });
    expect(badInt.extras).toContain('timeout');
    expect(badInt.extras).toContain('77');
    expect(badInt.extras).toContain(NOTE);
    expect(badInt.text).not.toContain('超时 77 秒');

    const badBool = renderCard('edit', {
      file_path: 'a',
      old_string: 'b',
      new_string: 'c',
      replace_all: 'true',
    });
    expect(badBool.extras).toContain('replace_all');
    expect(badBool.extras).toContain(NOTE);
    expect(badBool.text).not.toContain('替换文件里的每一处');

    const badEnum = renderCard('timer', { action: 'followup' });
    expect(badEnum.extras).toContain('action');
    expect(badEnum.extras).toContain('followup');
    expect(badEnum.extras).toContain(NOTE);

    const badStr = renderCard('write', { file_path: '/p/a', content: 123 });
    expect(badStr.extras).toContain('content');
    expect(badStr.extras).toContain('123');
    expect(badStr.extras).toContain(NOTE);
  });

  it('shows empty strings as （空） in dedicated fields and in other arguments', () => {
    const bash = renderCard('bash', { command: '' });
    expect(bash.text).toContain('（空）');
    expect(extraKeys(bash.view)).toEqual([]);

    const delegate = renderCard('delegate', { action: 'start', cwd: '' });
    expect(delegate.text).toContain('目录（空）');
    expect(extraKeys(delegate.view)).toEqual([]);

    const extra = renderCard('bash', { command: 'ls', note: '' });
    expect(extra.extras).toContain('note');
    expect(extra.extras).toContain('（空）');
  });

  it('a core key written badly leaves the rest of the card intact', () => {
    const { view, text, extras } = renderCard('bash', {
      command: null,
      timeout: 9,
    });
    expect(view.kind).toBe('bash');
    expect(text).toContain('超时 9 秒');
    expect(extras).toContain('command');
    expect(extras).toContain('null');
    expect(extras).toContain(NOTE);
  });

  it('a known tool missing its core key says so and keeps showing the rest', () => {
    const bash = renderCard('bash', { timeout: '7' });
    expect(bash.view.kind).toBe('bash');
    expect(bash.text).toContain('没有给出命令（command）');
    expect(bash.extras).toContain('timeout');
    expect(bash.extras).toContain('7');
    expect(bash.extras).toContain(NOTE);

    const edit = renderCard('edit', { file_path: '/p/a', new_string: 'x' });
    expect(edit.view.kind).toBe('edit');
    expect(edit.text).toContain('/p/a');
    expect(edit.text).toContain('没有给出改动前的文字（old_string）');
    expect(edit.text).not.toContain('没有给出改动后');

    const write = renderCard('write', { content: 'c' });
    expect(write.text).toContain('没有给出文件路径（file_path）');
    expect(write.text).toContain('c');

    expect(renderCard('send_message', {}).text).toContain(
      '没有给出消息内容（text）',
    );
    expect(renderCard('timer', { name: 'n' }).text).toContain(
      '没有给出动作（action）',
    );
    expect(renderCard('schedule', { name: 'n' }).text).toContain(
      '没有给出动作（action）',
    );
  });

  it('a core key written badly is listed, not reported as missing', () => {
    const { text, extras } = renderCard('bash', { command: null });
    expect(text).not.toContain('没有给出命令');
    expect(extras).toContain('command');
  });

  it('a nested number beyond the safe range is marked as possibly inexact', () => {
    const raw = '{"command":"ls","timeout":[9007199254740993]}';
    const known = renderWithProviders(
      <ActionDetail view={actionView('bash', raw)} />,
    );
    expect(known.container.textContent).toContain('可能不精确');
    known.unmount();
    const generic = renderWithProviders(
      <ActionDetail
        view={actionView('memory_write', '{"a":{"n":9007199254740993}}')}
      />,
    );
    expect(generic.container.textContent).toContain('可能不精确');
    generic.unmount();
    const plain = renderWithProviders(
      <ActionDetail view={actionView('bash', '{"command":"ls","x":[1]}')} />,
    );
    expect(plain.container.textContent).not.toContain('可能不精确');
    plain.unmount();
  });

  it('explicit defaults stay in view (false), and an absent key shows the default', () => {
    expect(
      renderCard('bash', { command: 'ls', run_in_background: false }).text,
    ).toContain('明确写了不放后台');
    expect(renderCard('bash', { command: 'ls' }).text).toContain(
      '超时 120 秒（默认）',
    );
    expect(
      renderCard('edit', {
        file_path: 'a',
        old_string: 'b',
        new_string: 'c',
        replace_all: false,
      }).text,
    ).toContain('只替换一处');
  });

  it('does not convert the shell would-be-accepted writings of timeout', () => {
    for (const bad of ['1', '1.0', true, 1.5, 0, 601, null]) {
      const { text, extras } = renderCard('bash', {
        command: 'ls',
        timeout: bad,
      });
      expect(text).not.toContain('默认');
      expect(text).not.toMatch(/超时 \d+ 秒/);
      expect(extras).toContain(NOTE);
    }
  });

  it('does not print a number it cannot represent exactly', () => {
    for (const tool of ['timer', 'schedule']) {
      const { extras, text } = renderCard(tool, {
        action: 'cancel',
        timer_id: 2 ** 53 + 1,
      });
      expect(extras).toContain('数太大，无法精确显示');
      expect(text).not.toContain('9007199254740993');
      expect(text).not.toContain('9007199254740992');
    }
  });

  it('an unknown key is listed without the note', () => {
    const { extras } = renderCard('write', {
      file_path: 'a',
      content: 'b',
      surprise: 1,
    });
    expect(extras).toContain('surprise');
    expect(extras).not.toContain(NOTE);
  });

  it('renders all tool views, warnings, empty markers, and missing fields in English with zero Chinese residue', () => {
    const cjk = /[\u4e00-\u9fff]/;
    const samples: [string, Args][] = [
      ['bash', { command: 'echo hi', timeout: 77, run_in_background: true }],
      ['bash', { command: '', timeout: 'bad', run_in_background: false }],
      ['bash', { timeout: '7' }],
      [
        'edit',
        {
          file_path: '/p/a.ts',
          old_string: 'old',
          new_string: 'new',
          replace_all: false,
        },
      ],
      ['edit', { file_path: '/p/a.ts', new_string: 'x', replace_all: true }],
      ['write', { file_path: '/p/out.txt', content: '' }],
      ['write', {}],
      ['send_message', {}],
      [
        'delegate',
        {
          action: 'start',
          agent: 'coder',
          task: 'fix bug',
          cwd: '/w',
          continue_session: 's1',
        },
      ],
      ['delegate', { action: 'cancel', session_id: 's2' }],
      [
        'timer',
        {
          action: 'recurring',
          name: 'Daily',
          cron: '0 9 * * *',
          timezone: 'UTC',
          prompt: 'Report',
        },
      ],
      ['timer', { action: 'cancel', timer_id: 2 ** 53 + 1 }],
      ['timer', { name: 'missing-action' }],
      ['memory_write', { a: { n: 2 ** 53 + 1 } }],
    ];

    for (const [tool, args] of samples) {
      const { text } = renderCard(tool, args, 'en');
      expect(text, `${tool} ${JSON.stringify(args)}`).not.toMatch(cjk);
    }

    getPrefsActions().setLocale('en');
    const raw = renderWithProviders(
      <ActionDetail view={actionView('bash', '{"command": ', 'en')} />,
    );
    expect(raw.container.textContent).toContain('not valid JSON');
    expect(raw.container.textContent).not.toMatch(cjk);
    raw.unmount();
  });
});
