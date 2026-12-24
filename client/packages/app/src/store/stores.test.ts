import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  getComposerDraftsActions,
  getComposerDraftsState,
  resetComposerDraftsState,
} from './composer-drafts';
import { getConnectionActions, resetConnectionState } from './connection';
import {
  getStreamBufferActions,
  getStreamBufferState,
  resetStreamBufferState,
} from './stream-buffer';
import {
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
} from './workbench';

describe('flat stores: bounded LRU, ObjectURL cleanup, and stream buffers', () => {
  afterEach(() => {
    resetWorkbenchState();
    resetComposerDraftsState();
    resetStreamBufferState();
    resetConnectionState();
    vi.restoreAllMocks();
  });

  it('caps expanded and scroll records with LRU eviction', () => {
    const wb = getWorkbenchActions();
    for (let i = 0; i < 505; i += 1) {
      wb.setExpanded(`k-${i}`, true);
    }
    const expanded = getWorkbenchState().expanded;
    expect(Object.keys(expanded).length).toBeLessThanOrEqual(500);
    expect(expanded['k-0']).toBeUndefined();
    expect(expanded['k-504']).toBe(true);

    for (let i = 0; i < 205; i += 1) {
      wb.setScroll(`s-${i}`, i);
    }
    const scroll = getWorkbenchState().scroll;
    expect(Object.keys(scroll).length).toBeLessThanOrEqual(200);
    expect(scroll['s-0']).toBeUndefined();
    expect(scroll['s-204']).toEqual({ top: 204, atBottom: false });
  });

  it('revokes blob ObjectURLs on clearDraft unless preserveObjectUrls transfers ownership', () => {
    const revoke = vi
      .spyOn(URL, 'revokeObjectURL')
      .mockImplementation(() => {});
    const drafts = getComposerDraftsActions();

    drafts.setDraft('s1', {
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
    drafts.clearDraft('s1', { preserveObjectUrls: true });
    expect(revoke).not.toHaveBeenCalled();

    drafts.setDraft('s2', {
      text: 'bye',
      attachments: [
        {
          id: 'att-2',
          kind: 'image',
          name: 'b.png',
          mediaType: 'image/png',
          bytes: 3,
          url: 'blob:http://localhost/2',
        },
      ],
    });
    drafts.clearDraft('s2');
    expect(revoke).toHaveBeenCalledWith('blob:http://localhost/2');
    expect(getComposerDraftsState().drafts.s2).toBeUndefined();
  });

  it('buffers streaming deltas cleanly and clears on beginConnection', () => {
    const stream = getStreamBufferActions();
    stream.applyStreamEvent(
      'sess-1',
      {
        seq: 1,
        event: 'text.delta',
        session_id: 'sess-1',
        harness: 'native',
        run_id: 'run-1',
        payload: { delta: 'Hello ' },
        at: '2026-12-11T00:00:00Z',
      },
      0,
    );
    stream.applyStreamEvent(
      'sess-1',
      {
        seq: 2,
        event: 'text.delta',
        session_id: 'sess-1',
        harness: 'native',
        run_id: 'run-1',
        payload: { delta: 'world' },
        at: '2026-12-11T00:00:01Z',
      },
      0,
    );
    expect(getStreamBufferState().buffers['sess-1']?.[0]?.items).toEqual([
      { kind: 'text', itemIndex: 0, text: 'Hello world' },
    ]);

    getConnectionActions().beginConnection();
    expect(getStreamBufferState().buffers['sess-1']).toBeUndefined();
  });
});
