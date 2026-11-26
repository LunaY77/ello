import { describe, expect, it, vi } from 'vitest';

import { decodeStreamEvent, SseParser } from './sse';

import {
  ApiClient,
  ApiError,
  isAbort,
  isAllowedBaseUrl,
  isLoopbackUrl,
  NetworkError,
  normalizeBaseUrl,
  watchChanges,
} from './index';

import { logger } from '@/lib/logger';
import { FakeBackend } from '@/testing/fake-backend';

describe('URL validation', () => {
  it('supports IPv6 loopback and reverse-proxy subpaths', () => {
    expect(isLoopbackUrl('http://[::1]:8765')).toBe(true);
    expect(isLoopbackUrl('http://127.0.0.1:8765/v1')).toBe(true);
    expect(isLoopbackUrl('http://localhost:8765/')).toBe(true);
    expect(isLoopbackUrl('http://192.168.1.2:8765')).toBe(false);

    expect(isAllowedBaseUrl('http://[::1]:8765')).toBe(true);
    expect(isAllowedBaseUrl('https://ello.example.com/proxy/ello/')).toBe(true);
    expect(isAllowedBaseUrl('https://ello.example.com/proxy/ello/v1')).toBe(
      true,
    );
    expect(normalizeBaseUrl('https://ello.example.com/proxy/ello/v1/')).toBe(
      'https://ello.example.com/proxy/ello',
    );
    expect(isAllowedBaseUrl('http://example.com')).toBe(false);
    expect(isAllowedBaseUrl('https://user:pass@example.com')).toBe(false);
  });
});

describe('ApiClient transport & errors', () => {
  it('fires onUnauthorized on 401 and propagates abort without NetworkError', async () => {
    const backend = new FakeBackend();
    const onUnauthorized = vi.fn();
    const client = new ApiClient(
      {
        baseUrl: 'http://127.0.0.1:8765',
        token: 'wrong-token',
        onUnauthorized,
      },
      backend.fetch,
    );
    await expect(client.health()).rejects.toBeInstanceOf(ApiError);
    expect(onUnauthorized).toHaveBeenCalledTimes(1);

    const controller = new AbortController();
    controller.abort(new DOMException('Aborted', 'AbortError'));
    let caught: unknown;
    try {
      await client.health(controller.signal);
    } catch (error) {
      caught = error;
    }
    expect(isAbort(caught)).toBe(true);
    expect(caught).not.toBeInstanceOf(NetworkError);
  });
});

describe('SseParser', () => {
  it('handles CRLF frames and warns on malformed JSON without throwing', () => {
    const warn = vi.spyOn(logger, 'warn').mockImplementation(() => {});
    const parser = new SseParser();
    const frames = parser.push(
      'event: full\r\ndata: {"run_id":"r1","items":[{"kind":"text","item_index":0,"text":"hi"}]}\r\n\r\n' +
        'event: delta\r\ndata: {bad json\r\n\r\n',
    );
    const events = frames
      .map((frame) => decodeStreamEvent(frame))
      .filter((event) => event !== null);
    expect(events).toEqual([
      {
        event: 'full',
        run_id: 'r1',
        items: [{ kind: 'text', item_index: 0, text: 'hi' }],
      },
    ]);
    expect(warn).toHaveBeenCalledTimes(1);
    warn.mockRestore();
  });
});

describe('watchChanges', () => {
  it('advances cursor before dispatching callback errors', async () => {
    const errSpy = vi.spyOn(logger, 'error').mockImplementation(() => {});
    const calls: number[] = [];
    let poll = 0;
    const watcher = watchChanges({
      client: {
        changes: (after) => {
          calls.push(after);
          poll += 1;
          if (poll === 1) {
            return Promise.resolve({ seq: 5, reset: false, changes: [] });
          }
          if (poll === 2) {
            return Promise.resolve({
              seq: 6,
              reset: false,
              changes: [{ seq: 6, entity: 'session', entity_id: 's1' }],
            });
          }
          watcher.stop();
          return Promise.resolve({ seq: 6, reset: false, changes: [] });
        },
      },
      onChanges: () => {
        throw new Error('downstream crash');
      },
      onReset: () => {},
      onState: () => {},
      wait: 0,
    });

    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(calls).toEqual([0, 5, 6]);
    expect(errSpy).toHaveBeenCalled();
    errSpy.mockRestore();
  });
});
