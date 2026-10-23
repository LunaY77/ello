import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { ResizeHandle } from './ResizeHandle';

import { usePrefsStore } from '@/store/prefs';

describe('ResizeHandle', () => {
  it('is a focusable separator adjusted with arrows and Home/End', () => {
    render(<ResizeHandle />);
    const handle = screen.getByRole('separator', { name: '调整侧栏宽度' });
    expect(handle).toHaveAttribute('aria-valuenow', '280');
    fireEvent.keyDown(handle, { key: 'ArrowRight' });
    expect(usePrefsStore.getState().sidebar.width).toBe(296);
    fireEvent.keyDown(handle, { key: 'Home' });
    expect(usePrefsStore.getState().sidebar.width).toBe(220);
    fireEvent.keyDown(handle, { key: 'End' });
    expect(handle).toHaveAttribute('aria-valuenow', '400');
    fireEvent.doubleClick(handle);
    expect(usePrefsStore.getState().sidebar.width).toBe(280);
  });
});
