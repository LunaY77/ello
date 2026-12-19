import { fireEvent, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { PromptContextTab } from './PromptContextTab';
import { SoulCard } from './SoulCard';

import { ContextPopover } from '@/features/session';
import { getPrefsActions } from '@/store/prefs';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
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

    await user.type(editor, '\n- Appended rule.');
    await user.click(screen.getByTestId('prompt-layer-save-global_rules'));
    await waitFor(() => {
      expect(backend.globalRulesContent).toContain('- Appended rule.');
    });
  });

  it('edits MEMORY.md via /v1/bots/{bot_id}/memory-index and preserves non-zero snapshot while streaming', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      title: '流式记忆测试',
      bot_id: SEED_BOT_IDS.devLead,
      project_id: SEED_PROJECT_IDS.ello,
      context: { tokens: 24_000, prev_tokens: 24_000, window: 1_000_000 },
    });
    const shell = createTestShell(backend);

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

    renderWithProviders(<StreamingHarness />, { shell });

    expect(await screen.findByTestId('prompt-context-total')).toHaveTextContent(
      '24.0K',
    );

    // Enter streaming state: retains non-zero total and disables compact button
    await user.click(screen.getByTestId('toggle-streaming'));
    expect(screen.getByTestId('prompt-context-total')).toHaveTextContent(
      '24.0K',
    );
    expect(screen.getByTestId('prompt-context-compact-btn')).toBeDisabled();

    // Edit MEMORY.md via authoritative /memory-index endpoint
    await user.click(screen.getByTestId('prompt-layer-hover-edit-memory'));
    const memEditor = await screen.findByTestId('prompt-layer-editor-memory');
    await user.clear(memEditor);
    await user.type(memEditor, '# Memory\n- Updated index rule');
    await user.click(screen.getByTestId('prompt-layer-save-memory'));

    await waitFor(() => {
      expect(backend.memoryIndices[SEED_BOT_IDS.devLead]).toBe(
        '# Memory\n- Updated index rule',
      );
    });
  });

  it('wires ContextPopover and SoulCard entry points to open/focus the right workbench context tab', async () => {
    const user = userEvent.setup();
    const onOpenInspector = vi.fn();
    const backend = new FakeBackend();
    const bot = backend.bots[0];
    if (!bot) throw new Error('expected default bot');

    renderWithProviders(
      <div>
        <ContextPopover
          ctxTokens={18_400}
          ctxPrevTokens={18_400}
          ctxWindow={1_000_000}
          running={false}
          onOpenInspector={onOpenInspector}
          defaultOpen
        />
        <SoulCard botId={bot.id} />
      </div>,
      { shell: createTestShell(backend) },
    );

    // Entry 1: ContextPopover
    await user.click(screen.getByTestId('context-open-inspector'));
    expect(onOpenInspector).toHaveBeenCalledTimes(1);
    await waitFor(() => {
      expect(screen.queryByTestId('context-open-inspector')).toBeNull();
    });

    // Entry 2: SoulCard opens right workbench tab idempotently
    getWorkbenchActions().openSessionTab({
      botId: bot.id,
      sessionId: 'sess_active_9',
      title: '权限审查',
    });
    await user.click(screen.getByTestId('soul-preview-prompt-btn'));
    await user.click(screen.getByTestId('soul-preview-prompt-btn'));

    const layout = getWorkbenchState().spacesByKey[botSpaceKey(bot.id)];
    expect(layout?.secondary?.activeTabId).toBe(
      'context:session:sess_active_9',
    );
    expect(
      layout?.secondary?.tabs.filter(
        (tab) => tab.id === 'context:session:sess_active_9',
      ),
    ).toHaveLength(1);
  });
});
