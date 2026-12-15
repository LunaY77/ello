import { describe, expect, it } from 'vitest';

import {
  ariaShortcut,
  matches,
  SHORTCUTS,
  shortcutText,
  type ShortcutId,
} from './keymap';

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
});
