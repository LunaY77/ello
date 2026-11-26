import { afterEach, describe, expect, it, vi } from 'vitest';

import { sanitize } from './prefs/sanitize';
import { getUiState, useUiStore } from './ui';

describe('sanitizePrefs', () => {
  it('guards non-finite numbers and invalid URLs', () => {
    const clean = sanitize({
      fontSize: Number.NaN,
      sidebar: { collapsed: false, width: Number.POSITIVE_INFINITY },
      connection: { source: 'manual', baseUrl: 'http://evil.com' },
    });
    expect(clean.fontSize).toBeUndefined();
    expect(clean.sidebar?.width).toBe(280);
    expect(clean.connection).toBeUndefined();

    const valid = sanitize({
      fontSize: 16,
      sidebar: { collapsed: true, width: 300 },
      connection: { source: 'local', baseUrl: 'http://[::1]:8765' },
    });
    expect(valid.fontSize).toBe(16);
    expect(valid.sidebar?.width).toBe(300);
    expect(valid.connection?.baseUrl).toBe('http://[::1]:8765');
  });
});

describe('useUiStore bounded LRU and ObjectURL cleanup', () => {
  afterEach(() => {
    useUiStore.setState({ expanded: {}, scroll: {}, drafts: {} });
    vi.restoreAllMocks();
  });

  it('caps expanded and scroll records with LRU eviction', () => {
    const ui = getUiState();
    for (let i = 0; i < 505; i += 1) {
      ui.setExpanded(`k-${i}`, true);
    }
    const expandedKeys = Object.keys(useUiStore.getState().expanded);
    expect(expandedKeys.length).toBeLessThanOrEqual(500);
    expect(useUiStore.getState().expanded['k-0']).toBeUndefined();
    expect(useUiStore.getState().expanded['k-504']).toBe(true);

    for (let i = 0; i < 205; i += 1) {
      ui.setScroll(`s-${i}`, i);
    }
    const scrollKeys = Object.keys(useUiStore.getState().scroll);
    expect(scrollKeys.length).toBeLessThanOrEqual(200);
    expect(useUiStore.getState().scroll['s-0']).toBeUndefined();
    expect(useUiStore.getState().scroll['s-204']).toBe(204);
  });

  it('revokes attachment preview ObjectURLs when clearing drafts', () => {
    const revoke = vi
      .spyOn(URL, 'revokeObjectURL')
      .mockImplementation(() => {});
    const ui = getUiState();
    ui.setDraft('s1', {
      text: 'hi',
      attachments: [
        {
          id: 'att-1',
          kind: 'image',
          name: 'a.png',
          mediaType: 'image/png',
          bytes: 3,
          url: 'blob:http://localhost/1',
        },
      ],
    });
    ui.clearDraft('s1');
    expect(revoke).toHaveBeenCalledWith('blob:http://localhost/1');
  });
});
