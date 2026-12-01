import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';

import { ResizeHandle } from './ResizeHandle';

import { RIGHT_PANEL_WIDTH, SIDEBAR_WIDTH, usePrefsStore } from '@/store/prefs';

describe('ResizeHandle', () => {
  it('is a focusable separator adjusted with arrows and Home/End', () => {
    render(<ResizeHandle />);
    const handle = screen.getByRole('separator', { name: '调整侧栏宽度' });
    expect(handle).toHaveAttribute(
      'aria-valuenow',
      String(SIDEBAR_WIDTH.default),
    );
    fireEvent.keyDown(handle, { key: 'ArrowRight' });
    expect(usePrefsStore.getState().sidebar.width).toBe(
      SIDEBAR_WIDTH.default + 16,
    );
    fireEvent.keyDown(handle, { key: 'Home' });
    expect(usePrefsStore.getState().sidebar.width).toBe(SIDEBAR_WIDTH.min);
    fireEvent.keyDown(handle, { key: 'End' });
    expect(handle).toHaveAttribute('aria-valuenow', String(SIDEBAR_WIDTH.max));
    fireEvent.doubleClick(handle);
    expect(usePrefsStore.getState().sidebar.width).toBe(SIDEBAR_WIDTH.default);
  });

  it('supports resizing the right side panel and double-click reset', () => {
    render(<ResizeHandle side="right" />);
    const handle = screen.getByRole('separator', { name: '调整右侧栏宽度' });
    expect(handle).toHaveAttribute(
      'aria-valuenow',
      String(RIGHT_PANEL_WIDTH.default),
    );
    fireEvent.keyDown(handle, { key: 'ArrowLeft' });
    expect(usePrefsStore.getState().rightPanel.width).toBe(
      RIGHT_PANEL_WIDTH.default + 16,
    );
    fireEvent.doubleClick(handle);
    expect(usePrefsStore.getState().rightPanel.width).toBe(
      RIGHT_PANEL_WIDTH.default,
    );
  });

  it('ends dragging on pointercancel and lostpointercapture', () => {
    const onDraggingChange = vi.fn();
    render(<ResizeHandle onDraggingChange={onDraggingChange} />);
    const handle = screen.getByRole('separator', { name: '调整侧栏宽度' });
    handle.setPointerCapture = vi.fn();

    fireEvent.pointerDown(handle, { clientX: 252, pointerId: 1 });
    expect(onDraggingChange).toHaveBeenCalledWith(true);
    fireEvent.pointerCancel(handle);
    expect(onDraggingChange).toHaveBeenCalledWith(false);

    fireEvent.pointerDown(handle, { clientX: 252, pointerId: 2 });
    fireEvent.lostPointerCapture(handle);
    expect(onDraggingChange).toHaveBeenLastCalledWith(false);
  });
});
