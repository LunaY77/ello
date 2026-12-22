import { act, screen, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { HostSwitcher } from './HostSwitcher';

import { HOST_HEALTHZ_TIMEOUT_MS } from '@/lib/api/domains/system';
import { getOverlaysActions, getOverlaysState } from '@/store/overlays';
import { getPrefsActions, type SavedHostProfile } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

const PROFILES: readonly SavedHostProfile[] = [
  {
    id: 'host_local',
    name: '本机 Mac',
    source: 'local',
    baseUrl: 'http://127.0.0.1:18421',
  },
  {
    id: 'host_win_ok',
    name: 'Windows 主脑',
    source: 'paired',
    baseUrl: 'http://100.64.0.8:18421',
  },
  {
    id: 'host_nas_timeout',
    name: 'NAS 离线节点',
    source: 'paired',
    baseUrl: 'http://100.64.0.99:18421',
  },
];

describe('HostSwitcher /healthz concurrent probe & occlusion', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    while (getOverlaysState().nativeBrowserOccludedCount > 0) {
      getOverlaysActions().popNativeBrowserOcclusion();
    }
  });

  it('probes non-active hosts via GET /healthz with 1.5s timeout instead of showing hardcoded green dots', async () => {
    vi.useFakeTimers();
    try {
      let resolveWinHealth!: (res: Response) => void;
      const probeFetch: typeof fetch = (input, init) => {
        const url =
          typeof input === 'string'
            ? input
            : input instanceof URL
              ? input.href
              : input.url;
        if (url === 'http://100.64.0.8:18421/healthz') {
          return new Promise<Response>((resolve) => {
            resolveWinHealth = resolve;
          });
        }
        return new Promise<Response>((_resolve, reject) => {
          init?.signal?.addEventListener('abort', () => {
            reject(new DOMException('Aborted', 'AbortError'));
          });
        });
      };

      const backend = new FakeBackend();
      const view = renderWithProviders(
        <HostSwitcher
          defaultOpen
          profilesOverride={PROFILES}
          activeProfileIdOverride="host_local"
          probeFetchOverride={probeFetch}
        />,
        { shell: createTestShell(backend) },
      );

      // Popover open increments native browser occlusion counter
      expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

      // Before probe resolves: non-active hosts show neutral probing state (NOT fake green live)
      const winItem = screen.getByTestId('host-switcher-item-host_win_ok');
      const nasItem = screen.getByTestId('host-switcher-item-host_nas_timeout');
      expect(within(winItem).getByText('探测中')).toBeInTheDocument();
      expect(within(nasItem).getByText('探测中')).toBeInTheDocument();

      // Windows host responds 200 OK -> transitions to 在线
      await act(async () => {
        resolveWinHealth(new Response('{"status":"ok"}', { status: 200 }));
        await Promise.resolve();
      });
      expect(within(winItem).getByText('在线')).toBeInTheDocument();
      expect(within(nasItem).getByText('探测中')).toBeInTheDocument();

      // NAS host exceeds 1.5s timeout -> aborts and transitions to 离线
      await act(async () => {
        await vi.advanceTimersByTimeAsync(HOST_HEALTHZ_TIMEOUT_MS + 50);
      });
      expect(within(nasItem).getByText('离线')).toBeInTheDocument();

      view.unmount();
      expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    } finally {
      vi.useRealTimers();
    }
  });
});
