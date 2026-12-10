import { describe, expect, it } from 'vitest';

import { CdpWsProxy } from './cdp-proxy.js';
import {
  DESKTOP_IPC_CHANNELS,
  KeepAwakeController,
  QuitHoldGuard,
  executeOpenIn,
  registerDesktopIpcHandlers,
  validateCustomApp,
  validateOpenInPath,
  validateOpenInTarget,
} from './desktop-ipc.js';
import { createMockElectronRuntime } from './test-helpers.js';
import { WindowManager } from './window-manager.js';

describe('desktop-ipc openIn validation (Decision A9)', () => {
  it('validates paths and blocks traversal, control chars, relative paths, and shell injection', () => {
    expect(validateOpenInPath('~/projects/ello', '/Users/alice')).toBe(
      '/Users/alice/projects/ello',
    );
    expect(validateOpenInPath('/tmp/worktree')).toBe('/tmp/worktree');
    expect(() => validateOpenInPath('')).toThrow(/must not be empty/);
    expect(() => validateOpenInPath('relative/path')).toThrow(/absolute/);
    expect(() => validateOpenInPath('/Users/alice/../../etc/passwd')).toThrow(
      /parent traversal/,
    );
    expect(() => validateOpenInPath('/tmp/bad\u0000path')).toThrow(
      /control characters/,
    );

    expect(validateCustomApp('Cursor')).toBe('Cursor');
    expect(() => validateCustomApp('Cursor; rm -rf /')).toThrow(
      /Invalid customApp/,
    );
    expect(() => validateCustomApp('$(whoami)')).toThrow(/Invalid customApp/);
    expect(() => validateOpenInTarget('bash')).toThrow(/Unsupported openIn/);
  });

  it('executes finder, vscode, terminal, and custom targets via execFile argv (never shell)', async () => {
    const calls: { file: string; args: readonly string[] }[] = [];
    const execRunner = (file: string, args: readonly string[]) => {
      calls.push({ file, args });
      return Promise.resolve();
    };
    const shown: string[] = [];

    await executeOpenIn({
      target: 'finder',
      path: '~/repo',
      homeDirectory: '/Users/alice',
      shell: {
        showItemInFolder: (p) => {
          shown.push(p);
        },
      },
      execRunner,
    });
    expect(shown).toEqual(['/Users/alice/repo']);

    await executeOpenIn({
      target: 'vscode',
      path: '/Users/alice/repo',
      platform: 'darwin',
      execRunner,
    });
    await executeOpenIn({
      target: 'terminal',
      path: '/Users/alice/repo',
      platform: 'darwin',
      execRunner,
    });
    await executeOpenIn({
      target: 'custom',
      path: '/Users/alice/repo',
      customApp: 'Cursor',
      platform: 'darwin',
      execRunner,
    });

    expect(calls).toEqual([
      {
        file: 'open',
        args: ['-a', 'Visual Studio Code', '/Users/alice/repo'],
      },
      { file: 'open', args: ['-a', 'Terminal', '/Users/alice/repo'] },
      { file: 'open', args: ['-a', 'Cursor', '/Users/alice/repo'] },
    ]);

    await expect(
      executeOpenIn({
        target: 'vscode',
        path: '/Users/alice/repo',
        customApp: 'NotAllowed',
        execRunner,
      }),
    ).rejects.toThrow(/only allowed when target is "custom"/);
  });
});

describe('KeepAwakeController & QuitHoldGuard', () => {
  it('toggles powerSaveBlocker idempotently and cleans up on dispose', () => {
    const mock = createMockElectronRuntime();
    const keepAwake = new KeepAwakeController(mock.runtime.powerSaveBlocker);

    expect(keepAwake.enabled).toBe(false);
    expect(keepAwake.setEnabled(true)).toBe(true);
    expect(keepAwake.setEnabled(true)).toBe(true);
    expect(mock.powerBlockerState.activeIds.size).toBe(1);

    expect(keepAwake.setEnabled(false)).toBe(false);
    expect(mock.powerBlockerState.activeIds.size).toBe(0);
  });

  it('blocks first before-quit when Quit: Hold is enabled and allows second attempt within hold window', () => {
    let clock = 1000;
    const prompts: number[] = [];
    const guard = new QuitHoldGuard({
      holdWindowMs: 1200,
      now: () => clock,
      onPrompt: (ms) => prompts.push(ms),
    });

    // Disabled -> allows immediately
    let prevented = false;
    expect(
      guard.handleBeforeQuit({
        preventDefault: () => {
          prevented = true;
        },
      }),
    ).toBe(true);
    expect(prevented).toBe(false);

    // Enabled -> first attempt blocked and prompts renderer
    guard.setEnabled(true);
    prevented = false;
    expect(
      guard.handleBeforeQuit({
        preventDefault: () => {
          prevented = true;
        },
      }),
    ).toBe(false);
    expect(prevented).toBe(true);
    expect(prompts).toEqual([1200]);

    // Second attempt within 1200ms -> allowed
    clock += 600;
    prevented = false;
    expect(
      guard.handleBeforeQuit({
        preventDefault: () => {
          prevented = true;
        },
      }),
    ).toBe(true);
    expect(prevented).toBe(false);
  });

  it('wires all desktop IPC handlers and unregisters cleanly', async () => {
    const mock = createMockElectronRuntime();
    const windowManager = new WindowManager(mock.runtime);
    const cdpProxy = new CdpWsProxy(windowManager);
    await cdpProxy.start();
    const keepAwake = new KeepAwakeController(mock.runtime.powerSaveBlocker);
    const quitHold = new QuitHoldGuard();

    const unregister = registerDesktopIpcHandlers({
      ipcMain: mock.runtime.ipcMain,
      app: mock.runtime.app,
      shell: mock.runtime.shell,
      windowManager,
      cdpProxy,
      keepAwake,
      quitHold,
      homeDirectory: '/Users/alice',
      execRunner: () => Promise.resolve(),
    });

    const createTab = mock.ipcHandlers.get(
      DESKTOP_IPC_CHANNELS.browserCreateTab,
    );
    const getCdp = mock.ipcHandlers.get(
      DESKTOP_IPC_CHANNELS.browserGetCdpEndpoint,
    );
    const setKeepAwake = mock.ipcHandlers.get(
      DESKTOP_IPC_CHANNELS.setKeepAwake,
    );
    expect(createTab).toBeDefined();
    expect(getCdp).toBeDefined();

    // 安全红线：明文 Token 读取通道已永久下线，不得注册任何处理器
    expect(mock.ipcHandlers.has('ello:desktop:token:local')).toBe(false);
    expect(mock.ipcHandlers.has('ello:desktop:token:remote-load')).toBe(false);
    expect(mock.ipcHandlers.has(DESKTOP_IPC_CHANNELS.proxyHasToken)).toBe(true);
    expect(mock.ipcHandlers.has(DESKTOP_IPC_CHANNELS.proxyHttp)).toBe(true);
    expect(mock.ipcHandlers.has(DESKTOP_IPC_CHANNELS.proxySseStart)).toBe(true);

    await createTab?.(
      {},
      { browserTabId: 'btab_ipc01', url: 'http://localhost:3000' },
    );
    const endpoint = (await getCdp?.({}, 'btab_ipc01')) as {
      browser_tab_id: string;
      cdp_ws_url: string;
    };
    expect(endpoint.browser_tab_id).toBe('btab_ipc01');
    expect(endpoint.cdp_ws_url).toMatch(
      /^ws:\/\/127\.0\.0\.1:\d+\/cdp\/btab_ipc01\?token=[0-9a-f]{64}$/,
    );

    const awakeRes = setKeepAwake?.({}, true);
    expect(awakeRes).toEqual({ enabled: true });

    unregister();
    expect(mock.ipcHandlers.size).toBe(0);
    await cdpProxy.close();
  });
});
