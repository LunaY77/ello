import { act, fireEvent, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  computeFlyoutSide,
  computeFlyoutTop,
  isRowVisibleInScrollContainer,
} from './flyout-position';
import { ModelPickerPopover } from './ModelPickerPopover';

import {
  buildHarnessCapabilityCatalog,
  type HarnessCapabilitySchema,
  type ModelCapabilitySchema,
} from '@/lib/composer';
import { createDefaultHarnesses } from '@/testing/fake-seed';
import { renderWithProviders } from '@/testing/RenderWithProviders';

function createLongClaudeCatalog(
  count = 32,
): Record<'agy' | 'claude' | 'codex' | 'native', HarnessCapabilitySchema> {
  const base = buildHarnessCapabilityCatalog(
    createDefaultHarnesses('2026-12-03T10:00:00.000Z'),
  );
  const models: ModelCapabilitySchema[] = Array.from(
    { length: count },
    (_, idx) => ({
      id: `claude-route-${idx + 1}`,
      name: `claude-model-${String(idx + 1).padStart(2, '0')} (pool-${idx % 4})`,
      harness: 'claude',
      routingGroup: `pool-${idx % 4}`,
      contextWindow: 1_000_000,
      effort_levels: ['low', 'medium', 'high'],
      fast: true,
      ultracode: false,
      available: true,
    }),
  );
  return {
    ...base,
    claude: {
      ...base.claude,
      models,
    },
  };
}

function makeDomRect(
  top: number,
  height: number,
  left = 100,
  width = 276,
): DOMRect {
  return {
    x: left,
    y: top,
    top,
    left,
    width,
    height,
    right: left + width,
    bottom: top + height,
    toJSON: () => ({}),
  };
}

describe('flyout-position math', () => {
  it('aligns top and middle rows directly beside the hovered row and clamps bottom rows to menu bottom', () => {
    const base = {
      containerTop: 300,
      containerBottom: 700,
      containerBorderTop: 1,
      flyoutHeight: 196,
      viewportHeight: 820,
    };

    // Top row (rowTop = 334 -> desired = 328 -> relative top = 27)
    expect(computeFlyoutTop({ ...base, rowTop: 334 })).toBe(27);
    // Middle row (rowTop = 486 -> desired = 480 -> relative top = 179)
    expect(computeFlyoutTop({ ...base, rowTop: 486 })).toBe(179);
    // Bottom row (rowTop = 656 -> desired = 650 -> clamped to 700 - 196 = 504 -> relative top = 203)
    expect(computeFlyoutTop({ ...base, rowTop: 656 })).toBe(203);
  });

  it('clamps to viewport top and bottom margins when the container extends near viewport edges', () => {
    // Near bottom of a tight 720px viewport
    expect(
      computeFlyoutTop({
        containerTop: 340,
        containerBottom: 740,
        containerBorderTop: 1,
        rowTop: 690,
        flyoutHeight: 200,
        viewportHeight: 720,
      }),
    ).toBe(512 - 341);

    // Near top of viewport when containerTop is clipped above viewport
    expect(
      computeFlyoutTop({
        containerTop: -20,
        containerBottom: 380,
        containerBorderTop: 1,
        rowTop: 4,
        flyoutHeight: 180,
        viewportHeight: 720,
      }),
    ).toBe(8 - -19);
  });

  it('keeps bottom flush with container for short menus shorter than the flyout', () => {
    // Short 3-model menu (height 150 < flyoutHeight 200)
    expect(
      computeFlyoutTop({
        containerTop: 500,
        containerBottom: 650,
        containerBorderTop: 1,
        rowTop: 534,
        flyoutHeight: 200,
        viewportHeight: 820,
      }),
    ).toBe(450 - 501);
  });

  it('flips flyout side to left when right viewport space is insufficient', () => {
    expect(computeFlyoutSide(100, 376, 1280)).toBe('right');
    expect(computeFlyoutSide(700, 976, 1024)).toBe('left');
    expect(computeFlyoutSide(100, 376, 400)).toBe('right');
  });

  it('checks scrollport visibility safely including unmeasured zero-height rects', () => {
    expect(isRowVisibleInScrollContainer(0, 0, 0, 0)).toBe(true);
    expect(isRowVisibleInScrollContainer(400, 436, 340, 700)).toBe(true);
    expect(isRowVisibleInScrollContainer(300, 336, 340, 700)).toBe(false);
    expect(isRowVisibleInScrollContainer(704, 740, 340, 700)).toBe(false);
  });
});

describe('ModelPickerPopover long-list scroll & dynamic flyout alignment', () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('bounds long model list with internal scroll and aligns/clamps thinking-effort flyout across top, middle, bottom rows and scrolling', async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    const catalog = createLongClaudeCatalog(32);

    Object.defineProperty(window, 'innerHeight', {
      configurable: true,
      value: 820,
    });
    Object.defineProperty(window, 'innerWidth', {
      configurable: true,
      value: 1280,
    });

    renderWithProviders(
      <ModelPickerPopover
        engine="claude"
        model="claude-route-1"
        effort="medium"
        fast={false}
        catalog={catalog}
        onChange={onChange}
      />,
    );

    await user.click(screen.getByTestId('model-picker-trigger'));
    const menu = await screen.findByTestId('model-picker-menu');
    expect(menu.className).toContain('overflow-y-auto');
    expect(menu.className).toContain('max-h-[');

    const rows = within(menu).getAllByRole('menuitemradio');
    expect(rows).toHaveLength(32);

    // Mock realistic layout rects for the popover container, scroll menu, and rows
    const popoverContent = menu.closest<HTMLElement>('[data-state="open"]');
    expect(popoverContent).not.toBeNull();
    if (!popoverContent) return;

    let scrollOffset = 0;
    const containerTop = 300;
    const containerHeight = 404;
    const menuTop = 334;
    const menuHeight = 360;
    const rowHeight = 36;
    const rowStep = 38;

    vi.spyOn(popoverContent, 'getBoundingClientRect').mockImplementation(() =>
      makeDomRect(containerTop, containerHeight, 80, 276),
    );
    vi.spyOn(menu, 'getBoundingClientRect').mockImplementation(() =>
      makeDomRect(menuTop, menuHeight, 86, 264),
    );
    rows.forEach((row, idx) => {
      vi.spyOn(row, 'getBoundingClientRect').mockImplementation(() =>
        makeDomRect(menuTop + idx * rowStep - scrollOffset, rowHeight, 86, 264),
      );
    });

    // 1. Hover top row (index 0): flyout aligns near top row, not pinned to bottom
    const topRow = rows[0];
    if (!topRow) throw new Error('missing top row');
    await user.hover(topRow);
    const flyout = await screen.findByTestId('thinking-effort-flyout');
    vi.spyOn(flyout, 'getBoundingClientRect').mockImplementation(() =>
      makeDomRect(containerTop, 196, 356, 198),
    );
    // Trigger layout update after flyout height mock
    fireEvent.scroll(menu);

    const topRowFlyoutTop = Number.parseInt(flyout.style.top, 10);
    expect(topRowFlyoutTop).toBe(28); // (334 - 6) - 300

    // 2. Hover middle row (index 4): flyout tracks down to align with row 4
    const middleRow = rows[4];
    if (!middleRow) throw new Error('missing middle row');
    await user.hover(middleRow);
    const middleRowFlyoutTop = Number.parseInt(flyout.style.top, 10);
    expect(middleRowFlyoutTop).toBe(180); // (334 + 4*38 - 6) - 300
    expect(middleRowFlyoutTop).toBeGreaterThan(topRowFlyoutTop);

    // 3. Hover bottom visible row (index 9): flyout clamps to menu bottom without overflow
    const bottomVisibleRow = rows[9];
    if (!bottomVisibleRow) throw new Error('missing bottom visible row');
    await user.hover(bottomVisibleRow);
    const bottomRowFlyoutTop = Number.parseInt(flyout.style.top, 10);
    expect(bottomRowFlyoutTop).toBe(208); // (704 - 196) - 300 = 208

    // 4. Scroll the menu so row 9 moves up near the upper-middle of the scrollport: flyout follows upward
    scrollOffset = 228;
    fireEvent.scroll(menu);
    const afterScrollTop = Number.parseInt(flyout.style.top, 10);
    expect(afterScrollTop).toBe(142); // (334 + 9*38 - 228 - 6) - 300
    expect(afterScrollTop).toBeLessThan(bottomRowFlyoutTop);

    // 5. Scroll row 9 completely out of the visible scrollport: flyout closes to avoid ghost menu
    scrollOffset = 600;
    fireEvent.scroll(menu);
    expect(screen.queryByTestId('thinking-effort-flyout')).toBeNull();
  });

  it('keeps flyout open when moving into flyout within grace period and cleans up timers on unmount', () => {
    vi.useFakeTimers();
    const catalog = createLongClaudeCatalog(32);

    const { unmount } = renderWithProviders(
      <ModelPickerPopover
        engine="claude"
        model="claude-route-1"
        effort="medium"
        fast={false}
        catalog={catalog}
        defaultOpen
        onChange={vi.fn()}
      />,
    );

    const menu = screen.getByTestId('model-picker-menu');
    const firstRow = within(menu).getAllByRole('menuitemradio')[0];
    if (!firstRow) throw new Error('missing first row');
    fireEvent.mouseEnter(firstRow);

    const flyout = screen.getByTestId('thinking-effort-flyout');
    const popoverContent = menu.closest<HTMLElement>('[data-state="open"]');
    if (!popoverContent) throw new Error('missing popover content');

    // Leaving popover schedules delayed close, entering flyout cancels timer
    fireEvent.mouseLeave(popoverContent);
    act(() => {
      vi.advanceTimersByTime(80);
    });
    fireEvent.mouseEnter(flyout);
    act(() => {
      vi.advanceTimersByTime(200);
    });
    expect(screen.getByTestId('thinking-effort-flyout')).toBeInTheDocument();

    // Leaving without re-entering closes after grace period; unmounting mid-timer does not leak
    fireEvent.mouseLeave(popoverContent);
    unmount();
    act(() => {
      vi.advanceTimersByTime(200);
    });
  });

  it('preserves a custom model outside the static catalog without silently falling back to models[0]', () => {
    const catalog = createLongClaudeCatalog(3);
    renderWithProviders(
      <ModelPickerPopover
        engine="native"
        model="zai/glm-5.4[1m]"
        effort="medium"
        fast={false}
        catalog={catalog}
        onChange={vi.fn()}
      />,
    );

    const trigger = screen.getByTestId('model-picker-trigger');
    expect(trigger).toHaveTextContent('zai/glm-5.4[1m]');
    expect(trigger).not.toHaveTextContent('claude-model-01');
  });
});
