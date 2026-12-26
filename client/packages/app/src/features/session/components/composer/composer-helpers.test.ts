import { describe, expect, it } from 'vitest';

import { computeSelectionToolbarPosition } from '../transcript/selection-toolbar-position';

import {
  computeFlyoutLayout,
  computeFlyoutSide,
  computeFlyoutTop,
  computeSuggestPlacement,
  isRowVisibleInScrollContainer,
} from './flyout-position';
import { isHumanComposerQueueItem } from './queue-filter';

import { composeTextWithQuotes } from '@/store/composer-drafts';

describe('composer pure helpers (flyout, queue filter, selection toolbar, quotes)', () => {
  it('aligns top and middle rows directly beside the hovered row and clamps bottom rows to menu bottom', () => {
    const base = {
      containerTop: 300,
      containerBottom: 700,
      containerBorderTop: 1,
      flyoutHeight: 196,
      viewportHeight: 820,
    };

    expect(computeFlyoutTop({ ...base, rowTop: 334 })).toBe(27);
    expect(computeFlyoutTop({ ...base, rowTop: 486 })).toBe(179);
    expect(computeFlyoutTop({ ...base, rowTop: 656 })).toBe(203);
  });

  it('clamps flyout top to viewport margins and keeps bottom flush for short menus', () => {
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

  it('computes flyout side, layout mode, suggest placement, and scrollport visibility', () => {
    expect(computeFlyoutSide(100, 376, 1280)).toBe('right');
    expect(computeFlyoutSide(700, 976, 1024)).toBe('left');
    expect(computeFlyoutSide(100, 376, 400)).toBe('right');

    expect(computeFlyoutLayout(40, 316, 360)).toBe('inline');
    expect(computeFlyoutLayout(300, 576, 620)).toBe('left');
    expect(computeFlyoutLayout(40, 316, 1024)).toBe('right');

    expect(computeSuggestPlacement(100, 180, 600).placement).toBe('bottom');
    expect(computeSuggestPlacement(300, 380, 600).placement).toBe('top');

    expect(isRowVisibleInScrollContainer(0, 0, 0, 0)).toBe(true);
    expect(isRowVisibleInScrollContainer(400, 436, 340, 700)).toBe(true);
    expect(isRowVisibleInScrollContainer(300, 336, 340, 700)).toBe(false);
    expect(isRowVisibleInScrollContainer(704, 740, 340, 700)).toBe(false);
  });

  it('excludes mailbox/swarm/automation source_kind and [mail:*]/[swarm:*] prefixes while keeping app messages', () => {
    expect(
      isHumanComposerQueueItem({ source_kind: 'app', text: '继续分析下一步' }),
    ).toBe(true);
    expect(
      isHumanComposerQueueItem({
        source_kind: 'mailbox',
        text: '[mail:reply] from=原生 质检员 msg_id=bmsg_1\n已完成',
      }),
    ).toBe(false);
    expect(
      isHumanComposerQueueItem({
        source_kind: 'swarm',
        text: '[swarm:task] task_id=stsk_1 dispatch_id=sdsp_1',
      }),
    ).toBe(false);
    expect(
      isHumanComposerQueueItem({
        source_kind: 'automation',
        text: 'cron trigger',
      }),
    ).toBe(false);
    expect(
      isHumanComposerQueueItem({
        text: '[mail:reply] from=原生 质检员 msg_id=bmsg_1',
      }),
    ).toBe(false);
    expect(
      isHumanComposerQueueItem({
        text: '[swarm:task] task_id=stsk_1 dispatch_id=sdsp_1',
      }),
    ).toBe(false);
  });

  it('positions SelectionActionToolbar inside viewport and prepends Markdown quotes', () => {
    const flipped = computeSelectionToolbarPosition(
      { left: 10, top: 760, bottom: 785, width: 40 },
      1280,
      800,
      220,
    );
    expect(flipped.placement).toBe('top');
    expect(flipped.top).toBeLessThan(760);
    expect(flipped.left).toBe(12);

    const normal = computeSelectionToolbarPosition(
      { left: 400, top: 200, bottom: 220, width: 100 },
      1280,
      800,
      220,
    );
    expect(normal.placement).toBe('bottom');
    expect(normal.top).toBe(228);

    expect(
      composeTextWithQuotes('帮我解释这一段', [
        { id: 'q1', text: '第一行\n第二行' },
      ]),
    ).toBe('> 第一行\n> 第二行\n\n帮我解释这一段');
  });
});
