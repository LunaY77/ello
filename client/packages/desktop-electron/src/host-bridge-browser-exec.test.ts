import {
  mkdtempSync,
  mkdirSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';

import { afterEach, describe, expect, it, vi } from 'vitest';

import { DESKTOP_IPC_CHANNELS } from './desktop-ipc.js';
import {
  executeHostBridgeBrowserAction,
  executeHostBridgeBrowserSnapshot,
} from './host-bridge-browser-exec.js';
import { createMockElectronRuntime } from './test-helpers.js';
import { WindowManager, isSensitiveLocalFilePath } from './window-manager.js';

describe('host-bridge-browser-exec (ElectronDebuggerLease CDP)', () => {
  const tempDirs: string[] = [];

  function makeTempDir(prefix: string): string {
    const dir = mkdtempSync(path.join(tmpdir(), prefix));
    tempDirs.push(dir);
    return dir;
  }

  afterEach(() => {
    vi.useRealTimers();
    while (tempDirs.length > 0) {
      const dir = tempDirs.pop();
      if (dir) rmSync(dir, { recursive: true, force: true });
    }
  });

  async function setupTab(options?: {
    tabId?: string;
    url?: string;
    homeDir?: string;
    elloHome?: string;
  }) {
    const mock = createMockElectronRuntime();
    const windowManager = new WindowManager(mock.runtime, {
      ...(options?.homeDir ? { homeDirectory: options.homeDir } : {}),
      ...(options?.elloHome ? { elloHome: options.elloHome } : {}),
    });
    await windowManager.createMainWindow({ appUrl: 'http://127.0.0.1:4198' });
    const tabId = options?.tabId ?? 'btab_cdp01';
    await windowManager.createTab({
      browserTabId: tabId,
      profileId: 'default',
      url: options?.url ?? 'https://example.com/app',
    });
    const tabWc = mock.createdViews[0]?.webContents;
    if (!tabWc) {
      throw new Error('Expected created tab WebContents');
    }
    return { mock, windowManager, tabId, tabWc };
  }

  it('executes scroll with direction, amount, and value over CDP mouseWheel and returns truthful output', async () => {
    const { windowManager, tabId, tabWc } = await setupTab();
    tabWc.mockDebugger.setCommandResponder((method, params) => {
      if (method === 'Runtime.evaluate') {
        const expr =
          typeof params?.expression === 'string' ? params.expression : '';
        if (expr.includes('beforeWindowX') && !expr.includes('canScrollSelf')) {
          return {
            result: {
              value: {
                ok: true,
                x: 640,
                y: 400,
                hasTarget: false,
                beforeTargetX: 0,
                beforeTargetY: 0,
                beforeWindowX: 0,
                beforeWindowY: 0,
              },
            },
          };
        }
        return {
          result: {
            value: { url: 'https://example.com/app', title: 'App' },
          },
        };
      }
      return {};
    });

    const res1 = await executeHostBridgeBrowserAction(
      { windowManager },
      {
        action: 'scroll',
        extra_args: { direction: 'up', amount: 650 },
      },
      tabId,
    );
    expect(res1.ok).toBe(true);
    expect(res1.output).toBe('Scrolled up 650px');
    expect(
      tabWc.mockDebugger.commands.some(
        (c) =>
          c.method === 'Input.dispatchMouseEvent' &&
          c.params?.type === 'mouseWheel' &&
          c.params.deltaX === 0 &&
          c.params.deltaY === -650,
      ),
    ).toBe(true);

    // Value syntax: "left 300"
    tabWc.mockDebugger.commands.length = 0;
    const res2 = await executeHostBridgeBrowserAction(
      { windowManager },
      { action: 'scroll', value: 'left 300' },
      tabId,
    );
    expect(res2.ok).toBe(true);
    expect(res2.output).toBe('Scrolled left 300px');
    expect(
      tabWc.mockDebugger.commands.some(
        (c) =>
          c.method === 'Input.dispatchMouseEvent' &&
          c.params?.type === 'mouseWheel' &&
          c.params.deltaX === -300 &&
          c.params.deltaY === 0,
      ),
    ).toBe(true);

    // Invalid direction fails closed
    const badRes = await executeHostBridgeBrowserAction(
      { windowManager },
      { action: 'scroll', extra_args: { direction: 'diagonal', amount: 100 } },
      tabId,
    );
    expect(badRes.ok).toBe(false);
    expect(badRes.error_code).toBe('INVALID_PARAMS');
    expect(windowManager.getLease(tabId)?.refCount).toBe(0);
  });

  it('executes hover via CDP Input.dispatchMouseEvent at element coordinates and emits cursor', async () => {
    const { mock, windowManager, tabId, tabWc } = await setupTab();
    tabWc.mockDebugger.setCommandResponder((method) => {
      if (method === 'Runtime.evaluate') {
        return {
          result: {
            value: { ok: true, x: 312, y: 188, label: '#menu-trigger' },
          },
        };
      }
      return {};
    });

    const res = await executeHostBridgeBrowserAction(
      { windowManager },
      { action: 'hover', selector: '#menu-trigger' },
      tabId,
    );
    expect(res.ok).toBe(true);
    expect(res.output).toBe('Hovered #menu-trigger');
    expect(
      tabWc.mockDebugger.commands.some(
        (c) =>
          c.method === 'Input.dispatchMouseEvent' &&
          c.params?.type === 'mouseMoved' &&
          c.params.x === 312 &&
          c.params.y === 188,
      ),
    ).toBe(true);
    const mainWc = mock.getMainWebContents();
    expect(
      mainWc?.sentMessages.some(
        (m) =>
          m.channel === DESKTOP_IPC_CHANNELS.eventAgentCursor &&
          (m.args[0] as { action: string; x: number; y: number }).action ===
            'hover' &&
          (m.args[0] as { x: number }).x === 312,
      ),
    ).toBe(true);
    expect(windowManager.getLease(tabId)?.refCount).toBe(0);
  });

  it('enforces fail-closed focus validation for press and dispatches real CDP key chords', async () => {
    const { windowManager, tabId, tabWc } = await setupTab();

    // 1. No focused element -> MUST fail closed (never fall back to document.body)
    tabWc.mockDebugger.setCommandResponder((method) => {
      if (method === 'Runtime.evaluate') {
        return {
          result: {
            value: {
              ok: false,
              error_code: 'FOCUS_TARGET_MISSING',
              error_message: 'No focused element for press action',
            },
          },
        };
      }
      return {};
    });
    const noFocusRes = await executeHostBridgeBrowserAction(
      { windowManager },
      { action: 'press', key: 'Enter' },
      tabId,
    );
    expect(noFocusRes.ok).toBe(false);
    expect(noFocusRes.error_code).toBe('FOCUS_TARGET_MISSING');
    expect(
      tabWc.mockDebugger.commands.some(
        (c) => c.method === 'Input.dispatchKeyEvent',
      ),
    ).toBe(false);

    // 2. Valid focused element with chord "Control+a" -> real modifier down, keyDown with commands, keyUp, modifier up
    tabWc.mockDebugger.commands.length = 0;
    tabWc.mockDebugger.setCommandResponder((method, params) => {
      if (method === 'Runtime.evaluate') {
        const expr =
          typeof params?.expression === 'string' ? params.expression : '';
        if (expr.includes('printCountBefore')) {
          return {
            result: {
              value: {
                ok: true,
                x: 50,
                y: 40,
                label: '#input',
                printCountBefore: 0,
              },
            },
          };
        }
        return {
          result: {
            value: {
              url: 'https://example.com/app',
              title: 'App',
              printCount: 0,
            },
          },
        };
      }
      return {};
    });

    const chordRes = await executeHostBridgeBrowserAction(
      { windowManager },
      { action: 'press', selector: '#input', key: 'Control+a' },
      tabId,
    );
    expect(chordRes.ok).toBe(true);
    expect(chordRes.output).toBe('Pressed Control+a');
    const keyEvents = tabWc.mockDebugger.commands.filter(
      (c) => c.method === 'Input.dispatchKeyEvent',
    );
    expect(keyEvents).toHaveLength(4);
    expect(keyEvents[0]?.params).toMatchObject({
      type: 'rawKeyDown',
      key: 'Control',
      code: 'ControlLeft',
      modifiers: 2,
    });
    expect(keyEvents[1]?.params).toMatchObject({
      type: 'rawKeyDown',
      key: 'a',
      code: 'KeyA',
      windowsVirtualKeyCode: 65,
      modifiers: 2,
      commands: ['selectAll'],
    });
    expect(keyEvents[2]?.params).toMatchObject({
      type: 'keyUp',
      key: 'a',
      code: 'KeyA',
    });
    expect(keyEvents[3]?.params).toMatchObject({
      type: 'keyUp',
      key: 'Control',
      code: 'ControlLeft',
      modifiers: 0,
    });
  });

  it('executes React-compatible select over CDP and fails closed when option is missing', async () => {
    const { windowManager, tabId, tabWc } = await setupTab();
    let capturedSelectScript = '';
    tabWc.mockDebugger.setCommandResponder((method, params) => {
      if (method === 'Runtime.evaluate') {
        const expr =
          typeof params?.expression === 'string' ? params.expression : '';
        if (expr.includes('HTMLSelectElement.prototype')) {
          capturedSelectScript = expr;
          return {
            result: {
              value: {
                ok: true,
                output: 'Selected pro',
                cursor: { x: 80, y: 120, label: '#plan' },
                printCountBefore: 0,
              },
            },
          };
        }
        return {
          result: {
            value: {
              url: 'https://example.com/app',
              title: 'App',
              printCount: 0,
            },
          },
        };
      }
      return {};
    });

    const okRes = await executeHostBridgeBrowserAction(
      { windowManager },
      { action: 'select', selector: '#plan', value: 'pro' },
      tabId,
    );
    expect(okRes.ok).toBe(true);
    expect(okRes.output).toBe('Selected pro');
    expect(capturedSelectScript).toContain('HTMLSelectElement.prototype');
    expect(capturedSelectScript).toContain("new Event('input'");
    expect(capturedSelectScript).toContain("new Event('change'");

    tabWc.mockDebugger.setCommandResponder((method) => {
      if (method === 'Runtime.evaluate') {
        return {
          result: {
            value: {
              ok: false,
              error_code: 'OPTION_NOT_FOUND',
              error_message: 'Option not found: ghost',
            },
          },
        };
      }
      return {};
    });
    const missingRes = await executeHostBridgeBrowserAction(
      { windowManager },
      { action: 'select', selector: '#plan', value: 'ghost' },
      tabId,
    );
    expect(missingRes.ok).toBe(false);
    expect(missingRes.error_code).toBe('OPTION_NOT_FOUND');
  });

  it('handles JS modal dialogs via CDP Page.handleJavaScriptDialog with promptText and dialog-hold non-deadlock', async () => {
    const { windowManager, tabId, tabWc } = await setupTab();
    const lease = windowManager.getLease(tabId);
    expect(lease).not.toBeNull();

    // Clicking a button opens a prompt dialog while Input.dispatchMouseEvent is pending.
    tabWc.mockDebugger.setCommandResponder((method, params) => {
      if (method === 'Runtime.evaluate') {
        return {
          result: {
            value: {
              ok: true,
              x: 120,
              y: 80,
              label: '#prompt-btn',
              printCountBefore: 0,
            },
          },
        };
      }
      if (
        method === 'Input.dispatchMouseEvent' &&
        params?.type === 'mouseReleased'
      ) {
        tabWc.mockDebugger.emitEvent('Page.javascriptDialogOpening', {
          type: 'prompt',
          message: 'Enter confirmation token',
          defaultPrompt: '',
        });
        // Simulate Chromium suspending mouseReleased until dialog is handled.
        return new Promise(() => undefined);
      }
      return {};
    });

    const clickRes = await executeHostBridgeBrowserAction(
      { windowManager },
      { action: 'click', selector: '#prompt-btn' },
      tabId,
    );
    expect(clickRes.ok).toBe(true);
    expect(clickRes.dialogs).toEqual(['prompt: Enter confirmation token']);
    // Dialog hold keeps the lease attached until action: "dialog" resolves it.
    expect(lease?.refCount).toBe(1);

    // Follow-up dialog action MUST NOT call Runtime.evaluate and MUST send Page.handleJavaScriptDialog with promptText.
    tabWc.mockDebugger.commands.length = 0;
    tabWc.mockDebugger.setCommandResponder((method) => {
      if (method === 'Page.handleJavaScriptDialog') {
        tabWc.mockDebugger.emitEvent('Page.javascriptDialogClosed', {
          result: true,
        });
        return {};
      }
      return {};
    });

    const dlgRes = await executeHostBridgeBrowserAction(
      { windowManager },
      {
        action: 'dialog',
        value: 'accept',
        extra_args: { prompt_text: 'CONFIRMED-42' },
      },
      tabId,
    );
    expect(dlgRes.ok).toBe(true);
    expect(dlgRes.output).toBe('Accepted dialog');
    expect(
      tabWc.mockDebugger.commands.some((c) => c.method === 'Runtime.evaluate'),
    ).toBe(false);
    expect(tabWc.mockDebugger.commands).toContainEqual({
      method: 'Page.handleJavaScriptDialog',
      params: { accept: true, promptText: 'CONFIRMED-42' },
    });
    expect(lease?.refCount).toBe(0);

    // No active dialog fails closed with NO_ACTIVE_DIALOG
    tabWc.mockDebugger.setCommandResponder((method) => {
      if (method === 'Page.handleJavaScriptDialog') {
        throw new Error('No dialog is showing');
      }
      return {};
    });
    const noDlgRes = await executeHostBridgeBrowserAction(
      { windowManager },
      { action: 'dialog', value: 'dismiss' },
      tabId,
    );
    expect(noDlgRes.ok).toBe(false);
    expect(noDlgRes.error_code).toBe('NO_ACTIVE_DIALOG');
  });

  it('supports CDP upload (direct input & file chooser intercept) and blocks sensitive local files and symlinks', async () => {
    const fakeHome = makeTempDir('ello-upload-home-');
    const fakeElloHome = path.join(fakeHome, '.ello');
    const safeDir = makeTempDir('ello-upload-safe-');
    mkdirSync(path.join(fakeHome, '.ssh'), { recursive: true });
    mkdirSync(path.join(fakeHome, '.aws'), { recursive: true });
    mkdirSync(path.join(fakeHome, 'Library', 'Keychains'), { recursive: true });
    mkdirSync(path.join(fakeElloHome, 'run'), { recursive: true });

    const safeFile = path.join(safeDir, 'report.pdf');
    writeFileSync(safeFile, 'pdf-content', 'utf8');
    const sshKey = path.join(fakeHome, '.ssh', 'id_rsa');
    writeFileSync(sshKey, 'secret-key', 'utf8');
    const awsCreds = path.join(fakeHome, '.aws', 'credentials');
    writeFileSync(awsCreds, 'aws-secret', 'utf8');
    const keychainDb = path.join(
      fakeHome,
      'Library',
      'Keychains',
      'login.keychain-db',
    );
    writeFileSync(keychainDb, 'keychain', 'utf8');
    const elloDb = path.join(fakeElloHome, 'ello.db');
    writeFileSync(elloDb, 'sqlite', 'utf8');
    const apiToken = path.join(fakeElloHome, 'run', 'api.token');
    writeFileSync(apiToken, 'token', 'utf8');
    const connectorKey = path.join(fakeElloHome, 'connector.key');
    writeFileSync(connectorKey, 'key', 'utf8');
    const symlinkToSsh = path.join(safeDir, 'innocent.txt');
    symlinkSync(sshKey, symlinkToSsh);

    const { windowManager, tabId, tabWc } = await setupTab({
      homeDir: fakeHome,
      elloHome: fakeElloHome,
    });

    // 1. Every sensitive path + symlink-to-sensitive MUST fail closed with PATH_ACCESS_DENIED before DOM.setFileInputFiles
    for (const blockedPath of [
      sshKey,
      awsCreds,
      keychainDb,
      elloDb,
      apiToken,
      connectorKey,
      symlinkToSsh,
    ]) {
      tabWc.mockDebugger.commands.length = 0;
      const denied = await executeHostBridgeBrowserAction(
        { windowManager },
        { action: 'upload', selector: 'input[type=file]', value: blockedPath },
        tabId,
      );
      expect(denied.ok, `Expected upload to reject ${blockedPath}`).toBe(false);
      expect(denied.error_code).toBe('PATH_ACCESS_DENIED');
      expect(
        tabWc.mockDebugger.commands.some(
          (c) => c.method === 'DOM.setFileInputFiles',
        ),
      ).toBe(false);
    }

    // 2. Empty upload value returns HandoffDetector-compatible file_picker signal
    const handoffRes = await executeHostBridgeBrowserAction(
      { windowManager },
      { action: 'upload', selector: 'input[type=file]' },
      tabId,
    );
    expect(handoffRes.ok).toBe(false);
    expect(handoffRes.error_code).toBe('FILE_CHOOSER_HANDOFF_REQUIRED');
    expect(handoffRes.signals).toMatchObject({
      file_chooser_opened: true,
      handoff_category: 'file_picker',
    });

    // 3. Direct <input type="file"> path -> DOM.describeNode + DOM.setFileInputFiles
    tabWc.mockDebugger.commands.length = 0;
    tabWc.mockDebugger.setCommandResponder((method, params) => {
      if (method === 'Runtime.evaluate' && params?.returnByValue === true) {
        return {
          result: {
            value: {
              ok: true,
              kind: 'file_input',
              multiple: false,
              label: '#file',
            },
          },
        };
      }
      if (method === 'Runtime.evaluate' && params?.returnByValue === false) {
        return { result: { objectId: 'obj-file-1' } };
      }
      if (method === 'DOM.describeNode') {
        return { node: { backendNodeId: 77 } };
      }
      return {};
    });

    const directRes = await executeHostBridgeBrowserAction(
      { windowManager },
      { action: 'upload', selector: '#file', value: safeFile },
      tabId,
    );
    expect(directRes.ok).toBe(true);
    expect(directRes.output).toContain('Uploaded 1 file(s)');
    const setFilesCmd = tabWc.mockDebugger.commands.find(
      (c) => c.method === 'DOM.setFileInputFiles',
    );
    expect(setFilesCmd?.params?.backendNodeId).toBe(77);
    expect((setFilesCmd?.params?.files as string[])[0]).toContain('report.pdf');

    // 4. Custom button trigger -> Page.setInterceptFileChooserDialog(true) -> Page.fileChooserOpened -> DOM.setFileInputFiles -> reset(false)
    tabWc.mockDebugger.commands.length = 0;
    tabWc.mockDebugger.setCommandResponder((method, params) => {
      if (method === 'Runtime.evaluate' && params?.returnByValue === true) {
        return {
          result: {
            value: {
              ok: true,
              kind: 'trigger',
              x: 200,
              y: 150,
              label: '#upload-btn',
            },
          },
        };
      }
      if (
        method === 'Input.dispatchMouseEvent' &&
        params?.type === 'mouseReleased'
      ) {
        queueMicrotask(() => {
          tabWc.mockDebugger.emitEvent('Page.fileChooserOpened', {
            backendNodeId: 88,
            mode: 'selectSingle',
          });
        });
      }
      return {};
    });

    const chooserRes = await executeHostBridgeBrowserAction(
      { windowManager },
      { action: 'upload', selector: '#upload-btn', value: safeFile },
      tabId,
    );
    expect(chooserRes.ok).toBe(true);
    expect(chooserRes.output).toContain('via file chooser');
    expect(tabWc.mockDebugger.commands).toContainEqual({
      method: 'Page.setInterceptFileChooserDialog',
      params: { enabled: true },
    });
    expect(tabWc.mockDebugger.commands).toContainEqual({
      method: 'Page.setInterceptFileChooserDialog',
      params: { enabled: false },
    });
    expect(
      tabWc.mockDebugger.commands.find(
        (c) => c.method === 'DOM.setFileInputFiles',
      )?.params?.backendNodeId,
    ).toBe(88);
    expect(windowManager.getLease(tabId)?.refCount).toBe(0);
  });

  it('collects real effects.* (console_errors, downloads with bot attribution, new_tab_ids, blocked_print) and recovers from DevTools detach', async () => {
    const { windowManager, tabId, tabWc } = await setupTab();
    let evalAttempts = 0;

    tabWc.mockDebugger.setCommandResponder((method, params) => {
      if (method === 'Runtime.evaluate') {
        const expr =
          typeof params?.expression === 'string' ? params.expression : '';
        if (
          expr.includes('printCountBefore') &&
          !expr.includes('printCount:')
        ) {
          return { result: { value: 0 } };
        }
        if (expr.includes('printCount:')) {
          return {
            result: {
              value: {
                url: 'https://example.com/app',
                title: 'App',
                printCount: 1,
              },
            },
          };
        }
        evalAttempts += 1;
        if (evalAttempts === 1) {
          // Simulate external DevTools detach mid-command -> triggers single automatic re-attach recovery
          tabWc.mockDebugger.emitDetach('replaced_with_devtools');
          throw new Error('Debugger lease is not active');
        }
        // On retry, emit real CDP effects
        tabWc.mockDebugger.emitEvent('Runtime.consoleAPICalled', {
          type: 'error',
          args: [{ value: 'TypeError: broken widget' }],
        });
        tabWc.mockDebugger.emitEvent('Log.entryAdded', {
          entry: { level: 'error', text: 'Failed to load resource: 500' },
        });
        tabWc.mockDebugger.emitEvent('Browser.downloadWillBegin', {
          url: 'https://example.com/files/export.csv',
          suggestedFilename: 'export.csv',
        });
        tabWc.mockDebugger.emitEvent('Page.windowOpen', {
          url: 'https://example.com/popup',
        });
        return { result: { value: 'eval-recovered-ok' } };
      }
      return {};
    });

    const res = await executeHostBridgeBrowserAction(
      { windowManager },
      {
        action: 'eval',
        value: 'window.print(); "eval-recovered-ok"',
        initiated_by_bot_id: 'bot_alpha',
        initiated_by_bot_name: '@AlphaBot',
      },
      tabId,
    );
    expect(res.ok).toBe(true);
    expect(res.output).toBe('eval-recovered-ok');
    expect(evalAttempts).toBe(2);
    expect(res.console_errors).toEqual([
      'TypeError: broken widget',
      'Failed to load resource: 500',
    ]);
    expect(res.downloads).toEqual([
      {
        filename: 'export.csv',
        url: 'https://example.com/files/export.csv',
        initiated_by_bot_id: 'bot_alpha',
        initiated_by_bot_name: 'AlphaBot',
      },
    ]);
    expect(res.new_tab_ids).toEqual(['https://example.com/popup']);
    expect(res.blocked_print).toBe(true);
    expect(res.signals).toMatchObject({
      blocked_print: true,
      handoff_category: 'native_dialog_print',
    });
    expect(windowManager.getLease(tabId)?.refCount).toBe(0);
  });

  it('supports screenshot --selector region clip capture and serializes concurrent actions on the same tab', async () => {
    const { windowManager, tabId, tabWc } = await setupTab();

    // 1. Region screenshot via CDP clip
    tabWc.mockDebugger.setCommandResponder((method) => {
      if (method === 'Runtime.evaluate') {
        return {
          result: {
            value: {
              ok: true,
              rect: { x: 20, y: 40, width: 320, height: 180 },
              url: 'https://example.com/app',
              title: 'App',
            },
          },
        };
      }
      if (method === 'Page.captureScreenshot') {
        return { data: Buffer.from('region-png').toString('base64') };
      }
      return {};
    });

    const shotRes = await executeHostBridgeBrowserAction(
      { windowManager },
      { action: 'screenshot', selector: '#hero-card' },
      tabId,
    );
    expect(shotRes.ok).toBe(true);
    expect(shotRes.output).toBe(
      `data:image/png;base64,${Buffer.from('region-png').toString('base64')}`,
    );
    expect(tabWc.mockDebugger.commands).toContainEqual({
      method: 'Page.captureScreenshot',
      params: {
        format: 'png',
        clip: { x: 20, y: 40, width: 320, height: 180, scale: 1 },
      },
    });
    // Offscreen hidden tab applied 1280x800 metrics override and cleared it in finally
    expect(tabWc.mockDebugger.commands).toContainEqual({
      method: 'Emulation.setDeviceMetricsOverride',
      params: {
        width: 1280,
        height: 800,
        deviceScaleFactor: 1,
        mobile: false,
      },
    });
    expect(tabWc.mockDebugger.commands).toContainEqual({
      method: 'Emulation.clearDeviceMetricsOverride',
      params: undefined,
    });

    // 2. Concurrent actions on the same tab run strictly sequentially without overlapping
    const timeline: string[] = [];
    let releaseFirst!: () => void;
    const firstGate = new Promise<void>((resolve) => {
      releaseFirst = resolve;
    });
    let callIndex = 0;
    tabWc.mockDebugger.setCommandResponder(async (method) => {
      if (method === 'Runtime.evaluate') {
        callIndex += 1;
        const current = callIndex;
        timeline.push(`start-${String(current)}`);
        if (current === 1) {
          await firstGate;
        }
        timeline.push(`end-${String(current)}`);
        return {
          result: {
            value: {
              snapshot: `snap-${String(current)}`,
              url: 'https://example.com/app',
              title: 'App',
              refCount: 0,
            },
          },
        };
      }
      return {};
    });

    const p1 = executeHostBridgeBrowserSnapshot({ windowManager }, {}, tabId);
    const p2 = executeHostBridgeBrowserSnapshot({ windowManager }, {}, tabId);
    await vi.waitFor(() => {
      expect(timeline).toEqual(['start-1']);
    });
    releaseFirst();
    const [r1, r2] = await Promise.all([p1, p2]);
    expect(r1.snapshot).toBe('snap-1');
    expect(r2.snapshot).toBe('snap-2');
    expect(timeline).toEqual(['start-1', 'end-1', 'start-2', 'end-2']);
    expect(windowManager.getLease(tabId)?.refCount).toBe(0);
  });

  it('never deadlocks an offscreen tab when a JS modal dialog opens or ACTION_TIMEOUT fires while clearDeviceMetricsOverride hangs', async () => {
    const { windowManager, tabId, tabWc } = await setupTab();
    const lease = windowManager.getLease(tabId);
    expect(lease).not.toBeNull();

    // 1. Offscreen click opens JS modal dialog; Chromium hangs Emulation.clearDeviceMetricsOverride while dialog is open.
    tabWc.mockDebugger.setCommandResponder((method, params) => {
      if (method === 'Runtime.evaluate') {
        return {
          result: {
            value: {
              ok: true,
              x: 100,
              y: 80,
              label: '#open-alert',
              printCountBefore: 0,
            },
          },
        };
      }
      if (
        method === 'Input.dispatchMouseEvent' &&
        params?.type === 'mousePressed'
      ) {
        tabWc.mockDebugger.emitEvent('Page.javascriptDialogOpening', {
          type: 'alert',
          message: 'offscreen-modal',
          defaultPrompt: '',
        });
        return new Promise(() => undefined);
      }
      if (method === 'Emulation.clearDeviceMetricsOverride') {
        // Simulates Chromium InspectorEmulationAgent blocking indefinitely while modal dialog pauses main thread.
        return new Promise(() => undefined);
      }
      if (method === 'Page.handleJavaScriptDialog') {
        tabWc.mockDebugger.emitEvent('Page.javascriptDialogClosed', {
          result: true,
        });
        return {};
      }
      return {};
    });

    const clickRes = await executeHostBridgeBrowserAction(
      { windowManager },
      { action: 'click', selector: '#open-alert', timeout_ms: 300 },
      tabId,
    );
    expect(clickRes.ok).toBe(true);
    expect(clickRes.dialogs).toEqual(['alert: offscreen-modal']);
    // Must have skipped Emulation.clearDeviceMetricsOverride while modal dialog is open.
    expect(
      tabWc.mockDebugger.commands.some(
        (c) => c.method === 'Emulation.clearDeviceMetricsOverride',
      ),
    ).toBe(false);
    // Only the hb-dialog-hold consumer remains; the click consumer was released cleanly.
    expect(lease?.refCount).toBe(1);

    // Subsequent action: "dialog" MUST run immediately through serializeTabAction without deadlocking.
    const dlgRes = await executeHostBridgeBrowserAction(
      { windowManager },
      { action: 'dialog', value: 'accept', timeout_ms: 300 },
      tabId,
    );
    expect(dlgRes.ok).toBe(true);
    expect(dlgRes.output).toBe('Accepted dialog');
    expect(lease?.refCount).toBe(0);

    // 2. Offscreen ACTION_TIMEOUT also skips hanging clearDeviceMetricsOverride and unblocks the tab queue.
    tabWc.mockDebugger.commands.length = 0;
    tabWc.mockDebugger.setCommandResponder((method) => {
      if (method === 'Runtime.evaluate') {
        return new Promise(() => undefined);
      }
      if (method === 'Emulation.clearDeviceMetricsOverride') {
        return new Promise(() => undefined);
      }
      return {};
    });

    const timedOut = await executeHostBridgeBrowserAction(
      { windowManager },
      { action: 'eval', value: 'while(true){}', timeout_ms: 120 },
      tabId,
    );
    expect(timedOut.ok).toBe(false);
    expect(timedOut.error_code).toBe('ACTION_TIMEOUT');
    expect(
      tabWc.mockDebugger.commands.some(
        (c) => c.method === 'Emulation.clearDeviceMetricsOverride',
      ),
    ).toBe(false);
    expect(lease?.refCount).toBe(0);

    // Follow-up action on the same tab succeeds immediately.
    tabWc.mockDebugger.setCommandResponder((method) => {
      if (method === 'Runtime.evaluate') {
        return { result: { value: { ok: true, output: 'alive' } } };
      }
      return {};
    });
    const followUp = await executeHostBridgeBrowserAction(
      { windowManager },
      { action: 'read', timeout_ms: 300 },
      tabId,
    );
    expect(followUp.ok).toBe(true);
    expect(followUp.output).toBe('alive');
    expect(lease?.refCount).toBe(0);
  });

  it('prevents lease re-acquire and ghost CDP commands when a timed-out action resolves late', async () => {
    const { windowManager, tabId, tabWc } = await setupTab();
    // Make tab visible so offscreen metrics override is not involved.
    windowManager.setTabBounds(tabId, {
      x: 0,
      y: 0,
      width: 1280,
      height: 800,
      visible: true,
    });

    const lease = windowManager.getLease(tabId);
    expect(lease).not.toBeNull();

    let resolveLateMousePressed!: () => void;
    tabWc.mockDebugger.setCommandResponder((method, params) => {
      if (method === 'Runtime.evaluate') {
        return {
          result: {
            value: {
              ok: true,
              x: 140,
              y: 90,
              label: '#slow-btn',
              printCountBefore: 0,
            },
          },
        };
      }
      if (
        method === 'Input.dispatchMouseEvent' &&
        params?.type === 'mousePressed'
      ) {
        return new Promise<Record<string, unknown>>((resolve) => {
          resolveLateMousePressed = () => {
            resolve({});
          };
        });
      }
      return {};
    });

    const res = await executeHostBridgeBrowserAction(
      { windowManager },
      { action: 'click', selector: '#slow-btn', timeout_ms: 120 },
      tabId,
    );
    expect(res.ok).toBe(false);
    expect(res.error_code).toBe('ACTION_TIMEOUT');
    expect(lease?.refCount).toBe(0);
    expect(lease?.isAttached).toBe(false);

    // Resolve the orphaned mousePressed promise AFTER session teardown.
    resolveLateMousePressed();
    await new Promise((resolve) => setTimeout(resolve, 20));

    // Zero lease re-acquire and zero ghost mouseReleased events.
    expect(lease?.refCount).toBe(0);
    expect(lease?.isAttached).toBe(false);
    const ghostReleases = tabWc.mockDebugger.commands.filter(
      (c) =>
        c.method === 'Input.dispatchMouseEvent' &&
        c.params?.type === 'mouseReleased',
    );
    expect(ghostReleases).toHaveLength(0);
  });

  it('blocks extended sensitive paths (~/.claude, ~/.codex, ~/.gemini, TCC, keyrings, Windows DPAPI/Credentials/Vault, NTUSER.DAT)', async () => {
    const fakeHome = makeTempDir('ello-sens-home-');
    const fakeElloHome = path.join(fakeHome, '.ello');
    mkdirSync(path.join(fakeHome, '.claude'), { recursive: true });
    mkdirSync(path.join(fakeHome, '.codex'), { recursive: true });
    mkdirSync(path.join(fakeHome, '.gemini'), { recursive: true });
    mkdirSync(
      path.join(fakeHome, 'Library', 'Application Support', 'com.apple.TCC'),
      { recursive: true },
    );
    mkdirSync(path.join(fakeHome, '.local', 'share', 'keyrings'), {
      recursive: true,
    });

    const blockedFiles = [
      path.join(fakeHome, '.claude', 'settings.json'),
      path.join(fakeHome, '.codex', 'auth.json'),
      path.join(fakeHome, '.gemini', 'oauth_creds.json'),
      path.join(
        fakeHome,
        'Library',
        'Application Support',
        'com.apple.TCC',
        'TCC.db',
      ),
      path.join(fakeHome, '.local', 'share', 'keyrings', 'login.keyring'),
    ];
    for (const file of blockedFiles) {
      writeFileSync(file, 'sensitive', 'utf8');
    }

    const { windowManager, tabId } = await setupTab({
      homeDir: fakeHome,
      elloHome: fakeElloHome,
    });

    for (const file of blockedFiles) {
      const denied = await executeHostBridgeBrowserAction(
        { windowManager },
        { action: 'upload', selector: 'input[type=file]', value: file },
        tabId,
      );
      expect(denied.ok, `Expected upload to deny ${file}`).toBe(false);
      expect(denied.error_code).toBe('PATH_ACCESS_DENIED');
    }

    // Windows simulated DPAPI / Credential Manager / Vault / NTUSER.DAT / agent config paths
    const winHome = 'C:\\Users\\alice';
    const winOpts = {
      platform: 'win32' as const,
      elloHome: 'C:\\Users\\alice\\.ello',
    };
    const blockedWinPaths = [
      'C:\\Users\\alice\\AppData\\Local\\Microsoft\\Credentials\\DFBE70A7E5CC19A398EBF1B96859CE5D',
      'C:\\Users\\alice\\AppData\\Roaming\\Microsoft\\Credentials\\0123456789ABCDEF',
      'C:\\Users\\alice\\AppData\\Roaming\\Microsoft\\Protect\\S-1-5-21\\masterkey',
      'C:\\Users\\alice\\AppData\\Local\\Microsoft\\Vault\\4BF4C442\\Policy.vpol',
      '\\\\?\\C:\\Users\\alice\\AppData\\Local\\Microsoft\\Credentials\\DFBE70A7',
      'C:\\Users\\alice\\NTUSER.DAT',
      'C:\\Users\\alice\\NTUSER.DAT.LOG1',
      'C:\\Users\\alice\\.claude\\settings.json',
      'C:\\Users\\alice\\.codex\\auth.json',
      'C:\\Users\\alice\\.gemini\\settings.json',
    ];
    for (const winPath of blockedWinPaths) {
      expect(
        isSensitiveLocalFilePath(winPath, winHome, winOpts),
        `Expected Windows path ${winPath} to be blocked`,
      ).toBe(true);
    }
    expect(
      isSensitiveLocalFilePath(
        'C:\\Users\\alice\\Documents\\report.pdf',
        winHome,
        winOpts,
      ),
    ).toBe(false);
  });

  it('tracks target and window scroll offsets separately for non-scrollable scroll targets', async () => {
    const { windowManager, tabId, tabWc } = await setupTab();
    let capturedPostScript = '';
    tabWc.mockDebugger.setCommandResponder((method, params) => {
      if (method === 'Runtime.evaluate') {
        const expr =
          typeof params?.expression === 'string' ? params.expression : '';
        if (expr.includes('beforeTargetX') && expr.includes('beforeWindowX')) {
          if (expr.includes('canScrollSelf')) {
            capturedPostScript = expr;
            return {
              result: {
                value: { url: 'https://example.com/app', title: 'App' },
              },
            };
          }
          return {
            result: {
              value: {
                ok: true,
                x: 200,
                y: 300,
                label: '#static-card',
                hasTarget: true,
                beforeTargetX: 0,
                beforeTargetY: 0,
                beforeWindowX: 0,
                beforeWindowY: 450,
              },
            },
          };
        }
      }
      return {};
    });

    const res = await executeHostBridgeBrowserAction(
      { windowManager },
      {
        action: 'scroll',
        selector: '#static-card',
        extra_args: { direction: 'down', amount: 300 },
      },
      tabId,
    );
    expect(res.ok).toBe(true);
    expect(res.output).toBe('Scrolled #static-card down 300px');
    expect(capturedPostScript).toContain('"beforeTargetY":0');
    expect(capturedPostScript).toContain('"beforeWindowY":450');
    expect(capturedPostScript).toContain(
      '(window.scrollY || 0) === args.beforeWindowY',
    );
  });
});
