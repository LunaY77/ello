import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axe from 'axe-core';
import { useState } from 'react';
import { describe, expect, it, vi } from 'vitest';

import { CommentChipPopover } from './CommentChipPopover';
import { Composer } from './Composer';
import { ContextPopover } from './ContextPopover';
import { ModelPickerPopover } from './ModelPickerPopover';

import { HARNESSES } from '@/lib/api';
import { getPrefsState } from '@/store/prefs';
import { draftKey, getUiState } from '@/store/ui';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('Composer Workbench features', () => {
  it('scopes ModelPickerPopover strictly to the owning bot harness and updates session meta', async () => {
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
    // 严格只显示 Antigravity (agy) 的模型，不混入 Claude / Codex 模型
    for (const model of HARNESSES.agy.models) {
      expect(
        within(listbox).getByRole('option', { name: model }),
      ).toBeInTheDocument();
    }
    expect(
      within(listbox).queryByRole('option', { name: 'Claude Opus 5.5' }),
    ).toBeNull();

    // 切换思考强度与 Fast
    await user.click(screen.getByRole('button', { name: 'XHigh' }));
    await user.click(screen.getByRole('button', { name: 'Fast' }));

    // 搜索过滤并选中 Gemini 4 Flash
    const search = screen.getByPlaceholderText(/搜索 Antigravity 模型/);
    await user.type(search, 'Flash');
    expect(within(listbox).getAllByRole('option')).toHaveLength(1);
    await user.click(
      within(listbox).getByRole('option', { name: 'Gemini 4 Flash' }),
    );

    await waitFor(() => {
      const meta = backend.workbench.sessionMeta.get(session.id);
      expect(meta?.model).toBe('Gemini 4 Flash');
      expect(meta?.effort).toBe('xhigh');
      expect(meta?.fast).toBe(true);
    });
  });

  it('renders Orca dual-state ContextPopover (idle 7-row + compact vs running estimated note)', async () => {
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

    // 空闲态：7 行明细 + 压缩历史按钮
    expect(await screen.findByText('可用空间')).toBeInTheDocument();
    expect(screen.getByText('自动压缩预留')).toBeInTheDocument();
    expect(screen.getByText('系统工具')).toBeInTheDocument();
    expect(screen.getByText('系统提示词')).toBeInTheDocument();
    expect(screen.getByText('对话消息')).toBeInTheDocument();
    expect(screen.getByText('技能')).toBeInTheDocument();
    expect(screen.getByText('记忆文件')).toBeInTheDocument();
    expect(screen.queryByText('根据上一条回复估算')).toBeNull();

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

    // 切换到运行态：仅展示估算说明，无 7 行明细，底部切换为停止按钮
    await user.click(screen.getByRole('button', { name: 'toggle-running' }));
    const ctxBtnRunning = await screen.findByRole('button', {
      name: /Context /,
    });
    await user.click(ctxBtnRunning);
    expect(await screen.findByText('根据上一条回复估算')).toBeInTheDocument();
    expect(screen.queryByText('可用空间')).toBeNull();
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

    // 点击批注跳转代码并打开右侧栏
    await user.click(screen.getByRole('button', { name: /跳到代码 L44-48/ }));
    expect(getUiState().codeFlash).toEqual({
      file: 'python/ello/agents/__init__.py',
      start: 44,
      end: 48,
    });
    expect(getUiState().activeTab).toBe('file:python/ello/agents/__init__.py');
    expect(getPrefsState().rightPanel.open).toBe(true);

    // 重新打开并删除批注
    await user.click(screen.getByRole('button', { name: '1 条批注' }));
    await user.click(screen.getByRole('button', { name: '移除批注' }));
    await waitFor(() => {
      expect(backend.workbench.comments.some((c) => c.id === 'c-test-1')).toBe(
        false,
      );
    });
  });

  it('adds and removes reference chips and changes permission mode', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession({ title: '权限测试' });
    const shell = createTestShell(backend);
    const user = userEvent.setup();
    const key = draftKey(session.id);
    getUiState().addComposerChip(key, {
      id: 'file:init',
      type: 'file',
      label: '@__init__.py#L14-20',
    });

    renderWithProviders(
      <Composer sessionId={session.id} onSubmit={vi.fn()} />,
      { shell },
    );

    expect(screen.getByText('@__init__.py#L14-20')).toBeInTheDocument();
    await user.click(
      screen.getByRole('button', { name: '移除 @__init__.py#L14-20' }),
    );
    expect(screen.queryByText('@__init__.py#L14-20')).toBeNull();

    // 切换权限模式到 Turbo
    const permBtn = await screen.findByRole('button', { name: /权限:/ });
    await user.click(permBtn);
    await user.click(await screen.findByRole('menuitem', { name: /Turbo/ }));
    await waitFor(() => {
      expect(backend.workbench.sessionMeta.get(session.id)?.perm).toBe('turbo');
    });
  });

  it('has zero axe violations across popovers and composer', async () => {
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
