import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { type ReactNode } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { HtmlPreviewTab } from './HtmlPreviewTab';
import { TerminalPortPill } from './TerminalPortPill';

import { ConnectionProvider } from '@/features/connection';
import type { ListeningPortListResponse } from '@/lib/api';
import type { ElloDesktopBridge } from '@/lib/desktop';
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

describe('TerminalPortPill real backend ListeningPortListResponse.items & Electron HtmlPreviewTab IPC', () => {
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

  it('authorizes ello-preview:// URL via Electron bridge in HtmlPreviewTab and revokes token on unmount', async () => {
    const authorizeHtmlPreview = vi.fn(() =>
      Promise.resolve({
        token: 'tok_preview_abc123',
        previewUrl: 'ello-preview://local/tok_preview_abc123/report.html',
        partition: 'ello-doc-preview',
        expiresAt: Date.now() + 60_000,
      }),
    );
    const revokeHtmlPreview = vi.fn(() => Promise.resolve({ revoked: true }));

    window.elloDesktop = {
      isElectron: true,
      platform: 'darwin',
      authorizeHtmlPreview,
      revokeHtmlPreview,
    } as unknown as ElloDesktopBridge;

    const { container, unmount } = renderWithInterceptedFetch(
      <HtmlPreviewTab
        title="report.html"
        filePath="docs/report.html"
        worktreeId="wt_real_01"
        worktreePath="/Users/alice/repo"
      />,
    );

    await waitFor(() => {
      const iframe = container.querySelector('iframe');
      expect(iframe?.getAttribute('src')).toBe(
        'ello-preview://local/tok_preview_abc123/report.html',
      );
    });

    expect(authorizeHtmlPreview).toHaveBeenCalledWith({
      filePath: 'docs/report.html',
      allowedRoot: '/Users/alice/repo',
    });
    expect(
      container
        .querySelector('[data-preview-transport]')
        ?.getAttribute('data-preview-transport'),
    ).toBe('ello-preview');

    // 卸载时自动撤销 ello-preview:// 令牌
    unmount();
    expect(revokeHtmlPreview).toHaveBeenCalledWith('tok_preview_abc123');
  });

  it('falls back gracefully to Web srcDoc CSP sandbox when Electron authorization fails', async () => {
    const authorizeHtmlPreview = vi.fn(() =>
      Promise.reject(new Error('Remote worktree not found on local disk')),
    );
    const revokeHtmlPreview = vi.fn(() => Promise.resolve({ revoked: false }));

    window.elloDesktop = {
      isElectron: true,
      platform: 'darwin',
      authorizeHtmlPreview,
      revokeHtmlPreview,
    } as unknown as ElloDesktopBridge;

    const { container } = renderWithInterceptedFetch(
      <HtmlPreviewTab
        title="remote.html"
        filePath="docs/remote.html"
        worktreeId="wt_remote"
        worktreePath="/remote/server/path"
      />,
      (url) => {
        if (url.includes('/v1/worktrees/wt_remote/file')) {
          return new Response(
            JSON.stringify({
              path: 'docs/remote.html',
              content:
                '<!doctype html><html><head></head><body>Remote OK</body></html>',
              encoding: 'utf-8',
              truncated: false,
              size_bytes: 64,
            }),
            {
              status: 200,
              headers: { 'Content-Type': 'application/json; charset=utf-8' },
            },
          );
        }
        return null;
      },
    );

    await waitFor(() => {
      const iframe = container.querySelector('iframe');
      expect(iframe?.getAttribute('srcdoc')).toContain('Remote OK');
    });
    const iframe = container.querySelector('iframe');
    expect(iframe?.getAttribute('srcdoc')).toContain("connect-src 'none'");
    expect(
      container
        .querySelector('[data-preview-transport]')
        ?.getAttribute('data-preview-transport'),
    ).toBe('srcdoc');
  });
});
