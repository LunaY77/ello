import { describe, expect, it } from 'vitest';

import type { PromptPreviewResponse } from '../api/prompt-preview-api';

import {
  computeMonochromeBarSegments,
  computePromptContextOverview,
  estimatePromptTokens,
  formatOverviewPct,
  formatOverviewTokens,
  isImeComposingEvent,
  MONOCHROME_BAR_LOW_USAGE_FLOOR_PCT,
  parsePromptLines,
} from './prompt-context-helpers';

import {
  botSpaceKey,
  contextTabId,
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
} from '@/store/workbench';

const SAMPLE_PREVIEW: PromptPreviewResponse = {
  bot_id: 'bot_lead',
  session_id: 'sess_1',
  harness_id: 'agy',
  engine_channel: 'agy:first_turn_host_context',
  channel_label: 'AGY · 首轮附注',
  total_prompt_tokens: 4_200,
  layers: [],
};

describe('prompt-context-helpers', () => {
  it('formats overview token numbers and percentages cleanly', () => {
    expect(formatOverviewTokens(0)).toBe('0');
    expect(formatOverviewTokens(620)).toBe('620');
    expect(formatOverviewTokens(18_400)).toBe('18.4K');
    expect(formatOverviewTokens(1_000_000)).toBe('1M');
    expect(formatOverviewTokens(1_500_000)).toBe('1.5M');

    expect(formatOverviewPct(0)).toBe('0.0%');
    expect(formatOverviewPct(0.02)).toBe('<0.1%');
    expect(formatOverviewPct(1.84)).toBe('1.8%');
    expect(formatOverviewPct(42.5)).toBe('42.5%');
  });

  it('estimates prompt tokens accurately and preserves baseline when unchanged', () => {
    expect(estimatePromptTokens('   ')).toBe(0);
    expect(
      estimatePromptTokens('# lead\n你好世界', {
        text: '# lead\n你好世界',
        tokens: 580,
      }),
    ).toBe(580);
    const grown = estimatePromptTokens(
      '# lead\n你好世界\n新增一段较长的中文规则说明用于验证增量估算。',
      { text: '# lead\n你好世界', tokens: 580 },
    );
    expect(grown).toBeGreaterThan(580);
  });

  it('maps low usage (<28%) to 28% visual floor and renders >=28% linearly', () => {
    const low = computeMonochromeBarSegments({
      promptTokens: 4_200,
      toolsTokens: 6_800,
      messagesTokens: 7_400,
      totalUsed: 18_400,
      maxTokens: 1_000_000,
    });
    const lowUsedSum = low.promptPct + low.toolsPct + low.messagesPct;
    expect(lowUsedSum).toBeCloseTo(MONOCHROME_BAR_LOW_USAGE_FLOOR_PCT, 5);
    expect(low.freePct).toBeCloseTo(72, 5);
    expect(low.promptPct).toBeCloseTo((4_200 / 18_400) * 28, 4);
    expect(low.toolsPct).toBeCloseTo((6_800 / 18_400) * 28, 4);
    expect(low.messagesPct).toBeCloseTo((7_400 / 18_400) * 28, 4);

    const high = computeMonochromeBarSegments({
      promptTokens: 100_000,
      toolsTokens: 100_000,
      messagesTokens: 400_000,
      totalUsed: 600_000,
      maxTokens: 1_000_000,
    });
    expect(high.promptPct + high.toolsPct + high.messagesPct).toBeCloseTo(
      60,
      5,
    );
    expect(high.freePct).toBeCloseTo(40, 5);

    const zero = computeMonochromeBarSegments({
      promptTokens: 0,
      toolsTokens: null,
      messagesTokens: 0,
      totalUsed: 0,
      maxTokens: 1_000_000,
    });
    expect(zero).toEqual({
      promptPct: 0,
      toolsPct: 0,
      messagesPct: 0,
      freePct: 100,
    });
  });

  it('computes honest session breakdown, unsegmented fallback, bot mode, and streaming non-zero snapshot', () => {
    const withBreakdown = computePromptContextOverview({
      mode: 'session',
      sessionContext: {
        tokens: 18_400,
        prev_tokens: 16_000,
        window: 1_000_000,
        breakdown: {
          precision: 'exact',
          system_prompt: 2_560,
          skills: 680,
          memory_files: 960,
          system_tools: 6_800,
          messages: 7_400,
          autocompact_buffer: 0,
          free_space: 981_600,
        },
      },
      promptPreview: SAMPLE_PREVIEW,
      running: false,
    });
    expect(withBreakdown.hasBreakdown).toBe(true);
    expect(withBreakdown.promptTokens).toBe(4_200);
    expect(withBreakdown.toolsTokens).toBe(6_800);
    expect(withBreakdown.messagesTokens).toBe(7_400);
    expect(withBreakdown.freeTokens).toBe(981_600);
    expect(withBreakdown.usedPct).toBeCloseTo(1.84, 2);

    // Without breakdown: never fabricates toolsTokens
    const withoutBreakdown = computePromptContextOverview({
      mode: 'session',
      sessionContext: {
        tokens: 10_200,
        prev_tokens: 10_200,
        window: 1_000_000,
      },
      promptPreview: SAMPLE_PREVIEW,
      running: false,
    });
    expect(withoutBreakdown.hasBreakdown).toBe(false);
    expect(withoutBreakdown.toolsTokens).toBeNull();
    expect(withoutBreakdown.promptTokens).toBe(4_200);
    expect(withoutBreakdown.messagesTokens).toBe(6_000);

    // Bot preview mode: messages = 0, tools = null
    const botMode = computePromptContextOverview({
      mode: 'bot',
      promptPreview: SAMPLE_PREVIEW,
      running: false,
    });
    expect(botMode.totalUsed).toBe(4_200);
    expect(botMode.messagesTokens).toBe(0);
    expect(botMode.toolsTokens).toBeNull();
    expect(botMode.freeTokens).toBe(995_800);

    // Streaming with transient 0 tokens retains non-zero snapshot
    const streaming = computePromptContextOverview({
      mode: 'session',
      sessionContext: {
        tokens: 0,
        prev_tokens: 0,
        window: 1_000_000,
      },
      promptPreview: SAMPLE_PREVIEW,
      running: true,
      lastNonZeroSnapshot: withBreakdown,
    });
    expect(streaming.totalUsed).toBe(18_400);
    expect(streaming.toolsTokens).toBe(6_800);
  });

  it('detects Chinese IME composing events and parses prompt lines safely', () => {
    expect(isImeComposingEvent({ isComposing: true })).toBe(true);
    expect(isImeComposingEvent({ keyCode: 229 })).toBe(true);
    expect(isImeComposingEvent({ nativeEvent: { isComposing: true } })).toBe(
      true,
    );
    expect(isImeComposingEvent({ nativeEvent: { keyCode: 229 } })).toBe(true);
    expect(
      isImeComposingEvent({
        isComposing: false,
        keyCode: 27,
        nativeEvent: { isComposing: false, keyCode: 27 },
      }),
    ).toBe(false);

    const parsed = parsePromptLines(
      '# Runtime\n- Workspace: /tmp/ello\nPlain line',
    );
    expect(parsed).toEqual([
      { kind: 'heading', text: '# Runtime' },
      { kind: 'key-value', prefix: '- Workspace:', text: ' /tmp/ello' },
      { kind: 'plain', text: 'Plain line' },
    ]);
  });

  it('opens and upgrades context SpaceTab idempotently with at most one context tab per bot space', () => {
    resetWorkbenchState();
    const actions = getWorkbenchActions();
    actions.activateBotSpace('bot_a', 'Home');

    expect(contextTabId('bot_a', 'sess_42')).toBe('context:session:sess_42');
    expect(contextTabId('bot_a', null)).toBe('context:bot:bot_a');

    // Start from bot-level preview (e.g. / or /new)
    const botTab = actions.openContextTab('bot_a', {
      sessionId: null,
      title: '提示词与上下文',
    });
    expect(botTab.id).toBe('context:bot:bot_a');

    // Opening a session context tab in the same bot space upgrades in-place without leaving an orphan duplicate
    const tab1 = actions.openContextTab('bot_a', {
      sessionId: 'sess_42',
      title: '提示词与上下文',
    });
    const tab2 = actions.openContextTab('bot_a', {
      sessionId: 'sess_42',
      title: '提示词与上下文',
    });
    expect(tab1.id).toBe('context:session:sess_42');
    expect(tab2.id).toBe(tab1.id);

    const layout = getWorkbenchState().spacesByKey[botSpaceKey('bot_a')];
    expect(layout?.secondary?.tabs).toHaveLength(1);
    expect(layout?.secondary?.activeTabId).toBe('context:session:sess_42');
    expect(layout?.focusedPane).toBe('secondary');

    // Switching back to bot-level or another session still keeps strictly 1 context tab
    const nextBotTab = actions.openContextTab('bot_a', {
      sessionId: null,
      title: '提示词与上下文',
    });
    expect(nextBotTab.id).toBe('context:bot:bot_a');
    const updatedLayout = getWorkbenchState().spacesByKey[botSpaceKey('bot_a')];
    expect(updatedLayout?.secondary?.tabs).toHaveLength(1);
    expect(updatedLayout?.secondary?.activeTabId).toBe('context:bot:bot_a');
  });
});
