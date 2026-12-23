import { describe, expect, it } from 'vitest';

import {
  closeWorkbenchSideTab,
  DEFAULT_SESSION_SPLIT_RATIO,
  isImeComposingKeyboardEvent,
  isWorkbenchTabOpen,
  openOrFocusWorkbenchTab,
  shouldHandleSessionSplitShortcut,
  toggleSplitWorkbenchLayout,
} from './session-workbench-helpers';

import { createSinglePaneLayout } from '@/store/workbench-layout';

describe('session-workbench-helpers', () => {
  it('detects IME composition across standard isComposing, Process key, and WebKit keyCode 229', () => {
    expect(isImeComposingKeyboardEvent({ isComposing: true })).toBe(true);
    expect(isImeComposingKeyboardEvent({ key: 'Process' })).toBe(true);
    expect(
      isImeComposingKeyboardEvent({
        nativeEvent: { isComposing: false },
        ...({ keyCode: 229 } as object),
      }),
    ).toBe(true);
    expect(isImeComposingKeyboardEvent({ isComposing: false, key: '\\' })).toBe(
      false,
    );
  });

  it('guards split shortcut against repeat, IME, modifiers, and disconnected roots', () => {
    const makeEvent = (overrides: Record<string, unknown> = {}) =>
      ({
        key: '\\',
        metaKey: true,
        ctrlKey: false,
        altKey: false,
        shiftKey: false,
        repeat: false,
        defaultPrevented: false,
        isComposing: false,
        target: null,
        ...overrides,
      }) as unknown as KeyboardEvent;

    const baseEvent = makeEvent();
    expect(shouldHandleSessionSplitShortcut(baseEvent, null, true)).toBe(false);

    const fakeRoot = {
      isConnected: true,
      closest: () => null,
    } as unknown as HTMLElement;

    expect(shouldHandleSessionSplitShortcut(baseEvent, fakeRoot, true)).toBe(
      true,
    );
    expect(shouldHandleSessionSplitShortcut(baseEvent, fakeRoot, false)).toBe(
      false,
    );
    expect(
      shouldHandleSessionSplitShortcut(
        makeEvent({ repeat: true }),
        fakeRoot,
        true,
      ),
    ).toBe(false);
    expect(
      shouldHandleSessionSplitShortcut(
        makeEvent({ key: 'Process' }),
        fakeRoot,
        true,
      ),
    ).toBe(false);
  });

  it('toggles single/split workbench layout with 57/43 default ratio and protects main session tab', () => {
    const single = createSinglePaneLayout('session:s1');
    const split = toggleSplitWorkbenchLayout({
      layout: single,
      mainSessionTabId: 'session:s1',
      defaultSideTabId: 'term:t1',
      viewport: { width: 1280, height: 800 },
    });
    expect(split.type).toBe('split');
    if (split.type === 'split') {
      expect(split.ratio).toBe(DEFAULT_SESSION_SPLIT_RATIO);
    }
    expect(isWorkbenchTabOpen(split, 'term:t1')).toBe(true);

    const collapsed = toggleSplitWorkbenchLayout({
      layout: split,
      mainSessionTabId: 'session:s1',
      defaultSideTabId: 'term:t1',
    });
    expect(collapsed.type).toBe('group');
    expect(isWorkbenchTabOpen(collapsed, 'term:t1')).toBe(false);

    const reopened = openOrFocusWorkbenchTab({
      layout: single,
      mainSessionTabId: 'session:s1',
      targetTabId: 'btw:1',
    });
    expect(isWorkbenchTabOpen(reopened, 'btw:1')).toBe(true);

    const stillProtected = closeWorkbenchSideTab(
      reopened,
      'session:s1',
      'session:s1',
    );
    expect(isWorkbenchTabOpen(stillProtected, 'session:s1')).toBe(true);

    const closedBtw = closeWorkbenchSideTab(reopened, 'btw:1', 'session:s1');
    expect(isWorkbenchTabOpen(closedBtw, 'btw:1')).toBe(false);
  });
});
