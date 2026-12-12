import {
  mkdirSync,
  mkdtempSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';

import { describe, expect, it } from 'vitest';

import { CdpWsProxy } from './cdp-proxy.js';
import {
  DESKTOP_IPC_CHANNELS,
  KeepAwakeController,
  QuitHoldGuard,
  executeOpenIn,
  readSafeLocalTextFile,
  registerDesktopIpcHandlers,
  validateCustomApp,
  validateOpenInPath,
  validateOpenInTarget,
} from './desktop-ipc.js';
import {
  ELLO_PREVIEW_PARTITION,
  PreviewAuthorizationRegistry,
} from './preview-protocol.js';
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

  it('authorizes only workspace .html/.htm files via preview IPC, blocks non-HTML & symlink bypass, and revokes cleanly', async () => {
    const rootDir = mkdtempSync(path.join(tmpdir(), 'ello-ipc-preview-root-'));
    const outsideDir = mkdtempSync(
      path.join(tmpdir(), 'ello-ipc-preview-out-'),
    );
    try {
      mkdirSync(path.join(rootDir, 'docs'), { recursive: true });
      const htmlPath = path.join(rootDir, 'docs', 'demo.html');
      const envPath = path.join(rootDir, '.env');
      const sneakyLink = path.join(rootDir, 'sneaky.html');
      const outsideHtml = path.join(outsideDir, 'escape.html');
      writeFileSync(htmlPath, '<!doctype html><h1>IPC Preview</h1>', 'utf8');
      writeFileSync(envPath, 'SECRET=1', 'utf8');
      writeFileSync(outsideHtml, '<h1>Escape</h1>', 'utf8');
      symlinkSync(envPath, sneakyLink);

      const mock = createMockElectronRuntime();
      const windowManager = new WindowManager(mock.runtime);
      const cdpProxy = new CdpWsProxy(windowManager);
      const keepAwake = new KeepAwakeController(mock.runtime.powerSaveBlocker);
      const quitHold = new QuitHoldGuard();
      const previewRegistry = new PreviewAuthorizationRegistry();

      const unregister = registerDesktopIpcHandlers({
        ipcMain: mock.runtime.ipcMain,
        app: mock.runtime.app,
        shell: mock.runtime.shell,
        windowManager,
        cdpProxy,
        keepAwake,
        quitHold,
        previewRegistry,
      });

      const authorize = mock.ipcHandlers.get(
        DESKTOP_IPC_CHANNELS.previewAuthorizeHtml,
      );
      const revoke = mock.ipcHandlers.get(DESKTOP_IPC_CHANNELS.previewRevoke);
      expect(authorize).toBeDefined();
      expect(revoke).toBeDefined();

      // 1. 允许工作区内相对路径 .html 并通过 ello-preview:// 返回 200 + 严格 CSP
      const authorized = authorize?.(
        {},
        { filePath: 'docs/demo.html', allowedRoot: rootDir },
      ) as {
        token: string;
        previewUrl: string;
        partition: string;
        expiresAt: number;
      };
      expect(authorized.partition).toBe(ELLO_PREVIEW_PARTITION);
      expect(authorized.previewUrl).toMatch(
        /^ello-preview:\/\/local\/[0-9a-f]+\/demo\.html$/,
      );
      const okRes = previewRegistry.handleRequest(authorized.previewUrl);
      expect(okRes.status).toBe(200);
      expect(await okRes.text()).toContain('IPC Preview');

      // 2. 拒绝非 HTML 文件（.env）、同名 .html 符号链接绕过（sneaky.html -> .env）与目录越界
      expect(() =>
        authorize?.({}, { filePath: '.env', allowedRoot: rootDir }),
      ).toThrow(/unsupported preview file extension/i);
      expect(() =>
        authorize?.({}, { filePath: 'sneaky.html', allowedRoot: rootDir }),
      ).toThrow(/unsupported preview file extension/i);
      expect(() =>
        authorize?.({}, { filePath: outsideHtml, allowedRoot: rootDir }),
      ).toThrow(/outside allowed workspace root/i);
      expect(() =>
        authorize?.(
          {},
          {
            filePath: path.relative(rootDir, outsideHtml),
            allowedRoot: rootDir,
          },
        ),
      ).toThrow(/outside allowed workspace root/i);

      // 3. 撤销后立即 403
      const revoked = revoke?.({}, authorized.token) as { revoked: boolean };
      expect(revoked).toEqual({ revoked: true });
      expect(previewRegistry.handleRequest(authorized.previewUrl).status).toBe(
        403,
      );

      unregister();
    } finally {
      rmSync(rootDir, { recursive: true, force: true });
      rmSync(outsideDir, { recursive: true, force: true });
    }
  });

  it('readSafeLocalTextFile reads plain text files and blocks sensitive, symlink-escaped, binary, and oversized files', () => {
    const baseDir = mkdtempSync(path.join(tmpdir(), 'ello-local-read-'));
    try {
      const skillFile = path.join(baseDir, 'SKILL.md');
      writeFileSync(skillFile, '# Demo Skill\nline 2\n', 'utf8');

      const envFile = path.join(baseDir, '.env');
      writeFileSync(envFile, 'SECRET=123\n', 'utf8');

      const sshDir = path.join(baseDir, '.ssh');
      mkdirSync(sshDir, { recursive: true });
      const sshKey = path.join(sshDir, 'id_rsa');
      writeFileSync(sshKey, 'PRIVATE KEY', 'utf8');

      const symlinkToEnv = path.join(baseDir, 'innocent.md');
      symlinkSync(envFile, symlinkToEnv);

      const binaryFile = path.join(baseDir, 'binary.dat');
      writeFileSync(
        binaryFile,
        Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x00, 0x01]),
      );

      const okRes = readSafeLocalTextFile(skillFile, baseDir);
      expect(okRes.content).toContain('# Demo Skill');
      expect(okRes.sizeBytes).toBeGreaterThan(0);

      const tildeRes = readSafeLocalTextFile('~/SKILL.md', baseDir);
      expect(tildeRes.content).toContain('# Demo Skill');

      expect(() => readSafeLocalTextFile(envFile, baseDir)).toThrow();
      expect(() => readSafeLocalTextFile(sshKey, baseDir)).toThrow();
      expect(() => readSafeLocalTextFile(symlinkToEnv, baseDir)).toThrow();
      expect(() => readSafeLocalTextFile(binaryFile, baseDir)).toThrow(
        /Binary files/i,
      );
      expect(() => readSafeLocalTextFile('relative/SKILL.md', baseDir)).toThrow(
        /absolute/i,
      );
      expect(() =>
        readSafeLocalTextFile(path.join(baseDir, 'missing.md'), baseDir),
      ).toThrow();
    } finally {
      rmSync(baseDir, { recursive: true, force: true });
    }
  });

  it('windowTitlebarDoubleClick respects macOS AppleActionOnDoubleClick preferences and toggles maximize/unmaximize', async () => {
    const mock = createMockElectronRuntime();
    let maximized = false;
    let minimizeCount = 0;
    let maximizeCount = 0;
    let unmaximizeCount = 0;
    let doubleClickPref = 'Maximize';

    const windowManager = new WindowManager(mock.runtime);
    const hostWindow = await windowManager.createMainWindow({
      appUrl: 'http://127.0.0.1:4198',
    });
    hostWindow.minimize = () => {
      minimizeCount += 1;
    };
    hostWindow.isMaximized = () => maximized;
    hostWindow.maximize = () => {
      maximized = true;
      maximizeCount += 1;
    };
    hostWindow.unmaximize = () => {
      maximized = false;
      unmaximizeCount += 1;
    };

    const cdpProxy = new CdpWsProxy(windowManager);
    const keepAwake = new KeepAwakeController(mock.runtime.powerSaveBlocker);
    const quitHold = new QuitHoldGuard();
    const unregister = registerDesktopIpcHandlers({
      ipcMain: mock.runtime.ipcMain,
      app: mock.runtime.app,
      shell: mock.runtime.shell,
      systemPreferences: {
        getUserDefault: () => doubleClickPref,
      },
      windowManager,
      cdpProxy,
      keepAwake,
      quitHold,
      platform: 'darwin',
    });

    const handler = mock.ipcHandlers.get(
      DESKTOP_IPC_CHANNELS.windowTitlebarDoubleClick,
    );
    expect(handler).toBeDefined();

    // Default / Maximize -> toggles maximize then unmaximize
    expect(handler?.({})).toEqual({ action: 'maximize' });
    expect(maximizeCount).toBe(1);
    expect(handler?.({})).toEqual({ action: 'unmaximize' });
    expect(unmaximizeCount).toBe(1);

    // macOS 'Minimize' preference -> minimizes window
    doubleClickPref = 'Minimize';
    expect(handler?.({})).toEqual({ action: 'minimize' });
    expect(minimizeCount).toBe(1);

    // macOS 'None' preference -> noop
    doubleClickPref = 'None';
    expect(handler?.({})).toEqual({ action: 'none' });

    unregister();
  });
});
