import { describe, expect, it } from 'vitest';

import { timerDisplayName } from './timer-name';

describe('timerDisplayName', () => {
  it('shows the system dream timer in Chinese, only when it is a system timer', () => {
    expect(timerDisplayName('dream', true)).toBe('整理记忆');
    expect(timerDisplayName(' dream ', true)).toBe('整理记忆');
    expect(timerDisplayName('dream', false)).toBe('dream');
  });

  it('keeps every other name as given, trimmed, and null when empty', () => {
    expect(timerDisplayName(' 早间简报 ', false)).toBe('早间简报');
    expect(timerDisplayName(' 早间简报 ', true)).toBe('早间简报');
    expect(timerDisplayName('', true)).toBeNull();
    expect(timerDisplayName(null, false)).toBeNull();
  });

  it('only looks up its own keys, not the ones on the prototype', () => {
    for (const name of [
      'constructor',
      'toString',
      '__proto__',
      'hasOwnProperty',
    ])
      expect(timerDisplayName(name, true)).toBe(name);
  });
});
