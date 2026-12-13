import { describe, expect, it, vi } from 'vitest';

import {
  CDP_USER_TYPING_BUSY_CODE,
  CdpWsProxy,
  ElectronDebuggerLease,
} from './cdp-proxy.js';
import {
  AgentInputFocusGuard,
  IME_GUARD_CONSOLE_PREFIX,
  buildImeGuardInjectScript,
  generateImeGuardNonce,
  isCdpMethodInputSensitive,
  parseImeGuardConsoleMessage,
} from './input-focus-guard.js';
import {
  createMockElectronRuntime,
  createMockWebContents,
} from './test-helpers.js';
import { WindowManager } from './window-manager.js';

describe('AgentInputFocusGuard', () => {
  it('marks tab busy during IME composition and throughout cooldown after compositionend', () => {
    let now = 10_000;
    const guard = new AgentInputFocusGuard({
      cooldownMs: 1_500,
      now: () => now,
    });

    expect(guard.getBusyState('btab_ime01').busy).toBe(false);

    guard.setComposing('btab_ime01', true);
    expect(guard.getBusyState('btab_ime01')).toEqual({
      busy: true,
      reason: 'ime_composing',
      retryAfterMs: 1_500,
      composing: true,
    });

    // Even after 10 seconds, active composition stays busy
    now += 10_000;
    expect(guard.getBusyState('btab_ime01').busy).toBe(true);
    expect(guard.getBusyState('btab_ime01').reason).toBe('ime_composing');

    // End composition -> enters 1500ms cooldown window
    guard.setComposing('btab_ime01', false);
    now += 500;
    expect(guard.getBusyState('btab_ime01')).toEqual({
      busy: true,
      reason: 'recent_user_typing',
      retryAfterMs: 1_000,
      composing: false,
    });

    // After cooldown expires -> idle
    now += 1_100;
    expect(guard.getBusyState('btab_ime01').busy).toBe(false);
  });

  it('validates IME console messages with constant-time nonce and rejects forged messages', () => {
    const nonce = generateImeGuardNonce();
    const script = buildImeGuardInjectScript(nonce);
    expect(script).toContain('compositionstart');
    expect(script).toContain('compositionend');

    expect(
      parseImeGuardConsoleMessage(
        `${IME_GUARD_CONSOLE_PREFIX}${nonce}:compositionstart`,
        nonce,
      ),
    ).toEqual({ type: 'compositionstart' });

    expect(
      parseImeGuardConsoleMessage(
        `${IME_GUARD_CONSOLE_PREFIX}wrong-nonce:compositionstart`,
        nonce,
      ),
    ).toBeNull();
    expect(
      parseImeGuardConsoleMessage(
        `${IME_GUARD_CONSOLE_PREFIX}${nonce}:evil`,
        nonce,
      ),
    ).toBeNull();
  });

  it('classifies input-sensitive CDP methods vs read-only CDP methods', () => {
    expect(isCdpMethodInputSensitive('Input.dispatchKeyEvent')).toBe(true);
    expect(isCdpMethodInputSensitive('Input.insertText')).toBe(true);
    expect(isCdpMethodInputSensitive('DOM.focus')).toBe(true);
    expect(isCdpMethodInputSensitive('Page.bringToFront')).toBe(true);
    expect(
      isCdpMethodInputSensitive('Runtime.evaluate', { userGesture: true }),
    ).toBe(true);
    expect(
      isCdpMethodInputSensitive('Runtime.evaluate', { userGesture: false }),
    ).toBe(false);
    expect(isCdpMethodInputSensitive('DOM.getDocument')).toBe(false);
  });

  it('causes CdpWsProxy to return USER_TYPING_BUSY without forwarding input commands to debugger', async () => {
    const guard = new AgentInputFocusGuard({ cooldownMs: 1_500 });
    guard.setComposing('btab_busy01', true);

    const wc = createMockWebContents();
    const sendSpy = vi.spyOn(wc.debugger, 'sendCommand');
    const lease = new ElectronDebuggerLease(wc);
    const proxy = new CdpWsProxy({
      getLease: (id) => (id === 'btab_busy01' ? lease : null),
      listTabIds: () => ['btab_busy01'],
      getUserTypingBusyState: (id) => guard.getBusyState(id),
    });

    await proxy.start();
    const cdpUrl = proxy.getCdpUrl('btab_busy01');

    const ws = new WebSocket(cdpUrl);
    await new Promise<void>((resolve, reject) => {
      ws.addEventListener('open', () => {
        resolve();
      });
      ws.addEventListener('error', () => {
        reject(new Error('WebSocket connection error'));
      });
    });

    const sendRpc = (payload: Record<string, unknown>) =>
      new Promise<Record<string, unknown>>((resolve) => {
        const onMsg = (ev: MessageEvent) => {
          const parsed = JSON.parse(String(ev.data)) as Record<string, unknown>;
          if (parsed.id === payload.id) {
            ws.removeEventListener('message', onMsg);
            resolve(parsed);
          }
        };
        ws.addEventListener('message', onMsg);
        ws.send(JSON.stringify(payload));
      });

    // Input command blocked with -32010 USER_TYPING_BUSY, debugger NOT called
    const busyResp = await sendRpc({
      id: 1,
      method: 'Input.dispatchKeyEvent',
      params: { type: 'keyDown', text: 'a' },
    });
    expect(sendSpy).not.toHaveBeenCalled();
    expect(busyResp.error).toMatchObject({
      code: CDP_USER_TYPING_BUSY_CODE,
      data: {
        error_code: 'USER_TYPING_BUSY',
        reason: 'ime_composing',
        composing: true,
      },
    });

    // Read-only CDP command still succeeds while composing
    const readResp = await sendRpc({
      id: 2,
      method: 'Runtime.evaluate',
      params: { expression: '1+1', userGesture: false },
    });
    expect(readResp.error).toBeUndefined();
    expect(sendSpy).toHaveBeenCalledTimes(1);

    ws.close();
    await proxy.close();
  });

  it('tracks before-input-event on managed WebContentsView tabs in WindowManager', async () => {
    const mock = createMockElectronRuntime();
    const wm = new WindowManager(mock.runtime);
    await wm.createTab({
      browserTabId: 'btab_wm_ime',
      url: 'http://127.0.0.1:4198',
    });

    expect(wm.getUserTypingBusyState('btab_wm_ime').busy).toBe(false);
    const view = mock.createdViews[0];
    expect(view).toBeDefined();
    view?.webContents.emit('before-input-event', {}, { type: 'keyDown' });
    expect(wm.getUserTypingBusyState('btab_wm_ime')).toMatchObject({
      busy: true,
      reason: 'recent_user_typing',
    });
  });
});
