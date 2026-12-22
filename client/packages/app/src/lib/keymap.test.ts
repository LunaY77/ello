import { describe, expect, it } from 'vitest';

import {
  ariaShortcut,
  buildShortcutGroups,
  matches,
  SHORTCUTS,
  shortcutLabel,
  shortcutText,
  type ShortcutId,
} from './keymap';

const CJK_RE = /[\u4e00-\u9fff]/;

const key = (init: KeyboardEventInit): KeyboardEvent => {
  const evt = {
    key: init.key ?? '',
    code: init.code ?? '',
    metaKey: Boolean(init.metaKey),
    ctrlKey: Boolean(init.ctrlKey),
    altKey: Boolean(init.altKey),
    shiftKey: Boolean(init.shiftKey),
    repeat: Boolean(init.repeat),
    isComposing: false,
    defaultPrevented: false,
    preventDefault() {
      if (init.cancelable) {
        evt.defaultPrevented = true;
      }
    },
  };
  return evt as unknown as KeyboardEvent;
};

describe('keymap', () => {
  it('renders platform-specific text and aria-keyshortcuts', () => {
    expect(shortcutText('app.new-session', true)).toBe('⌘⇧O');
    expect(shortcutText('app.new-session', false)).toBe('Ctrl+Shift+O');
    expect(ariaShortcut('app.new-session', true)).toBe('Meta+Shift+O');
    expect(ariaShortcut('app.new-session', false)).toBe('Control+Shift+O');
    for (const id of Object.keys(SHORTCUTS) as ShortcutId[]) {
      expect(shortcutText(id, true)).not.toBe('');
      expect(shortcutText(id, false)).not.toBe('');
    }
  });

  it('matches only the primary modifier and skips repeats and handled events', () => {
    const options = { mac: true, desktop: true };
    expect(
      matches(key({ key: 'b', metaKey: true }), 'app.sidebar', options),
    ).toBe(true);
    expect(
      matches(
        key({ key: 'b', metaKey: true, ctrlKey: true }),
        'app.sidebar',
        options,
      ),
    ).toBe(false);
    expect(
      matches(key({ key: 'b', ctrlKey: true }), 'app.sidebar', options),
    ).toBe(false);
    expect(
      matches(
        key({ key: 'b', metaKey: true, repeat: true }),
        'app.sidebar',
        options,
      ),
    ).toBe(false);
    const handled = key({ key: 'b', metaKey: true, cancelable: true });
    handled.preventDefault();
    expect(matches(handled, 'app.sidebar', options)).toBe(false);
    expect(
      matches(key({ key: 'b', ctrlKey: true }), 'app.sidebar', {
        mac: false,
        desktop: true,
      }),
    ).toBe(true);
    expect(
      matches(key({ key: 'n', ctrlKey: true }), 'app.new-session-desktop', {
        mac: false,
        desktop: false,
      }),
    ).toBe(false);
  });

  it('never binds reserved system combinations or ⌥/⌃ modifiers', () => {
    const reserved = ['q', 'w', 'h', 'm', 'c', 'v', 'x', 'a', 'z', '`', 'f'];
    for (const shortcut of Object.values(SHORTCUTS)) {
      const chord: { key: string; shift?: boolean } = shortcut.chord;
      if (!chord.shift) expect(reserved).not.toContain(chord.key);
      expect(chord.key === 'z' && chord.shift).toBe(false);
    }
  });

  it('builds single-source bilingual shortcut groups with zero Chinese residue in en', () => {
    for (const id of Object.keys(SHORTCUTS) as ShortcutId[]) {
      expect(shortcutLabel(id, 'zh-CN')).not.toBe('');
      expect(shortcutLabel(id, 'en')).not.toBe('');
      expect(shortcutLabel(id, 'en')).not.toMatch(CJK_RE);
    }

    for (const desktop of [true, false]) {
      for (const mac of [true, false]) {
        for (const sendKeyMode of ['enter', 'cmd-enter'] as const) {
          const { composerRows, globalRows } = buildShortcutGroups({
            locale: 'en',
            desktop,
            mac,
            sendKeyMode,
          });
          expect(
            globalRows.filter((row) => row.title === 'New conversation'),
          ).toHaveLength(1);
          for (const row of [...composerRows, ...globalRows]) {
            expect(row.title).not.toMatch(CJK_RE);
            if (row.description) {
              expect(row.description).not.toMatch(CJK_RE);
            }
          }
        }
      }
    }
  });

  it('shows Ctrl+Enter instead of ⌘Enter in cmd-enter mode on non-macOS platforms', () => {
    const winZh = buildShortcutGroups({
      locale: 'zh-CN',
      desktop: true,
      mac: false,
      sendKeyMode: 'cmd-enter',
    });
    const winEn = buildShortcutGroups({
      locale: 'en',
      desktop: true,
      mac: false,
      sendKeyMode: 'cmd-enter',
    });
    const macZh = buildShortcutGroups({
      locale: 'zh-CN',
      desktop: true,
      mac: true,
      sendKeyMode: 'cmd-enter',
    });
    const macEn = buildShortcutGroups({
      locale: 'en',
      desktop: true,
      mac: true,
      sendKeyMode: 'cmd-enter',
    });

    const sendRow = (rows: typeof winZh.composerRows) =>
      rows.find((row) => row.id === 'send');

    expect(sendRow(winZh.composerRows)?.description).toBe(
      '当前为 Ctrl+Enter 发送模式',
    );
    expect(sendRow(winZh.composerRows)?.description).not.toContain('⌘');
    expect(sendRow(winZh.composerRows)?.keys).toBe('Ctrl+↩');

    expect(sendRow(winEn.composerRows)?.description).toBe(
      'Active in Ctrl+Enter-to-send mode',
    );
    expect(sendRow(winEn.composerRows)?.description).not.toContain('⌘');
    expect(sendRow(winEn.composerRows)?.keys).toBe('Ctrl+↩');

    expect(sendRow(macZh.composerRows)?.description).toBe(
      '当前为 ⌘Enter 发送模式',
    );
    expect(sendRow(macEn.composerRows)?.description).toBe(
      'Active in ⌘Enter-to-send mode',
    );
  });
});
