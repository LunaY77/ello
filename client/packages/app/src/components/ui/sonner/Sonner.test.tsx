import { act, cleanup, render } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { Toaster } from './Sonner';

import { getPrefsActions, resetPrefsState } from '@/store/prefs';

const capturedSonnerProps: Record<string, unknown>[] = [];

vi.mock('sonner', () => ({
  Toaster: (props: Record<string, unknown>) => {
    capturedSonnerProps.push(props);
    return (
      <div
        data-testid="mock-sonner-toaster"
        data-position={typeof props.position === 'string' ? props.position : ''}
      />
    );
  },
}));

describe('Sonner <Toaster /> safe positioning', () => {
  beforeEach(() => {
    capturedSonnerProps.length = 0;
    resetPrefsState();
  });

  afterEach(() => {
    cleanup();
  });

  it('anchors at top-left main-column safe zone with var(--z-toast) to avoid overlapping right-hand native WebContentsView', () => {
    getPrefsActions().setSidebarCollapsed(false);
    const { rerender } = render(<Toaster />);

    const expandedProps = capturedSonnerProps.at(-1);
    expect(expandedProps?.position).toBe('top-left');
    expect(expandedProps?.position).not.toBe('bottom-right');
    expect(expandedProps?.offset).toEqual({ top: 48, left: 272 });
    expect(
      (expandedProps?.style as Record<string, unknown> | undefined)?.zIndex,
    ).toBe('var(--z-toast)');

    // 侧栏收起至 56px 窄轨时，左偏移自动收缩至 72px，始终贴合左主列顶部安全区
    act(() => {
      getPrefsActions().setSidebarCollapsed(true);
    });
    rerender(<Toaster />);

    const collapsedProps = capturedSonnerProps.at(-1);
    expect(collapsedProps?.position).toBe('top-left');
    expect(collapsedProps?.offset).toEqual({ top: 48, left: 72 });
  });
});
