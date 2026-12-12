import { fireEvent, render, screen } from '@testing-library/react';
import { type ReactNode } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { TerminalPortPill } from './TerminalPortPill';

import { ConnectionProvider } from '@/features/connection';
import type { ListeningPortListResponse } from '@/lib/api';
import { getPrefsActions } from '@/store/prefs';
import { createTestShell, TEST_BASE_URL } from '@/testing/RenderWithProviders';

function extractRequestUrl(input: RequestInfo | URL): string {
  if (typeof input === 'string') return input;
  if (input instanceof URL) return input.toString();
  return input.url;
}

function renderWithInterceptedFetch(
  ui: ReactNode,
  interceptor?: (
    url: string,
    init?: RequestInit,
  ) => Response | Promise<Response> | null,
) {
  getPrefsActions().saveConnection({
    source: 'local',
    baseUrl: TEST_BASE_URL,
  });
  const shell = createTestShell();
  const baseFetch = shell.backend.fetch;
  const wrappedFetch: typeof fetch = async (input, init) => {
    const url = extractRequestUrl(input);
    const intercepted = interceptor ? await interceptor(url, init) : null;
    if (intercepted) return intercepted;
    return await baseFetch(input, init);
  };

  return render(
    <ConnectionProvider
      credentials={shell.credentials}
      shellOptions={{ ...shell.shellOptions, fetch: wrappedFetch }}
    >
      {ui}
    </ConnectionProvider>,
  );
}

describe('TerminalPortPill real backend ListeningPortListResponse.items', () => {
  afterEach(() => {
    delete window.elloDesktop;
    vi.restoreAllMocks();
  });

  it('parses real backend { worktree_id, items, next_cursor, has_more } payload and opens preview URL', async () => {
    const realPayload: ListeningPortListResponse = {
      worktree_id: 'wt_real_01',
      items: [
        {
          worktree_id: 'wt_real_01',
          host: '127.0.0.1',
          port: 8000,
          pid: 42100,
          process_name: 'python3',
          terminal_id: 'term_01',
          url: 'http://127.0.0.1:8000',
        },
        {
          worktree_id: 'wt_real_01',
          host: 'localhost',
          port: 5173,
          pid: 42101,
          process_name: 'vite',
          terminal_id: 'term_02',
          url: 'http://localhost:5173',
        },
      ],
      next_cursor: null,
      has_more: false,
    };

    const requestedUrls: string[] = [];
    const onOpenPreview = vi.fn();

    renderWithInterceptedFetch(
      <TerminalPortPill
        worktreeId="wt_real_01"
        onOpenPreview={onOpenPreview}
        pollIntervalMs={60_000}
      />,
      (url) => {
        if (url.includes('/v1/worktrees/wt_real_01/ports')) {
          requestedUrls.push(url);
          return new Response(JSON.stringify(realPayload), {
            status: 200,
            headers: { 'Content-Type': 'application/json; charset=utf-8' },
          });
        }
        return null;
      },
    );

    const pill8000 = await screen.findByTestId('terminal-port-pill-8000');
    const pill5173 = await screen.findByTestId('terminal-port-pill-5173');
    expect(pill8000).toBeInTheDocument();
    expect(pill5173).toBeInTheDocument();
    expect(requestedUrls.length).toBeGreaterThan(0);

    fireEvent.click(pill8000);
    expect(onOpenPreview).toHaveBeenCalledWith('http://127.0.0.1:8000');
    fireEvent.click(pill5173);
    expect(onOpenPreview).toHaveBeenCalledWith('http://localhost:5173');
  });
});
