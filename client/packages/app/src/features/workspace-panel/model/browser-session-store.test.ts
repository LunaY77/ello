import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  collectBrowserSessionTabIds,
  deleteBrowserSessionSnapshot,
  disposeBrowserSessionViews,
  getBrowserSessionSnapshot,
  resetBrowserSessionSnapshots,
  setBrowserSessionSnapshot,
} from './browser-session-store';

describe('browser-session-store', () => {
  beforeEach(() => {
    resetBrowserSessionSnapshots();
  });

  afterEach(() => {
    vi.unstubAllGlobals();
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
    });

    deleteBrowserSessionSnapshot('btab_1');
    expect(getBrowserSessionSnapshot('btab_1')).toBeUndefined();
  });

  it('collects deduplicated primary and sub-tab IDs and closes every WebContentsView before deleting snapshot', () => {
    const closeBrowserTab = vi.fn().mockResolvedValue({ closed: true });
    vi.stubGlobal('window', {
      elloDesktop: {
        isElectron: true,
        platform: 'darwin',
        closeBrowserTab,
      },
    });

    setBrowserSessionSnapshot('btab_main', {
      subTabs: [
        {
          browser_tab_id: 'btab_main',
          url: 'http://localhost:5173',
          title: 'Main',
        },
        {
          browser_tab_id: 'btab_sub_1',
          url: 'http://localhost:6006',
          title: 'Storybook',
        },
        {
          browser_tab_id: 'btab_sub_2',
          url: 'http://localhost:8765/docs',
          title: 'Docs',
        },
        {
          browser_tab_id: 'btab_sub_1',
          url: 'http://localhost:6006',
          title: 'Duplicate',
        },
      ],
      activeSubTabId: 'btab_sub_2',
      history: ['http://localhost:5173'],
      historyIndex: 0,
    });

    expect(collectBrowserSessionTabIds('btab_main')).toEqual([
      'btab_main',
      'btab_sub_1',
      'btab_sub_2',
    ]);

    const disposedIds = disposeBrowserSessionViews('btab_main');
    expect(disposedIds).toEqual(['btab_main', 'btab_sub_1', 'btab_sub_2']);
    expect(closeBrowserTab).toHaveBeenCalledTimes(3);
    expect(closeBrowserTab).toHaveBeenNthCalledWith(1, 'btab_main');
    expect(closeBrowserTab).toHaveBeenNthCalledWith(2, 'btab_sub_1');
    expect(closeBrowserTab).toHaveBeenNthCalledWith(3, 'btab_sub_2');
    expect(getBrowserSessionSnapshot('btab_main')).toBeUndefined();
  });

  it('deletes snapshot without closing desktop views when closeDesktopViews is false', () => {
    const closeBrowserTab = vi.fn().mockResolvedValue({ closed: true });
    vi.stubGlobal('window', {
      elloDesktop: {
        isElectron: true,
        platform: 'darwin',
        closeBrowserTab,
      },
    });

    setBrowserSessionSnapshot('btab_keep_check', {
      subTabs: [
        {
          browser_tab_id: 'btab_keep_check',
          url: 'http://localhost:5173',
          title: 'Main',
        },
        {
          browser_tab_id: 'btab_keep_sub',
          url: 'http://localhost:6006',
          title: 'Sub',
        },
      ],
      activeSubTabId: 'btab_keep_sub',
      history: ['http://localhost:5173'],
      historyIndex: 0,
    });

    disposeBrowserSessionViews('btab_keep_check', { closeDesktopViews: false });
    expect(closeBrowserTab).not.toHaveBeenCalled();
    expect(getBrowserSessionSnapshot('btab_keep_check')).toBeUndefined();
  });

  it('evicts oldest snapshots when exceeding the bounded LRU capacity', () => {
    for (let i = 0; i < 36; i += 1) {
      setBrowserSessionSnapshot(`btab_${String(i)}`, {
        subTabs: [],
        activeSubTabId: `btab_${String(i)}`,
        history: [`https://example.com/${String(i)}`],
        historyIndex: 0,
      });
    }
    expect(getBrowserSessionSnapshot('btab_0')).toBeUndefined();
    expect(getBrowserSessionSnapshot('btab_35')?.history).toEqual([
      'https://example.com/35',
    ]);
  });
});
