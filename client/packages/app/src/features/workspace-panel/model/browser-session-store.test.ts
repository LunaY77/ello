import { beforeEach, describe, expect, it } from 'vitest';

import {
  deleteBrowserSessionSnapshot,
  getBrowserSessionSnapshot,
  resetBrowserSessionSnapshots,
  setBrowserSessionSnapshot,
} from './browser-session-store';

describe('browser-session-store', () => {
  beforeEach(() => {
    resetBrowserSessionSnapshots();
  });

  it('preserves cloned browser session state across switches and deletes cleanly on close', () => {
    const initial = {
      subTabs: [
        {
          browser_tab_id: 'btab_1',
          url: 'http://localhost:5173/dashboard',
          title: 'Dashboard',
        },
      ],
      activeSubTabId: 'btab_1',
      history: ['http://localhost:5173', 'http://localhost:5173/dashboard'],
      historyIndex: 1,
      controlOwner: 'human' as const,
      controlEpoch: 2,
    };

    setBrowserSessionSnapshot('btab_1', initial);
    // Mutating caller objects must not corrupt stored snapshot
    initial.history.push('https://mutated.example');
    const firstSubTab = initial.subTabs[0];
    if (firstSubTab) firstSubTab.title = 'Mutated';

    const restored = getBrowserSessionSnapshot('btab_1');
    expect(restored).toEqual({
      subTabs: [
        {
          browser_tab_id: 'btab_1',
          url: 'http://localhost:5173/dashboard',
          title: 'Dashboard',
        },
      ],
      activeSubTabId: 'btab_1',
      history: ['http://localhost:5173', 'http://localhost:5173/dashboard'],
      historyIndex: 1,
      controlOwner: 'human',
      controlEpoch: 2,
    });

    deleteBrowserSessionSnapshot('btab_1');
    expect(getBrowserSessionSnapshot('btab_1')).toBeUndefined();
  });

  it('evicts oldest snapshots when exceeding the bounded LRU capacity', () => {
    for (let i = 0; i < 36; i += 1) {
      setBrowserSessionSnapshot(`btab_${String(i)}`, {
        subTabs: [],
        activeSubTabId: `btab_${String(i)}`,
        history: [`https://example.com/${String(i)}`],
        historyIndex: 0,
        controlOwner: 'agent',
        controlEpoch: 0,
      });
    }
    expect(getBrowserSessionSnapshot('btab_0')).toBeUndefined();
    expect(getBrowserSessionSnapshot('btab_35')?.history).toEqual([
      'https://example.com/35',
    ]);
  });
});
