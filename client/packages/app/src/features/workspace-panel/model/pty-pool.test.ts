import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  acquirePtyEntry,
  attachPtyEntry,
  destroyAllPtyEntries,
  destroyPtyEntriesByPrefix,
  detachPtyEntry,
  hasPtyPoolEntry,
  PTY_RESIZE_THROTTLE_MS,
  resizePtyEntryThrottled,
} from './pty-pool';

import { getPrefsState } from '@/store/prefs';

beforeEach(() => {
  destroyAllPtyEntries();
  vi.useFakeTimers();
});

afterEach(() => {
  destroyAllPtyEntries();
  vi.useRealTimers();
});

describe('pty-pool (Bot Spaces v2 persistent terminal pool)', () => {
  it('keeps backend terminal alive on detach and only calls deleteTerminal on explicit destroy', async () => {
    const connectPty = vi.fn().mockResolvedValue({
      wsUrl: 'ws://127.0.0.1:8765/v1/terminals/term_backend_1/ws?ticket=abc',
      terminalId: 'term_backend_1',
    });
    const onDisconnectPty = vi.fn();

    acquirePtyEntry('terminal:1:pane-1', {
      cwd: '~/code/ello',
      branch: 'dev',
      connectPty,
      onDisconnectPty,
      terminalPrefs: getPrefsState().terminal,
      supportsXterm: false,
    });

    await vi.runOnlyPendingTimersAsync();
    expect(connectPty).toHaveBeenCalledTimes(1);
    expect(hasPtyPoolEntry('terminal:1:pane-1')).toBe(true);

    const listenerA = { onLogsChange: vi.fn() };
    attachPtyEntry('terminal:1:pane-1', null, listenerA);

    // Simulating tab switch or Bot Space switch (detach only, NEVER destroy!)
    detachPtyEntry('terminal:1:pane-1', null, listenerA);
    expect(hasPtyPoolEntry('terminal:1:pane-1')).toBe(true);
    expect(onDisconnectPty).not.toHaveBeenCalled();

    // Re-acquiring same poolKey reuses existing entry without reconnecting
    acquirePtyEntry('terminal:1:pane-1', {
      cwd: '~/code/ello',
      branch: 'dev',
      connectPty,
      onDisconnectPty,
      terminalPrefs: getPrefsState().terminal,
      supportsXterm: false,
    });
    expect(connectPty).toHaveBeenCalledTimes(1);

    // Explicit close destroys entry and notifies backend deleteTerminal
    const removedCount = destroyPtyEntriesByPrefix('terminal:1');
    expect(removedCount).toBe(1);
    expect(hasPtyPoolEntry('terminal:1:pane-1')).toBe(false);
    expect(onDisconnectPty).toHaveBeenCalledWith('term_backend_1');
  });

  it('coalesces rapid split-drag resize calls via 50ms throttle without throwing', () => {
    acquirePtyEntry('terminal:2:pane-1', {
      cwd: '~/code/ello',
      branch: 'dev',
      terminalPrefs: getPrefsState().terminal,
      supportsXterm: false,
    });
    resizePtyEntryThrottled('terminal:2:pane-1');
    resizePtyEntryThrottled('terminal:2:pane-1');
    resizePtyEntryThrottled('terminal:2:pane-1');
    vi.advanceTimersByTime(PTY_RESIZE_THROTTLE_MS);
    expect(hasPtyPoolEntry('terminal:2:pane-1')).toBe(true);
  });
});
