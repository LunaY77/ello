import {
  existsSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  statSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';

import { describe, expect, it } from 'vitest';

import {
  materializeAppleApiKeyFile,
  resolveBuilderSigningPlan,
} from '../scripts/run-builder.mjs';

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
  MAX_UPDATE_RESPONSE_BYTES,
  compareSemverVersions,
  isUpdateCheckDisabledByEnv,
  sanitizeGitHubReleaseUrl,
  validateUpdateApiBaseUrl,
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

  it('queues pre-ready macOS open-url without creating a window early and resets deep-link subscription when window recreates', async () => {
    const userDataDir = mkdtempSync(path.join(tmpdir(), 'ello-coldstart-'));
    try {
      let resolveReady!: () => void;
      const whenReadyPromise = new Promise<void>((resolve) => {
        resolveReady = resolve;
      });
      const mock = createMockElectronRuntime({ userDataDir, whenReadyPromise });
      const appHandle = createElloDesktopApp({
        appUrl: 'http://127.0.0.1:4199',
        runtime: mock.runtime,
        platform: 'darwin',
        enableProtocolClient: true,
      });

      const startPromise = appHandle.start();

      // macOS delivers open-url BEFORE app.whenReady() resolves:
      // must prevent default and queue the URL, but MUST NOT create a BrowserWindow early.
      expect(mock.triggerOpenUrl('ello://pair?v=1&c=early_mac').prevented).toBe(
        true,
      );
      expect(mock.browserWindowCreatedCount).toBe(0);
      expect(appHandle.windowManager.getMainWindow()).toBeNull();

      resolveReady();
      await startPromise;
      expect(mock.browserWindowCreatedCount).toBe(1);

      const makeMainEvent = () => {
        const wc = mock.getMainWebContents() as unknown as {
          mainFrame?: { frameId: number };
        } | null;
        const frame = { frameId: 1 };
        if (wc) {
          wc.mainFrame = frame;
        }
        return { sender: wc, senderFrame: frame };
      };

      const consumeHandler = mock.ipcHandlers.get(
        DESKTOP_IPC_CHANNELS.consumePendingDeepLinks,
      );
      expect(consumeHandler?.(makeMainEvent())).toEqual([
        'ello://pair?v=1&c=early_mac',
      ]);

      // Close the first BrowserWindow -> closed listener must reset rendererSubscribedDeepLinks.
      const firstWindow = appHandle.windowManager.getMainWindow();
      expect(firstWindow).not.toBeNull();
      firstWindow?.close();
      expect(appHandle.windowManager.getMainWindow()).toBeNull();

      // Deep link arriving after window close recreates the window AND queues the link
      // until the newly mounted renderer calls consumePendingDeepLinks().
      mock.triggerOpenUrl('ello://sessions/ses_recreated');
      await Promise.resolve();
      await Promise.resolve();
      expect(mock.browserWindowCreatedCount).toBe(2);
      expect(
        (mock.getMainWebContents()?.sentMessages ?? []).filter(
          (m) => m.channel === DESKTOP_IPC_CHANNELS.eventDeepLink,
        ),
      ).toEqual([]);

      expect(consumeHandler?.(makeMainEvent())).toEqual([
        'ello://sessions/ses_recreated',
      ]);

      await appHandle.dispose();
    } finally {
      rmSync(userDataDir, { recursive: true, force: true });
    }
  });
});

describe('DesktopUpdateChecker', () => {
  it('compares SemVer 2.0.0 and monotonic nightly versions accurately and respects ELLO_DISABLE_UPDATE_CHECK', () => {
    expect(compareSemverVersions('0.1.0', '0.2.0')).toBe(-1);
    expect(compareSemverVersions('0.2.0-nightly.20261227', '0.2.0')).toBe(-1);
    expect(compareSemverVersions('0.1.0', '0.1.1-nightly.20261227.42')).toBe(
      -1,
    );
    expect(
      compareSemverVersions(
        '0.1.1-nightly.20261227.42',
        '0.1.1-nightly.20261227.43',
      ),
    ).toBe(-1);
    expect(
      compareSemverVersions(
        '0.1.1-nightly.20261227.9',
        '0.1.1-nightly.20261227.10',
      ),
    ).toBe(-1);
    expect(
      compareSemverVersions(
        '0.1.1-nightly.20261227.42',
        '0.1.1-nightly.20261227.42',
      ),
    ).toBe(0);
    expect(compareSemverVersions('0.1.1-nightly.20261227.42', '0.1.1')).toBe(
      -1,
    );
    expect(compareSemverVersions('0.2.0', '0.2.0')).toBe(0);
    expect(compareSemverVersions('0.3.0', '0.2.9')).toBe(1);

    expect(isUpdateCheckDisabledByEnv({ ELLO_DISABLE_UPDATE_CHECK: '1' })).toBe(
      true,
    );
    expect(isUpdateCheckDisabledByEnv({ NODE_ENV: 'production' })).toBe(false);
  });

  it('detects monotonic nightly updates (0.1.0 -> nightly.42 -> nightly.43) and idempotent same nightly', async () => {
    const fixedDate = new Date('2026-12-27T01:00:00.000Z');
    const makeNightlyFetch = (assetVer: string): typeof fetch => {
      return () =>
        Promise.resolve(
          new Response(
            JSON.stringify([
              {
                tag_name: 'nightly',
                html_url:
                  'https://github.com/LunaY77/ello/releases/tag/nightly',
                draft: false,
                prerelease: true,
                assets: [
                  {
                    name: `ello-binaries_${assetVer}_darwin_arm64.tar.gz`,
                  },
                ],
              },
              {
                tag_name: 'v0.1.0',
                html_url: 'https://github.com/LunaY77/ello/releases/tag/v0.1.0',
                draft: false,
                prerelease: false,
                assets: [],
              },
            ]),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          ),
        );
    };

    const fromBase = new DesktopUpdateChecker({
      currentVersion: '0.1.0',
      includePrerelease: true,
      enabled: true,
      delayMs: 0,
      now: () => fixedDate,
      fetchImpl: makeNightlyFetch('0.1.1-nightly.20261227.42'),
    });
    expect(await fromBase.checkOnce()).toMatchObject({
      latestVersion: '0.1.1-nightly.20261227.42',
      updateAvailable: true,
    });
    fromBase.dispose();

    const sameNightly = new DesktopUpdateChecker({
      currentVersion: '0.1.1-nightly.20261227.42',
      enabled: true,
      delayMs: 0,
      now: () => fixedDate,
      fetchImpl: makeNightlyFetch('0.1.1-nightly.20261227.42'),
    });
    expect(await sameNightly.checkOnce()).toMatchObject({
      latestVersion: '0.1.1-nightly.20261227.42',
      updateAvailable: false,
    });
    sameNightly.dispose();

    const nextNightly = new DesktopUpdateChecker({
      currentVersion: '0.1.1-nightly.20261227.42',
      enabled: true,
      delayMs: 0,
      now: () => fixedDate,
      fetchImpl: makeNightlyFetch('0.1.1-nightly.20261227.43'),
    });
    expect(await nextNightly.checkOnce()).toMatchObject({
      latestVersion: '0.1.1-nightly.20261227.43',
      updateAvailable: true,
    });
    nextNightly.dispose();
  });

  it('enforces repository release URL whitelist, HTTPS apiBaseUrl, no HTTPS->HTTP redirect downgrade, and 4 MiB response limit', async () => {
    const fixedDate = new Date('2026-12-27T01:00:00.000Z');

    // 1. Direct URL sanitizer whitelist checks.
    expect(
      sanitizeGitHubReleaseUrl(
        'https://github.com/lunay77/ello/releases/tag/v0.2.0',
        'LunaY77/ello',
        'v0.2.0',
      ),
    ).toBe('https://github.com/lunay77/ello/releases/tag/v0.2.0');
    expect(
      sanitizeGitHubReleaseUrl(
        'https://github.com/attacker/evil/releases/tag/v9.9.9',
        'LunaY77/ello',
        'v0.2.0',
      ),
    ).toBe('https://github.com/LunaY77/ello/releases/tag/v0.2.0');
    expect(
      sanitizeGitHubReleaseUrl(
        'https://github.com/LunaY77/ello/issues/99',
        'LunaY77/ello',
        'v0.2.0',
      ),
    ).toBe('https://github.com/LunaY77/ello/releases/tag/v0.2.0');
    expect(
      sanitizeGitHubReleaseUrl(
        'https://user:pass@github.com/LunaY77/ello/releases/tag/v0.2.0',
        'LunaY77/ello',
        'v0.2.0',
      ),
    ).toBe('https://github.com/LunaY77/ello/releases/tag/v0.2.0');
    expect(
      sanitizeGitHubReleaseUrl(
        'https://github.com:8443/LunaY77/ello/releases/tag/v0.2.0',
        'LunaY77/ello',
        'v0.2.0',
      ),
    ).toBe('https://github.com/LunaY77/ello/releases/tag/v0.2.0');

    // 2. apiBaseUrl validator allows HTTPS and loopback HTTP only.
    expect(validateUpdateApiBaseUrl('https://api.github.com/')).toBe(
      'https://api.github.com',
    );
    expect(validateUpdateApiBaseUrl('http://127.0.0.1:8080/')).toBe(
      'http://127.0.0.1:8080',
    );
    expect(validateUpdateApiBaseUrl('http://evil.example')).toBeNull();
    expect(validateUpdateApiBaseUrl('https://u:p@api.github.com')).toBeNull();

    // 3. Non-HTTPS apiBaseUrl skips fetch entirely.
    let called = false;
    const insecureChecker = new DesktopUpdateChecker({
      currentVersion: '0.1.0',
      enabled: true,
      apiBaseUrl: 'http://evil.example',
      fetchImpl: () => {
        called = true;
        return Promise.resolve(new Response('{}', { status: 200 }));
      },
    });
    expect(await insecureChecker.checkOnce()).toMatchObject({
      latestVersion: null,
      updateAvailable: false,
    });
    expect(called).toBe(false);
    insecureChecker.dispose();

    // 4. Third-party html_url in API payload is rewritten to safe fallback URL.
    const hijackUrlChecker = new DesktopUpdateChecker({
      currentVersion: '0.1.0',
      enabled: true,
      now: () => fixedDate,
      fetchImpl: () =>
        Promise.resolve(
          new Response(
            JSON.stringify({
              tag_name: 'v0.2.0',
              html_url: 'https://github.com/attacker/malware/releases/tag/v9',
              draft: false,
              prerelease: false,
            }),
            { status: 200, headers: { 'Content-Type': 'application/json' } },
          ),
        ),
    });
    expect(await hijackUrlChecker.checkOnce()).toEqual({
      currentVersion: '0.1.0',
      latestVersion: '0.2.0',
      updateAvailable: true,
      releaseUrl: 'https://github.com/LunaY77/ello/releases/tag/v0.2.0',
      checkedAt: '2026-12-27T01:00:00.000Z',
    });
    hijackUrlChecker.dispose();

    // 5. HTTPS -> HTTP redirect downgrade on response.url is rejected.
    const downgradeChecker = new DesktopUpdateChecker({
      currentVersion: '0.1.0',
      enabled: true,
      fetchImpl: () => {
        const res = new Response(
          JSON.stringify({ tag_name: 'v0.9.0', draft: false }),
          { status: 200 },
        );
        Object.defineProperty(res, 'url', {
          value: 'http://api.github.com/repos/LunaY77/ello/releases/latest',
        });
        return Promise.resolve(res);
      },
    });
    expect(await downgradeChecker.checkOnce()).toMatchObject({
      latestVersion: null,
      updateAvailable: false,
    });
    downgradeChecker.dispose();

    // 6. Oversized Content-Length (> 4 MiB) is rejected without updating status.
    const headerOversizeChecker = new DesktopUpdateChecker({
      currentVersion: '0.1.0',
      enabled: true,
      fetchImpl: () =>
        Promise.resolve(
          new Response('{}', {
            status: 200,
            headers: {
              'Content-Length': String(MAX_UPDATE_RESPONSE_BYTES + 1),
            },
          }),
        ),
    });
    expect(await headerOversizeChecker.checkOnce()).toMatchObject({
      latestVersion: null,
      updateAvailable: false,
    });
    headerOversizeChecker.dispose();

    // 7. Streaming body exceeding 4 MiB without Content-Length is aborted mid-stream.
    let streamCancelled = false;
    const streamOversizeChecker = new DesktopUpdateChecker({
      currentVersion: '0.1.0',
      enabled: true,
      fetchImpl: () => {
        let chunksEmitted = 0;
        const body = new ReadableStream<Uint8Array>({
          pull(controller) {
            chunksEmitted += 1;
            controller.enqueue(new Uint8Array(1024 * 1024));
            if (chunksEmitted >= 6) {
              controller.close();
            }
          },
          cancel() {
            streamCancelled = true;
          },
        });
        return Promise.resolve(new Response(body, { status: 200 }));
      },
    });
    expect(await streamOversizeChecker.checkOnce()).toMatchObject({
      latestVersion: null,
      updateAvailable: false,
    });
    expect(streamCancelled).toBe(true);
    streamOversizeChecker.dispose();
  });

  it('falls back to /releases/tags/nightly when prerelease list omits nightly and emits live status updates on checkNow()', async () => {
    const fixedDate = new Date('2026-12-27T02:00:00.000Z');
    const pushedStatuses: Array<{
      latestVersion: string | null;
      updateAvailable: boolean;
    }> = [];
    let fetchCalls = 0;

    const checker = new DesktopUpdateChecker({
      currentVersion: '0.1.0',
      enabled: false, // Even when startup auto-check is off, explicit checkNow() must still run.
      includePrerelease: true,
      now: () => fixedDate,
      onStatusChanged: (next) => {
        pushedStatuses.push({
          latestVersion: next.latestVersion,
          updateAvailable: next.updateAvailable,
        });
      },
      fetchImpl: (input) => {
        fetchCalls += 1;
        const url =
          typeof input === 'string'
            ? input
            : input instanceof URL
              ? input.href
              : input.url;
        if (url.endsWith('/releases?per_page=20')) {
          return Promise.resolve(
            new Response(
              JSON.stringify([
                {
                  tag_name: 'v0.1.0',
                  html_url:
                    'https://github.com/LunaY77/ello/releases/tag/v0.1.0',
                  draft: false,
                  prerelease: false,
                  assets: [],
                },
              ]),
              { status: 200, headers: { 'Content-Type': 'application/json' } },
            ),
          );
        }
        if (url.endsWith('/releases/tags/nightly')) {
          return Promise.resolve(
            new Response(
              JSON.stringify({
                tag_name: 'nightly',
                html_url:
                  'https://github.com/LunaY77/ello/releases/tag/nightly',
                draft: false,
                prerelease: true,
                assets: [
                  {
                    name: 'ello-binaries_0.1.1-nightly.20261227.55_darwin_arm64.tar.gz',
                  },
                ],
              }),
              { status: 200, headers: { 'Content-Type': 'application/json' } },
            ),
          );
        }
        return Promise.resolve(new Response('{}', { status: 404 }));
      },
    });

    // Concurrent checkNow() calls must deduplicate into one single in-flight check.
    const [s1, s2] = await Promise.all([
      checker.checkNow(),
      checker.checkNow(),
    ]);
    expect(s1).toEqual(s2);
    expect(fetchCalls).toBe(2); // 1 list + 1 nightly fallback
    expect(s1).toMatchObject({
      currentVersion: '0.1.0',
      latestVersion: '0.1.1-nightly.20261227.55',
      updateAvailable: true,
      releaseUrl: 'https://github.com/LunaY77/ello/releases/tag/nightly',
    });
    expect(pushedStatuses).toEqual([
      { latestVersion: '0.1.1-nightly.20261227.55', updateAvailable: true },
    ]);
    checker.dispose();
  });

  it('pushes eventUpdateStatus to renderer when checkForUpdates IPC is invoked on createElloDesktopApp', async () => {
    const userDataDir = mkdtempSync(path.join(tmpdir(), 'ello-update-ipc-'));
    try {
      const mock = createMockElectronRuntime({ userDataDir });
      const appHandle = createElloDesktopApp({
        appUrl: 'http://127.0.0.1:4199',
        runtime: mock.runtime,
        platform: 'darwin',
        appVersion: '0.1.0',
        enableUpdateCheck: false,
        updateCheckerOptions: {
          now: () => new Date('2026-12-27T03:00:00.000Z'),
          fetchImpl: () =>
            Promise.resolve(
              new Response(
                JSON.stringify({
                  tag_name: 'v0.3.0',
                  html_url:
                    'https://github.com/LunaY77/ello/releases/tag/v0.3.0',
                  draft: false,
                  prerelease: false,
                }),
                {
                  status: 200,
                  headers: { 'Content-Type': 'application/json' },
                },
              ),
            ),
        },
      });
      await appHandle.start();

      const mainWc = mock.getMainWebContents() as unknown as {
        mainFrame?: { frameId: number };
      } | null;
      const mainFrame = { frameId: 1 };
      if (mainWc) {
        mainWc.mainFrame = mainFrame;
      }
      const mainEvent = { sender: mainWc, senderFrame: mainFrame };

      const checkHandler = mock.ipcHandlers.get(
        DESKTOP_IPC_CHANNELS.checkForUpdates,
      );
      const result = await checkHandler?.(mainEvent);
      expect(result).toMatchObject({
        currentVersion: '0.1.0',
        latestVersion: '0.3.0',
        updateAvailable: true,
      });

      const pushed = (mock.getMainWebContents()?.sentMessages ?? [])
        .filter((m) => m.channel === DESKTOP_IPC_CHANNELS.eventUpdateStatus)
        .map((m) => m.args[0]);
      expect(pushed).toEqual([result]);

      await appHandle.dispose();
    } finally {
      rmSync(userDataDir, { recursive: true, force: true });
    }
  });
});

describe('run-builder platform signing plan', () => {
  it('preserves WIN_CSC_LINK Authenticode signing on Windows and only disables auto-discovery when no cert is set', () => {
    const signedWin = resolveBuilderSigningPlan({
      userArgs: ['--win', 'nsis', 'zip', '--x64'],
      env: { WIN_CSC_LINK: 'base64-pfx-data', WIN_CSC_KEY_PASSWORD: 'secret' },
      hostPlatform: 'win32',
    });
    expect(signedWin.targetPlatform).toBe('win32');
    expect(signedWin.signed).toBe(true);
    expect(signedWin.notarize).toBe(false);
    expect(signedWin.childEnv.CSC_IDENTITY_AUTO_DISCOVERY).toBeUndefined();
    expect(signedWin.extraBuilderArgs).toEqual([]);

    const unsignedWin = resolveBuilderSigningPlan({
      userArgs: ['--win', 'nsis', 'zip', '--x64'],
      env: {},
      hostPlatform: 'win32',
    });
    expect(unsignedWin.targetPlatform).toBe('win32');
    expect(unsignedWin.signed).toBe(false);
    expect(unsignedWin.childEnv.CSC_IDENTITY_AUTO_DISCOVERY).toBe('false');
    expect(unsignedWin.extraBuilderArgs).toEqual([]);
  });

  it('configures certificate-free ad-hoc vs signed+notarized macOS builds independently of WIN_CSC_LINK', () => {
    const unsignedMac = resolveBuilderSigningPlan({
      userArgs: ['--mac', 'dmg', 'zip', '--arm64'],
      env: { WIN_CSC_LINK: 'irrelevant-for-mac' },
      hostPlatform: 'darwin',
    });
    expect(unsignedMac.targetPlatform).toBe('darwin');
    expect(unsignedMac.signed).toBe(false);
    expect(unsignedMac.notarize).toBe(false);
    expect(unsignedMac.childEnv.CSC_IDENTITY_AUTO_DISCOVERY).toBe('false');
    expect(unsignedMac.extraBuilderArgs).toEqual(['-c.mac.identity=null']);

    const notarizedMac = resolveBuilderSigningPlan({
      userArgs: ['--mac', 'dmg', 'zip', '--arm64'],
      env: {
        CSC_LINK: 'base64-p12-data',
        APPLE_API_KEY: 'key-pem',
        APPLE_API_KEY_ID: 'ABC123',
        APPLE_API_ISSUER: 'issuer-uuid',
      },
      hostPlatform: 'darwin',
    });
    expect(notarizedMac.targetPlatform).toBe('darwin');
    expect(notarizedMac.signed).toBe(true);
    expect(notarizedMac.notarize).toBe(true);
    expect(notarizedMac.childEnv.CSC_IDENTITY_AUTO_DISCOVERY).toBeUndefined();
    expect(notarizedMac.extraBuilderArgs).toEqual(['-c.mac.notarize=true']);
  });

  it('materializes PEM and Base64 APPLE_API_KEY secrets to 0600 temp .p8 files with cleanup, and passes existing file paths through', () => {
    const tempRoot = mkdtempSync(path.join(tmpdir(), 'ello-p8-test-'));
    const samplePem =
      '-----BEGIN PRIVATE KEY-----\nMIGTAgEAMBMGByqGSM49AgEGCCqGSM49AwEHBHkwdwIBAQQgTESTKEY\n-----END PRIVATE KEY-----\n';
    try {
      // 1. Raw PEM string -> materialized 0600 temp .p8 file -> erased on cleanup().
      const fromPem = materializeAppleApiKeyFile(samplePem, { tempRoot });
      expect(fromPem.materialized).toBe(true);
      expect(fromPem.filePath.endsWith('.p8')).toBe(true);
      expect(existsSync(fromPem.filePath)).toBe(true);
      expect(readFileSync(fromPem.filePath, 'utf8')).toBe(samplePem);
      if (process.platform !== 'win32') {
        expect(statSync(fromPem.filePath).mode & 0o777).toBe(0o600);
      }
      fromPem.cleanup();
      expect(existsSync(fromPem.filePath)).toBe(false);
      // Cleanup is idempotent.
      fromPem.cleanup();

      // 2. Base64-encoded .p8 -> decoded to 0600 temp .p8 file -> erased on cleanup().
      const encodedB64 = Buffer.from(samplePem, 'utf8').toString('base64');
      const fromB64 = materializeAppleApiKeyFile(encodedB64, { tempRoot });
      expect(fromB64.materialized).toBe(true);
      expect(existsSync(fromB64.filePath)).toBe(true);
      expect(readFileSync(fromB64.filePath, 'utf8')).toBe(samplePem);
      if (process.platform !== 'win32') {
        expect(statSync(fromB64.filePath).mode & 0o777).toBe(0o600);
      }
      fromB64.cleanup();
      expect(existsSync(fromB64.filePath)).toBe(false);

      // 3. Existing local .p8 file path -> passed through untouched and preserved after cleanup().
      const existingPath = path.join(tempRoot, 'AuthKey_EXISTING.p8');
      writeFileSync(existingPath, samplePem, { mode: 0o600 });
      const fromPath = materializeAppleApiKeyFile(existingPath, { tempRoot });
      expect(fromPath.materialized).toBe(false);
      expect(fromPath.filePath).toBe(path.resolve(existingPath));
      fromPath.cleanup();
      expect(existsSync(existingPath)).toBe(true);

      // 4. Malformed non-PEM content is rejected fail-closed (both invalid charset and non-PEM Base64).
      expect(() =>
        materializeAppleApiKeyFile('not-a-key-or-file', { tempRoot }),
      ).toThrow(/existing \.p8 file path/);
      expect(() =>
        materializeAppleApiKeyFile(
          Buffer.from('not a pem key', 'utf8').toString('base64'),
          { tempRoot },
        ),
      ).toThrow(/valid PEM private key/);
    } finally {
      rmSync(tempRoot, { recursive: true, force: true });
    }
  });
});
