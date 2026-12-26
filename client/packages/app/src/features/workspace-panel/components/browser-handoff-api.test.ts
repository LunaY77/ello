import { describe, expect, it, vi } from 'vitest';

import { createBrowserHandoffApi } from './browser-handoff-api';

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

describe('browser-handoff-api', () => {
  it('sends POST /v1/browser/tabs/{browser_tab_id}/handoff/takeover with Idempotency-Key and omits unknown expected_control_epoch field', async () => {
    const fetchMock = vi.fn<typeof fetch>(() =>
      Promise.resolve(
        jsonResponse({
          tab: {
            browser_tab_id: 'btab_01',
            control_owner: 'human',
            control_epoch: 3,
            handoff_active: true,
            handoff_inbox_item_id: null,
          },
        }),
      ),
    );

    const api = createBrowserHandoffApi({
      baseUrl: 'http://127.0.0.1:8765/',
      getToken: () => Promise.resolve('tok_secret'),
      fetchImpl: fetchMock,
    });

    const result = await api.takeover({
      browserTabId: 'btab_01',
      expectedControlEpoch: 2,
      idempotencyKey: 'idem_takeover_1',
      reason: 'manual_takeover',
    });

    expect(result.conflicted).toBe(false);
    expect(result.tab).toMatchObject({
      browser_tab_id: 'btab_01',
      control_owner: 'human',
      control_epoch: 3,
      handoff_active: true,
    });

    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [url, init] = fetchMock.mock.calls[0] ?? [];
    expect(url).toBe(
      'http://127.0.0.1:8765/v1/browser/tabs/btab_01/handoff/takeover',
    );
    expect(init?.method).toBe('POST');
    const headers = new Headers(init?.headers);
    expect(headers.get('Authorization')).toBe('Bearer tok_secret');
    expect(headers.get('Idempotency-Key')).toBe('idem_takeover_1');
    expect(typeof init?.body).toBe('string');
    expect(JSON.parse(typeof init?.body === 'string' ? init.body : '')).toEqual(
      {
        reason: 'manual_takeover',
      },
    );
  });

  it('recovers smoothly on 409 epoch conflict by fetching latest tab state', async () => {
    const fetchMock = vi
      .fn<typeof fetch>()
      .mockResolvedValueOnce(
        jsonResponse(
          {
            type: 'urn:ello:error:common.revision_conflict',
            title: 'Revision Conflict',
            status: 409,
            code: 'common.revision_conflict',
            detail: 'control_epoch mismatch',
            origin: 'client',
            retryable: true,
          },
          409,
        ),
      )
      .mockResolvedValueOnce(
        jsonResponse({
          browser_tab_id: 'btab_01',
          control_owner: 'human',
          control_epoch: 5,
          handoff_active: true,
          handoff_inbox_item_id: 'inb_42',
        }),
      );

    const api = createBrowserHandoffApi({
      baseUrl: 'http://127.0.0.1:8765',
      getToken: () => Promise.resolve('tok_secret'),
      fetchImpl: fetchMock,
    });

    const result = await api.takeover({
      browserTabId: 'btab_01',
      expectedControlEpoch: 1,
    });

    expect(result.conflicted).toBe(true);
    expect(result.tab.control_owner).toBe('human');
    expect(result.tab.control_epoch).toBe(5);
    expect(result.tab.handoff_inbox_item_id).toBe('inb_42');
    expect(fetchMock).toHaveBeenCalledTimes(2);
    expect(fetchMock.mock.calls[1]?.[0]).toBe(
      'http://127.0.0.1:8765/v1/browser/tabs/btab_01',
    );
  });

  it('sends POST /v1/browser/tabs/{browser_tab_id}/handoff/resume and handles 409 conflict', async () => {
    const fetchMock = vi
      .fn<typeof fetch>()
      .mockResolvedValueOnce(
        jsonResponse({
          tab: {
            browser_tab_id: 'btab_02',
            control_owner: 'agent',
            control_epoch: 4,
            handoff_active: false,
            handoff_inbox_item_id: null,
          },
          resolved_inbox_item_id: 'inb_99',
        }),
      )
      .mockResolvedValueOnce(
        jsonResponse(
          {
            type: 'urn:ello:error:common.conflict',
            title: 'Conflict',
            status: 409,
            code: 'common.conflict',
            detail: 'Conflict',
            origin: 'client',
            retryable: false,
          },
          409,
        ),
      )
      .mockResolvedValueOnce(
        jsonResponse({
          browser_tab_id: 'btab_02',
          control_owner: 'agent',
          control_epoch: 6,
          handoff_active: false,
          handoff_inbox_item_id: null,
        }),
      );

    const api = createBrowserHandoffApi({
      baseUrl: 'http://127.0.0.1:8765',
      getToken: () => Promise.resolve('tok_secret'),
      fetchImpl: fetchMock,
    });

    const okRes = await api.resume({
      browserTabId: 'btab_02',
      action: 'completed',
      expectedControlEpoch: 3,
      idempotencyKey: 'idem_resume_1',
    });
    expect(okRes.conflicted).toBe(false);
    expect(okRes.tab.control_owner).toBe('agent');
    expect(okRes.resolved_inbox_item_id).toBe('inb_99');
    const resumeBody = JSON.parse(
      typeof fetchMock.mock.calls[0]?.[1]?.body === 'string'
        ? fetchMock.mock.calls[0][1].body
        : '{}',
    ) as Record<string, unknown>;
    expect(resumeBody).toEqual({
      action: 'completed',
      decided_via: 'app',
    });
    expect('expected_control_epoch' in resumeBody).toBe(false);

    const conflictRes = await api.resume({
      browserTabId: 'btab_02',
      action: 'cancel',
      expectedControlEpoch: 3,
    });
    expect(conflictRes.conflicted).toBe(true);
    expect(conflictRes.tab.control_epoch).toBe(6);
  });

  it('rejects responses containing forbidden browser_page_id field', async () => {
    const fetchMock = vi.fn<typeof fetch>(() =>
      Promise.resolve(
        jsonResponse({
          browser_tab_id: 'btab_bad',
          browser_page_id: 'bpage_legacy',
          control_owner: 'agent',
          control_epoch: 0,
        }),
      ),
    );

    const api = createBrowserHandoffApi({
      baseUrl: 'http://127.0.0.1:8765',
      getToken: () => Promise.resolve(null),
      fetchImpl: fetchMock,
    });

    await expect(api.getTab('btab_bad')).rejects.toThrow(/browser_page_id/);
  });
});
