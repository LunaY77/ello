import { describe, expect, it, vi } from 'vitest';

import { CdpWsProxy } from './cdp-proxy.js';
import {
  ComputerSafetyError,
  CuaComputerDriver,
  MACOS_ACCESSIBILITY_SETTINGS_URL,
  MACOS_SCREEN_RECORDING_SETTINGS_URL,
} from './computer-driver.js';
import {
  checkBlockedHotkeyCombo,
  checkBlockedHotkeyFields,
  checkL3BlockedApp,
  normalizeAppNameForPolicy,
  normalizeKeyCombo,
} from './computer-safety.js';
import {
  HostBridgeClient,
  JSONRPC_SAFETY_BLOCKED,
} from './host-bridge-client.js';
import { FakeWebSocket, createMockElectronRuntime } from './test-helpers.js';
import { WindowManager } from './window-manager.js';

function createMockCuaSdk(overrides?: {
  accessibility?: boolean;
  screenRecording?: boolean;
  clickEffect?: number;
  clickError?: { code: string; hint?: string };
}) {
  const ActionEffect = {
    Confirmed: 0,
    Partial: 1,
    Unverifiable: 2,
    SuspectedNoop: 3,
    Refused: 4,
  };
  const ActionRoute = {
    Accessibility: 0,
    SyntheticEvents: 1,
    GlobalInput: 2,
    SystemApi: 3,
    Dom: 4,
    TrustedInput: 5,
  };
  const ActionDeliveryMode = {
    Background: 0,
    Foreground: 1,
    NotApplicable: 2,
    Unknown: 3,
  };
  const ActionCommit = {
    Committed: 0,
    NotCommitted: 1,
    Unproven: 2,
  };
  const ActionEvidenceKind = {
    ValueReadback: 0,
    WindowChange: 1,
  };
  const InputDeliveryMode = { Background: 0, Foreground: 1 };
  const ClickButton = { Left: 0, Right: 1, Middle: 2 };
  const ScrollDirection = { Up: 0, Down: 1, Left: 2, Right: 3 };

  const clickMock = vi.fn(() =>
    Promise.resolve({
      effect: overrides?.clickEffect ?? ActionEffect.Confirmed,
      route: ActionRoute.Accessibility,
      delivery: { mode: ActionDeliveryMode.Background, deliveredCount: 1 },
      evidence: [{ kind: ActionEvidenceKind.WindowChange, detail: 'ok' }],
      committed: ActionCommit.Committed,
      summary: 'clicked element',
      error: overrides?.clickError,
    }),
  );

  const callToolMock = vi.fn(() =>
    Promise.resolve({
      text: 'set_value ok',
      isError: false,
      images: [],
      structuredJson: JSON.stringify({
        effect: 'confirmed',
        route: 'accessibility',
        delivery: { mode: 'background' },
        committed: 'committed',
        observed_value: 'hello',
      }),
    }),
  );

  const driverInstance = {
    isAvailable: () => true,
    metadata: vi.fn(() =>
      Promise.resolve({
        driverVersion: '0.73.7',
        embedded: true,
      }),
    ),
    listApps: vi.fn(() =>
      Promise.resolve({
        apps: [
          {
            pid: 100,
            name: 'Finder',
            bundleId: 'com.apple.finder',
            running: true,
            active: false,
          },
          {
            pid: 200,
            name: '1Password',
            bundleId: 'com.1password.1password',
            running: true,
            active: false,
          },
          {
            pid: 201,
            name: 'Keychain Access',
            bundleId: 'com.apple.keychainaccess',
            running: true,
            active: false,
          },
        ],
      }),
    ),
    listWindows: vi.fn((input: { pid?: number }) =>
      Promise.resolve({
        windows: [
          {
            windowId: 9001n,
            pid: 100,
            appName: 'Finder',
            title: 'Documents',
            bounds: { x: 0, y: 0, width: 800, height: 600 },
            isOnScreen: true,
            minimized: false,
          },
          {
            windowId: 9002n,
            pid: 200,
            appName: '1Password',
            title: 'Vault',
            bounds: { x: 0, y: 0, width: 600, height: 500 },
            isOnScreen: true,
            minimized: false,
          },
        ].filter((w) => input.pid === undefined || w.pid === input.pid),
      }),
    ),
    getWindowState: vi.fn(() =>
      Promise.resolve({
        pid: 100,
        windowId: 9001n,
        snapshotId: 's00000001',
        appName: 'Finder',
        windowTitle: 'Documents',
        treeMarkdown: '[1] button "New Folder"',
        elements: [
          {
            elementIndex: 1n,
            elementToken: 's00000001:1',
            role: 'AXButton',
            depth: 1,
            label: 'New Folder',
            value: undefined,
            enabled: true,
            isPassword: false,
            actions: ['AXPress'],
          },
          {
            elementIndex: 2n,
            elementToken: 's00000001:2',
            role: 'AXTextField',
            depth: 1,
            label: 'PIN',
            value: 'super-secret-pin',
            enabled: true,
            isPassword: true,
            actions: [],
          },
        ],
        returnedElementCount: 2n,
        totalElementCount: 2n,
        screenshotWidth: 800,
        screenshotHeight: 600,
        screenshotMimeType: 'image/png',
        screenshotFrameValid: true,
        images: [{ mimeType: 'image/png', dataBase64: 'iVBORw0KGgo=' }],
      }),
    ),
    getDesktopState: vi.fn(() =>
      Promise.resolve({
        isError: false,
        text: '',
        images: [{ mimeType: 'image/png', dataBase64: 'ZGVza3RvcA==' }],
      }),
    ),
    click: clickMock,
    callTool: callToolMock,
    typeText: vi.fn(() =>
      Promise.resolve({
        isError: false,
        text: 'typed',
        images: [],
        structuredJson: JSON.stringify({
          effect: 'unverifiable',
          route: 'synthetic_events',
          delivery: { mode: 'background' },
        }),
      }),
    ),
    pressKey: vi.fn(() =>
      Promise.resolve({
        isError: false,
        text: 'pressed',
        images: [],
      }),
    ),
    hotkey: vi.fn(() =>
      Promise.resolve({
        isError: false,
        text: 'hotkey',
        images: [],
      }),
    ),
    scroll: vi.fn(() =>
      Promise.resolve({
        isError: false,
        text: 'scrolled',
        images: [],
      }),
    ),
    drag: vi.fn(() =>
      Promise.resolve({
        isError: false,
        text: 'dragged',
        images: [],
      }),
    ),
    shutdown: vi.fn(() => Promise.resolve(undefined)),
    uniffiDestroy: vi.fn(),
  };

  const sdk = {
    CuaDriver: {
      create: vi.fn(() => driverInstance),
    },
    currentMacOsPermissionStatus: vi.fn(() => ({
      accessibility: overrides?.accessibility ?? true,
      screenRecording: overrides?.screenRecording ?? true,
    })),
    ListAppsInput: { new: (x: unknown) => x },
    ListWindowsInput: { new: (x: unknown) => x },
    GetWindowStateInput: { new: (x: unknown) => x },
    GetDesktopStateInput: { new: (x: unknown) => x },
    ClickInput: { new: (x: unknown) => x },
    TypeTextInput: { new: (x: unknown) => x },
    PressKeyInput: { new: (x: unknown) => x },
    HotkeyInput: { new: (x: unknown) => x },
    ScrollInput: { new: (x: unknown) => x },
    DragInput: { new: (x: unknown) => x },
    ActionTarget: {
      Window: { new: (x: unknown) => ({ tag: 'Window', inner: x }) },
      Desktop: { new: (x: unknown) => ({ tag: 'Desktop', inner: x }) },
    },
    ClickPosition: {
      Element: { new: (x: unknown) => ({ tag: 'Element', inner: x }) },
      Coordinates: { new: (x: unknown) => ({ tag: 'Coordinates', inner: x }) },
    },
    ActionEffect,
    ActionRoute,
    ActionDeliveryMode,
    ActionCommit,
    ActionEvidenceKind,
    InputDeliveryMode,
    ClickButton,
    ScrollDirection,
  };

  return { sdk, driverInstance, clickMock, callToolMock };
}

describe('computer-safety guardrails', () => {
  it('blocks L3 password managers and OS security prompts by app name, bundle ID, or window title', () => {
    expect(checkL3BlockedApp({ appName: '1Password' }).blocked).toBe(true);
    expect(checkL3BlockedApp({ appName: 'Keychain Access' }).blocked).toBe(
      true,
    );
    expect(checkL3BlockedApp({ appName: 'Bitwarden' }).blocked).toBe(true);
    expect(checkL3BlockedApp({ appName: 'KeePassXC' }).blocked).toBe(true);
    expect(checkL3BlockedApp({ appName: 'Dashlane' }).blocked).toBe(true);
    expect(checkL3BlockedApp({ appName: 'LastPass' }).blocked).toBe(true);
    expect(
      checkL3BlockedApp({ bundleId: 'com.apple.SecurityAgent' }).blocked,
    ).toBe(true);
    expect(
      checkL3BlockedApp({ bundleId: 'com.apple.CoreServicesUIAgent' }).blocked,
    ).toBe(true);
    expect(
      checkL3BlockedApp({ bundleId: 'com.apple.UserNotificationCenter' })
        .blocked,
    ).toBe(true);
    expect(
      checkL3BlockedApp({ windowTitle: 'os_security_prompt dialog' }).blocked,
    ).toBe(true);

    expect(
      checkL3BlockedApp({ appName: 'Finder', bundleId: 'com.apple.finder' })
        .blocked,
    ).toBe(false);
  });

  it('blocks cross-platform destructive hotkeys while allowing benign macOS Cmd+L', () => {
    expect(normalizeKeyCombo(['Command', 'Q'])).toBe('cmd+q');
    expect(checkBlockedHotkeyCombo(['Cmd', 'Q'], 'darwin').blocked).toBe(true);
    expect(
      checkBlockedHotkeyCombo(['Cmd', 'Ctrl', 'Q'], 'darwin').blocked,
    ).toBe(true);
    expect(
      checkBlockedHotkeyCombo(['Command', 'Shift', 'Q'], 'darwin').blocked,
    ).toBe(true);
    expect(
      checkBlockedHotkeyCombo(['Cmd', 'Option', 'Esc'], 'darwin').blocked,
    ).toBe(true);
    expect(
      checkBlockedHotkeyCombo(['Cmd', 'Shift', 'Delete'], 'darwin').blocked,
    ).toBe(true);
    expect(checkBlockedHotkeyCombo(['Alt', 'F4'], 'darwin').blocked).toBe(true);
    expect(checkBlockedHotkeyCombo(['Win', 'L'], 'darwin').blocked).toBe(true);
    expect(
      checkBlockedHotkeyCombo(['Ctrl', 'Shift', 'Esc'], 'darwin').blocked,
    ).toBe(true);

    // Benign on macOS
    expect(checkBlockedHotkeyCombo(['Cmd', 'L'], 'darwin').blocked).toBe(false);
    expect(checkBlockedHotkeyCombo(['Cmd', 'C'], 'darwin').blocked).toBe(false);
    // Win+L / Meta+L blocked on win32 and conservatively when platform is unknown (null / '')
    expect(checkBlockedHotkeyCombo(['Cmd', 'L'], 'win32').blocked).toBe(true);
    expect(checkBlockedHotkeyCombo(['Cmd', 'L'], null).blocked).toBe(true);
    expect(checkBlockedHotkeyCombo(['Cmd', 'L'], '').blocked).toBe(true);
  });

  it('blocks dual-field hotkey bypasses, symbol/hyphen/space/left-right modifier variants, and L3 path/suffix/bundle/ZH variants', () => {
    // Symbol, hyphen, space, comma, and left/right modifier normalization
    expect(normalizeKeyCombo('⌘-Q')).toBe('cmd+q');
    expect(normalizeKeyCombo('CommandLeft Q')).toBe('cmd+q');
    expect(normalizeKeyCombo(['LeftMeta', 'ShiftRight', 'Backspace'])).toBe(
      'cmd+shift+backspace',
    );
    expect(normalizeKeyCombo('Super_L+L')).toBe('cmd+l');
    expect(normalizeKeyCombo('⌘⌥⎋')).toBe('cmd+alt+esc');

    // Dual-field checks: keys only, key+modifiers, and split across both fields
    expect(
      checkBlockedHotkeyFields({ key: 'q', modifiers: ['LeftMeta'] }, 'darwin')
        .blocked,
    ).toBe(true);
    expect(
      checkBlockedHotkeyFields({ keys: ['CommandLeft'], key: 'q' }, 'darwin')
        .blocked,
    ).toBe(true);
    expect(checkBlockedHotkeyFields({ key: '⌘-Q' }, 'darwin').blocked).toBe(
      true,
    );
    expect(
      checkBlockedHotkeyFields({ key: 'F4', modifiers: ['Alt_R'] }, 'darwin')
        .blocked,
    ).toBe(true);
    expect(
      checkBlockedHotkeyFields({ key: 'l', modifiers: ['Super_L'] }, null)
        .blocked,
    ).toBe(true);

    // L3 path/suffix stripping, bundle IDs without trailing-dot bug, EN & ZH variants
    expect(
      normalizeAppNameForPolicy('/Applications/1Password.app').normalized,
    ).toBe('1password');
    expect(
      normalizeAppNameForPolicy('C:\\Program Files\\KeePassXC\\KeePassXC.exe')
        .normalized,
    ).toBe('keepassxc');

    const blockedAppNames = [
      '/Applications/1Password.app',
      'OnePassword',
      'Passwords',
      'System Settings',
      'System Preferences',
      'Enpass',
      'RoboForm',
      'AuthorizationHost',
      'LocalAuthentication',
      '钥匙串访问',
      '密码',
      '系统设置',
      '系统偏好设置',
    ];
    for (const appName of blockedAppNames) {
      expect(
        checkL3BlockedApp({ appName }).blocked,
        `expected appName=${appName} to be L3 blocked`,
      ).toBe(true);
    }

    const blockedBundleIds = [
      'com.1password',
      'com.1password.1password',
      'com.bitwarden',
      'org.keepassxc',
      'com.dashlane',
      'com.lastpass',
      'com.apple.Passwords',
      'com.apple.systempreferences',
      'com.apple.SystemSettings',
      'com.apple.SecurityAgent',
      'com.apple.LocalAuthentication',
      'com.apple.LocalAuthentication.UIAgent',
      'com.apple.authorizationhost',
      'in.sinew.Enpass-Desktop',
      'com.roboform.mac',
    ];
    for (const bundleId of blockedBundleIds) {
      expect(
        checkL3BlockedApp({ bundleId }).blocked,
        `expected bundleId=${bundleId} to be L3 blocked`,
      ).toBe(true);
    }
  });
});

describe('CuaComputerDriver', () => {
  it('reports MIT cua-driver status and honest macOS TCC permission guidance', async () => {
    const { sdk } = createMockCuaSdk({
      accessibility: false,
      screenRecording: true,
    });
    const driver = new CuaComputerDriver({
      platform: 'darwin',
      sdkLoader: () => Promise.resolve(sdk as never),
    });

    const status = await driver.getStatus();
    expect(status.driver).toBe('cua-driver');
    expect(status.driver_version).toBe('0.73.7');
    expect(status.license).toBe('MIT');
    expect(status.embedded).toBe(true);
    expect(status.available).toBe(false);
    expect(status.permissions.accessibility).toBe(false);
    expect(status.permissions.screen_recording).toBe(true);
    expect(status.permissions.guidance.accessibility_settings_url).toBe(
      MACOS_ACCESSIBILITY_SETTINGS_URL,
    );
    expect(status.permissions.guidance.screen_recording_settings_url).toBe(
      MACOS_SCREEN_RECORDING_SETTINGS_URL,
    );
    expect(status.permissions.guidance.message).toContain('Accessibility');
    await driver.dispose();
  });

  it('filters L3 apps from listApps, masks password elements in snapshot, and defaults clicks to background mode', async () => {
    const { sdk, clickMock } = createMockCuaSdk();
    const driver = new CuaComputerDriver({
      platform: 'darwin',
      sdkLoader: () => Promise.resolve(sdk as never),
    });

    const listed = await driver.listApps({});
    const apps = listed.apps as Array<{ name: string }>;
    expect(apps.map((a) => a.name)).toEqual(['Finder']);

    const snap = await driver.captureSnapshot({ app: 'Finder' });
    expect(snap.ok).toBe(true);
    expect(snap.window_id).toBe('9001');
    const elements = snap.elements as Array<{
      label: string;
      value: string | null;
      is_password: boolean;
    }>;
    const pinEl = elements.find((e) => e.label === 'PIN');
    expect(pinEl?.is_password).toBe(true);
    expect(pinEl?.value).toBe('••••••••');

    const res = await driver.executeAction({
      app: 'Finder',
      action: 'click',
      ref: 's00000001:1',
    });
    expect(res.ok).toBe(true);
    expect(res.effect).toBe('confirmed');
    expect(res.delivery_mode).toBe('background');
    expect(clickMock).toHaveBeenCalledWith(
      expect.objectContaining({
        deliveryMode: sdk.InputDeliveryMode.Background,
      }),
    );

    await driver.dispose();
  });

  it('hard-blocks L3 targets, destructive hotkeys, and os_security_prompt refusals', async () => {
    const { sdk } = createMockCuaSdk({
      clickEffect: 4,
      clickError: {
        code: 'os_security_prompt',
        hint: 'Touch ID prompt refused',
      },
    });
    const driver = new CuaComputerDriver({
      platform: 'darwin',
      sdkLoader: () => Promise.resolve(sdk as never),
    });

    await expect(
      driver.executeAction({ app: '1Password', action: 'click', x: 10, y: 10 }),
    ).rejects.toThrow(ComputerSafetyError);

    await expect(
      driver.executeAction({
        app: 'Finder',
        action: 'hotkey',
        keys: ['Cmd', 'Q'],
      }),
    ).rejects.toMatchObject({ code: 'COMPUTER_DANGEROUS_HOTKEY_BLOCKED' });

    // Dual-field bypass attempts via action=press + key/modifiers or split keys+key
    await expect(
      driver.executeAction({
        app: 'Finder',
        action: 'press',
        key: 'q',
        modifiers: ['LeftMeta'],
      }),
    ).rejects.toMatchObject({ code: 'COMPUTER_DANGEROUS_HOTKEY_BLOCKED' });

    await expect(
      driver.executeAction({
        app: 'Finder',
        action: 'hotkey',
        keys: ['CommandLeft'],
        key: 'q',
      }),
    ).rejects.toMatchObject({ code: 'COMPUTER_DANGEROUS_HOTKEY_BLOCKED' });

    await expect(
      driver.executeAction({
        app: 'Finder',
        action: 'press',
        key: '⌘-Q',
      }),
    ).rejects.toMatchObject({ code: 'COMPUTER_DANGEROUS_HOTKEY_BLOCKED' });

    await expect(
      driver.executeAction({
        app: '/Applications/1Password.app',
        action: 'click',
        x: 10,
        y: 10,
      }),
    ).rejects.toMatchObject({ code: 'HARD_BLOCKED_L3' });

    await expect(
      driver.executeAction({
        app: '系统设置',
        action: 'click',
        x: 10,
        y: 10,
      }),
    ).rejects.toMatchObject({ code: 'HARD_BLOCKED_L3' });

    await expect(
      driver.executeAction({
        app: 'Finder',
        action: 'click',
        ref: 's00000001:1',
      }),
    ).rejects.toMatchObject({ code: 'HARD_BLOCKED_L3' });

    await driver.dispose();
  });

  it('registers macos_computer_use on HostBridgeClient and serves computer.* RPCs', async () => {
    const mock = createMockElectronRuntime();
    const wm = new WindowManager(mock.runtime);
    const cdpProxy = new CdpWsProxy(wm);
    await cdpProxy.start();

    const { sdk } = createMockCuaSdk();
    const computerDriver = new CuaComputerDriver({
      platform: 'darwin',
      sdkLoader: () => Promise.resolve(sdk as never),
    });

    const sockets: FakeWebSocket[] = [];
    const client = new HostBridgeClient({
      bridgeUrl: 'ws://127.0.0.1:8765/v1/hosts/bridge',
      hostId: 'host_cua01',
      autoReconnect: false,
      windowManager: wm,
      cdpProxy,
      computerDriver,
      webSocketFactory: (url) => {
        const ws = new FakeWebSocket(url);
        sockets.push(ws);
        return ws;
      },
    });

    client.connect();
    const ws = sockets[0];
    ws?.simulateOpen();

    const regFrame = JSON.parse(ws?.sent[0] ?? '{}') as {
      params: { capabilities: string[] };
    };
    expect(regFrame.params.capabilities).toEqual([
      'webview_browser',
      'macos_computer_use',
    ]);

    ws?.simulateMessage({
      jsonrpc: '2.0',
      id: 'c-1',
      method: 'computer.status',
      params: {},
    });
    await new Promise((r) => setTimeout(r, 10));
    const statusResp = JSON.parse(ws?.sent.at(-1) ?? '{}') as {
      result: { driver: string; license: string };
    };
    expect(statusResp.result.driver).toBe('cua-driver');
    expect(statusResp.result.license).toBe('MIT');

    ws?.simulateMessage({
      jsonrpc: '2.0',
      id: 'c-l3',
      method: 'computer.action',
      params: { app: 'Keychain Access', action: 'click', x: 1, y: 1 },
    });
    await new Promise((r) => setTimeout(r, 10));
    const l3Resp = JSON.parse(ws?.sent.at(-1) ?? '{}') as {
      error: { code: number; message: string };
    };
    expect(l3Resp.error.code).toBe(JSONRPC_SAFETY_BLOCKED);
    expect(l3Resp.error.message).toContain('HARD_BLOCKED_L3');

    client.dispose();
    await computerDriver.dispose();
    await cdpProxy.close();
  });
});
