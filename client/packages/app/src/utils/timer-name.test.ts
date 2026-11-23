import { describe, expect, it } from 'vitest';

import { systemTimerName, timerDisplayName } from './timer-name';

describe('timer names', () => {
  it('shows the system dream timer in Chinese', () => {
    expect(systemTimerName('dream')).toBe('整理记忆');
    expect(timerDisplayName(' dream ')).toBe('整理记忆');
  });

  it('keeps every other name as given, trimmed, and null when empty', () => {
    expect(timerDisplayName(' 早间简报 ')).toBe('早间简报');
    expect(timerDisplayName('')).toBeNull();
    expect(timerDisplayName(null)).toBeNull();
    expect(systemTimerName('早间简报')).toBeNull();
  });
});
