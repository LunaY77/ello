import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axe from 'axe-core';
import { useState } from 'react';
import { describe, expect, it, vi } from 'vitest';

import { CommentChipPopover } from './CommentChipPopover';
import { Composer } from './Composer';
import { ContextPopover } from './ContextPopover';
import { ModelPickerPopover } from './ModelPickerPopover';
import { PermissionSegmentedControl } from './PermissionSegmentedControl';

import { HARNESSES } from '@/lib/api';
import { getPrefsState } from '@/store/prefs';
import { draftKey, getUiState } from '@/store/ui';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('Composer Workbench features', () => {
  it('renders 3-column dynamic ModelPickerPopover with capability pruning, ★ Favorites, ⌘1-⌘9, and Unavailable fallback', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession({ title: '调研任务' });
    backend.workbench.setSessionMeta({
      sessionId: session.id,
      botId: 'researcher', // agy harness
      projectId: 'ello',
      branch: 'master',
      pinned: false,
      unread: false,
      muted: false,
      archived: false,
      model: 'Gemini 4 Hydrogen',
      effort: 'high',
      fast: false,
      perm: 'default',
      ctxTokens: 52.8,
      ctxPrevTokens: 47.5,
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

    const listbox = await screen.findByRole('listbox', { name: '模型' });
    // 默认聚焦当前 Bot 绑定的 Antigravity 引擎模型，不混入其他引擎
    for (const model of HARNESSES.agy.models) {
      expect(
        within(listbox).getByRole('option', { name: new RegExp(model) }),
      ).toBeInTheDocument();
    }
    expect(
      within(listbox).queryByRole('option', { name: /Claude Opus 5\.5/ }),
    ).toBeNull();

    // 动态能力裁剪：Antigravity 无 Max 和 Ultracode
    expect(screen.queryByRole('button', { name: 'Max' })).toBeNull();
    expect(screen.queryByRole('button', { name: /Ultracode/ })).toBeNull();

    // 切换思考强度与 Fast
    await user.click(screen.getByRole('button', { name: 'XHigh' }));
    await user.click(screen.getByRole('button', { name: /Fast/ }));

    // 收藏模型并切到收藏栏核验
    await user.click(screen.getByRole('button', { name: '收藏模型' }));
    await user.click(screen.getByRole('tab', { name: '收藏' }));
    expect(
      within(listbox).getByRole('option', { name: /Gemini 4 Hydrogen/ }),
    ).toBeInTheDocument();

    // 切到 Claude 栏核验 CLI 升级提示、Ultracode 与不可用模型标注
    await user.click(screen.getByRole('tab', { name: 'Claude' }));
    expect(screen.getByTestId('cli-upgrade-hint')).toHaveTextContent('2.2.0');
    const unavailableOpt = within(listbox).getByRole('option', {
      name: /Claude Fable 5\.1.*不可用/,
    });
    await user.click(unavailableOpt);
    expect(
      screen.getByRole('button', { name: /切换至 Claude Sonnet 5\.5/ }),
    ).toBeInTheDocument();

    // 切回 Antigravity 并通过 ⌘3 直选第 3 项 Gemini 4 Flash（Flash 最大支持 high，自动从 xhigh 贴近收敛为 high）
    await user.click(screen.getByRole('tab', { name: 'Antigravity' }));
    await user.keyboard('{Meta>}3{/Meta}');

    await waitFor(() => {
      const meta = backend.workbench.sessionMeta.get(session.id);
      expect(meta?.model).toBe('Gemini 4 Flash');
      expect(meta?.effort).toBe('high');
      expect(meta?.fast).toBe(true);
    });
  });

  it('renders 7-row exact integer ContextPopover, retains Compact button, and never resets to 0 while streaming', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession({ title: '上下文测试' });
    backend.workbench.setSessionMeta({
      sessionId: session.id,
      botId: 'dev-lead',
      projectId: 'ello',
      branch: 'master',
      pinned: false,
      unread: false,
      muted: false,
      archived: false,
      ctxTokens: 120.0,
      ctxPrevTokens: 112.4,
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
                ? { totalTokens: 0, prevTotalTokens: 0 }
                : {
                    maxTokens: 1_000_000,
                    totalTokens: 120_000,
                    prevTotalTokens: 112_400,
                    systemPromptTokens: 12_000,
                    systemToolsTokens: 31_000,
                    skillsTokens: 5_000,
                    memoryFilesTokens: 2_000,
                    messagesTokens: 70_000,
                    autocompactBufferTokens: 33_000,
                    freeSpaceTokens: 847_000,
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

    await user.click(screen.getByRole('button', { name: '停止' }));
    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) =>
            req.method === 'POST' &&
            req.path === `/v1/sessions/${session.id}/cancel`,
        ),
      ).toBe(true);
    });
  });

  it('shows synced code comments chip with modified badge, jumps to code, and deletes with Undo', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession({ title: '批注同步' });
    backend.workbench.comments.push({
      id: 'c-test-1',
      sessionId: session.id,
      file: 'python/ello/agents/__init__.py',
      startLine: 44,
      endLine: 48,
      text: { zh: '这里检查白名单逻辑', en: 'Check allowlist logic' },
    });
    const shell = createTestShell(backend);
    const user = userEvent.setup();
    getPrefsState().setRightPanelOpen(false);

    renderWithProviders(
      <Composer sessionId={session.id} onSubmit={vi.fn()} />,
      { shell },
    );

    const chipBtn = await screen.findByRole('button', { name: '1 条批注' });
    await user.click(chipBtn);

    expect(await screen.findByText('__init__.py')).toBeInTheDocument();
    expect(screen.getByText('L44-48')).toBeInTheDocument();
    expect(screen.getByText('已修改')).toBeInTheDocument();
    expect(screen.getByText('这里检查白名单逻辑')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: /跳到代码 L44-48/ }));
    expect(getUiState().codeFlash).toEqual({
      file: 'python/ello/agents/__init__.py',
      start: 44,
      end: 48,
    });
    expect(getUiState().activeTab).toBe('file:python/ello/agents/__init__.py');
    expect(getPrefsState().rightPanel.open).toBe(true);

    await user.click(screen.getByRole('button', { name: '1 条批注' }));
    await user.click(screen.getByRole('button', { name: '移除批注' }));
    await waitFor(() => {
      expect(backend.workbench.comments.some((c) => c.id === 'c-test-1')).toBe(
        false,
      );
    });
  });

  it('switches across all 4 permission levels with amber caution styling on Full access and handles external chips', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession({ title: '权限测试' });
    const shell = createTestShell(backend);
    const user = userEvent.setup();
    const onPermissionChange = vi.fn();
    const key = draftKey(session.id);
    getUiState().addComposerChip(key, {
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

    const group = screen.getByRole('radiogroup', { name: '权限' });
    expect(within(group).getAllByRole('radio')).toHaveLength(4);

    // 切换至智能代审 (smart_auto)
    const autoBtn = within(group).getByRole('radio', { name: /智能代审/ });
    await user.click(autoBtn);
    expect(autoBtn).toHaveAttribute('aria-checked', 'true');
    expect(onPermissionChange).toHaveBeenCalledWith('smart_auto');

    // 切换至完全放行 (full_access)，验证琥珀警示类与持久化
    const fullBtn = within(group).getByRole('radio', { name: /完全放行/ });
    await user.click(fullBtn);
    expect(fullBtn).toHaveAttribute('aria-checked', 'true');
    expect(fullBtn.className).toContain('ello-composer-caution-active');
    expect(onPermissionChange).toHaveBeenCalledWith('full_access');

    await waitFor(() => {
      expect(backend.workbench.sessionMeta.get(session.id)?.perm).toBe('turbo');
    });
  });

  it('has zero axe violations across popovers, 4-level permissions, and rich composer', async () => {
    const { container } = renderWithProviders(
      <div>
        <ContextPopover
          ctxTokens={52.8}
          ctxPrevTokens={47.5}
          running={false}
          onCompact={vi.fn()}
        />
        <ModelPickerPopover
          engine="claude"
          model="Claude Opus 5.5"
          effort="medium"
          fast={true}
          onChange={vi.fn()}
        />
        <PermissionSegmentedControl value="full_access" onChange={vi.fn()} />
        <CommentChipPopover
          comments={[
            {
              id: 'c1',
              sessionId: 's1',
              file: 'python/ello/agents/__init__.py',
              startLine: 44,
              endLine: 48,
              text: { zh: '检查这里', en: 'Check here' },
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
