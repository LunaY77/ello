import { describe, expect, it } from 'vitest';

import { createMockElectronRuntime } from './test-helpers.js';
import {
  WindowManager,
  buildProfilePartitionKey,
  sanitizeBounds,
  validateBrowserNavigationUrl,
} from './window-manager.js';

describe('WindowManager', () => {
  it('validates isolated profile partitions and http(s) navigation URLs', () => {
    expect(buildProfilePartitionKey('work-1')).toEqual({
      profileId: 'work-1',
      partitionKey: 'persist:ello-profile-work-1',
    });
    expect(() => buildProfilePartitionKey('../escape')).toThrow(
      /Invalid browser profile id/,
    );
    expect(validateBrowserNavigationUrl('http://localhost:5173')).toBe(
      'http://localhost:5173/',
    );
    expect(() => validateBrowserNavigationUrl('javascript:alert(1)')).toThrow(
      /Unsupported URL scheme/,
    );
    expect(() => validateBrowserNavigationUrl('file:///etc/passwd')).toThrow(
      /Unsupported URL scheme/,
    );
    expect(
      sanitizeBounds({ x: -10.4, y: 42.6, width: 640.2, height: Number.NaN }),
    ).toEqual({ x: 0, y: 43, width: 640, height: 0 });
  });

  it('manages WebContentsView tabs, bounds sync, DevTools, profile switch, and clean disposal', async () => {
    const mock = createMockElectronRuntime();
    const manager = new WindowManager(mock.runtime);
    await manager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });

    const tab = await manager.createTab({
      browserTabId: 'btab_main01',
      profileId: 'default',
      url: 'http://localhost:5173',
      bounds: { x: 800, y: 84, width: 620, height: 780, visible: true },
    });
    expect(tab.browser_tab_id).toBe('btab_main01');
    expect(tab.partition_key).toBe('persist:ello-profile-default');
    expect(tab.visible).toBe(true);
    expect(tab.bounds).toEqual({ x: 800, y: 84, width: 620, height: 780 });
    expect(mock.childViews.size).toBe(1);

    // Toggle DevTools
    const withDevTools = manager.toggleDevTools('btab_main01');
    expect(withDevTools.devtools_open).toBe(true);
    const withoutDevTools = manager.toggleDevTools('btab_main01', false);
    expect(withoutDevTools.devtools_open).toBe(false);

    // Navigate and test Back/Forward history
    await manager.navigate('btab_main01', 'https://example.com/docs');
    const afterBack = manager.navigateHistory('btab_main01', 'back');
    expect(afterBack.url).toBe('http://localhost:5173/');
    expect(afterBack.can_go_forward).toBe(true);

    // Hide view when bounds become invisible
    const hidden = manager.setTabBounds('btab_main01', {
      x: 800,
      y: 84,
      width: 620,
      height: 780,
      visible: false,
    });
    expect(hidden.visible).toBe(false);
    expect(mock.childViews.size).toBe(0);

    // Switch isolated profile recreates WebContentsView under new partition and preserves URL
    const firstLease = manager.getLease('btab_main01');
    firstLease?.acquire('cdp-test');
    const switched = await manager.switchProfile('btab_main01', 'staging');
    expect(switched.profile_id).toBe('staging');
    expect(switched.partition_key).toBe('persist:ello-profile-staging');
    expect(switched.url).toBe('http://localhost:5173/');
    expect(firstLease?.isAttached).toBe(false);
    expect(mock.createdPartitions).toEqual([
      'persist:ello-profile-default',
      'persist:ello-profile-staging',
    ]);

    // Dispose cleans up all views
    const closedTabs: string[] = [];
    manager.onTabClosed((id) => closedTabs.push(id));
    manager.disposeAllTabs();
    expect(closedTabs).toEqual(['btab_main01']);
    expect(manager.listTabs()).toHaveLength(0);
  });
});
