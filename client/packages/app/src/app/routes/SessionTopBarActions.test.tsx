import { cleanup, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { SessionTopBarActions } from './SessionTopBarActions';

import { getPrefsActions } from '@/store/prefs';
import { resetWorkbenchState } from '@/store/workbench';
import { renderWithProviders } from '@/testing/RenderWithProviders';

describe('SessionTopBarActions (semantic split button)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    resetWorkbenchState();
  });

  afterEach(() => {
    cleanup();
  });

  it('defaults showSplitButton to false to avoid duplicating the persistent TopBar split button', () => {
    renderWithProviders(
      <SessionTopBarActions
        backgroundProcesses={[]}
        onFocusBackgroundProcess={() => undefined}
        onStopBackgroundProcess={() => undefined}
        onStopAllBackgroundProcesses={() => undefined}
        isSplit={false}
      />,
    );

    expect(screen.queryByTestId('session-topbar-split-btn')).toBeNull();
  });

  it('renders semantic ◫ 分屏 button when showSplitButton is enabled and invokes onToggleSplit', async () => {
    const user = userEvent.setup();
    const onToggleSplit = vi.fn();

    renderWithProviders(
      <SessionTopBarActions
        backgroundProcesses={[]}
        onFocusBackgroundProcess={() => undefined}
        onStopBackgroundProcess={() => undefined}
        onStopAllBackgroundProcesses={() => undefined}
        onToggleSplit={onToggleSplit}
        isSplit={false}
        showSplitButton
      />,
    );

    const splitBtn = screen.getByTestId('session-topbar-split-btn');
    expect(splitBtn).toHaveTextContent('分屏');
    expect(splitBtn).toHaveAttribute('aria-pressed', 'false');

    await user.click(splitBtn);
    expect(onToggleSplit).toHaveBeenCalledTimes(1);
  });
});
