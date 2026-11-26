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
  it('persists theme and sidebar width across restarts', async () => {
    const first = await freshStore();
    first.getState().setTheme('dark');
    first.getState().setSidebarWidth(320);
    const second = await freshStore();
    expect(second.getState().theme).toBe('dark');
    expect(second.getState().sidebar.width).toBe(320);
  });

  it('clamps sidebar width and font size', async () => {
    const store = await freshStore();
    store.getState().setSidebarWidth(219);
    expect(store.getState().sidebar.width).toBe(220);
    store.getState().setSidebarWidth(401);
    expect(store.getState().sidebar.width).toBe(400);
    store.getState().setFontSize(11);
    expect(store.getState().fontSize).toBe(12);
    store.getState().setFontSize(19);
    expect(store.getState().fontSize).toBe(18);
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
      JSON.stringify({ version: 1, state: { theme: 'dark' } }),
    );
    expect((await freshStore()).getState().theme).toBe('system');
    localStorage.setItem(PREFS_KEY, '{not json');
    expect((await freshStore()).getState().theme).toBe('system');
  });

  it('sanitizes out-of-range persisted values', async () => {
    localStorage.setItem(
      PREFS_KEY,
      JSON.stringify({
        version: 2,
        state: {
          theme: 'neon',
          fontSize: 40,
          sidebar: { width: 10 },
          connection: { source: 'manual', baseUrl: 'javascript:alert(1)' },
        },
      }),
    );
    const store = await freshStore();
    expect(store.getState().theme).toBe('system');
    expect(store.getState().fontSize).toBe(18);
    expect(store.getState().sidebar.width).toBe(220);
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
    });
    first.getState().setNotification('answer', false);
    const second = await freshStore();
    expect(second.getState().notifications.answer).toBe(false);
    expect(second.getState().notifications.proactive).toBe(true);
  });

  it('ignores wrong types in saved data', async () => {
    localStorage.setItem(
      PREFS_KEY,
      JSON.stringify({
        version: 2,
        state: { notifications: { enabled: 'no', approval: false } },
      }),
    );
    const store = await freshStore();
    expect(store.getState().notifications.enabled).toBe(true);
    expect(store.getState().notifications.approval).toBe(false);
  });
});
