import { screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { actionView } from '../model/action';

import { ActionDetail } from './ActionDetail';

import { renderWithProviders } from '@/testing/RenderWithProviders';

type Args = Record<string, unknown>;

/** 每种有专门渲染的工具：基础参数（让它走专门的分支）和全部已知字段。 */
const TOOLS: { tool: string; bases: Args[]; keys: string[] }[] = [
  {
    tool: 'bash',
    bases: [{ command: 'ls' }],
    keys: ['timeout', 'run_in_background'],
  },
  {
    tool: 'edit',
    bases: [{ file_path: 'a', old_string: 'b', new_string: 'c' }],
    keys: ['replace_all'],
  },
  { tool: 'write', bases: [{ file_path: 'a', content: 'b' }], keys: [] },
  { tool: 'send_message', bases: [{ text: 'hi' }], keys: [] },
  {
    tool: 'delegate',
    bases: [{ action: 'start' }, { action: 'cancel' }, {}],
    keys: ['agent', 'task', 'cwd', 'continue_session', 'session_id'],
  },
  {
    tool: 'schedule',
    bases: [
      { action: 'followup' },
      { action: 'schedule' },
      { action: 'list' },
      { action: 'cancel' },
    ],
    keys: ['at', 'cron', 'name', 'timezone', 'prompt', 'timer_id'],
  },
];

const TOKEN = 424242;
/** 各种类型的变体：每个都带着 TOKEN，渲染后在卡片文字里必须找得到。 */
const VARIANTS: [string, unknown][] = [
  ['string', `s${TOKEN}`],
  ['number string', `${TOKEN}`],
  ['number', TOKEN],
  ['negative number', -TOKEN],
  ['fraction', TOKEN + 0.5],
  ['array', [TOKEN]],
  ['object', { n: TOKEN }],
];
/** 没有数字可找的变体：渲染后卡片里不能少了这个键（空串、null、布尔）。 */
const BARE: [string, unknown][] = [
  ['empty string', ''],
  ['null', null],
  ['true', true],
  ['false', false],
];

function render(tool: string, args: Args) {
  const view = actionView(tool, JSON.stringify(args));
  const { container } = renderWithProviders(<ActionDetail view={view} />);
  return { view, text: container.textContent ?? '' };
}

function listed(view: ReturnType<typeof actionView>): string[] {
  return 'extra' in view ? view.extra.map((item) => item.key) : [];
}

describe('every argument ends up on the card', () => {
  for (const { tool, bases, keys } of TOOLS) {
    const all = [...new Set([...bases.flatMap(Object.keys), ...keys, 'zzz'])];
    it(`${tool}: each key, with each kind of value, is shown or listed`, () => {
      for (const base of bases) {
        for (const key of all) {
          if (key in base) continue;
          for (const [kind, value] of [...VARIANTS, ...BARE]) {
            const bare = BARE.some(([name]) => name === kind);
            const args = { ...base, [key]: value };
            const { view, text } = render(tool, args);
            const where = `${tool} ${JSON.stringify(args)} (${kind})`;
            if (view.kind === 'generic' || view.kind === 'raw') {
              expect(text, where).toContain(key);
              continue;
            }
            if (listed(view).includes(key)) {
              expect(text, where).toContain('其他参数');
              expect(text, where).toContain(key);
              if (typeof value === 'number')
                expect(text, where).toContain(String(value));
              continue;
            }
            // 被专门显示：带数字的变体，数字（外壳实际用的值）必须在卡片上；空串显示成“（空）”。
            if (value === '') expect(text, where).toContain('（空）');
            else if (!bare && value !== null) {
              expect(text, where).toContain(String(TOKEN));
            }
          }
          screenCleanup();
        }
      }
    });
  }

  it('shows the timezone of a followup, which the shell will reject', () => {
    const { view, text } = render('schedule', {
      action: 'followup',
      at: '2026-01-01T00:00:00Z',
      prompt: 'p',
      timezone: 'Asia/Shanghai',
    });
    expect(text).toContain('Asia/Shanghai');
    expect(listed(view)).not.toContain('timezone');
  });

  it('shows all keys given together', () => {
    for (const { tool, bases, keys } of TOOLS) {
      for (const base of bases) {
        const args: Args = { ...base };
        for (const key of keys) args[key] = `v-${key}`;
        args.zzz = 'unknown-key';
        const { view, text } = render(tool, args);
        const where = `${tool} ${JSON.stringify(args)}`;
        if (view.kind === 'generic' || view.kind === 'raw') continue;
        for (const key of keys) {
          expect(text, where).toContain(`v-${key}`);
        }
        expect(text, where).toContain('unknown-key');
      }
    }
  });
});

describe('bash timeout is the value the shell will use', () => {
  const shown = (timeout: unknown) =>
    render('bash', { command: 'ls', timeout }).text;

  it('converts a numeric string like the shell does', () => {
    expect(shown('1')).toContain('超时 1 秒');
    expect(shown(' 30 ')).toContain('超时 30 秒');
  });

  it('does not fall back to the default for a value it cannot read', () => {
    for (const bad of ['abc', null, true, 0, 601, 1.5, '1.5', [], '']) {
      const text = shown(bad);
      expect(text).not.toContain('默认');
      expect(text).toContain('其他参数');
    }
  });

  it('shows the default only when no timeout was given', () => {
    expect(render('bash', { command: 'ls' }).text).toContain(
      '超时 120 秒（默认）',
    );
  });

  it('reads run_in_background written as a string', () => {
    const text = render('bash', {
      command: 'ls',
      run_in_background: 'true',
    }).text;
    expect(text).toContain('批准后会改为等它跑完');
    expect(text).not.toContain('其他参数');
  });
});

function screenCleanup() {
  document.body.innerHTML = '';
  void screen;
}
