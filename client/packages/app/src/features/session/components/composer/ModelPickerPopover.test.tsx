import { act, fireEvent, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { ContextPopover } from './ContextPopover';
import { ModelPickerPopover } from './ModelPickerPopover';

import type { ReasoningEffort } from '@/lib/api';
import {
  buildHarnessCapabilityCatalog,
  type HarnessCapabilitySchema,
  type ModelCapabilitySchema,
} from '@/lib/composer';
import { getOverlaysState } from '@/store/overlays';
import { FakeBackend } from '@/testing/fake-backend';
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

  it('shows unavailable model fallback CTA inside right flyout for Claude harness without cluttering main list', async () => {
    const onChange = vi.fn();
    const user = userEvent.setup();
    const catalog = buildHarnessCapabilityCatalog(
      createDefaultHarnesses('2026-12-02T08:00:00Z'),
    );

    renderWithProviders(
      <ModelPickerPopover
        engine="claude"
        model="Claude Opus 5.5"
        effort="medium"
        fast={false}
        catalog={catalog}
        onChange={onChange}
      />,
    );

    await user.click(screen.getByTestId('model-picker-trigger'));
    const menu = await screen.findByTestId('model-picker-menu');
    const unavailableRow = within(menu).getByRole('menuitemradio', {
      name: /Claude Fable 5\.1.*不可用/,
    });
    await user.hover(unavailableRow);

    const flyout = await screen.findByTestId('thinking-effort-flyout');
    const fallbackBtn = within(flyout).getByRole('button', {
      name: /切换至 Claude Sonnet 5\.5/,
    });
    await user.click(fallbackBtn);

    expect(onChange).toHaveBeenCalledWith({
      model: 'Claude Sonnet 5.5',
      effort: 'medium',
      fast: false,
      engine: 'claude',
    });
    expect(screen.queryByText(/ultracode/i)).toBeNull();
  });

  it('keeps thinking effort strictly independent per model and checks the hovered non-active model effort in the right flyout', async () => {
    const user = userEvent.setup();

    function IndependentEffortHarness() {
      const [selection, setSelection] = useState<{
        model: string;
        effort: ReasoningEffort;
        fast: boolean;
      }>({
        model: 'Claude Opus 5.5',
        effort: 'low',
        fast: false,
      });
      const [effortByModel, setEffortByModel] = useState<
        Record<string, ReasoningEffort>
      >({
        'Claude Opus 5.5': 'low',
        'Claude Sonnet 5.5': 'high',
        'Claude Haiku 5.5': 'medium',
      });

      return (
        <ModelPickerPopover
          engine="claude"
          model={selection.model}
          effort={selection.effort}
          fast={selection.fast}
          catalog={buildHarnessCapabilityCatalog(
            createDefaultHarnesses('2026-12-02T08:00:00Z'),
          )}
          effortByModel={effortByModel}
          onChange={(next) => {
            setEffortByModel((prev) => ({
              ...prev,
              [selection.model]: selection.effort,
              [next.model]: next.effort,
            }));
            setSelection({
              model: next.model,
              effort: next.effort,
              fast: next.fast,
            });
          }}
        />
      );
    }

    renderWithProviders(<IndependentEffortHarness />);

    await user.click(screen.getByTestId('model-picker-trigger'));
    let menu = await screen.findByTestId('model-picker-menu');
    const opusRow = within(menu).getByRole('menuitemradio', {
      name: /Claude Opus 5\.5/,
    });
    expect(opusRow).toHaveTextContent('低');
    expect(
      within(menu).getByRole('menuitemradio', { name: /Claude Sonnet 5\.5/ }),
    ).toHaveTextContent('高');
    expect(
      within(menu).getByRole('menuitemradio', { name: /Claude Haiku 5\.5/ }),
    ).toHaveTextContent('中');

    await user.hover(opusRow);
    let flyout = await screen.findByTestId('thinking-effort-flyout');
    expect(
      within(flyout).getByRole('menuitemradio', { name: '低' }),
    ).toHaveAttribute('aria-checked', 'true');
    await user.click(
      within(flyout).getByRole('menuitemradio', { name: '超高' }),
    );

    await user.click(screen.getByTestId('model-picker-trigger'));
    menu = await screen.findByTestId('model-picker-menu');
    expect(
      within(menu).getByRole('menuitemradio', { name: /Claude Opus 5\.5/ }),
    ).toHaveTextContent('超高');
    const sonnetRow = within(menu).getByRole('menuitemradio', {
      name: /Claude Sonnet 5\.5/,
    });
    expect(sonnetRow).toHaveTextContent('高');
    expect(
      within(menu).getByRole('menuitemradio', { name: /Claude Haiku 5\.5/ }),
    ).toHaveTextContent('中');

    await user.hover(sonnetRow);
    flyout = await screen.findByTestId('thinking-effort-flyout');
    const highItem = within(flyout).getByRole('menuitemradio', { name: '高' });
    expect(highItem).toHaveAttribute('aria-checked', 'true');
    expect(highItem.querySelector('svg')).not.toBeNull();
    expect(
      within(flyout).getByRole('menuitemradio', { name: '超高' }),
    ).toHaveAttribute('aria-checked', 'false');

    await user.click(sonnetRow);
    const trigger = screen.getByTestId('model-picker-trigger');
    expect(trigger).toHaveTextContent('Claude Sonnet 5.5');
    expect(trigger).toHaveTextContent('高');
  });

  it('C16: supports ModelPicker search >= 8 models, nativeBrowserOccludedCount, and ContextPopover 92%/96% tones', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const baseCatalog = buildHarnessCapabilityCatalog(backend.harnesses);
    const manyModels: ModelCapabilitySchema[] = Array.from(
      { length: 10 },
      (_, idx) => ({
        id: `claude-model-${idx + 1}`,
        name: `Claude Model ${idx + 1}`,
        harness: 'claude',
        contextWindow: 200_000,
        effort_levels: ['low', 'medium', 'high'],
        defaultEffort: 'medium',
        fast: idx % 2 === 0,
        ultracode: false,
        available: true,
      }),
    );
    const catalog: Record<keyof typeof baseCatalog, HarnessCapabilitySchema> = {
      ...baseCatalog,
      claude: {
        ...baseCatalog.claude,
        models: manyModels,
      },
    };

    renderWithProviders(
      <>
        <ModelPickerPopover
          engine="claude"
          model="claude-model-1"
          effort="medium"
          fast={false}
          catalog={catalog}
          onChange={vi.fn()}
        />
        <ContextPopover
          ctxTokens={920_000}
          ctxPrevTokens={920_000}
          ctxWindow={1_000_000}
          running={false}
        />
        <ContextPopover
          ctxTokens={960_000}
          ctxPrevTokens={960_000}
          ctxWindow={1_000_000}
          running={false}
        />
      </>,
    );

    const trigger = screen.getByTestId('model-picker-trigger');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    await user.click(trigger);
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    const searchInput = await screen.findByTestId('model-picker-search');
    expect(searchInput.getAttribute('placeholder')).not.toContain('{harness}');
    expect(searchInput.getAttribute('aria-label')).not.toContain('{harness}');
    await user.type(searchInput, 'Model 9');
    expect(
      within(screen.getByTestId('model-picker-menu')).getByText(
        'Claude Model 9',
      ),
    ).toBeInTheDocument();
    await user.keyboard('{Escape}');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    const ctxTriggers = screen.getAllByTestId('context-popover-trigger');
    expect(ctxTriggers[0]).toHaveAttribute('data-context-tone', 'warning');
    expect(ctxTriggers[1]).toHaveAttribute('data-context-tone', 'critical');
  });
});
