import { fireEvent, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { PromptContextTab } from './PromptContextTab';

import { paths } from '@/config/paths';
import { LiveBotConfigView } from '@/features/bots';
import { Composer, ContextPopover } from '@/features/session';
import { registerNavigator } from '@/lib/navigation';
import { getPrefsActions } from '@/store/prefs';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
  selectFocusedGroupAndTab,
  selectSpaceTabsByKind,
} from '@/store/workbench';
import {
  FakeBackend,
  SEED_BOT_IDS,
  SEED_PROJECT_IDS,
} from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('PromptContextTab & dual entry points', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    resetWorkbenchState();
  });

  it('renders monochrome overview, 7 layers, read-only labels, expand/collapse, and copy feedback', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      title: '上下文检查',
      bot_id: SEED_BOT_IDS.devLead,
      project_id: SEED_PROJECT_IDS.ello,
      harness_id: 'agy',
      context: {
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
    });

    renderWithProviders(
      <PromptContextTab botId={SEED_BOT_IDS.devLead} sessionId={session.id} />,
      { shell: createTestShell(backend) },
    );

    expect(
      await screen.findByTestId('prompt-context-channel'),
    ).toHaveTextContent('AGY · 首轮附注');
    expect(screen.getByTestId('prompt-context-total')).toHaveTextContent(
      '18.4K',
    );
    expect(screen.getByTestId('prompt-context-sub')).toHaveTextContent(
      '/ 1M · 1.8%',
    );
    expect(screen.getByTestId('prompt-context-bar-prompt')).toBeInTheDocument();
    expect(screen.getByTestId('prompt-context-bar-tools')).toBeInTheDocument();
    expect(
      screen.getByTestId('prompt-context-bar-messages'),
    ).toBeInTheDocument();

    // 7 layers rendered in collapsed state
    expect(screen.getByTestId('prompt-layer-runtime')).toBeInTheDocument();
    expect(screen.getByTestId('prompt-layer-global_rules')).toBeInTheDocument();
    expect(screen.getByTestId('prompt-layer-soul')).toBeInTheDocument();
    expect(screen.getByTestId('prompt-layer-memory')).toBeInTheDocument();
    expect(screen.getByTestId('prompt-layer-rules')).toBeInTheDocument();
    expect(screen.getByTestId('prompt-layer-first_run')).toBeInTheDocument();
    expect(screen.getByTestId('prompt-layer-skills')).toBeInTheDocument();

    // Expand read-only runtime layer & copy
    await user.click(screen.getByTestId('prompt-layer-toggle-runtime'));
    expect(
      screen.getByTestId('prompt-layer-content-runtime'),
    ).toHaveTextContent('# Runtime Context');
    await user.click(screen.getByTestId('prompt-layer-copy-runtime'));
    expect(screen.getByTestId('prompt-layer-copy-runtime')).toHaveTextContent(
      '已复制',
    );
  });

  it('fetches authoritative document before editing, guards Chinese IME, and persists with expected_etag', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      title: '原地编辑测试',
      bot_id: SEED_BOT_IDS.devLead,
      project_id: SEED_PROJECT_IDS.ello,
    });

    renderWithProviders(
      <PromptContextTab botId={SEED_BOT_IDS.devLead} sessionId={session.id} />,
      { shell: createTestShell(backend) },
    );

    await screen.findByTestId('prompt-layer-soul');
    await user.click(screen.getByTestId('prompt-layer-toggle-soul'));
    await user.click(screen.getByTestId('prompt-layer-edit-soul'));

    const editor = await screen.findByTestId('prompt-layer-editor-soul');
    expect(editor).toHaveValue(backend.souls[SEED_BOT_IDS.devLead]);
    expect(
      backend.requests.some(
        (r) =>
          r.method === 'GET' &&
          r.path === `/v1/bots/${SEED_BOT_IDS.devLead}/soul`,
      ),
    ).toBe(true);

    // IME composing Escape and Cmd+S must be ignored
    fireEvent.keyDown(editor, {
      key: 'Escape',
      isComposing: true,
      keyCode: 229,
    });
    expect(screen.getByTestId('prompt-layer-editor-soul')).toBeInTheDocument();

    await user.clear(editor);
    await user.type(editor, '# Updated Authoritative Soul\nLine two.');
    expect(
      screen.getByTestId('prompt-layer-live-tokens-soul'),
    ).toHaveTextContent('未保存');

    fireEvent.keyDown(editor, {
      key: 's',
      metaKey: true,
      isComposing: true,
      keyCode: 229,
    });
    expect(backend.souls[SEED_BOT_IDS.devLead]).not.toBe(
      '# Updated Authoritative Soul\nLine two.',
    );

    // Non-composing Cmd+S saves cleanly
    await user.keyboard('{Meta>}s{/Meta}');
    await waitFor(() => {
      expect(backend.souls[SEED_BOT_IDS.devLead]).toBe(
        '# Updated Authoritative Soul\nLine two.',
      );
    });
    await waitFor(() => {
      expect(screen.queryByTestId('prompt-layer-editor-soul')).toBeNull();
    });
  });

  it('supports creating empty global rules (RULES.md) and handles 409 ETag conflict with reload', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.globalRulesContent = '';
    backend.globalRulesExists = false;

    renderWithProviders(
      <PromptContextTab botId={SEED_BOT_IDS.devLead} sessionId={null} />,
      { shell: createTestShell(backend) },
    );

    await screen.findByTestId('prompt-layer-global_rules');
    expect(screen.queryByTestId('prompt-context-compact-btn')).toBeNull();
    expect(
      screen.getByTestId('prompt-layer-tokens-global_rules'),
    ).toHaveTextContent('0');

    await user.click(screen.getByTestId('prompt-layer-toggle-global_rules'));
    expect(
      screen.getByTestId('prompt-layer-empty-global_rules'),
    ).toBeInTheDocument();

    await user.click(screen.getByTestId('prompt-layer-edit-global_rules'));
    const editor = await screen.findByTestId(
      'prompt-layer-editor-global_rules',
    );
    await user.type(editor, '# Created Global Rules\n- Keep concise.');

    // Simulate concurrent external update to force 409 ETag conflict
    backend.globalRulesContent = '# External Update\n- Server wins first.';
    backend.globalRulesExists = true;

    await user.click(screen.getByTestId('prompt-layer-save-global_rules'));
    expect(
      await screen.findByTestId('prompt-layer-conflict-global_rules'),
    ).toBeInTheDocument();
    // Draft is preserved on conflict
    expect(editor).toHaveValue('# Created Global Rules\n- Keep concise.');

    // Reload authoritative content and save cleanly
    await user.click(screen.getByTestId('prompt-layer-reload-global_rules'));
    await waitFor(() => {
      expect(editor).toHaveValue('# External Update\n- Server wins first.');
    });
    expect(
      screen.queryByTestId('prompt-layer-conflict-global_rules'),
    ).toBeNull();
    expect(
      screen.getByTestId('prompt-layer-live-tokens-global_rules'),
    ).not.toHaveTextContent('0 tok');

    await user.type(editor, '\n- Appended rule.');
    await user.click(screen.getByTestId('prompt-layer-save-global_rules'));
    await waitFor(() => {
      expect(backend.globalRulesContent).toContain('- Appended rule.');
    });
  });

  it('treats MEMORY.md as a read-only auto-maintained index, navigates to Bot config on link click, and preserves non-zero snapshot while streaming', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const originalMemoryIndex = backend.memoryIndices[SEED_BOT_IDS.devLead];
    const session = backend.addSession({
      title: '流式记忆测试',
      bot_id: SEED_BOT_IDS.devLead,
      project_id: SEED_PROJECT_IDS.ello,
      context: { tokens: 24_000, prev_tokens: 24_000, window: 1_000_000 },
    });
    const shell = createTestShell(backend);
    const navSpy = vi.fn();
    const unregister = registerNavigator(navSpy);

    function StreamingHarness() {
      const [running, setRunning] = useState(false);
      return (
        <>
          <button
            type="button"
            data-testid="toggle-streaming"
            onClick={() => {
              setRunning((prev) => !prev);
            }}
          >
            toggle
          </button>
          <PromptContextTab
            botId={SEED_BOT_IDS.devLead}
            sessionId={session.id}
            runningOverride={running}
          />
        </>
      );
    }

    try {
      renderWithProviders(<StreamingHarness />, { shell });

      expect(
        await screen.findByTestId('prompt-context-total'),
      ).toHaveTextContent('24.0K');

      // Enter streaming state: retains non-zero total and disables compact button
      await user.click(screen.getByTestId('toggle-streaming'));
      expect(screen.getByTestId('prompt-context-total')).toHaveTextContent(
        '24.0K',
      );
      expect(screen.getByTestId('prompt-context-compact-btn')).toBeDisabled();

      // MEMORY.md is strictly read-only (no hover/inline edit buttons) and links to Bot config route
      expect(
        screen.getByTestId('prompt-layer-memory-readonly-badge'),
      ).toHaveTextContent('只读索引');
      expect(screen.queryByTestId('prompt-layer-hover-edit-memory')).toBeNull();

      await user.click(screen.getByTestId('prompt-layer-toggle-memory'));
      expect(screen.queryByTestId('prompt-layer-edit-memory')).toBeNull();
      const openMemoryBtn = screen.getByTestId('prompt-layer-open-memory-tab');
      expect(openMemoryBtn).toHaveTextContent('前往记忆库编辑');
      await user.click(openMemoryBtn);

      expect(navSpy).toHaveBeenCalledWith(
        `/b/${encodeURIComponent(SEED_BOT_IDS.devLead)}?tab=memory`,
        { replace: false, state: undefined },
      );
      expect(backend.memoryIndices[SEED_BOT_IDS.devLead]).toBe(
        originalMemoryIndex,
      );
    } finally {
      unregister();
    }
  });

  it('wires ContextPopover and openContextTab idempotently in the session split workbench', async () => {
    const user = userEvent.setup();
    const onOpenInspector = vi.fn();
    const backend = new FakeBackend();
    const bot = backend.bots[0];
    if (!bot) throw new Error('expected default bot');

    renderWithProviders(
      <ContextPopover
        ctxTokens={18_400}
        ctxPrevTokens={18_400}
        ctxWindow={1_000_000}
        running={false}
        onOpenInspector={onOpenInspector}
        defaultOpen
      />,
      { shell: createTestShell(backend) },
    );

    // Entry 1: ContextPopover
    await user.click(screen.getByTestId('context-open-inspector'));
    expect(onOpenInspector).toHaveBeenCalledTimes(1);
    await waitFor(() => {
      expect(screen.queryByTestId('context-open-inspector')).toBeNull();
    });

    // Entry 2: openContextTab focuses split tab idempotently
    getWorkbenchActions().openSessionTab({
      botId: bot.id,
      sessionId: 'sess_active_9',
      title: '权限审查',
    });
    getWorkbenchActions().openContextTab(bot.id, {
      sessionId: 'sess_active_9',
      title: '提示词与上下文',
    });
    getWorkbenchActions().openContextTab(bot.id, {
      sessionId: 'sess_active_9',
      title: '提示词与上下文',
    });

    const space = getWorkbenchState().spacesByKey[botSpaceKey(bot.id)];
    expect(selectFocusedGroupAndTab(space)?.tab?.id).toBe(
      'context:session:sess_active_9',
    );
    expect(
      selectSpaceTabsByKind(space, 'context').filter(
        (tab) => tab.id === 'context:session:sess_active_9',
      ),
    ).toHaveLength(1);
  });

  it('P1 #1 regression: navigates into target bot space from / and /new and never leaves duplicate context tabs', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const bot = backend.bots[0];
    if (!bot) throw new Error('expected default bot');
    const navSpy = vi.fn();
    const unregister = registerNavigator(navSpy);

    try {
      for (const route of ['/', '/new']) {
        navSpy.mockClear();
        resetWorkbenchState();
        const { unmount } = renderWithProviders(
          <Composer sessionId={null} botId={bot.id} onSubmit={vi.fn()} />,
          { shell: createTestShell(backend), route },
        );

        const trigger = await screen.findByTestId('context-popover-trigger');
        await user.click(trigger);
        const dialog = await screen.findByRole('dialog', { name: 'Context' });
        expect(dialog).toBeInTheDocument();

        await user.click(screen.getByTestId('context-open-inspector'));
        expect(navSpy).toHaveBeenCalledWith(paths.bot.getHref(bot.id), {
          replace: false,
          state: undefined,
        });

        // Opening a child session's context tab afterwards upgrades in-place without leaving duplicate tabs
        getWorkbenchActions().openContextTab(bot.id, {
          sessionId: 'sess_child_follow',
          title: '提示词与上下文',
        });
        const space = getWorkbenchState().spacesByKey[botSpaceKey(bot.id)];
        const contextTabs = selectSpaceTabsByKind(space, 'context');
        expect(contextTabs).toHaveLength(1);
        expect(contextTabs[0]?.id).toBe('context:session:sess_child_follow');

        unmount();
      }
    } finally {
      unregister();
    }
  });

  it('P1 #2 regression: saving SOUL.md in LiveBotConfigView live-syncs side-by-side PromptContextTab', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const bot = backend.bots[0];
    if (!bot) throw new Error('expected default bot');
    const session = backend.addSession({
      title: '双向同步验证',
      bot_id: bot.id,
      project_id: SEED_PROJECT_IDS.ello,
    });

    renderWithProviders(
      <div className="flex">
        <PromptContextTab
          botId={bot.id}
          sessionId={session.id}
          initialExpandedIds={['soul']}
        />
        <LiveBotConfigView botId={bot.id} />
      </div>,
      { shell: createTestShell(backend) },
    );

    expect(
      await screen.findByTestId('prompt-layer-content-soul'),
    ).toHaveTextContent(/开发负责人/);

    await user.click(await screen.findByTestId('bot-header-tab-memory'));
    await user.click(await screen.findByTestId('soul-mode-source'));
    const soulEditor = await screen.findByTestId('soul-source-textarea');
    await user.clear(soulEditor);
    await user.type(soulEditor, '# Edited From BotConfig Side-by-Side');
    await user.click(screen.getByTestId('soul-save-btn'));

    await waitFor(() => {
      expect(screen.getByTestId('prompt-layer-content-soul')).toHaveTextContent(
        '# Edited From BotConfig Side-by-Side',
      );
    });
  });

  it('Issue #295 regression: pre-Turn-1 session with window=0 resolves model context_window instead of / 1 · 100.0%', async () => {
    const backend = new FakeBackend();
    // devLead defaults to claude / Claude Opus 5.5 (200K context_window in seed harnesses)
    const claudeSession = backend.addSession({
      title: '首轮前 Claude 会话',
      bot_id: SEED_BOT_IDS.devLead,
      project_id: SEED_PROJECT_IDS.ello,
      harness_id: 'claude',
      context: {
        tokens: 0,
        prev_tokens: 0,
        window: 0,
      },
    });

    const { unmount } = renderWithProviders(
      <PromptContextTab
        botId={SEED_BOT_IDS.devLead}
        sessionId={claudeSession.id}
      />,
      { shell: createTestShell(backend) },
    );

    const sub = await screen.findByTestId('prompt-context-sub');
    await waitFor(() => {
      expect(sub).toHaveTextContent('/ 200.0K ·');
    });
    expect(sub).not.toHaveTextContent('/ 1 ·');
    expect(sub).not.toHaveTextContent('100.0%');
    unmount();

    // AGY session (Gemini 4 Hydrogen -> 1M context_window in seed harnesses)
    const agySession = backend.addSession({
      title: '首轮前 AGY 会话',
      bot_id: SEED_BOT_IDS.devLead,
      project_id: SEED_PROJECT_IDS.ello,
      harness_id: 'agy',
      context: {
        tokens: 0,
        prev_tokens: 0,
        window: 0,
      },
    });
    agySession.effective_config.model = 'Gemini 4 Hydrogen';

    renderWithProviders(
      <PromptContextTab
        botId={SEED_BOT_IDS.devLead}
        sessionId={agySession.id}
      />,
      { shell: createTestShell(backend) },
    );

    const agySub = await screen.findByTestId('prompt-context-sub');
    await waitFor(() => {
      expect(agySub).toHaveTextContent('/ 1M ·');
    });
    expect(agySub).not.toHaveTextContent('/ 1 ·');
    expect(agySub).not.toHaveTextContent('100.0%');
  });

  it('draws honest linear width without 28% floor, reconciles reserved output + harness-base tools, and expands FTS5 delta memory layer', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      title: '冻结前缀与增量记忆',
      bot_id: SEED_BOT_IDS.devLead,
      project_id: SEED_PROJECT_IDS.ello,
      harness_id: 'agy',
      context: {
        tokens: 2_000,
        prev_tokens: 2_000,
        window: 1_000_000,
      },
    });
    const shell = createTestShell(backend);
    const origFetch = shell.shellOptions.fetch;
    shell.shellOptions.fetch = async (input, init) => {
      const url =
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url;
      if (url.includes('/prompt-preview')) {
        return new Response(
          JSON.stringify({
            bot_id: SEED_BOT_IDS.devLead,
            session_id: session.id,
            harness_id: 'agy',
            engine_channel: 'agy:first_turn_host_context',
            channel_label: 'AGY · 首轮附注',
            total_prompt_tokens: 1_620,
            prompt_frozen: true,
            frozen_prompt_tokens: 1_620,
            delta_memory_tokens: 380,
            delta_memory_entries: 3,
            pending_context_delta_preview:
              '# FTS5 Recall\n- memory/ux.md: 保持 36px 顶栏',
            reserved_output_tokens: 33_000,
            tools_included_in_harness_base: true,
            layers: [
              {
                id: 'soul',
                category: 'soul',
                label: 'SOUL.md',
                monospace_label: true,
                editable: true,
                edit_target: 'bot_soul',
                tokens: 1_620,
                content: '# developer',
              },
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (!origFetch) {
        throw new Error('missing origFetch');
      }
      return origFetch(input, init);
    };

    renderWithProviders(
      <PromptContextTab botId={SEED_BOT_IDS.devLead} sessionId={session.id} />,
      { shell },
    );

    const promptBar = await screen.findByTestId('prompt-context-bar-prompt');
    // 2_000 / 1_000_000 = 0.20% (never inflated to fake 28%)
    expect(promptBar).toHaveStyle({ width: '0.20%' });
    expect(screen.getByTestId('prompt-context-bar-reserved')).toHaveStyle({
      width: '3.30%',
    });
    expect(screen.getByTestId('prompt-context-frozen-badge')).toHaveTextContent(
      '前缀已冻结',
    );
    expect(screen.getByTestId('prompt-context-tools-row')).toHaveTextContent(
      '含于引擎底座',
    );
    expect(screen.getByTestId('prompt-context-reserved-row')).toHaveTextContent(
      '输出预留',
    );
    expect(
      screen.getByTestId('prompt-context-messages-tokens'),
    ).toHaveTextContent('0');

    const deltaLayer = screen.getByTestId('prompt-layer-delta-memory');
    expect(deltaLayer).toHaveTextContent('FTS5 记忆按需增量（3 条）');
    await user.click(screen.getByTestId('prompt-layer-toggle-delta-memory'));
    expect(
      screen.getByTestId('prompt-layer-content-delta-memory'),
    ).toHaveTextContent('memory/ux.md: 保持 36px 顶栏');
  });
});
