import { beforeEach, describe, expect, it, vi } from 'vitest';

import { PREFS_KEY } from './store';

/** 每个用例重新加载模块，模拟 App 重启后从 localStorage 恢复。 */
async function freshStore() {
  vi.resetModules();
  const module = await import('./store');
  await module.usePrefsStore.persist.rehydrate();
  return module.usePrefsStore;
}

beforeEach(() => {
  localStorage.clear();
});

describe('prefs store', () => {
  it('persists theme, locale and panel widths across restarts', async () => {
    const first = await freshStore();
    first.getState().setTheme('light');
    first.getState().setLocale('en');
    first.getState().setSidebarWidth(320);
    first.getState().setRightPanelWidth(520);
    const second = await freshStore();
    expect(second.getState().theme).toBe('light');
    expect(second.getState().locale).toBe('en');
    expect(second.getState().sidebar.width).toBe(320);
    expect(second.getState().rightPanel.width).toBe(520);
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
    const store = await freshStore();
    expect(store.getState().theme).toBe('light');
    expect(store.getState().locale).toBe('en');
    expect(store.getState().fontSize).toBe(16);
    expect(store.getState().sidebar.width).toBe(310);
    expect('accent' in store.getState()).toBe(false);
  });

  it('clamps sidebar width, right panel width and font size', async () => {
    const store = await freshStore();
    store.getState().setSidebarWidth(199);
    expect(store.getState().sidebar.width).toBe(200);
    store.getState().setSidebarWidth(421);
    expect(store.getState().sidebar.width).toBe(360);
    store.getState().setRightPanelWidth(300);
    expect(store.getState().rightPanel.width).toBe(320);
    store.getState().setRightPanelWidth(900);
    expect(store.getState().rightPanel.width).toBe(760);
    store.getState().setFontSize(11);
    expect(store.getState().fontSize).toBe(12);
    store.getState().setFontSize(19);
    expect(store.getState().fontSize).toBe(18);
  });

  it('migrates v4 prefs to v5 preserving existing values and initializing Batch 2 frozen fields', async () => {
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
    const store = await freshStore();
    expect(store.getState().theme).toBe('light');
    expect(store.getState().sidebar.width).toBe(280);
    // maximized is no longer persisted across restarts (moved to ui.rpMax)
    expect(store.getState().rightPanel.maximized).toBe(false);
    expect(store.getState().composer.sendKeyMode).toBe('enter');
    expect(store.getState().sidebarSort).toBe('recent');
    expect(store.getState().pinnedBotIds).toEqual([]);
    expect(store.getState().manualBotOrder).toEqual([]);
    expect(store.getState().teamFolders).toEqual([]);
    expect(store.getState().lastActiveRoute).toBeNull();
    expect(store.getState().notifications.answer).toBe(false);
    expect(store.getState().notifications.dnd.allowP0Bypass).toBe(true);
    expect(store.getState().notifications.preset).toBe('all');
    expect(store.getState().notifications.tiers).toEqual({
      p0: true,
      p1: true,
      p2: true,
    });
    expect(store.getState().notifications.mutedFolderIds).toEqual([]);
  });

  it('persists the connection address but never a token', async () => {
    const first = await freshStore();
    first
      .getState()
      .saveConnection({ source: 'manual', baseUrl: 'https://ello.example' });
    const raw = localStorage.getItem(PREFS_KEY) ?? '';
    expect(raw).toContain('https://ello.example');
    expect(raw).not.toMatch(/token/i);
    const second = await freshStore();
    expect(second.getState().connection).toEqual({
      source: 'manual',
      baseUrl: 'https://ello.example',
    });
  });

  it('falls back to defaults for another version or corrupt data', async () => {
    localStorage.setItem(
      PREFS_KEY,
      JSON.stringify({ version: 1, state: { theme: 'light' } }),
    );
    expect((await freshStore()).getState().theme).toBe('dark');
    localStorage.setItem(PREFS_KEY, '{not json');
    expect((await freshStore()).getState().theme).toBe('dark');
  });

  it('sanitizes out-of-range persisted values', async () => {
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
    const store = await freshStore();
    expect(store.getState().theme).toBe('dark');
    expect(store.getState().fontSize).toBe(18);
    expect(store.getState().sidebar.width).toBe(200);
    expect(store.getState().rightPanel.width).toBe(320);
    expect(store.getState().connection).toBeNull();
  });
});

describe('notification prefs', () => {
  it('default to all on, persist each switch, and fall back per field', async () => {
    const first = await freshStore();
    expect(first.getState().notifications).toEqual({
      enabled: true,
      proactive: true,
      answer: true,
      degraded: true,
      approval: true,
      dnd: {
        enabled: false,
        untilIso: null,
        allowP0Bypass: true,
        schedule: { enabled: false, start: '22:00', end: '08:00' },
      },
      preset: 'all',
      tiers: { p0: true, p1: true, p2: true },
      mutedFolderIds: [],
    });
    first.getState().setNotification('answer', false);
    first.getState().setDnd({ enabled: true, allowP0Bypass: false });
    const second = await freshStore();
    expect(second.getState().notifications.answer).toBe(false);
    expect(second.getState().notifications.proactive).toBe(true);
    expect(second.getState().notifications.dnd.enabled).toBe(true);
    expect(second.getState().notifications.dnd.allowP0Bypass).toBe(false);
  });

  it('ignores wrong types in saved data', async () => {
    localStorage.setItem(
      PREFS_KEY,
      JSON.stringify({
        version: 4,
        state: { notifications: { enabled: 'no', approval: false } },
      }),
    );
    const store = await freshStore();
    expect(store.getState().notifications.enabled).toBe(true);
    expect(store.getState().notifications.approval).toBe(false);
  });
});
