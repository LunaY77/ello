import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axe from 'axe-core';
import { useState } from 'react';
import { describe, expect, it, vi } from 'vitest';

import { CommentChipPopover } from './CommentChipPopover';
import { Composer } from './Composer';
import { ContextPopover } from './ContextPopover';
import { ModelPickerPopover } from './ModelPickerPopover';
import { PermissionPopover } from './PermissionPopover';

import type { ReasoningEffort } from '@/lib/api';
import { buildHarnessCapabilityCatalog } from '@/lib/composer';
import { draftKey, getComposerDraftsActions } from '@/store/composer-drafts';
import { getPrefsActions, getPrefsState } from '@/store/prefs';
import { getWorkbenchState } from '@/store/workbench';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createDefaultHarnesses,
  SEED_BOT_IDS,
  SEED_PROJECT_IDS,
  SEED_WORKTREE_IDS,
} from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('Composer Workbench features', () => {
  it('renders Antigravity single-list ModelPickerPopover scoped to bot harness with right-hover Thinking effort flyout and zero harness/usage/upgrade/new chrome', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({
      title: '调研任务',
      bot_id: SEED_BOT_IDS.researcher,
      project_id: SEED_PROJECT_IDS.ello,
      worktree_id: SEED_WORKTREE_IDS.elloMain,
      harness_id: 'agy',
      effective_config: {
        model: 'Gemini 4 Hydrogen',
        effort: 'high',
        fast: false,
        permission_mode: 'accept_edits',
        computer_target: 'local',
      },
      context: { tokens: 52_800, prev_tokens: 47_500, window: 1_000_000 },
    });
    const shell = createTestShell(backend);
    const user = userEvent.setup();

    renderWithProviders(
      <Composer sessionId={session.id} onSubmit={vi.fn()} />,
      { shell },
    );

    const modelBtn = await screen.findByRole('button', {
      name: /模型: Gemini 4 Hydrogen/,
    });
    await user.click(modelBtn);

    const menu = await screen.findByTestId('model-picker-menu');
    // 仅展示当前 Bot 所属 Antigravity 引擎模型，不渲染任何 Harness 切换器或 Usage/Upgrade/New 标签
    const agyHarness = backend.harnesses.find((h) => h.harness_id === 'agy');
    for (const model of agyHarness?.models ?? []) {
      expect(
        within(menu).getByRole('menuitemradio', {
          name: new RegExp(model.display_name),
        }),
      ).toBeInTheDocument();
    }
    expect(
      within(menu).queryByRole('menuitemradio', { name: /Claude Opus 5\.5/ }),
    ).toBeNull();
    expect(screen.queryByRole('tablist')).toBeNull();
    expect(
      screen.queryByText(/View Usage|Google AI Ultra|Upgrade|New/),
    ).toBeNull();

    // 悬浮到 Gemini 4 Neon Max 行：右侧展开 Thinking effort 浮层，动态裁剪（无 Max 与 Ultracode）
    const neonRow = within(menu).getByRole('menuitemradio', {
      name: /Gemini 4 Neon Max/,
    });
    await user.hover(neonRow);

    const flyout = await screen.findByTestId('thinking-effort-flyout');
    expect(within(flyout).getByText('思考强度')).toBeInTheDocument();
    expect(
      within(flyout).getByRole('menuitemradio', { name: '低' }),
    ).toBeInTheDocument();
    expect(
      within(flyout).getByRole('menuitemradio', { name: '中' }),
    ).toBeInTheDocument();
    expect(
      within(flyout).getByRole('menuitemradio', { name: '高' }),
    ).toBeInTheDocument();
    expect(
      within(flyout).getByRole('menuitemradio', { name: '超高' }),
    ).toBeInTheDocument();
    expect(
      within(flyout).queryByRole('menuitemradio', { name: '极高' }),
    ).toBeNull();
    expect(
      within(flyout).queryByRole('menuitemcheckbox', { name: /Ultracode/ }),
    ).toBeNull();

    // 在右侧浮层点击「超高」同时切换模型与思考强度并关闭弹层
    await user.click(
      within(flyout).getByRole('menuitemradio', { name: '超高' }),
    );

    await waitFor(() => {
      const updated = backend.session(session.id);
      expect(updated?.effective_config.model).toBe('Gemini 4 Neon Max');
      expect(updated?.effective_config.effort).toBe('xhigh');
    });
    expect(screen.queryByTestId('model-picker-menu')).toBeNull();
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
      ultracode: false,
      engine: 'claude',
    });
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

    // 1. 打开弹层：Opus=低，Sonnet=高，Haiku=中；切换 Opus 为 超高(xhigh)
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

    // 2. 再次打开：Opus=超高，但 Sonnet 仍保持 高，Haiku 仍保持 中（互不污染！）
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

    // 3. 问题 2：当前激活仍是 Opus，悬浮到非当前选中模型 Sonnet 上，右侧浮层必须给「高」打勾！
    await user.hover(sonnetRow);
    flyout = await screen.findByTestId('thinking-effort-flyout');
    const highItem = within(flyout).getByRole('menuitemradio', { name: '高' });
    expect(highItem).toHaveAttribute('aria-checked', 'true');
    expect(highItem.querySelector('svg')).not.toBeNull();
    expect(
      within(flyout).getByRole('menuitemradio', { name: '超高' }),
    ).toHaveAttribute('aria-checked', 'false');

    // 4. 直接点击 Sonnet 行切换模型，恢复其独立保存的「高」，而不是继承 Opus 的「超高」
    await user.click(sonnetRow);
    const trigger = screen.getByTestId('model-picker-trigger');
    expect(trigger).toHaveTextContent('Claude Sonnet 5.5');
    expect(trigger).toHaveTextContent('高');
  });

  it('renders 7-row exact integer ContextPopover, retains Compact button, and never resets to 0 while streaming', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({
      title: '上下文测试',
      bot_id: SEED_BOT_IDS.devLead,
      project_id: SEED_PROJECT_IDS.ello,
      context: { tokens: 120_000, prev_tokens: 112_400, window: 1_000_000 },
    });
    const shell = createTestShell(backend);
    const user = userEvent.setup();

    function DualStateHarness() {
      const [running, setRunning] = useState(false);
      return (
        <>
          <button
            type="button"
            onClick={() => {
              setRunning((prev) => !prev);
            }}
          >
            toggle-running
          </button>
          <Composer
            sessionId={session.id}
            running={running}
            contextBreakdown={
              running
                ? undefined
                : {
                    precision: 'exact',
                    system_prompt: 12_000,
                    system_tools: 31_000,
                    skills: 5_000,
                    memory_files: 2_000,
                    messages: 70_000,
                    autocompact_buffer: 33_000,
                    free_space: 847_000,
                  }
            }
            onSubmit={vi.fn()}
          />
        </>
      );
    }

    renderWithProviders(<DualStateHarness />, { shell });

    const ctxBtn = await screen.findByRole('button', {
      name: /Context 120\.0k\/1M/,
    });
    await user.click(ctxBtn);

    // 空闲态：精确整型 7 行明细 + 内嵌压缩历史按钮
    expect(await screen.findByText('系统提示词')).toBeInTheDocument();
    expect(screen.getByText('系统工具')).toBeInTheDocument();
    expect(screen.getByText('技能')).toBeInTheDocument();
    expect(screen.getByText('记忆文件')).toBeInTheDocument();
    expect(screen.getByText('对话消息')).toBeInTheDocument();
    expect(screen.getByText('自动压缩预留')).toBeInTheDocument();
    expect(screen.getByText('可用空间')).toBeInTheDocument();
    expect(screen.getByText('70,000')).toBeInTheDocument();
    expect(screen.getByText('847,000')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '压缩历史' }));
    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) =>
            req.method === 'POST' &&
            req.path === `/v1/sessions/${session.id}/compact`,
        ),
      ).toBe(true);
    });

    // 切换到运行态（即使后端瞬间上报 0）：保留压缩后的非零精确快照，绝不归零，且底部显示停止按钮
    await user.click(screen.getByRole('button', { name: 'toggle-running' }));
    const ctxBtnRunning = await screen.findByRole('button', {
      name: /Context [1-9]\d*\.\dk\/1M/,
    });
    await user.click(ctxBtnRunning);
    const streamingExact = await screen.findByTestId('context-streaming-exact');
    expect(streamingExact.textContent).not.toMatch(/^0\s*\//);
    expect(screen.queryByRole('button', { name: '压缩历史' })).toBeNull();

    // 等待 C13 280ms 防误停保护窗过去后再点击停止
    await new Promise((resolve) => {
      window.setTimeout(resolve, 310);
    });
    await user.click(screen.getByRole('button', { name: '停止' }));
    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) =>
            req.method === 'POST' &&
            req.path === `/v1/sessions/${session.id}/stop`,
        ),
      ).toBe(true);
    });
  });

  it('shows synced code comments chip with modified badge, jumps to code, and deletes with Undo', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({
      title: '批注同步',
      worktree_id: SEED_WORKTREE_IDS.elloMain,
    });
    backend.codeComments.push({
      id: 'c-test-1',
      project_id: SEED_PROJECT_IDS.ello,
      session_id: session.id,
      worktree_id: SEED_WORKTREE_IDS.elloMain,
      file_path: 'python/ello/agents/__init__.py',
      start_line: 44,
      end_line: 48,
      side: 'new',
      commit_sha: 'HEAD',
      body: '这里检查白名单逻辑',
      anchor: { kind: 'file', uri: 'python/ello/agents/__init__.py' },
      status: 'open',
      revision: 1,
      created_at: '2026-12-02T08:00:00.000Z',
      updated_at: '2026-12-02T08:00:00.000Z',
    });
    const shell = createTestShell(backend);
    const user = userEvent.setup();
    getPrefsActions().setRightPanelOpen(false);

    renderWithProviders(
      <Composer sessionId={session.id} onSubmit={vi.fn()} />,
      { shell },
    );

    const chipBtn = await screen.findByRole('button', { name: '1 条批注' });
    await user.click(chipBtn);

    expect(await screen.findByText('__init__.py')).toBeInTheDocument();
    expect(screen.getByText('L44-48')).toBeInTheDocument();
    expect(screen.getByText('这里检查白名单逻辑')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: /跳到代码 L44-48/ }));
    expect(getWorkbenchState().codeFlash).toEqual({
      file: 'python/ello/agents/__init__.py',
      start: 44,
      end: 48,
    });
    expect(getWorkbenchState().activeTab).toBe(
      'file:python/ello/agents/__init__.py',
    );
    expect(getPrefsState().rightPanel.open).toBe(true);

    await user.click(screen.getByRole('button', { name: '1 条批注' }));
    await user.click(screen.getByRole('button', { name: '移除批注' }));
    await waitFor(() => {
      expect(backend.codeComments.some((c) => c.id === 'c-test-1')).toBe(false);
    });
  });

  it('opens Orca-style PermissionPopover on single icon click, switches across 4 modes with amber Full access, and supports keyboard navigation', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({ title: '权限测试' });
    const shell = createTestShell(backend);
    const user = userEvent.setup();
    const onPermissionChange = vi.fn();
    const key = draftKey(session.id);
    getComposerDraftsActions().addComposerChip(key, {
      id: 'file:init',
      type: 'file',
      label: '@__init__.py#L14-20',
    });

    renderWithProviders(
      <Composer
        sessionId={session.id}
        onPermissionChange={onPermissionChange}
        onSubmit={vi.fn()}
      />,
      { shell },
    );

    expect(screen.getByText('__init__.py#L14-20')).toBeInTheDocument();
    expect(screen.queryByText('@__init__.py#L14-20')).toBeNull();
    await user.click(
      screen.getByRole('button', { name: '移除 __init__.py#L14-20' }),
    );
    expect(screen.queryByText('__init__.py#L14-20')).toBeNull();

    // 确认旧版 4 按钮横向分段条已移除，仅保留单图标触发按钮
    expect(screen.queryByRole('radiogroup', { name: '权限' })).toBeNull();
    const permTrigger = screen.getByTestId('permission-trigger');
    expect(permTrigger).toHaveAttribute('aria-haspopup', 'menu');

    // 点击展开 Orca 风格 4 项竖向弹窗菜单
    await user.click(permTrigger);
    const permMenu = await screen.findByTestId('permission-menu');
    expect(within(permMenu).getAllByRole('menuitemradio')).toHaveLength(4);
    expect(
      within(permMenu).getByTestId('permission-active-dot'),
    ).toBeInTheDocument();

    // 切换至智能代审 (smart_auto)
    await user.click(
      within(permMenu).getByRole('menuitemradio', { name: /智能代审/ }),
    );
    expect(onPermissionChange).toHaveBeenCalledWith('smart_auto');
    expect(screen.queryByTestId('permission-menu')).toBeNull();

    // 再次打开并用键盘 ArrowDown + Enter 切换至完全放行 (full_access)，验证琥珀警示类与持久化
    await user.click(permTrigger);
    await screen.findByTestId('permission-menu');
    await user.keyboard('{ArrowDown}{Enter}');
    expect(onPermissionChange).toHaveBeenCalledWith('full_access');
    expect(permTrigger).toHaveAttribute('data-perm-mode', 'full_access');
    expect(permTrigger.className).toContain('text-[var(--warning)]');

    await waitFor(() => {
      expect(
        backend.session(session.id)?.effective_config.permission_mode,
      ).toBe('full_access');
    });
  });

  it('has zero axe violations across popovers, Orca permission popover, Antigravity model flyout, and rich composer', async () => {
    const { container } = renderWithProviders(
      <div>
        <ContextPopover
          ctxTokens={52.8}
          ctxPrevTokens={47.5}
          running={false}
          onCompact={vi.fn()}
        />
        <ModelPickerPopover
          engine="agy"
          model="Gemini 4 Hydrogen"
          effort="xhigh"
          fast={true}
          defaultOpen
          defaultFlyoutModel="gemini-4-hydrogen"
          onChange={vi.fn()}
        />
        <PermissionPopover value="full_access" defaultOpen onChange={vi.fn()} />
        <CommentChipPopover
          comments={[
            {
              id: 'c1',
              project_id: SEED_PROJECT_IDS.ello,
              session_id: 's1',
              worktree_id: SEED_WORKTREE_IDS.elloMain,
              file_path: 'python/ello/agents/__init__.py',
              start_line: 44,
              end_line: 48,
              side: 'new',
              commit_sha: 'HEAD',
              body: '检查这里',
              anchor: { kind: 'file', uri: 'python/ello/agents/__init__.py' },
              status: 'open',
              revision: 1,
              created_at: '2026-12-02T08:00:00.000Z',
              updated_at: '2026-12-02T08:00:00.000Z',
            },
          ]}
        />
        <Composer sessionId="s1" onSubmit={vi.fn()} />
      </div>,
    );
    const result = await axe.run(container, {
      rules: { 'color-contrast': { enabled: false } },
    });
    expect(result.violations.map((v) => v.id)).toEqual([]);
  });
});
