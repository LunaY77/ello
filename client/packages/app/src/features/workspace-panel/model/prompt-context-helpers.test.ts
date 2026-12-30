import { describe, expect, it } from 'vitest';

import type { PromptPreviewResponse } from '../api/prompt-preview-api';

import {
  computeMonochromeBarSegments,
  computePromptContextOverview,
  estimatePromptTokens,
  formatOverviewPct,
  formatOverviewTokens,
  isImeComposingEvent,
  parsePromptLines,
  resolveEffectiveContextWindow,
  resolveModelContextWindow,
} from './prompt-context-helpers';

import type { HarnessInfo } from '@/lib/api';
import { DEFAULT_CONTEXT_MAX_TOKENS } from '@/lib/composer';
import {
  botSpaceKey,
  contextTabId,
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
  selectFocusedGroupAndTab,
  selectSpaceTabsByKind,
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

  it('renders true linear proportion without artificial 28% floor and includes reserved output budget', () => {
    const low = computeMonochromeBarSegments({
      promptTokens: 2_000,
      toolsTokens: null,
      messagesTokens: 0,
      reservedOutputTokens: 33_000,
      totalUsed: 2_000,
      maxTokens: 1_000_000,
    });
    expect(low.promptPct).toBeCloseTo(0.2, 5);
    expect(low.toolsPct).toBe(0);
    expect(low.messagesPct).toBe(0);
    expect(low.reservedOutputPct).toBeCloseTo(3.3, 5);
    expect(low.freePct).toBeCloseTo(96.5, 5);
    expect(
      low.promptPct +
        low.toolsPct +
        low.messagesPct +
        low.reservedOutputPct +
        low.freePct,
    ).toBeCloseTo(100, 5);

    const high = computeMonochromeBarSegments({
      promptTokens: 100_000,
      toolsTokens: 100_000,
      messagesTokens: 400_000,
      reservedOutputTokens: 50_000,
      totalUsed: 600_000,
      maxTokens: 1_000_000,
    });
    expect(high.promptPct + high.toolsPct + high.messagesPct).toBeCloseTo(
      60,
      5,
    );
    expect(high.reservedOutputPct).toBeCloseTo(5, 5);
    expect(high.freePct).toBeCloseTo(35, 5);

    const zero = computeMonochromeBarSegments({
      promptTokens: 0,
      toolsTokens: null,
      messagesTokens: 0,
      reservedOutputTokens: 0,
      totalUsed: 0,
      maxTokens: 1_000_000,
    });
    expect(zero).toEqual({
      promptPct: 0,
      toolsPct: 0,
      messagesPct: 0,
      reservedOutputPct: 0,
      freePct: 100,
    });
  });

  it('reconciles token identities, frozen prefix + FTS5 delta memory, reserved output, and harness-base tools', () => {
    const frozenPreview: PromptPreviewResponse = {
      ...SAMPLE_PREVIEW,
      prompt_frozen: true,
      frozen_prompt_tokens: 4_200,
      delta_memory_tokens: 380,
      delta_memory_entries: 3,
      reserved_output_tokens: 16_000,
      tools_included_in_harness_base: true,
    };
    const reconciled = computePromptContextOverview({
      mode: 'session',
      sessionContext: {
        tokens: 18_400,
        prev_tokens: 16_000,
        window: 200_000,
      },
      promptPreview: frozenPreview,
      running: false,
    });
    expect(reconciled.promptFrozen).toBe(true);
    expect(reconciled.frozenPromptTokens).toBe(4_200);
    expect(reconciled.deltaMemoryTokens).toBe(380);
    expect(reconciled.deltaMemoryEntries).toBe(3);
    expect(reconciled.promptTokens).toBe(4_580);
    expect(reconciled.toolsTokens).toBeNull();
    expect(reconciled.toolsIncludedInHarnessBase).toBe(true);
    expect(reconciled.messagesTokens).toBe(18_400 - 4_580);
    expect(reconciled.reservedOutputTokens).toBe(16_000);
    expect(reconciled.freeTokens).toBe(200_000 - 18_400 - 16_000);
    // Strict identity equations
    expect(
      reconciled.promptTokens +
        (reconciled.toolsTokens ?? 0) +
        reconciled.messagesTokens,
    ).toBe(reconciled.totalUsed);
    expect(
      reconciled.totalUsed +
        reconciled.freeTokens +
        reconciled.reservedOutputTokens,
    ).toBe(reconciled.maxTokens);
    expect(
      reconciled.usedPct + reconciled.freePct + reconciled.reservedOutputPct,
    ).toBeCloseTo(100, 5);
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

  it('Issue #295 regression: never clamps pre-Turn-1 window=0 to 1 and falls back to modelContextWindow -> DEFAULT_CONTEXT_MAX_TOKENS', () => {
    const preTurnPreview: PromptPreviewResponse = {
      ...SAMPLE_PREVIEW,
      total_prompt_tokens: 2_100,
    };

    // Pre-Turn-1 with window === 0 + modelContextWindow: 1_000_000 renders 2.1K / 1M · 0.2%
    const withModelWindow = computePromptContextOverview({
      mode: 'session',
      sessionContext: {
        tokens: 0,
        prev_tokens: 0,
        window: 0,
      },
      promptPreview: preTurnPreview,
      modelContextWindow: 1_000_000,
      running: false,
    });
    expect(withModelWindow.totalUsed).toBe(2_100);
    expect(withModelWindow.maxTokens).toBe(1_000_000);
    expect(withModelWindow.freeTokens).toBe(997_900);
    expect(formatOverviewTokens(withModelWindow.totalUsed)).toBe('2.1K');
    expect(formatOverviewTokens(withModelWindow.maxTokens)).toBe('1M');
    expect(formatOverviewPct(withModelWindow.usedPct)).toBe('0.2%');

    // Pre-Turn-1 with window === 0 and 200K model window
    const with200kModel = computePromptContextOverview({
      mode: 'session',
      sessionContext: {
        tokens: 0,
        prev_tokens: 0,
        window: 0,
      },
      promptPreview: preTurnPreview,
      modelContextWindow: 200_000,
      running: false,
    });
    expect(with200kModel.maxTokens).toBe(200_000);
    expect(formatOverviewTokens(with200kModel.maxTokens)).toBe('200.0K');
    expect(formatOverviewPct(with200kModel.usedPct)).toBe('1.1%');

    // Pre-Turn-1 with window === 0 and no catalog window falls back to DEFAULT_CONTEXT_MAX_TOKENS (never 1)
    const fallbackDefault = computePromptContextOverview({
      mode: 'session',
      sessionContext: {
        tokens: 0,
        prev_tokens: 0,
        window: 0,
      },
      promptPreview: preTurnPreview,
      running: false,
    });
    expect(fallbackDefault.maxTokens).toBe(DEFAULT_CONTEXT_MAX_TOKENS);
    expect(fallbackDefault.maxTokens).toBeGreaterThan(1);
    expect(formatOverviewPct(fallbackDefault.usedPct)).toBe('0.2%');

    // Model catalog context_window takes priority over stale/default sessionWindow
    expect(
      resolveEffectiveContextWindow({
        sessionWindow: 200_000,
        modelContextWindow: 400_000,
      }),
    ).toBe(400_000);
    // When model catalog window is absent, positive sessionWindow is used
    expect(
      resolveEffectiveContextWindow({
        sessionWindow: 256_000,
        modelContextWindow: null,
      }),
    ).toBe(256_000);
    // Negative / zero / NaN session window falls back cleanly
    expect(
      resolveEffectiveContextWindow({
        sessionWindow: -10,
        modelContextWindow: 200_000,
      }),
    ).toBe(200_000);
    expect(
      resolveEffectiveContextWindow({
        sessionWindow: Number.NaN,
        modelContextWindow: 0,
      }),
    ).toBe(DEFAULT_CONTEXT_MAX_TOKENS);

    // Harness catalog lookup prioritizes session model -> bot default -> harness first model
    const fakeHarnesses = [
      {
        harness_id: 'claude',
        models: [
          { model_id: 'claude-opus', context_window: 200_000 },
          { model_id: 'claude-1m', context_window: 1_000_000 },
        ],
      },
      {
        harness_id: 'agy',
        models: [{ model_id: 'gemini-4', context_window: 1_000_000 }],
      },
    ] as unknown as readonly HarnessInfo[];

    expect(
      resolveModelContextWindow({
        harnesses: fakeHarnesses,
        harnessId: 'claude',
        sessionModel: 'claude-1m',
        botDefaultModel: 'claude-opus',
      }),
    ).toBe(1_000_000);
    expect(
      resolveModelContextWindow({
        harnesses: fakeHarnesses,
        harnessId: 'claude',
        sessionModel: null,
        botDefaultModel: 'claude-opus',
      }),
    ).toBe(200_000);
    expect(
      resolveModelContextWindow({
        harnesses: fakeHarnesses,
        harnessId: 'agy',
        sessionModel: null,
        botDefaultModel: null,
      }),
    ).toBe(1_000_000);
    expect(
      resolveModelContextWindow({
        harnesses: [],
        harnessId: 'agy',
        sessionModel: 'gemini-4',
      }),
    ).toBeNull();

    // Cross-harness isolation: explicit harnessId missing from catalog must return null (never cross-scan other harnesses)
    const partialHarnesses = [
      {
        harness_id: 'claude',
        models: [
          { model_id: 'Claude Opus 5.5', context_window: 200_000 },
          { model_id: 'shared-model', context_window: 200_000 },
        ],
      },
      {
        harness_id: 'native',
        models: [{ model_id: 'shared-model', context_window: 1_000_000 }],
      },
    ] as unknown as readonly HarnessInfo[];

    expect(
      resolveModelContextWindow({
        harnesses: partialHarnesses,
        harnessId: 'agy',
        sessionModel: null,
        botDefaultModel: 'Claude Opus 5.5',
      }),
    ).toBeNull();
    expect(
      resolveModelContextWindow({
        harnesses: partialHarnesses,
        harnessId: 'codex',
        sessionModel: 'shared-model',
        botDefaultModel: null,
      }),
    ).toBeNull();
    // Same-named model resolves within its own harness without leaking across harnesses
    expect(
      resolveModelContextWindow({
        harnesses: partialHarnesses,
        harnessId: 'native',
        sessionModel: 'shared-model',
      }),
    ).toBe(1_000_000);
    // Fallback to DEFAULT_CONTEXT_MAX_TOKENS when explicit harness is absent from catalog
    const missingHarnessOverview = computePromptContextOverview({
      mode: 'session',
      sessionContext: { tokens: 0, prev_tokens: 0, window: 0 },
      promptPreview: preTurnPreview,
      modelContextWindow: resolveModelContextWindow({
        harnesses: partialHarnesses,
        harnessId: 'agy',
        sessionModel: null,
        botDefaultModel: 'Claude Opus 5.5',
      }),
      running: false,
    });
    expect(missingHarnessOverview.maxTokens).toBe(DEFAULT_CONTEXT_MAX_TOKENS);
  });

  it('recomputes freeTokens from effective contextWindow when model catalog overrides stale session window', () => {
    const staleBreakdown = {
      precision: 'exact' as const,
      system_prompt: 12_000,
      skills: 3_000,
      memory_files: 1_200,
      system_tools: 10_000,
      messages: 20_000,
      free_space: 153_800,
      autocompact_buffer: 0,
    };

    const idleOverview = computePromptContextOverview({
      mode: 'session',
      sessionContext: {
        tokens: 46_200,
        prev_tokens: 46_200,
        window: 200_000,
        breakdown: staleBreakdown,
      },
      modelContextWindow: 400_000,
      running: false,
    });
    expect(idleOverview.maxTokens).toBe(400_000);
    expect(idleOverview.totalUsed).toBe(46_200);
    expect(idleOverview.freeTokens).toBe(353_800);

    const streamingOverview = computePromptContextOverview({
      mode: 'session',
      sessionContext: {
        tokens: 46_200,
        prev_tokens: 46_200,
        window: 200_000,
        breakdown: staleBreakdown,
      },
      modelContextWindow: 400_000,
      running: true,
    });
    expect(streamingOverview.maxTokens).toBe(400_000);
    expect(streamingOverview.totalUsed).toBe(46_200);
    expect(streamingOverview.freeTokens).toBe(353_800);

    // Reconciled identity: freeTokens = maxTokens - totalUsed - reservedOutputTokens
    const matchingOverview = computePromptContextOverview({
      mode: 'session',
      sessionContext: {
        tokens: 46_200,
        prev_tokens: 46_200,
        window: 200_000,
        breakdown: {
          ...staleBreakdown,
          autocompact_buffer: 13_800,
          free_space: 140_000,
        },
      },
      modelContextWindow: 200_000,
      running: false,
    });
    expect(matchingOverview.maxTokens).toBe(200_000);
    expect(matchingOverview.freeTokens).toBe(140_000);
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

    const space = getWorkbenchState().spacesByKey[botSpaceKey('bot_a')];
    expect(selectSpaceTabsByKind(space, 'context')).toHaveLength(1);
    expect(selectFocusedGroupAndTab(space)?.tab?.id).toBe(
      'context:session:sess_42',
    );

    // Switching back to bot-level or another session still keeps strictly 1 context tab
    const nextBotTab = actions.openContextTab('bot_a', {
      sessionId: null,
      title: '提示词与上下文',
    });
    expect(nextBotTab.id).toBe('context:bot:bot_a');
    const updatedSpace = getWorkbenchState().spacesByKey[botSpaceKey('bot_a')];
    expect(selectSpaceTabsByKind(updatedSpace, 'context')).toHaveLength(1);
    expect(selectFocusedGroupAndTab(updatedSpace)?.tab?.id).toBe(
      'context:bot:bot_a',
    );
  });
});
