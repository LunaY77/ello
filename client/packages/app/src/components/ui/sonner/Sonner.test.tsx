import { act, cleanup, render } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  resolveToasterPlacement,
  resolveToasterSplitColumn,
  Toaster,
} from './Sonner';

import {
  getNavHistoryActions,
  resetNavHistoryState,
} from '@/store/nav-history';
import { getPrefsActions, resetPrefsState } from '@/store/prefs';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
} from '@/store/workbench';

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

describe('Sonner <Toaster /> workspace-centered & split-aware positioning', () => {
  beforeEach(() => {
    capturedSonnerProps.length = 0;
    resetPrefsState();
    resetNavHistoryState();
    resetWorkbenchState();
    window.location.hash = '#/';
  });

  afterEach(() => {
    cleanup();
  });

  it('centers at top-center (top: 14px) inside the main workspace on non-split routes without covering top-left h1 headings', () => {
    getPrefsActions().setSidebarCollapsed(false);
    getNavHistoryActions().record('/');
    const { rerender } = render(<Toaster />);

    const expandedProps = capturedSonnerProps.at(-1);
    expect(expandedProps?.position).toBe('top-center');
    expect(expandedProps?.offset).toEqual({ top: 14 });
    const expandedStyle = expandedProps?.style as Record<string, unknown>;
    expect(expandedStyle.zIndex).toBe('var(--z-toast)');
    expect(expandedStyle.left).toBe('calc(260px + (100vw - 270px) / 2)');

    // 侧栏收起至 56px 窄轨时，主工作区水平中心自动重算
    act(() => {
      getPrefsActions().setSidebarCollapsed(true);
    });
    rerender(<Toaster />);

    const collapsedProps = capturedSonnerProps.at(-1);
    expect(collapsedProps?.position).toBe('top-center');
    expect(collapsedProps?.offset).toEqual({ top: 14 });
    expect((collapsedProps?.style as Record<string, unknown>).left).toBe(
      'calc(56px + (100vw - 66px) / 2)',
    );

    // /settings/usage 左侧固定 272px 设置导航栏，Toast 居中于右主区
    act(() => {
      getNavHistoryActions().record('/settings/usage');
    });
    rerender(<Toaster />);
    const settingsProps = capturedSonnerProps.at(-1);
    expect((settingsProps?.style as Record<string, unknown>).left).toBe(
      'calc(272px + (100vw - 272px) / 2)',
    );
  });

  it('centers strictly within the left primary column during split workbench sessions to stay clear of right-hand BrowserTab / WebContentsView', () => {
    const botId = 'bot_toast_split';
    const sessionId = 'sess_toast_split';
    const spaceKey = botSpaceKey(botId);

    getPrefsActions().setSidebarCollapsed(true);
    getWorkbenchActions().openSessionTab({
      botId,
      sessionId,
      title: 'Split Session',
    });
    getWorkbenchActions().openToolTab(
      botId,
      {
        kind: 'browser',
        title: 'Preview',
        url: 'http://localhost:5173',
        sessionId,
      },
      'secondary',
    );
    getNavHistoryActions().record(`/s/${sessionId}`);

    const splitCol = resolveToasterSplitColumn(
      `/s/${sessionId}`,
      getWorkbenchState().spacesByKey,
      spaceKey,
    );
    expect(splitCol).not.toBeNull();
    expect(splitCol?.x0).toBe(0);
    expect(splitCol?.x1).toBeGreaterThan(0.35);
    expect(splitCol?.x1).toBeLessThan(0.7);
    const activeLayout =
      getWorkbenchState().spacesByKey[spaceKey]?.layoutsBySessionId[sessionId];
    expect(activeLayout?.type).toBe('split');
    if (activeLayout?.type === 'split') {
      expect(splitCol?.x1).toBeCloseTo(activeLayout.ratio, 4);
    }

    render(<Toaster />);
    const splitProps = capturedSonnerProps.at(-1);
    const splitStyle = splitProps?.style as Record<string, unknown>;
    expect(splitProps?.position).toBe('top-center');
    expect(splitProps?.offset).toEqual({ top: 14 });
    const expectedCenter = (
      ((splitCol?.x0 ?? 0) + (splitCol?.x1 ?? 0)) /
      2
    ).toFixed(4);
    expect(splitStyle.left).toBe(
      `calc(56px + (100vw - 66px) * ${expectedCenter})`,
    );

    const placement = resolveToasterPlacement({
      collapsed: true,
      splitColumn: splitCol,
    });
    expect(placement.splitCentered).toBe(true);
    expect(placement.widthCss).toContain('min(320px');
  });
});
