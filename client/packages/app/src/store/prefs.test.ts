import { afterAll, beforeEach, describe, expect, it, vi } from 'vitest';

const storageHarness = vi.hoisted(() => {
  const data = new Map<string, string>();
  const storage: Storage = {
    get length() {
      return data.size;
    },
    clear: () => {
      data.clear();
    },
    getItem: (key: string) => data.get(key) ?? null,
    key: (index: number) => Array.from(data.keys())[index] ?? null,
    removeItem: (key: string) => {
      data.delete(key);
    },
    setItem: (key: string, value: string) => {
      data.set(key, value);
    },
  };
  const origLocalStorage = Object.getOwnPropertyDescriptor(
    globalThis,
    'localStorage',
  );
  const origWindow = Object.getOwnPropertyDescriptor(globalThis, 'window');
  Object.defineProperty(globalThis, 'localStorage', {
    value: storage,
    configurable: true,
    writable: true,
  });
  Object.defineProperty(globalThis, 'window', {
    value: { localStorage: storage },
    configurable: true,
    writable: true,
  });
  return {
    storage,
    restore: () => {
      data.clear();
      if (origLocalStorage) {
        Object.defineProperty(globalThis, 'localStorage', origLocalStorage);
      } else {
        delete (globalThis as Record<string, unknown>).localStorage;
      }
      if (origWindow) {
        Object.defineProperty(globalThis, 'window', origWindow);
      } else {
        delete (globalThis as Record<string, unknown>).window;
      }
    },
  };
});

import {
  hydrateWorkbenchTabs,
  PREFS_KEY,
  sanitizePrefs,
  WORKBENCH_TABS_STORAGE_KEY,
} from './prefs';

/** 每个用例重新加载模块，模拟 App 重启后从 localStorage 恢复。 */
async function freshStores() {
  vi.resetModules();
  const prefs = await import('./prefs');
  await prefs.rehydratePrefs();
  return { prefs };
}

beforeEach(() => {
  storageHarness.storage.clear();
});

afterAll(() => {
  storageHarness.restore();
});

describe('prefs store', () => {
  it('persists theme, locale, and panel widths across restarts', async () => {
    const first = await freshStores();
    first.prefs.getPrefsActions().setTheme('light');
    first.prefs.getPrefsActions().setLocale('en');
    first.prefs.getPrefsActions().setSidebarWidth(320);
    first.prefs.getPrefsActions().setRightPanelWidth(520);
    first.prefs.getPrefsActions().setMcDrawerWidth(460);

    const second = await freshStores();
    expect(second.prefs.getPrefsState().theme).toBe('light');
    expect(second.prefs.getPrefsState().locale).toBe('en');
    expect(second.prefs.getPrefsState().sidebar.width).toBe(320);
    expect(second.prefs.getPrefsState().rightPanel.width).toBe(520);
    expect(second.prefs.getPrefsState().mcDrawerWidth).toBe(460);
  });

  it('sanitizes persisted ello.workbench.tabs by filtering unsupported tab kinds', () => {
    localStorage.setItem(
      WORKBENCH_TABS_STORAGE_KEY,
      JSON.stringify([
        { id: 'diff', kind: 'diff' },
        { id: 'items', kind: 'items' },
        { id: 'browser', kind: 'browser' },
        { id: 'terminal:1', kind: 'terminal', title: 'Terminal 1' },
      ]),
    );
    expect(hydrateWorkbenchTabs().map((t) => t.kind)).toEqual([
      'browser',
      'terminal',
    ]);
  });

  it('migrates v3 prefs by silently dropping legacy accent without losing other fields', async () => {
    localStorage.setItem(
      PREFS_KEY,
      JSON.stringify({
        version: 3,
        state: {
          theme: 'light',
          accent: 'jade',
          locale: 'en',
          fontSize: 16,
          sidebar: { collapsed: false, width: 310 },
        },
      }),
    );
    const { prefs } = await freshStores();
    expect(prefs.getPrefsState().theme).toBe('light');
    expect(prefs.getPrefsState().locale).toBe('en');
    expect(prefs.getPrefsState().fontSize).toBe(16);
    expect(prefs.getPrefsState().sidebar.width).toBe(310);
    expect('accent' in prefs.getPrefsState()).toBe(false);
  });

  it('clamps sidebar width, right panel width and font size', async () => {
    const { prefs } = await freshStores();
    prefs.getPrefsActions().setSidebarWidth(199);
    expect(prefs.getPrefsState().sidebar.width).toBe(200);
    prefs.getPrefsActions().setSidebarWidth(421);
    expect(prefs.getPrefsState().sidebar.width).toBe(360);
    prefs.getPrefsActions().setRightPanelWidth(300);
    expect(prefs.getPrefsState().rightPanel.width).toBe(320);
    prefs.getPrefsActions().setRightPanelWidth(900);
    expect(prefs.getPrefsState().rightPanel.width).toBe(760);
    prefs.getPrefsActions().setMcDrawerWidth(200);
    expect(prefs.getPrefsState().mcDrawerWidth).toBe(300);
    prefs.getPrefsActions().setMcDrawerWidth(999);
    expect(prefs.getPrefsState().mcDrawerWidth).toBe(680);
    prefs.getPrefsActions().setFontSize(11);
    expect(prefs.getPrefsState().fontSize).toBe(12);
    prefs.getPrefsActions().setFontSize(19);
    expect(prefs.getPrefsState().fontSize).toBe(18);
  });

  it('migrates v4 prefs to v5 preserving existing values and initializing defaults', async () => {
    localStorage.setItem(
      PREFS_KEY,
      JSON.stringify({
        version: 4,
        state: {
          theme: 'light',
          locale: 'en',
          sidebar: { collapsed: false, width: 280 },
          rightPanel: { open: true, maximized: true, width: 460 },
          notifications: { enabled: true, answer: false },
        },
      }),
    );
    const { prefs } = await freshStores();
    const state = prefs.getPrefsState();
    expect(state.theme).toBe('light');
    expect(state.sidebar.width).toBe(280);
    expect(state.rightPanel.maximized).toBe(false);
    expect(state.composer.sendKeyMode).toBe('enter');
    expect(state.sidebarSort).toBe('recent');
    expect(state.pinnedBotIds).toEqual([]);
    expect(state.manualBotOrder).toEqual([]);
    expect(state.collapsedFolderIds).toEqual([]);
    expect(state.lastActiveRoute).toBeNull();
    expect(state.notifications.answer).toBe(false);
    expect(state.notifications.dnd.allowP0Bypass).toBe(true);
    expect(state.notifications.preset).toBe('all');
    expect(state.notifications.tiers).toEqual({ p0: true, p1: true, p2: true });
  });

  it('migrates legacy collapsedGroupIds into collapsedFolderIds on rehydrate', async () => {
    localStorage.setItem(
      PREFS_KEY,
      JSON.stringify({
        version: 5,
        state: {
          collapsedGroupIds: ['bfld_1', 'bfld_2'],
        },
      }),
    );
    const { prefs } = await freshStores();
    expect(prefs.getPrefsState().collapsedFolderIds).toEqual([
      'bfld_1',
      'bfld_2',
    ]);
  });

  it('persists the connection address but never a token', async () => {
    const first = await freshStores();
    first.prefs
      .getPrefsActions()
      .saveConnection({ source: 'manual', baseUrl: 'https://ello.example' });
    const raw = localStorage.getItem(PREFS_KEY) ?? '';
    expect(raw).toContain('https://ello.example');
    expect(raw).not.toMatch(/token/i);
    const second = await freshStores();
    expect(second.prefs.getPrefsState().connection).toEqual({
      source: 'manual',
      baseUrl: 'https://ello.example',
    });
  });

  it('falls back to defaults for another version or corrupt data', async () => {
    localStorage.setItem(
      PREFS_KEY,
      JSON.stringify({ version: 1, state: { theme: 'light' } }),
    );
    expect((await freshStores()).prefs.getPrefsState().theme).toBe('dark');
    localStorage.setItem(PREFS_KEY, '{not json');
    expect((await freshStores()).prefs.getPrefsState().theme).toBe('dark');
  });

  it('sanitizes out-of-range persisted values and guards non-finite numbers', async () => {
    const clean = sanitizePrefs({
      fontSize: Number.NaN,
      sidebar: { collapsed: false, width: Number.POSITIVE_INFINITY },
      connection: { source: 'manual', baseUrl: 'http://evil.com' },
    });
    expect(clean.fontSize).toBeUndefined();
    expect(clean.sidebar?.width).toBe(252);
    expect(clean.connection).toBeUndefined();

    localStorage.setItem(
      PREFS_KEY,
      JSON.stringify({
        version: 4,
        state: {
          theme: 'neon',
          fontSize: 40,
          sidebar: { width: 10 },
          rightPanel: { open: true, width: 100 },
          connection: { source: 'manual', baseUrl: 'javascript:alert(1)' },
        },
      }),
    );
    const { prefs } = await freshStores();
    expect(prefs.getPrefsState().theme).toBe('dark');
    expect(prefs.getPrefsState().fontSize).toBe(18);
    expect(prefs.getPrefsState().sidebar.width).toBe(200);
    expect(prefs.getPrefsState().rightPanel.width).toBe(320);
    expect(prefs.getPrefsState().connection).toBeNull();
  });
});

describe('notification prefs', () => {
  it('defaults to all on, persists each switch, and ignores wrong types', async () => {
    const first = await freshStores();
    first.prefs.getPrefsActions().setNotification('answer', false);
    first.prefs
      .getPrefsActions()
      .setDnd({ enabled: true, allowP0Bypass: false });
    const second = await freshStores();
    expect(second.prefs.getPrefsState().notifications.answer).toBe(false);
    expect(second.prefs.getPrefsState().notifications.proactive).toBe(true);
    expect(second.prefs.getPrefsState().notifications.dnd.enabled).toBe(true);
    expect(second.prefs.getPrefsState().notifications.dnd.allowP0Bypass).toBe(
      false,
    );

    localStorage.setItem(
      PREFS_KEY,
      JSON.stringify({
        version: 4,
        state: { notifications: { enabled: 'no', approval: false } },
      }),
    );
    const third = await freshStores();
    expect(third.prefs.getPrefsState().notifications.enabled).toBe(true);
    expect(third.prefs.getPrefsState().notifications.approval).toBe(false);
  });

  it('persists defaultWorkspaceId and migrates legacy ello.defaultWorkspaceId key', async () => {
    localStorage.setItem('ello.defaultWorkspaceId', 'proj_legacy_1');
    const first = await freshStores();
    expect(first.prefs.getPrefsState().defaultWorkspaceId).toBe(
      'proj_legacy_1',
    );

    first.prefs.getPrefsActions().setDefaultWorkspaceId('proj_new_2');
    expect(localStorage.getItem('ello.defaultWorkspaceId')).toBe('proj_new_2');

    const second = await freshStores();
    expect(second.prefs.getPrefsState().defaultWorkspaceId).toBe('proj_new_2');
  });

  it('initializes terminal prefs in system mode without hardcoding /bin/zsh', async () => {
    const { prefs } = await freshStores();
    expect(prefs.getPrefsState().terminal.shellMode).toBe('system');
    expect(prefs.getPrefsState().terminal.customShellPath).toBe('');
  });

  it('uses default port 18421, computes unified 08:00 tomorrow morning DND ISO, and auto-expires untilIso via fake timers', async () => {
    vi.useFakeTimers();
    try {
      const now = new Date('2026-12-20T22:30:00.000Z');
      vi.setSystemTime(now);
      const { prefs } = await freshStores();

      expect(prefs.DEFAULT_BASE_URL).toBe('http://127.0.0.1:18421');

      const tomorrow8 = new Date(prefs.untilTomorrowMorningIso(now));
      expect(tomorrow8.getHours()).toBe(8);
      expect(tomorrow8.getMinutes()).toBe(0);
      expect(tomorrow8.getTime()).toBeGreaterThan(now.getTime());

      // Timed DND for 10 minutes auto-resets enabled=false & untilIso=null upon expiry
      const untilIso = new Date(now.getTime() + 10 * 60_000).toISOString();
      prefs.getPrefsActions().setDnd({ enabled: true, untilIso });
      expect(prefs.isDndActive(prefs.getPrefsState().notifications)).toBe(true);

      await vi.advanceTimersByTimeAsync(10 * 60_000 + 50);
      expect(prefs.getPrefsState().notifications.dnd.enabled).toBe(false);
      expect(prefs.getPrefsState().notifications.dnd.untilIso).toBeNull();
      expect(prefs.isDndActive(prefs.getPrefsState().notifications)).toBe(
        false,
      );
    } finally {
      vi.useRealTimers();
    }
  });
});

describe('prefs v5 -> v6 multi-host upgrade', () => {
  it('migrates v5 single manual connection into first SavedHostProfile without losing fields or leaking tokens', async () => {
    localStorage.setItem(
      PREFS_KEY,
      JSON.stringify({
        version: 5,
        state: {
          theme: 'light',
          connection: {
            source: 'manual',
            baseUrl: 'https://home-brain.example:8765/',
          },
        },
      }),
    );
    const { prefs } = await freshStores();
    const state = prefs.getPrefsState();
    expect(state.theme).toBe('light');
    expect(state.connection).toEqual({
      source: 'manual',
      baseUrl: 'https://home-brain.example:8765',
    });
    expect(state.hostProfiles).toHaveLength(1);
    expect(state.hostProfiles[0]).toMatchObject({
      id: 'host_legacy_remote',
      source: 'manual',
      baseUrl: 'https://home-brain.example:8765',
      name: 'home-brain.example:8765',
    });
    expect(state.activeHostProfileId).toBe('host_legacy_remote');
    expect(localStorage.getItem(PREFS_KEY) ?? '').not.toMatch(/token/i);
  });

  it('migrates v5 local connection into host_local profile and supports multi-host CRUD with Tailscale HTTP URLs', async () => {
    localStorage.setItem(
      PREFS_KEY,
      JSON.stringify({
        version: 5,
        state: {
          connection: {
            source: 'local',
            baseUrl: 'http://127.0.0.1:8765',
          },
        },
      }),
    );
    const first = await freshStores();
    expect(first.prefs.getPrefsState().hostProfiles).toHaveLength(1);
    expect(first.prefs.getPrefsState().activeHostProfileId).toBe('host_local');

    first.prefs.getPrefsActions().upsertHostProfile(
      {
        id: 'host_win_brain',
        name: 'Windows 主脑',
        source: 'paired',
        baseUrl: 'http://100.64.12.8:8765/',
        serverId: 'srv_01',
        serverPublicKey: 'pub_key_b64',
        serverFingerprint: '8aF9c2E1xYz',
        deviceId: 'dev_01JW8M',
        deviceName: 'Mac 桌面端',
      },
      { activate: true },
    );

    const second = await freshStores();
    const state = second.prefs.getPrefsState();
    expect(state.hostProfiles).toHaveLength(2);
    expect(state.activeHostProfileId).toBe('host_win_brain');
    expect(state.connection).toMatchObject({
      source: 'paired',
      baseUrl: 'http://100.64.12.8:8765',
      profileId: 'host_win_brain',
      deviceId: 'dev_01JW8M',
    });
    expect(localStorage.getItem(PREFS_KEY) ?? '').not.toMatch(/token/i);

    second.prefs.getPrefsActions().removeHostProfile('host_win_brain');
    expect(second.prefs.getPrefsState().activeHostProfileId).toBe('host_local');
    expect(second.prefs.getPrefsState().hostProfiles).toHaveLength(1);
  });

  it('persists and clamps botFloor tint preference across restarts', async () => {
    const first = await freshStores();
    expect(first.prefs.getPrefsState().botFloor).toEqual({
      enabled: true,
      hue: 260,
      chroma: 0,
    });

    first.prefs.getPrefsActions().setBotFloorHue(405.4, 2.5);
    expect(first.prefs.getPrefsState().botFloor).toEqual({
      enabled: true,
      hue: 45,
      chroma: 1.3,
    });

    first.prefs.getPrefsActions().setBotFloorEnabled(false);

    const second = await freshStores();
    expect(second.prefs.getPrefsState().botFloor).toEqual({
      enabled: false,
      hue: 45,
      chroma: 1.3,
    });

    expect(
      sanitizePrefs({
        botFloor: { enabled: true, hue: -30, chroma: -1 },
      }).botFloor,
    ).toEqual({
      enabled: true,
      hue: 330,
      chroma: 0,
    });
  });

  it('persists and sanitizes sidebarCollapsedBotIds across restarts', async () => {
    const first = await freshStores();
    expect(first.prefs.getPrefsState().sidebarCollapsedBotIds).toEqual([]);

    first.prefs.getPrefsActions().toggleBotSessionsCollapsed('bot_lead');
    first.prefs.getPrefsActions().setBotSessionsCollapsed('bot_fe', true);
    expect(first.prefs.getPrefsState().sidebarCollapsedBotIds).toEqual([
      'bot_lead',
      'bot_fe',
    ]);

    const second = await freshStores();
    expect(second.prefs.getPrefsState().sidebarCollapsedBotIds).toEqual([
      'bot_lead',
      'bot_fe',
    ]);

    second.prefs.getPrefsActions().toggleBotSessionsCollapsed('bot_lead');
    expect(second.prefs.getPrefsState().sidebarCollapsedBotIds).toEqual([
      'bot_fe',
    ]);

    expect(
      sanitizePrefs({
        sidebarCollapsedBotIds: ['bot_a', '', 'bot_a', 42, 'bot_b'],
      }).sidebarCollapsedBotIds,
    ).toEqual(['bot_a', 'bot_b']);
  });
});
