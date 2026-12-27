import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';

import { describe, expect, it } from 'vitest';

import { DESKTOP_IPC_CHANNELS } from './desktop-ipc.js';
import { createElloDesktopApp } from './main.js';
import {
  DEFAULT_DEV_APP_URL,
  extractElloProtocolUrlsFromArgv,
  resolveDesktopEntryTarget,
  sanitizeElloProtocolUrl,
} from './protocol-url.js';
import { createMockElectronRuntime } from './test-helpers.js';
import {
  DesktopUpdateChecker,
  compareSemverVersions,
  isUpdateCheckDisabledByEnv,
} from './update-checker.js';

describe('ello:// protocol validation & entry target resolution', () => {
  it('accepts valid ello:// deep links and rejects non-ello schemes, userinfo, backslashes, and control chars', () => {
    expect(sanitizeElloProtocolUrl('ello://pair?v=1&c=ABC123')).toBe(
      'ello://pair?v=1&c=ABC123',
    );
    expect(sanitizeElloProtocolUrl('  ELLO://sessions/ses_123#msg_1  ')).toBe(
      'ello://sessions/ses_123#msg_1',
    );
    expect(sanitizeElloProtocolUrl('ello://bots/bot_dev')).toBe(
      'ello://bots/bot_dev',
    );

    expect(sanitizeElloProtocolUrl('')).toBeNull();
    expect(sanitizeElloProtocolUrl('ello://')).toBeNull();
    expect(sanitizeElloProtocolUrl('javascript:alert(1)')).toBeNull();
    expect(sanitizeElloProtocolUrl('file:///etc/passwd')).toBeNull();
    expect(
      sanitizeElloProtocolUrl('https://evil.example/ello://pair'),
    ).toBeNull();
    expect(sanitizeElloProtocolUrl('ello://user:secret@pair?v=1')).toBeNull();
    expect(sanitizeElloProtocolUrl('ello://pair?c=abc\\..\\cmd')).toBeNull();
    expect(
      sanitizeElloProtocolUrl('ello://pair?c=abc\n--gpu-launcher=sh'),
    ).toBeNull();
    expect(sanitizeElloProtocolUrl('ello://pair with spaces')).toBeNull();
  });

  it('extracts quoted and unquoted ello:// deep links from process argv while ignoring CLI flags', () => {
    const argv = [
      'C:\\Users\\Alice\\AppData\\Local\\Programs\\Ello\\Ello.exe',
      '--allow-file-access-from-files',
      '"ello://pair?v=1&c=WinCode"',
      'https://ignore.example',
      'ello://sessions/ses_42',
    ];
    expect(extractElloProtocolUrlsFromArgv(argv)).toEqual([
      'ello://pair?v=1&c=WinCode',
      'ello://sessions/ses_42',
    ]);
  });

  it('resolves packaged app.asar renderer HTML and throws instead of white-screen dev fallback when isPackaged=true', () => {
    const asarRoot = '/Applications/Ello.app/Contents/Resources/app.asar';
    const asarDist = path.join(asarRoot, 'dist');
    const asarRendererHtml = path.join(asarRoot, 'renderer', 'index.html');

    expect(
      resolveDesktopEntryTarget({
        currentDir: asarDist,
        packageRoot: asarRoot,
        resourcesPath: '/Applications/Ello.app/Contents/Resources',
        isPackaged: true,
        env: {},
        fileExists: (p) => p === asarRendererHtml,
      }),
    ).toEqual({ distHtmlPath: asarRendererHtml });

    expect(() =>
      resolveDesktopEntryTarget({
        currentDir: asarDist,
        packageRoot: asarRoot,
        resourcesPath: '/Applications/Ello.app/Contents/Resources',
        isPackaged: true,
        env: {},
        fileExists: () => false,
      }),
    ).toThrow(/Bundled renderer index\.html not found/);

    expect(
      resolveDesktopEntryTarget({
        currentDir: '/repo/client/packages/desktop-electron/dist',
        packageRoot: '/repo/client/packages/desktop-electron',
        isPackaged: false,
        env: {},
        fileExists: () => false,
      }),
    ).toEqual({ appUrl: DEFAULT_DEV_APP_URL });
  });

  it('forwards cold-start argv, macOS open-url, and Windows second-instance ello:// deep links via IPC', async () => {
    const userDataDir = mkdtempSync(path.join(tmpdir(), 'ello-deeplink-'));
    try {
      const mock = createMockElectronRuntime({ userDataDir });
      const appHandle = createElloDesktopApp({
        appUrl: 'http://127.0.0.1:4199',
        runtime: mock.runtime,
        platform: 'darwin',
        enableProtocolClient: true,
        initialArgv: [
          '/Applications/Ello.app/Contents/MacOS/Ello',
          'ello://pair?v=1&c=cold',
        ],
      });

      await appHandle.start();
      expect(mock.protocolRegistrations).toEqual([
        { protocol: 'ello', path: undefined, args: undefined },
      ]);

      // Before renderer consumes pending links, macOS open-url queues safely and ignores unsafe schemes.
      expect(mock.triggerOpenUrl('ello://bots/bot_1').prevented).toBe(true);
      mock.triggerOpenUrl('javascript:evil()');

      const mainWc = mock.getMainWebContents() as unknown as {
        mainFrame?: { frameId: number };
      } | null;
      const mainFrame = { frameId: 1 };
      if (mainWc) {
        mainWc.mainFrame = mainFrame;
      }
      const mainEvent = { sender: mainWc, senderFrame: mainFrame };

      const consumeHandler = mock.ipcHandlers.get(
        DESKTOP_IPC_CHANNELS.consumePendingDeepLinks,
      );
      expect(consumeHandler?.(mainEvent)).toEqual([
        'ello://pair?v=1&c=cold',
        'ello://bots/bot_1',
      ]);
      expect(consumeHandler?.(mainEvent)).toEqual([]);

      // Subsequent open-url and second-instance events push live eventDeepLink IPC immediately.
      mock.triggerOpenUrl('ello://sessions/ses_live');
      mock.triggerSecondInstance([
        'Ello.exe',
        '--flag',
        '"ello://settings/connections"',
      ]);

      const pushed = (mock.getMainWebContents()?.sentMessages ?? [])
        .filter((m) => m.channel === DESKTOP_IPC_CHANNELS.eventDeepLink)
        .map((m) => m.args[0]);
      expect(pushed).toEqual([
        { url: 'ello://sessions/ses_live' },
        { url: 'ello://settings/connections' },
      ]);

      await appHandle.dispose();
    } finally {
      rmSync(userDataDir, { recursive: true, force: true });
    }
  });
});

describe('DesktopUpdateChecker', () => {
  it('compares SemVer 2.0.0 versions accurately and respects ELLO_DISABLE_UPDATE_CHECK', () => {
    expect(compareSemverVersions('0.1.0', '0.2.0')).toBe(-1);
    expect(compareSemverVersions('0.2.0-nightly.20261227', '0.2.0')).toBe(-1);
    expect(compareSemverVersions('0.2.0', '0.2.0')).toBe(0);
    expect(compareSemverVersions('0.3.0', '0.2.9')).toBe(1);

    expect(isUpdateCheckDisabledByEnv({ ELLO_DISABLE_UPDATE_CHECK: '1' })).toBe(
      true,
    );
    expect(isUpdateCheckDisabledByEnv({ NODE_ENV: 'production' })).toBe(false);
  });

  it('fetches GitHub Releases metadata non-blockingly and sanitizes releaseUrl to https://github.com', async () => {
    const fixedDate = new Date('2026-12-27T01:00:00.000Z');
    const checker = new DesktopUpdateChecker({
      currentVersion: '0.1.0',
      enabled: true,
      delayMs: 0,
      now: () => fixedDate,
      fetchImpl: () =>
        Promise.resolve(
          new Response(
            JSON.stringify({
              tag_name: 'v0.2.0',
              html_url: 'https://github.com/LunaY77/ello/releases/tag/v0.2.0',
              draft: false,
              prerelease: false,
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          ),
        ),
    });

    const status = await checker.checkOnce();
    expect(status).toEqual({
      currentVersion: '0.1.0',
      latestVersion: '0.2.0',
      updateAvailable: true,
      releaseUrl: 'https://github.com/LunaY77/ello/releases/tag/v0.2.0',
      checkedAt: '2026-12-27T01:00:00.000Z',
    });
    expect(checker.getStatus()).toEqual(status);
    checker.dispose();
  });
});
