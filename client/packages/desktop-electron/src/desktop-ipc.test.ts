import {
  mkdirSync,
  mkdtempSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';

import { pathToFileURL } from 'node:url';

import { describe, expect, it } from 'vitest';

import { CdpWsProxy } from './cdp-proxy.js';
import {
  DESKTOP_IPC_CHANNELS,
  KeepAwakeController,
  QuitHoldGuard,
  assertTrustedMainRendererSender,
  executeOpenIn,
  formatUnreadBadgeText,
  formatUnreadWindowTitle,
  readSafeLocalTextFile,
  registerDesktopIpcHandlers,
  validateCustomApp,
  validateOpenInPath,
  validateOpenInTarget,
} from './desktop-ipc.js';
import { createMockElectronRuntime } from './test-helpers.js';
import {
  createElloTrayNativeImage,
  renderElloTrayIconPng,
} from './tray-icon.js';
import { WindowManager } from './window-manager.js';

/**
 * 尝试创建文件符号链接：在未开启开发者模式/非管理员的 Windows 环境下若返回 EPERM/EACCES，
 * 返回 false 以便跳过仅限符号链接的子断言；POSIX 平台遇任何错误仍直接抛出。
 */
function tryCreateFileSymlink(target: string, linkPath: string): boolean {
  try {
    symlinkSync(target, linkPath);
    return true;
  } catch (err) {
    const code = (err as NodeJS.ErrnoException).code;
    if (
      process.platform === 'win32' &&
      (code === 'EPERM' || code === 'EACCES')
    ) {
      return false;
    }
    throw err;
  }
}

/** 为测试中已创建的主窗口挂载模拟 `mainFrame` 并返回合法主框架 IPC 事件对象。 */
function createTrustedMainEvent(windowManager: WindowManager): {
  sender: unknown;
  senderFrame: unknown;
  mainFrame: { frameId: number };
} {
  const mainWindow = windowManager.getMainWindow();
  if (!mainWindow) {
    throw new Error('Expected mainWindow to be created before IPC invocation');
  }
  const webContents = mainWindow.webContents as unknown as {
    mainFrame?: { frameId: number };
  };
  const mainFrame = webContents.mainFrame ?? { frameId: 1 };
  webContents.mainFrame = mainFrame;
  return {
    sender: mainWindow.webContents,
    senderFrame: mainFrame,
    mainFrame,
  };
}

describe('desktop-ipc openIn validation (Decision A9)', () => {
  it('validates paths and blocks traversal, control chars, relative paths, and shell injection', () => {
    expect(validateOpenInPath('~/projects/ello', '/Users/alice')).toBe(
      '/Users/alice/projects/ello',
    );
    expect(validateOpenInPath('~/projects/ello', 'C:\\Users\\alice')).toBe(
      'C:\\Users\\alice\\projects\\ello',
    );
    expect(() =>
      validateOpenInPath('~/../../etc/passwd', '/Users/alice'),
    ).toThrow(/parent traversal/);
    expect(() =>
      validateOpenInPath('~/../../Windows/System32', 'C:\\Users\\alice'),
    ).toThrow(/parent traversal/);
    expect(() =>
      validateOpenInPath('~\\..\\..\\Windows\\win.ini', 'C:\\Users\\alice'),
    ).toThrow(/parent traversal/);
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
    await windowManager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });
    const mainEvent = createTrustedMainEvent(windowManager);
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
    const closeTab = mock.ipcHandlers.get(DESKTOP_IPC_CHANNELS.browserCloseTab);
    const setKeepAwake = mock.ipcHandlers.get(
      DESKTOP_IPC_CHANNELS.setKeepAwake,
    );
    expect(createTab).toBeDefined();
    expect(closeTab).toBeDefined();

    // 安全红线与死 IPC 清理：明文 Token 读取与 4 个零调用死通道均不得注册任何处理器
    expect(mock.ipcHandlers.has('ello:desktop:token:local')).toBe(false);
    expect(mock.ipcHandlers.has('ello:desktop:token:remote-load')).toBe(false);
    expect(mock.ipcHandlers.has('ello:desktop:confirm-quit')).toBe(false);
    expect(mock.ipcHandlers.has('ello:desktop:get-state')).toBe(false);
    expect(mock.ipcHandlers.has('ello:desktop:browser:get-cdp-endpoint')).toBe(
      false,
    );
    expect(mock.ipcHandlers.has('ello:desktop:browser:switch-profile')).toBe(
      false,
    );
    expect(mock.ipcHandlers.has(DESKTOP_IPC_CHANNELS.proxyHasToken)).toBe(true);
    expect(mock.ipcHandlers.has(DESKTOP_IPC_CHANNELS.proxyHttp)).toBe(true);
    expect(mock.ipcHandlers.has(DESKTOP_IPC_CHANNELS.proxySseStart)).toBe(true);

    await createTab?.(mainEvent, {
      browserTabId: 'btab_ipc01',
      url: 'http://localhost:3000',
    });
    expect(cdpProxy.getCdpUrl('btab_ipc01')).toMatch(
      /^ws:\/\/127\.0\.0\.1:\d+\/cdp\/btab_ipc01\?token=[0-9a-f]{64}$/,
    );
    expect(closeTab?.(mainEvent, 'btab_ipc01')).toEqual({ closed: true });

    const awakeRes = setKeepAwake?.(mainEvent, true);
    expect(awakeRes).toEqual({ enabled: true });

    unregister();
    expect(mock.ipcHandlers.size).toBe(0);
    await cdpProxy.close();
  });

  it('rejects all privileged IPC handlers when sender is not mainWindow.webContents or senderFrame is not mainFrame', async () => {
    const mock = createMockElectronRuntime();
    const windowManager = new WindowManager(mock.runtime);
    const cdpProxy = new CdpWsProxy(windowManager);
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

    const setKeepAwake = mock.ipcHandlers.get(
      DESKTOP_IPC_CHANNELS.setKeepAwake,
    );
    const readText = mock.ipcHandlers.get(
      DESKTOP_IPC_CHANNELS.readLocalTextFile,
    );
    const openIn = mock.ipcHandlers.get(DESKTOP_IPC_CHANNELS.openIn);
    expect(setKeepAwake).toBeDefined();
    expect(readText).toBeDefined();
    expect(openIn).toBeDefined();

    // 1. 主窗口尚未创建时一律拒绝
    expect(() => setKeepAwake?.({}, true)).toThrow(/Blocked IPC invocation/i);

    await windowManager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });
    const mainEvent = createTrustedMainEvent(windowManager);
    await windowManager.createTab({
      browserTabId: 'btab_untrusted_sender',
      url: 'http://localhost:5173',
    });
    const tabWc = mock.createdViews[0]?.webContents as unknown as {
      mainFrame?: { frameId: number };
    };
    const tabMainFrame = { frameId: 99 };
    tabWc.mainFrame = tabMainFrame;

    const untrustedEvents: unknown[] = [
      undefined,
      null,
      {},
      { sender: tabWc, senderFrame: tabMainFrame },
      { sender: mainEvent.sender, senderFrame: null },
      { sender: mainEvent.sender, senderFrame: undefined },
      { sender: mainEvent.sender, senderFrame: { frameId: 2 } },
    ];

    // 2. 全部已注册通道对伪造 sender / 子 frame 统一同步拦截
    for (const [channel, handler] of mock.ipcHandlers.entries()) {
      for (const badEvent of untrustedEvents) {
        expect(() => handler(badEvent), `channel ${channel}`).toThrow(
          /Blocked IPC invocation/i,
        );
      }
    }

    // 3. 合法主窗口主框架调用正常放行
    expect(() => {
      assertTrustedMainRendererSender(mainEvent, windowManager);
    }).not.toThrow();
    expect(setKeepAwake?.(mainEvent, true)).toEqual({ enabled: true });

    // 4. 主窗口销毁后再次拒绝
    windowManager.getMainWindow()?.close();
    expect(() => setKeepAwake?.(mainEvent, false)).toThrow(
      /Blocked IPC invocation/i,
    );

    unregister();
    windowManager.disposeAllTabs();
  });

  it('opens workspace-scoped file:// HTML directly via WebContentsView IPC and blocks symlink escape & sensitive roots', async () => {
    const rootDir = mkdtempSync(path.join(tmpdir(), 'ello-ipc-file-root-'));
    const outsideDir = mkdtempSync(path.join(tmpdir(), 'ello-ipc-file-out-'));
    try {
      mkdirSync(path.join(rootDir, 'docs'), { recursive: true });
      const htmlPath = path.join(rootDir, 'docs', 'demo.html');
      const envPath = path.join(rootDir, '.env');
      const sneakyLink = path.join(rootDir, 'sneaky.html');
      const outsideHtml = path.join(outsideDir, 'escape.html');
      const junctionEscapeDir = path.join(rootDir, 'linked-outside');
      writeFileSync(
        htmlPath,
        '<!doctype html><h1>Direct Local HTML</h1>',
        'utf8',
      );
      writeFileSync(envPath, 'SECRET=1', 'utf8');
      writeFileSync(outsideHtml, '<h1>Escape</h1>', 'utf8');
      const hasSymlink = tryCreateFileSymlink(envPath, sneakyLink);
      // Windows 下通过目录 junction 验证无管理员权限时的真实符号链接逃逸拦截
      symlinkSync(
        outsideDir,
        junctionEscapeDir,
        process.platform === 'win32' ? 'junction' : undefined,
      );

      const mock = createMockElectronRuntime();
      const windowManager = new WindowManager(mock.runtime);
      await windowManager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });
      const mainEvent = createTrustedMainEvent(windowManager);
      const cdpProxy = new CdpWsProxy(windowManager);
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
      });

      const createTab = mock.ipcHandlers.get(
        DESKTOP_IPC_CHANNELS.browserCreateTab,
      );
      const navigateTab = mock.ipcHandlers.get(
        DESKTOP_IPC_CHANNELS.browserNavigate,
      );
      expect(createTab).toBeDefined();
      expect(navigateTab).toBeDefined();

      // 1. 允许工作区内合法 file:// HTML 在受控 WebContentsView 中直开
      const htmlUrl = pathToFileURL(htmlPath).toString();
      const snap = (await createTab?.(mainEvent, {
        browserTabId: 'btab_local1',
        url: htmlUrl,
        allowedLocalRoot: rootDir,
      })) as { browser_tab_id: string; url: string };
      expect(snap.browser_tab_id).toBe('btab_local1');
      expect(snap.url).toBe(htmlUrl);

      // 2. 拒绝敏感文件、符号链接绕过（sneaky.html -> .env）与目录越界
      await expect(
        navigateTab?.(
          mainEvent,
          'btab_local1',
          pathToFileURL(envPath).toString(),
        ),
      ).rejects.toThrow(/outside authorized workspace root/i);
      if (hasSymlink) {
        await expect(
          navigateTab?.(
            mainEvent,
            'btab_local1',
            pathToFileURL(sneakyLink).toString(),
          ),
        ).rejects.toThrow(/outside authorized workspace root/i);
      }
      await expect(
        navigateTab?.(
          mainEvent,
          'btab_local1',
          pathToFileURL(outsideHtml).toString(),
        ),
      ).rejects.toThrow(/outside authorized workspace root/i);
      await expect(
        navigateTab?.(
          mainEvent,
          'btab_local1',
          pathToFileURL(path.join(junctionEscapeDir, 'escape.html')).toString(),
        ),
      ).rejects.toThrow(/outside authorized workspace root/i);

      unregister();
      windowManager.disposeAllTabs();
      await cdpProxy.close();
    } finally {
      rmSync(rootDir, { recursive: true, force: true });
      rmSync(outsideDir, { recursive: true, force: true });
    }
  });

  it('readSafeLocalTextFile asynchronously reads plain text files and blocks sensitive, symlink-escaped, binary, and oversized files', async () => {
    const baseDir = mkdtempSync(path.join(tmpdir(), 'ello-local-read-'));
    try {
      const skillFile = path.join(baseDir, 'SKILL.md');
      writeFileSync(skillFile, '# Demo Skill\nline 2\n', 'utf8');

      const oversizedFile = path.join(baseDir, 'oversized.txt');
      writeFileSync(oversizedFile, 'x'.repeat(2 * 1024 * 1024 + 1), 'utf8');

      const envFile = path.join(baseDir, '.env');
      writeFileSync(envFile, 'SECRET=123\n', 'utf8');

      const sshDir = path.join(baseDir, '.ssh');
      mkdirSync(sshDir, { recursive: true });
      const sshKey = path.join(sshDir, 'id_rsa');
      writeFileSync(sshKey, 'PRIVATE KEY', 'utf8');

      const symlinkToEnv = path.join(baseDir, 'innocent.md');
      const hasSymlink = tryCreateFileSymlink(envFile, symlinkToEnv);
      const junctionToSsh = path.join(baseDir, 'innocent-dir');
      symlinkSync(
        sshDir,
        junctionToSsh,
        process.platform === 'win32' ? 'junction' : undefined,
      );

      const binaryFile = path.join(baseDir, 'binary.dat');
      writeFileSync(
        binaryFile,
        Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x00, 0x01]),
      );

      const elloRunDir = path.join(baseDir, '.ello', 'run');
      mkdirSync(elloRunDir, { recursive: true });
      const runServerJson = path.join(elloRunDir, 'server.json');
      const connectorKey = path.join(baseDir, '.ello', 'connector.key');
      const elloDb = path.join(baseDir, '.ello', 'ello.db');
      const envrcFile = path.join(baseDir, '.envrc');
      writeFileSync(runServerJson, '{"pid":1}', 'utf8');
      writeFileSync(connectorKey, 'secret-connector', 'utf8');
      writeFileSync(elloDb, 'sqlite', 'utf8');
      writeFileSync(envrcFile, 'export SECRET=1', 'utf8');

      const okRes = await readSafeLocalTextFile(skillFile, baseDir);
      expect(okRes.content).toContain('# Demo Skill');
      expect(okRes.sizeBytes).toBeGreaterThan(0);

      const tildeRes = await readSafeLocalTextFile('~/SKILL.md', baseDir);
      expect(tildeRes.content).toContain('# Demo Skill');

      await expect(readSafeLocalTextFile(envFile, baseDir)).rejects.toThrow();
      await expect(readSafeLocalTextFile(envrcFile, baseDir)).rejects.toThrow();
      await expect(
        readSafeLocalTextFile(runServerJson, baseDir),
      ).rejects.toThrow();
      await expect(
        readSafeLocalTextFile(connectorKey, baseDir),
      ).rejects.toThrow();
      await expect(readSafeLocalTextFile(elloDb, baseDir)).rejects.toThrow();
      await expect(readSafeLocalTextFile(sshKey, baseDir)).rejects.toThrow();
      await expect(
        readSafeLocalTextFile('C:\\Users\\alice\\note.txt:ads', baseDir),
      ).rejects.toThrow();
      await expect(
        readSafeLocalTextFile(path.join(junctionToSsh, 'id_rsa'), baseDir),
      ).rejects.toThrow();
      await expect(
        readSafeLocalTextFile('~/../../Windows/win.ini', baseDir),
      ).rejects.toThrow(/parent traversal/);
      if (hasSymlink) {
        await expect(
          readSafeLocalTextFile(symlinkToEnv, baseDir),
        ).rejects.toThrow();
      }
      await expect(readSafeLocalTextFile(binaryFile, baseDir)).rejects.toThrow(
        /Binary files/i,
      );
      await expect(
        readSafeLocalTextFile(oversizedFile, baseDir),
      ).rejects.toThrow(/2 MiB/i);
      await expect(
        readSafeLocalTextFile('relative/SKILL.md', baseDir),
      ).rejects.toThrow(/absolute/i);
      await expect(
        readSafeLocalTextFile(path.join(baseDir, 'missing.md'), baseDir),
      ).rejects.toThrow();

      // Custom --data-dir / elloHome run/ subtree must be blocked even when ELLO_DATA_DIR/ELLO_HOME env vars are unset.
      const customElloHome = path.join(baseDir, 'custom-data-dir');
      const customRunServerJson = path.join(
        customElloHome,
        'run',
        'server.json',
      );
      mkdirSync(path.dirname(customRunServerJson), { recursive: true });
      writeFileSync(customRunServerJson, '{"pid":9999}\n', 'utf8');
      const prevDataDir = process.env.ELLO_DATA_DIR;
      const prevHome = process.env.ELLO_HOME;
      delete process.env.ELLO_DATA_DIR;
      delete process.env.ELLO_HOME;
      try {
        await expect(
          readSafeLocalTextFile(customRunServerJson, baseDir, customElloHome),
        ).rejects.toThrow(/sensitive/i);
      } finally {
        if (prevDataDir !== undefined) process.env.ELLO_DATA_DIR = prevDataDir;
        if (prevHome !== undefined) process.env.ELLO_HOME = prevHome;
      }

      // 通过 IPC 通道异步读取合法文本文件
      const mock = createMockElectronRuntime();
      const windowManager = new WindowManager(mock.runtime);
      await windowManager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });
      const mainEvent = createTrustedMainEvent(windowManager);
      const cdpProxy = new CdpWsProxy(windowManager);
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
        homeDirectory: baseDir,
      });
      const readIpc = mock.ipcHandlers.get(
        DESKTOP_IPC_CHANNELS.readLocalTextFile,
      );
      const ipcRes = (await readIpc?.(mainEvent, {
        filePath: '~/SKILL.md',
      })) as { content: string; sizeBytes: number };
      expect(ipcRes.content).toContain('# Demo Skill');
      unregister();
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
    const mainEvent = createTrustedMainEvent(windowManager);

    // Default / Maximize -> toggles maximize then unmaximize
    expect(handler?.(mainEvent)).toEqual({ action: 'maximize' });
    expect(maximizeCount).toBe(1);
    expect(handler?.(mainEvent)).toEqual({ action: 'unmaximize' });
    expect(unmaximizeCount).toBe(1);

    // macOS 'Minimize' preference -> minimizes window
    doubleClickPref = 'Minimize';
    expect(handler?.(mainEvent)).toEqual({ action: 'minimize' });
    expect(minimizeCount).toBe(1);

    // macOS 'None' preference -> noop
    doubleClickPref = 'None';
    expect(handler?.(mainEvent)).toEqual({ action: 'none' });

    unregister();
  });

  it('syncs nativeTheme, anti-flash window backgroundColor, unread Dock/taskbar badges, windowFocus, and non-empty vector tray icon', async () => {
    const mock = createMockElectronRuntime({ systemDark: false });
    const windowManager = new WindowManager(mock.runtime, {
      platform: 'darwin',
    });
    await windowManager.createMainWindow({
      appUrl: 'http://127.0.0.1:4198',
    });
    const mainEvent = createTrustedMainEvent(windowManager);
    // systemDark=false + initial themeSource='system' -> light #ffffff background
    expect(mock.mainWindowBackgroundColor).toBe('#ffffff');

    const cdpProxy = new CdpWsProxy(windowManager);
    const keepAwake = new KeepAwakeController(mock.runtime.powerSaveBlocker);
    const quitHold = new QuitHoldGuard();
    const trayTooltips: string[] = [];

    const unregister = registerDesktopIpcHandlers({
      ipcMain: mock.runtime.ipcMain,
      app: mock.runtime.app,
      shell: mock.runtime.shell,
      nativeTheme: mock.runtime.nativeTheme,
      windowManager,
      cdpProxy,
      keepAwake,
      quitHold,
      platform: 'darwin',
      onUnreadBadgeChanged: (badge) => {
        trayTooltips.push(badge.windowTitle);
      },
    });

    // 1. 切换主题同步 nativeTheme.themeSource 与 BrowserWindow 背景色
    const setTheme = mock.ipcHandlers.get(DESKTOP_IPC_CHANNELS.setThemeSource);
    expect(setTheme?.(mainEvent, 'dark')).toEqual({
      themeSource: 'dark',
      shouldUseDarkColors: true,
      backgroundColor: '#0a0a0b',
    });
    expect(mock.nativeThemeState.themeSource).toBe('dark');
    expect(mock.mainWindowBackgroundColor).toBe('#0a0a0b');

    expect(setTheme?.(mainEvent, 'light')).toEqual({
      themeSource: 'light',
      shouldUseDarkColors: false,
      backgroundColor: '#ffffff',
    });
    expect(mock.mainWindowBackgroundColor).toBe('#ffffff');
    expect(() => setTheme?.(mainEvent, 'neon')).toThrow(
      /Unsupported desktop themeSource/,
    );

    // 2. 未读角标与 Needs you 提醒同步（Dock badge + setBadgeCount + 窗口标题 + 托盘提示）
    expect(formatUnreadBadgeText(0, false)).toBe('');
    expect(formatUnreadBadgeText(0, true)).toBe('•');
    expect(formatUnreadBadgeText(8, false)).toBe('8');
    expect(formatUnreadBadgeText(128, true)).toBe('99+');
    expect(formatUnreadWindowTitle(8, false)).toBe('(8) Ello');

    const setBadge = mock.ipcHandlers.get(DESKTOP_IPC_CHANNELS.setUnreadBadge);
    expect(setBadge?.(mainEvent, { count: 7, hasNeedsYou: false })).toEqual({
      ok: true,
      count: 7,
      hasNeedsYou: false,
      badgeText: '7',
      windowTitle: '(7) Ello',
    });
    expect(mock.badgeCount).toBe(7);
    expect(mock.dockBadgeText).toBe('7');
    expect(mock.mainWindowTitle).toBe('(7) Ello');

    expect(setBadge?.(mainEvent, { count: 0, hasNeedsYou: true })).toEqual({
      ok: true,
      count: 0,
      hasNeedsYou: true,
      badgeText: '•',
      windowTitle: '(•) Ello',
    });
    expect(mock.badgeCount).toBe(0);
    expect(mock.dockBadgeText).toBe('•');
    expect(mock.mainWindowTitle).toBe('(•) Ello');

    expect(setBadge?.(mainEvent, { count: 0, hasNeedsYou: false })).toEqual({
      ok: true,
      count: 0,
      hasNeedsYou: false,
      badgeText: '',
      windowTitle: 'Ello',
    });
    expect(mock.dockBadgeText).toBe('');
    expect(mock.mainWindowTitle).toBe('Ello');
    expect(trayTooltips).toEqual(['(7) Ello', '(•) Ello', 'Ello']);

    // 3. windowFocus 唤起并聚焦主窗口
    const focusHandler = mock.ipcHandlers.get(DESKTOP_IPC_CHANNELS.windowFocus);
    expect(focusHandler?.(mainEvent)).toEqual({ ok: true, focused: true });
    expect(mock.appFocusCalls).toBeGreaterThan(0);
    expect(mock.dockShowCalls).toBeGreaterThan(0);
    expect(mock.mainWindowFocusCount).toBeGreaterThan(0);

    // 4. 单色矢量模板托盘图标 PNG（1x 18x18 与 2x 36x36）严格非空且符合 PNG IHDR 规范
    const png1x = renderElloTrayIconPng({ scaleFactor: 1 });
    const png2x = renderElloTrayIconPng({ scaleFactor: 2 });
    expect(png1x.buffer.subarray(0, 8)).toEqual(
      Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    );
    expect(png1x.buffer.readUInt32BE(16)).toBe(18);
    expect(png1x.buffer.readUInt32BE(20)).toBe(18);
    expect(png2x.buffer.readUInt32BE(16)).toBe(36);
    expect(png2x.buffer.readUInt32BE(20)).toBe(36);
    expect(png1x.buffer.byteLength).toBeGreaterThan(80);
    expect(png2x.buffer.byteLength).toBeGreaterThan(png1x.buffer.byteLength);

    let templateMarked = false;
    const representations: number[] = [];
    createElloTrayNativeImage(
      {
        createEmpty: () => {
          throw new Error(
            'Should not call createEmpty when createFromBuffer exists',
          );
        },
        createFromBuffer: () => ({
          addRepresentation: ({ scaleFactor }) => {
            representations.push(scaleFactor);
          },
          setTemplateImage: (flag) => {
            templateMarked = flag;
          },
        }),
      },
      'darwin',
    );
    expect(representations).toEqual([2]);
    expect(templateMarked).toBe(true);

    unregister();
  });

  it('syncs renderer zoomFactor over IPC and immediately rescales visible WebContentsView DIP bounds', async () => {
    const mock = createMockElectronRuntime();
    const windowManager = new WindowManager(mock.runtime, {
      platform: 'darwin',
    });
    await windowManager.createMainWindow({
      appUrl: 'http://127.0.0.1:4198',
    });

    const cdpProxy = new CdpWsProxy(windowManager);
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
      platform: 'darwin',
    });

    const setZoomHandler = mock.ipcHandlers.get(
      DESKTOP_IPC_CHANNELS.setZoomFactor,
    );
    const createTabHandler = mock.ipcHandlers.get(
      DESKTOP_IPC_CHANNELS.browserCreateTab,
    );
    expect(setZoomHandler).toBeDefined();
    expect(createTabHandler).toBeDefined();
    const mainEvent = createTrustedMainEvent(windowManager);

    // 先以默认 14px (zoom=1) 打开可见浏览器标签页，采用实测 CSS 坐标 {817, 71, 524, 1073}
    await createTabHandler?.(mainEvent, {
      browserTabId: 'btab_zoom_ipc',
      url: 'http://localhost:5173',
      bounds: { x: 817, y: 71, width: 524, height: 1073, visible: true },
    });
    const view = mock.createdViews[0]?.view;
    expect(view?.getBounds()).toEqual({
      x: 817,
      y: 71,
      width: 524,
      height: 1073,
    });

    // 运行期通过 setZoomFactor IPC 切到 fontSize=15 (15/14)：无需重建标签页即精确换算为 DIP {875, 76, 562, 1150}
    expect(setZoomHandler?.(mainEvent, 15 / 14)).toEqual({
      zoomFactor: 15 / 14,
    });
    expect(mock.getMainWebContents()?.getZoomFactor?.()).toBeCloseTo(
      15 / 14,
      6,
    );
    expect(view?.getBounds()).toEqual({
      x: 875,
      y: 76,
      width: 562,
      height: 1150,
    });
    expect(windowManager.resolveRendererZoomFactor()).toBeCloseTo(15 / 14, 6);
    expect(windowManager.listTabs()[0]?.bounds).toEqual({
      x: 875,
      y: 76,
      width: 562,
      height: 1150,
    });

    // 切到多档字号（12 / 13 / 14 / 18）并校验非数值入参被拒
    for (const fontSize of [12, 13, 14, 18]) {
      expect(setZoomHandler?.(mainEvent, fontSize / 14)).toEqual({
        zoomFactor: fontSize / 14,
      });
    }
    expect(() => setZoomHandler?.(mainEvent, '1.25')).toThrow(/numeric factor/);
    expect(setZoomHandler?.(mainEvent, Number.NaN)).toEqual({ zoomFactor: 1 });

    unregister();
    windowManager.disposeAllTabs();
  });

  it('handles browserCaptureFreezeFrame IPC for live, missing, destroyed, and failing tabs without throwing', async () => {
    const mock = createMockElectronRuntime();
    const windowManager = new WindowManager(mock.runtime, {
      platform: 'darwin',
    });
    await windowManager.createMainWindow({
      appUrl: 'http://127.0.0.1:4198',
    });
    const mainEvent = createTrustedMainEvent(windowManager);

    const cdpProxy = new CdpWsProxy(windowManager);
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
      platform: 'darwin',
    });

    const captureFreeze = mock.ipcHandlers.get(
      DESKTOP_IPC_CHANNELS.browserCaptureFreezeFrame,
    );
    const createTab = mock.ipcHandlers.get(
      DESKTOP_IPC_CHANNELS.browserCreateTab,
    );
    expect(captureFreeze).toBeDefined();

    // 1. 非法/缺失/未知 tabId 均安全降级返回 null
    await expect(captureFreeze?.(mainEvent, undefined)).resolves.toBeNull();
    await expect(captureFreeze?.(mainEvent, '')).resolves.toBeNull();
    await expect(
      captureFreeze?.(mainEvent, 'btab_unknown'),
    ).resolves.toBeNull();

    // 2. 正常存活标签返回 dataUrl 与尺寸
    await createTab?.(mainEvent, {
      browserTabId: 'btab_freeze_ipc',
      url: 'http://localhost:5173',
      bounds: { x: 200, y: 60, width: 640, height: 480, visible: true },
    });
    const okFrame = (await captureFreeze?.(mainEvent, 'btab_freeze_ipc')) as {
      dataUrl: string;
      width: number;
      height: number;
    } | null;
    expect(okFrame).not.toBeNull();
    expect(okFrame?.dataUrl).toMatch(/^data:image\/(png|jpeg);base64,/);
    expect(okFrame?.width).toBe(640);
    expect(okFrame?.height).toBe(480);

    // 3. capturePage 异常降级返回 null
    const tabWc = mock.createdViews[0]?.webContents;
    if (tabWc) {
      tabWc.capturePage = () => {
        throw new Error('capture failed synchronously');
      };
    }
    await expect(
      captureFreeze?.(mainEvent, 'btab_freeze_ipc'),
    ).resolves.toBeNull();

    // 4. WebContents 已销毁安全返回 null
    tabWc?.destroy?.();
    await expect(
      captureFreeze?.(mainEvent, 'btab_freeze_ipc'),
    ).resolves.toBeNull();

    unregister();
    windowManager.disposeAllTabs();
  });
});
