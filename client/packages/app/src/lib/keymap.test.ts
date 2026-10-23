import { describe, expect, it } from 'vitest';

import {
  ariaShortcut,
  matches,
  SHORTCUTS,
  shortcutText,
  type ShortcutId,
} from './keymap';

const key = (init: KeyboardEventInit) => new KeyboardEvent('keydown', init);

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
      matches(key({ key: 'j', metaKey: true }), 'app.palette', options),
    ).toBe(true);
    expect(
      matches(
        key({ key: 'j', metaKey: true, ctrlKey: true }),
        'app.palette',
        options,
      ),
    ).toBe(false);
    expect(
      matches(key({ key: 'j', ctrlKey: true }), 'app.palette', options),
    ).toBe(false);
    expect(
      matches(
        key({ key: 'j', metaKey: true, repeat: true }),
        'app.palette',
        options,
      ),
    ).toBe(false);
    const handled = key({ key: 'j', metaKey: true, cancelable: true });
    handled.preventDefault();
    expect(matches(handled, 'app.palette', options)).toBe(false);
    expect(
      matches(key({ key: 'j', ctrlKey: true }), 'app.palette', {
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
    const reserved = [
      'q',
      'w',
      'h',
      'm',
      'c',
      'v',
      'x',
      'a',
      'z',
      '`',
      'k',
      'f',
    ];
    for (const shortcut of Object.values(SHORTCUTS)) {
      const chord: { key: string; shift?: boolean } = shortcut.chord;
      if (!chord.shift) expect(reserved).not.toContain(chord.key);
      expect(chord.key === 'z' && chord.shift).toBe(false);
    }
  });
});
