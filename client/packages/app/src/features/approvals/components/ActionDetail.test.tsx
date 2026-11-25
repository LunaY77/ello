import { describe, expect, it } from 'vitest';

import { actionView, headline, type ActionView } from '../model/action';

import { ActionDetail } from './ActionDetail';

import { renderWithProviders } from '@/testing/RenderWithProviders';

type Args = Record<string, unknown>;
type Kind = 'string' | 'int' | 'bool' | 'enum';

/** 一个参数：类型，以及标准值各自在卡片上的样子；`prop` 是它在视图里的字段。 */
interface Param {
  kind: Kind;
  /** 标准值 -> 卡片文字里必须有的内容。 */
  shows: [unknown, string][];
  /** 视图里对应的字段；值不标准时它必须是 null（没有专门显示）。 */
  prop?: string;
  min?: number;
  max?: number;
}

interface Spec {
  tool: string;
  /** 让工具走专门渲染分支的基础参数组合。 */
  bases: Args[];
  params: Record<string, Param>;
}

const str = (key: string, prop?: string): Param => ({
  kind: 'string',
  shows: [[`v-${key}`, `v-${key}`]],
  prop,
});

const SPECS: Spec[] = [
  {
    tool: 'bash',
    bases: [{ command: 'ls' }],
    params: {
      command: {
        kind: 'string',
        shows: [['echo hi', 'echo hi']],
        prop: 'command',
      },
      timeout: {
        kind: 'int',
        min: 1,
        max: 600,
        shows: [
          [77, '超时 77 秒'],
          [600, '超时 600 秒'],
        ],
        prop: 'timeout',
      },
      run_in_background: {
        kind: 'bool',
        shows: [
          [true, '批准后会改为等它跑完'],
          [false, '明确写了不放后台'],
        ],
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
        shows: [['/p/v-file', '/p/v-file']],
        prop: 'path',
      },
      old_string: {
        kind: 'string',
        shows: [['v-old', 'v-old']],
        prop: 'before',
      },
      new_string: {
        kind: 'string',
        shows: [['v-new', 'v-new']],
        prop: 'after',
      },
      replace_all: {
        kind: 'bool',
        shows: [
          [true, '替换文件里的每一处'],
          [false, '只替换一处'],
        ],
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
        shows: [['/p/v-file', '/p/v-file']],
        prop: 'path',
      },
      content: {
        kind: 'string',
        shows: [['v-content', 'v-content']],
        prop: 'content',
      },
    },
  },
  {
    tool: 'send_message',
    bases: [{ text: 'hi' }],
    params: {
      text: { kind: 'string', shows: [['v-text', 'v-text']], prop: 'text' },
    },
  },
  {
    tool: 'delegate',
    bases: [{ action: 'start' }, { action: 'cancel' }, {}],
    params: {
      action: {
        kind: 'enum',
        shows: [
          ['start', '开始任务'],
          ['cancel', '取消任务'],
        ],
      },
      agent: str('agent', 'agent'),
      task: str('task', 'task'),
      cwd: str('cwd', 'cwd'),
      continue_session: str('continue_session', 'continueSession'),
      session_id: str('session_id', 'sessionId'),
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
        shows: [
          ['once', '设一个一次性提醒'],
          ['recurring', '设一个周期日程'],
          ['list', '列出定时器'],
          ['cancel', '取消定时器'],
        ],
        prop: 'action',
      },
      at: str('at', 'at'),
      cron: str('cron', 'cron'),
      name: str('name', 'name'),
      timezone: str('timezone', 'timezone'),
      prompt: str('prompt', 'prompt'),
      timer_id: {
        kind: 'int',
        min: 1,
        shows: [[77, '#77']],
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
        shows: [
          ['followup', '设一个跟进提醒'],
          ['schedule', '设一个日程'],
          ['list', '列出定时器'],
          ['cancel', '取消定时器'],
        ],
        prop: 'action',
      },
      at: str('at', 'at'),
      cron: str('cron', 'cron'),
      name: str('name', 'name'),
      timezone: str('timezone', 'timezone'),
      prompt: str('prompt', 'prompt'),
      timer_id: {
        kind: 'int',
        min: 1,
        shows: [[77, '#77']],
        prop: 'timerId',
      },
    },
  },
];

/** 各种不标准的写法：不论哪个参数，类型和范围对不上的都落在这里。 */
const VARIANTS: unknown[] = [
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

function standard(param: Param, value: unknown): boolean {
  switch (param.kind) {
    case 'string':
      return typeof value === 'string';
    case 'enum':
      return param.shows.some(([shown]) => shown === value);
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

function render(tool: string, args: Args) {
  const view = actionView(tool, JSON.stringify(args));
  const { container, unmount } = renderWithProviders(
    <div>
      <p>{headline(view)}</p>
      <ActionDetail view={view} />
    </div>,
  );
  const text = container.textContent ?? '';
  const extras =
    container.querySelector('[aria-label="其他参数"]')?.textContent ?? '';
  unmount();
  return { view, text, extras };
}

const NOTE = '这个值的写法不标准，外壳可能按自己的规则理解，也可能拒绝';

function extraKeys(view: ActionView): string[] {
  return 'extra' in view ? view.extra.map((item) => item.key) : [];
}

describe('a standard value is shown as itself; any other writing is listed untouched', () => {
  for (const spec of SPECS) {
    for (const [key, param] of Object.entries(spec.params)) {
      it(`${spec.tool}.${key}: standard values are shown, not listed`, () => {
        for (const base of spec.bases) {
          for (const [value, shown] of param.shows) {
            const args = { ...base, [key]: value };
            const where = `${spec.tool} ${JSON.stringify(args)}`;
            const { view, text } = render(spec.tool, args);
            expect(view.kind, where).not.toBe('generic');
            expect(text, where).toContain(shown);
            expect(extraKeys(view), where).not.toContain(key);
          }
        }
      });

      it(`${spec.tool}.${key}: a non-standard writing is listed as written, with the note, and not shown`, () => {
        for (const base of spec.bases) {
          for (const value of VARIANTS) {
            if (standard(param, value)) continue;
            const args = { ...base, [key]: value };
            const where = `${spec.tool} ${JSON.stringify(args)}`;
            const { view, text, extras } = render(spec.tool, args);
            expect(view.kind, where).not.toBe('generic');
            expect(view.kind, where).not.toBe('raw');
            expect(extraKeys(view), where).toContain(key);
            const written =
              typeof value === 'string' ? value : JSON.stringify(value);
            expect(extras, where).toContain(key);
            expect(extras, where).toContain(written);
            expect(extras, where).toContain(NOTE);
            if (param.prop)
              expect(
                (view as Record<string, unknown>)[param.prop],
                where,
              ).toBeNull();
            for (const [, shown] of param.shows)
              expect(text, where).not.toContain(shown);
          }
        }
      });
    }
  }

  it('every string field shows an empty string as （空）, never a blank line', () => {
    for (const spec of SPECS) {
      for (const [key, param] of Object.entries(spec.params)) {
        if (param.kind !== 'string') continue;
        for (const base of spec.bases) {
          const where = `${spec.tool}.${key}`;
          const args = { ...base, [key]: '' };
          const { text, view } = render(spec.tool, args);
          expect(text, where).toContain('（空）');
          expect(extraKeys(view), where).not.toContain(key);
        }
      }
    }
  });

  it('an empty string in the other arguments is shown as （空）', () => {
    const { extras } = render('bash', { command: 'ls', note: '' });
    expect(extras).toContain('note');
    expect(extras).toContain('（空）');
  });

  it('a core key written badly leaves the rest of the card intact', () => {
    const { view, text, extras } = render('bash', {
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
    const bash = render('bash', { timeout: '7' });
    expect(bash.view.kind).toBe('bash');
    expect(bash.text).toContain('没有给出命令（command）');
    expect(bash.extras).toContain('timeout');
    expect(bash.extras).toContain('7');
    expect(bash.extras).toContain(NOTE);

    const edit = render('edit', { file_path: '/p/a', new_string: 'x' });
    expect(edit.view.kind).toBe('edit');
    expect(edit.text).toContain('/p/a');
    expect(edit.text).toContain('没有给出改动前的文字（old_string）');
    expect(edit.text).not.toContain('没有给出改动后');

    const write = render('write', { content: 'c' });
    expect(write.text).toContain('没有给出文件路径（file_path）');
    expect(write.text).toContain('c');

    expect(render('send_message', {}).text).toContain(
      '没有给出消息内容（text）',
    );
    expect(render('timer', { name: 'n' }).text).toContain(
      '没有给出动作（action）',
    );
    expect(render('schedule', { name: 'n' }).text).toContain(
      '没有给出动作（action）',
    );
  });

  it('a core key written badly is listed, not reported as missing', () => {
    const { text, extras } = render('bash', { command: null });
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

  it('a standard empty string is shown as empty, not dropped', () => {
    const { text, view } = render('delegate', { action: 'start', cwd: '' });
    expect(text).toContain('目录（空）');
    expect(extraKeys(view)).toEqual([]);
  });

  it('explicit defaults stay in view (false), and an absent key shows the default', () => {
    expect(
      render('bash', { command: 'ls', run_in_background: false }).text,
    ).toContain('明确写了不放后台');
    expect(render('bash', { command: 'ls' }).text).toContain(
      '超时 120 秒（默认）',
    );
    expect(
      render('edit', {
        file_path: 'a',
        old_string: 'b',
        new_string: 'c',
        replace_all: false,
      }).text,
    ).toContain('只替换一处');
  });

  it('does not convert the shell would-be-accepted writings of timeout', () => {
    for (const bad of ['1', '1.0', true, 1.5, 0, 601, null]) {
      const { text, extras } = render('bash', { command: 'ls', timeout: bad });
      expect(text).not.toContain('默认');
      expect(text).not.toMatch(/超时 \d+ 秒/);
      expect(extras).toContain(NOTE);
    }
  });

  it('does not print a number it cannot represent exactly', () => {
    for (const tool of ['timer', 'schedule']) {
      const { extras, text } = render(tool, {
        action: 'cancel',
        timer_id: 2 ** 53 + 1,
      });
      expect(extras).toContain('数太大，无法精确显示');
      expect(text).not.toContain('9007199254740993');
      expect(text).not.toContain('9007199254740992');
    }
  });

  it('an unknown key is listed without the note', () => {
    const { extras } = render('write', {
      file_path: 'a',
      content: 'b',
      surprise: 1,
    });
    expect(extras).toContain('surprise');
    expect(extras).not.toContain(NOTE);
  });
});
