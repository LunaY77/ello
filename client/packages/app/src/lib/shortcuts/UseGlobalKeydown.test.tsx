// @vitest-environment jsdom
import { fireEvent, render, renderHook, screen } from '@testing-library/react';
import { useRef } from 'react';
import { describe, expect, it, vi } from 'vitest';

import {
  findTopmostOpenOverlay,
  IME_POST_COMPOSITION_GUARD_MS,
  useGlobalKeydown,
  type UseGlobalKeydownOptions,
} from './use-global-keydown';

function dispatchWindowKey(
  key: string,
  init: Omit<KeyboardEventInit, 'keyCode'> & { legacyKeyCode?: number } = {},
): KeyboardEvent {
  const { legacyKeyCode, ...rest } = init;
  const event = new KeyboardEvent('keydown', {
    key,
    bubbles: true,
    cancelable: true,
    ...rest,
  });
  if (typeof legacyKeyCode === 'number') {
    Object.defineProperty(event, 'keyCode', { value: legacyKeyCode });
  }
  window.dispatchEvent(event);
  return event;
}

describe('useGlobalKeydown five-layer guards', () => {
  it('guard 1: skips defaultPrevented events by default and allows explicit override', () => {
    const blockedHandler = vi.fn();
    const allowedHandler = vi.fn();

    const first = renderHook(() => {
      useGlobalKeydown(blockedHandler);
    });
    const second = renderHook(() => {
      useGlobalKeydown(allowedHandler, { allowDefaultPrevented: true });
    });

    const canceled = new KeyboardEvent('keydown', {
      key: 'k',
      bubbles: true,
      cancelable: true,
    });
    canceled.preventDefault();
    window.dispatchEvent(canceled);

    expect(blockedHandler).not.toHaveBeenCalled();
    expect(allowedHandler).toHaveBeenCalledTimes(1);

    first.unmount();
    second.unmount();
  });

  it('guard 2: skips key repeat by default and allows allowRepeat override', () => {
    const defaultHandler = vi.fn();
    const repeatHandler = vi.fn();

    const a = renderHook(() => {
      useGlobalKeydown(defaultHandler);
    });
    const b = renderHook(() => {
      useGlobalKeydown(repeatHandler, { allowRepeat: true });
    });

    dispatchWindowKey('j', { repeat: true });
    expect(defaultHandler).not.toHaveBeenCalled();
    expect(repeatHandler).toHaveBeenCalledTimes(1);

    dispatchWindowKey('j', { repeat: false });
    expect(defaultHandler).toHaveBeenCalledTimes(1);
    expect(repeatHandler).toHaveBeenCalledTimes(2);

    a.unmount();
    b.unmount();
  });

  it('guard 3: unconditionally blocks IME composition (isComposing, Process, keyCode 229)', () => {
    const handler = vi.fn();
    const hook = renderHook(() => {
      useGlobalKeydown(handler, {
        allowRepeat: true,
        allowInEditable: true,
        allowWhenModalOpen: true,
      });
    });

    dispatchWindowKey('Enter', { isComposing: true });
    dispatchWindowKey('Process');
    dispatchWindowKey('Enter', { legacyKeyCode: 229 });

    expect(handler).not.toHaveBeenCalled();

    dispatchWindowKey('Enter');
    expect(handler).toHaveBeenCalledTimes(1);
    hook.unmount();
  });

  it('guard 3B: blocks macOS Safari/WebKit post-compositionend trailing Enter/Escape within guard window and resumes normally afterwards', () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-12-27T12:00:00.000Z'));

    const handler = vi.fn();
    const hookA = renderHook(() => {
      useGlobalKeydown(handler, {
        allowInEditable: true,
        allowWhenModalOpen: true,
      });
    });
    const hookB = renderHook(() => {
      useGlobalKeydown(vi.fn(), {
        allowInEditable: true,
        allowWhenModalOpen: true,
      });
    });

    try {
      // Active composition between compositionstart and compositionend blocks all keys even when isComposing=false
      document.dispatchEvent(new Event('compositionstart', { bubbles: true }));
      dispatchWindowKey('a', { isComposing: false });
      dispatchWindowKey('Enter', { isComposing: false, legacyKeyCode: 13 });
      expect(handler).not.toHaveBeenCalled();

      // WebKit fires compositionend FIRST, then immediately fires keydown(Enter/Escape, isComposing=false)
      document.dispatchEvent(new Event('compositionend', { bubbles: true }));
      dispatchWindowKey('Enter', { isComposing: false, legacyKeyCode: 13 });
      dispatchWindowKey('Escape', { isComposing: false, legacyKeyCode: 27 });
      expect(handler).not.toHaveBeenCalled();

      // Still blocked inside guard window
      vi.advanceTimersByTime(IME_POST_COMPOSITION_GUARD_MS);
      dispatchWindowKey('Enter', { isComposing: false, legacyKeyCode: 13 });
      expect(handler).not.toHaveBeenCalled();

      // Once guard window elapses, normal Enter fires cleanly
      vi.advanceTimersByTime(1);
      dispatchWindowKey('Enter', { isComposing: false, legacyKeyCode: 13 });
      expect(handler).toHaveBeenCalledTimes(1);

      // Unmounting one listener keeps document tracker active for remaining listener
      hookB.unmount();
      document.dispatchEvent(new Event('compositionstart', { bubbles: true }));
      document.dispatchEvent(new Event('compositionend', { bubbles: true }));
      dispatchWindowKey('Enter', { isComposing: false, legacyKeyCode: 13 });
      expect(handler).toHaveBeenCalledTimes(1);

      // Unmounting last listener resets document tracker state cleanly
      hookA.unmount();
      const freshHandler = vi.fn();
      const hookC = renderHook(() => {
        useGlobalKeydown(freshHandler);
      });
      dispatchWindowKey('Enter', { isComposing: false, legacyKeyCode: 13 });
      expect(freshHandler).toHaveBeenCalledTimes(1);
      hookC.unmount();
    } finally {
      hookA.unmount();
      hookB.unmount();
      vi.useRealTimers();
    }
  });

  it('guard 3C: auto-resets composition state when composing input unmounts without compositionend or when window blurs', () => {
    const handler = vi.fn();
    const hook = renderHook(() => {
      useGlobalKeydown(handler, {
        allowInEditable: true,
        allowWhenModalOpen: true,
      });
    });

    const inputA = document.createElement('input');
    document.body.appendChild(inputA);
    inputA.focus();

    // Start composition on inputA, then unmount inputA directly (no compositionend fires)
    inputA.dispatchEvent(new Event('compositionstart', { bubbles: true }));
    dispatchWindowKey('k', { isComposing: false });
    expect(handler).not.toHaveBeenCalled();

    inputA.remove();
    dispatchWindowKey('k', { isComposing: false });
    expect(handler).toHaveBeenCalledTimes(1);

    // Start composition on inputB, then blur the window (no compositionend fires)
    const inputB = document.createElement('input');
    document.body.appendChild(inputB);
    inputB.focus();
    inputB.dispatchEvent(new Event('compositionstart', { bubbles: true }));
    dispatchWindowKey('k', { isComposing: false });
    expect(handler).toHaveBeenCalledTimes(1);

    window.dispatchEvent(new Event('blur'));
    dispatchWindowKey('k', { isComposing: false });
    expect(handler).toHaveBeenCalledTimes(2);

    inputB.remove();
    hook.unmount();
  });

  it('guard 4: blocks [inert] / hidden keep-alive scopeRef or [inert] event targets while allowing foreground scope', () => {
    const inertScopedHandler = vi.fn();
    const activeScopedHandler = vi.fn();
    const unscopedHandler = vi.fn();

    function ScopeHarness() {
      const inertRef = useRef<HTMLDivElement>(null);
      const activeRef = useRef<HTMLDivElement>(null);

      useGlobalKeydown(inertScopedHandler, { scopeRef: inertRef });
      useGlobalKeydown(activeScopedHandler, { scopeRef: activeRef });
      useGlobalKeydown(unscopedHandler);

      return (
        <div>
          <div inert>
            <div ref={inertRef} data-testid="inert-scope">
              <button type="button" data-testid="inert-btn">
                Background session
              </button>
            </div>
          </div>
          <div ref={activeRef} data-testid="active-scope">
            <button type="button" data-testid="active-btn">
              Foreground session
            </button>
          </div>
        </div>
      );
    }

    const view = render(<ScopeHarness />);

    // Global keydown only reaches active foreground scope and unscoped listener
    dispatchWindowKey('j');
    expect(inertScopedHandler).not.toHaveBeenCalled();
    expect(activeScopedHandler).toHaveBeenCalledTimes(1);
    expect(unscopedHandler).toHaveBeenCalledTimes(1);

    // Event originating inside an [inert] subtree is blocked everywhere
    fireEvent.keyDown(screen.getByTestId('inert-btn'), { key: 'j' });
    expect(inertScopedHandler).not.toHaveBeenCalled();
    expect(activeScopedHandler).toHaveBeenCalledTimes(1);
    expect(unscopedHandler).toHaveBeenCalledTimes(1);

    // Unscoped listener also blocks when document.activeElement sits inside [inert]
    const inertBtn = screen.getByTestId('inert-btn');
    inertBtn.focus();
    dispatchWindowKey('k');
    expect(unscopedHandler).toHaveBeenCalledTimes(1);
    expect(activeScopedHandler).toHaveBeenCalledTimes(2);

    inertBtn.blur();
    view.unmount();
  });

  it('guard 4B: does NOT misclassify responsive Tailwind elements carrying "hidden" class when computed style is visible', () => {
    const handler = vi.fn();
    const hook = renderHook(() => {
      useGlobalKeydown(handler);
    });

    const responsiveNav = document.createElement('nav');
    responsiveNav.className = 'hidden md:flex @[440px]:flex';
    responsiveNav.style.display = 'flex';
    responsiveNav.style.visibility = 'visible';
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.textContent = 'Responsive tick';
    responsiveNav.appendChild(btn);
    document.body.appendChild(responsiveNav);

    // Works with jsdom getComputedStyle fallback
    btn.focus();
    fireEvent.keyDown(btn, { key: 'j' });
    expect(handler).toHaveBeenCalledTimes(1);

    // Also works when browser checkVisibility API reports visible
    const mockCheckVisibility = vi.fn(() => true);
    Object.defineProperty(btn, 'checkVisibility', {
      configurable: true,
      value: mockCheckVisibility,
    });
    fireEvent.keyDown(btn, { key: 'k' });
    expect(mockCheckVisibility).toHaveBeenCalled();
    expect(handler).toHaveBeenCalledTimes(2);

    btn.blur();
    responsiveNav.remove();
    hook.unmount();
  });

  it('guard 5A: blocks non-modal shortcuts when Dialog / AlertDialog / Popover menu is open, allows topmost modal scope or allowWhenModalOpen, and ignores tooltips & closed poppers', () => {
    const backgroundHandler = vi.fn();
    const modalInternalHandler = vi.fn();
    const modalOverrideHandler = vi.fn();

    function ModalHarness({
      showDialog,
      showChildPopover,
      showTooltipOnly,
      showClosedPopper,
    }: {
      showDialog: boolean;
      showChildPopover?: boolean;
      showTooltipOnly?: boolean;
      showClosedPopper?: boolean;
    }) {
      const bgRef = useRef<HTMLDivElement>(null);
      const modalInnerRef = useRef<HTMLDivElement>(null);

      useGlobalKeydown(backgroundHandler, { scopeRef: bgRef });
      useGlobalKeydown(modalInternalHandler, { scopeRef: modalInnerRef });
      useGlobalKeydown(modalOverrideHandler, { allowWhenModalOpen: true });

      return (
        <div>
          <div ref={bgRef}>Background page</div>
          {showTooltipOnly ? (
            <div data-radix-popper-content-wrapper="">
              <div data-slot="tooltip-content" data-state="open">
                Tooltip hint
              </div>
            </div>
          ) : null}
          {showClosedPopper ? (
            <div data-radix-popper-content-wrapper="">
              <div data-state="closed">Exiting menu</div>
            </div>
          ) : null}
          {showDialog ? (
            <div role="dialog" aria-modal="true">
              <div ref={modalInnerRef}>Inside modal</div>
            </div>
          ) : null}
          {showChildPopover ? (
            <div data-radix-popper-content-wrapper="">
              <div role="menu" data-state="open">
                Dropdown menu on top of dialog
              </div>
            </div>
          ) : null}
        </div>
      );
    }

    // Tooltip and closed Radix popper must NOT block background shortcuts
    const view = render(
      <ModalHarness showDialog={false} showTooltipOnly showClosedPopper />,
    );
    dispatchWindowKey('1');
    expect(backgroundHandler).toHaveBeenCalledTimes(1);
    expect(modalOverrideHandler).toHaveBeenCalledTimes(1);

    // Open Dialog blocks background listener, allows listener scoped inside the Dialog and allowWhenModalOpen
    view.rerender(<ModalHarness showDialog />);
    dispatchWindowKey('1');
    expect(backgroundHandler).toHaveBeenCalledTimes(1);
    expect(modalInternalHandler).toHaveBeenCalledTimes(1);
    expect(modalOverrideHandler).toHaveBeenCalledTimes(2);

    // Child Popover/DropdownMenu stacked above Dialog blocks Dialog's internal shortcut too
    view.rerender(<ModalHarness showDialog showChildPopover />);
    dispatchWindowKey('1');
    expect(backgroundHandler).toHaveBeenCalledTimes(1);
    expect(modalInternalHandler).toHaveBeenCalledTimes(1);
    expect(modalOverrideHandler).toHaveBeenCalledTimes(3);

    view.unmount();
  });

  it('guard 5A-nested: keeps modal Dialog scopeRef active when containing inline listbox/menu while letting popper child menu take over', () => {
    const backgroundHandler = vi.fn();
    const dialogHandler = vi.fn();
    const childMenuHandler = vi.fn();

    function NestedListboxDialogHarness({
      showPopperMenu = false,
    }: {
      showPopperMenu?: boolean;
    }) {
      const bgRef = useRef<HTMLDivElement>(null);
      const dialogRef = useRef<HTMLDivElement>(null);
      const childMenuRef = useRef<HTMLDivElement>(null);

      useGlobalKeydown(backgroundHandler, { scopeRef: bgRef });
      useGlobalKeydown(dialogHandler, { scopeRef: dialogRef });
      useGlobalKeydown(childMenuHandler, { scopeRef: childMenuRef });

      return (
        <div>
          <div ref={bgRef}>Background surface</div>
          <div
            ref={dialogRef}
            role="dialog"
            aria-modal="true"
            data-testid="palette-dialog"
          >
            <div role="listbox" data-testid="inner-listbox">
              <div role="option" aria-selected="true">
                Option A
              </div>
            </div>
            <div role="menu" data-testid="inner-inline-menu">
              <div role="menuitem">Inline action</div>
            </div>
          </div>
          {showPopperMenu ? (
            <div
              data-radix-popper-content-wrapper=""
              data-testid="child-popper"
            >
              <div ref={childMenuRef} role="menu" data-state="open">
                <div role="menuitem">Popper child action</div>
              </div>
            </div>
          ) : null}
        </div>
      );
    }

    const view = render(<NestedListboxDialogHarness />);

    // Inline listbox/menu inside Dialog must NOT shrink topmost overlay away from Dialog root
    expect(findTopmostOpenOverlay()).toBe(screen.getByTestId('palette-dialog'));
    dispatchWindowKey('ArrowDown');
    expect(dialogHandler).toHaveBeenCalledTimes(1);
    expect(backgroundHandler).not.toHaveBeenCalled();

    // Independent floating DropdownMenu/Popover above Dialog takes priority cleanly
    view.rerender(<NestedListboxDialogHarness showPopperMenu />);
    expect(findTopmostOpenOverlay()).toBe(screen.getByTestId('child-popper'));
    dispatchWindowKey('ArrowDown');
    expect(dialogHandler).toHaveBeenCalledTimes(1);
    expect(childMenuHandler).toHaveBeenCalledTimes(1);
    expect(backgroundHandler).not.toHaveBeenCalled();

    view.unmount();
  });

  it('guard 5B: skips INPUT, TEXTAREA, SELECT, and contentEditable by default and honors allowInEditable', () => {
    const strictHandler = vi.fn();
    const editableAllowedHandler = vi.fn();

    function EditableHarness({ opts }: { opts?: UseGlobalKeydownOptions }) {
      useGlobalKeydown(strictHandler, opts);
      useGlobalKeydown(editableAllowedHandler, { allowInEditable: true });
      return (
        <div>
          <input data-testid="ed-input" />
          <textarea data-testid="ed-textarea" />
          <select data-testid="ed-select">
            <option value="a">A</option>
          </select>
          <div
            data-testid="ed-rich"
            contentEditable
            suppressContentEditableWarning
          />
        </div>
      );
    }

    const view = render(<EditableHarness />);
    for (const testId of ['ed-input', 'ed-textarea', 'ed-select', 'ed-rich']) {
      const el = screen.getByTestId(testId);
      fireEvent.keyDown(el, { key: 'b' });
    }

    expect(strictHandler).not.toHaveBeenCalled();
    expect(editableAllowedHandler).toHaveBeenCalledTimes(4);

    // Also skips .monaco-editor containers and Shadow DOM <input> resolved via event.composedPath()
    const monacoHost = document.createElement('div');
    monacoHost.className = 'monaco-editor';
    const monacoChild = document.createElement('div');
    monacoHost.appendChild(monacoChild);
    document.body.appendChild(monacoHost);
    fireEvent.keyDown(monacoChild, { key: 'b' });
    expect(strictHandler).not.toHaveBeenCalled();
    expect(editableAllowedHandler).toHaveBeenCalledTimes(5);
    monacoHost.remove();

    const shadowHost = document.createElement('div');
    const shadowRoot = shadowHost.attachShadow({ mode: 'open' });
    const shadowInput = document.createElement('input');
    shadowRoot.appendChild(shadowInput);
    document.body.appendChild(shadowHost);
    const shadowKeyEvent = new KeyboardEvent('keydown', {
      key: 'b',
      bubbles: true,
      composed: true,
      cancelable: true,
    });
    Object.defineProperty(shadowKeyEvent, 'composedPath', {
      value: () => [shadowInput, shadowRoot, shadowHost, document.body, window],
    });
    shadowHost.dispatchEvent(shadowKeyEvent);
    expect(strictHandler).not.toHaveBeenCalled();
    expect(editableAllowedHandler).toHaveBeenCalledTimes(6);
    shadowHost.remove();

    // Also respects enabled=false and clean unmount
    const toggleHook = renderHook(
      ({ enabled }) => {
        useGlobalKeydown(strictHandler, { enabled });
      },
      { initialProps: { enabled: false } },
    );
    view.unmount();

    dispatchWindowKey('b');
    expect(strictHandler).not.toHaveBeenCalled();

    toggleHook.rerender({ enabled: true });
    dispatchWindowKey('b');
    expect(strictHandler).toHaveBeenCalledTimes(1);

    toggleHook.unmount();
    dispatchWindowKey('b');
    expect(strictHandler).toHaveBeenCalledTimes(1);
  });
});
