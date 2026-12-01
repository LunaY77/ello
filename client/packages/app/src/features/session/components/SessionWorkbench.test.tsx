import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axe from 'axe-core';
import { useEffect } from 'react';
import { Route, Routes, useNavigate, useParams } from 'react-router';
import { describe, expect, it } from 'vitest';

import { SessionView } from './SessionView';

import { Toaster } from '@/components/ui/sonner';
import { registerNavigator } from '@/lib/navigation';
import { getPrefsState } from '@/store/prefs';
import { draftKey, getUiState } from '@/store/ui';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function SessionRoute() {
  const { sessionId = '' } = useParams();
  return <SessionView key={sessionId} sessionId={sessionId} />;
}

function BotRoute() {
  const { botId = '' } = useParams();
  return <SessionView key={`home-${botId}`} sessionId={`home-${botId}`} />;
}

function RoutedApp() {
  const go = useNavigate();
  useEffect(
    () => registerNavigator((to, options) => void go(to, options)),
    [go],
  );
  return (
    <>
      <Routes>
        <Route path="/s/:sessionId" element={<SessionRoute />} />
        <Route path="/b/:botId" element={<BotRoute />} />
      </Routes>
      <Toaster />
    </>
  );
}

describe('Session Workbench (Actions, Header, Split View, Owner Switcher)', () => {
  it('renders user hover actions in Orca order, rewinds into composer draft, and restores on Undo', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession({ title: '回退测试' });
    backend.startRun(session.id);
    backend.appendItem(session.id, {
      type: 'message',
      role: 'user',
      content: '请帮我重构 permissions.py',
    });
    backend.appendItem(session.id, {
      type: 'message',
      role: 'assistant',
      content: [{ type: 'output_text', text: '好的，已经完成初步拆分。' }],
    });
    backend.endRun(session.id);

    const user = userEvent.setup();
    renderWithProviders(<RoutedApp />, {
      route: `/s/${session.id}`,
      shell: createTestShell(backend),
    });

    const log = await screen.findByRole('log', { name: '对话' });
    await within(log).findByText('请帮我重构 permissions.py');
    await within(log).findByText('好的，已经完成初步拆分。');

    // 验证用户操作条顺序：Copy -> 时间 -> Rewind
    const rewindBtn = within(log).getByRole('button', { name: '回退到此处' });
    const userActionBar = rewindBtn.parentElement;
    expect(userActionBar).not.toBeNull();
    const children = Array.from(userActionBar?.children ?? []);
    expect(children[0]).toHaveAttribute('aria-label', '复制消息');
    expect(children[1]?.tagName).toBe('SPAN');
    expect(children[2]).toHaveAttribute('aria-label', '回退到此处');

    // 点击回退：正文回到输入框、记录被移除、弹出可撤销 toast
    await user.click(rewindBtn);
    await waitFor(() => {
      expect(getUiState().drafts[draftKey(session.id)]?.text).toBe(
        '请帮我重构 permissions.py',
      );
    });
    await waitFor(() => {
      expect(within(log).queryByText('好的，已经完成初步拆分。')).toBeNull();
    });

    // 点击撤销恢复记录（用 fireEvent.click 避开 jsdom 缺失 setPointerCapture）
    const undoBtn = await screen.findByRole('button', { name: '撤销' });
    fireEvent.click(undoBtn);
    expect(
      await within(log).findByText('好的，已经完成初步拆分。'),
    ).toBeInTheDocument();
  });

  it('renders AI reply bottom actions in Orca order and opens a btw fork tab in the right panel', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession({ title: '主分支会话' });
    backend.startRun(session.id);
    backend.appendItem(session.id, {
      type: 'message',
      role: 'user',
      content: '给出方案 A 和 B',
    });
    backend.appendItem(session.id, {
      type: 'message',
      role: 'assistant',
      content: [{ type: 'output_text', text: '方案 A 更稳妥。' }],
    });
    backend.endRun(session.id);

    getPrefsState().setRightPanelOpen(false);
    const user = userEvent.setup();
    renderWithProviders(<RoutedApp />, {
      route: `/s/${session.id}`,
      shell: createTestShell(backend),
    });

    const log = await screen.findByRole('log', { name: '对话' });
    await within(log).findByText('方案 A 更稳妥。');

    // 验证 AI 操作条顺序：Copy -> Fork -> Scroll to top -> 时间
    const forkBtn = within(log).getByRole('button', { name: '从此回复分支' });
    const aiBar = forkBtn.parentElement;
    const items = Array.from(aiBar?.children ?? []);
    expect(items[0]).toHaveAttribute('aria-label', '复制消息');
    expect(items[1]).toHaveAttribute('aria-label', '从此回复分支');
    expect(items[2]).toHaveAttribute('aria-label', '滚动到顶部');
    expect(items[3]?.tagName).toBe('SPAN');

    await user.click(forkBtn);
    await waitFor(() => {
      expect(getPrefsState().rightPanel.open).toBe(true);
      const forkTab = getUiState().rpTabs.find((tab) => tab.kind === 'fork');
      expect(forkTab).toBeDefined();
      expect(forkTab?.sourceSessionId).toBe(session.id);
      expect(getUiState().activeTab).toBe(forkTab?.id);
    });
    // 主会话保持不变，不跳转也不污染项目会话列表
    expect(within(log).getByText('方案 A 更稳妥。')).toBeInTheDocument();
  });

  it('shows right panel toggle ONLY when right panel is closed and renders project breadcrumb + Bot pill', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession({ title: 'ACL 收紧' });
    backend.workbench.setSessionMeta({
      sessionId: session.id,
      botId: 'dev-lead',
      projectId: 'ello',
      branch: 'master',
      pinned: false,
      unread: false,
      muted: false,
      archived: false,
      ctxTokens: 52.8,
      ctxPrevTokens: 47.5,
    });
    getPrefsState().setRightPanelOpen(true);

    const user = userEvent.setup();
    renderWithProviders(<RoutedApp />, {
      route: `/s/${session.id}`,
      shell: createTestShell(backend),
    });

    expect(await screen.findByText('ello')).toBeInTheDocument();
    const header = screen.getByRole('banner');
    expect(
      within(header).getByRole('button', {
        name: '负责 Bot @dev-lead',
      }),
    ).toBeInTheDocument();
    // 右侧栏打开时，顶栏绝不渲染打开右侧栏按钮
    expect(
      within(header).queryByRole('button', { name: '打开右侧栏' }),
    ).toBeNull();

    // 收起右侧栏后，顶栏出现唯一的打开右侧栏按钮
    act(() => {
      getPrefsState().setRightPanelOpen(false);
    });
    const openBtn = await within(header).findByRole('button', {
      name: '打开右侧栏',
    });
    await user.click(openBtn);
    expect(getPrefsState().rightPanel.open).toBe(true);
    await waitFor(() => {
      expect(
        within(header).queryByRole('button', { name: '打开右侧栏' }),
      ).toBeNull();
    });
  });

  it('renders split view with secondary header and closes split on X click', async () => {
    const backend = new FakeBackend();
    const s1 = backend.createSession({ title: '左侧主会话' });
    const s2 = backend.createSession({ title: '右侧对照会话' });
    backend.workbench.setSessionMeta({
      sessionId: s1.id,
      botId: 'dev-lead',
      projectId: 'ello',
      branch: 'master',
      pinned: false,
      unread: false,
      muted: false,
      archived: false,
      ctxTokens: 50,
      ctxPrevTokens: 48,
    });
    backend.workbench.setSessionMeta({
      sessionId: s2.id,
      botId: 'qa-watch',
      projectId: 'ello',
      branch: 'master',
      pinned: false,
      unread: false,
      muted: false,
      archived: false,
      ctxTokens: 60,
      ctxPrevTokens: 55,
    });
    getUiState().setSplit({ sessionId: s2.id, direction: 'right' });

    const user = userEvent.setup();
    renderWithProviders(<RoutedApp />, {
      route: `/s/${s1.id}`,
      shell: createTestShell(backend),
    });

    const splitContainer = await screen.findByTestId('split-view');
    expect(splitContainer).toHaveClass('flex-row');
    expect(await screen.findByText('右侧对照会话')).toBeInTheDocument();
    expect(screen.getAllByText('@qa-watch').length).toBeGreaterThan(0);
    // 只有一个 #composer，无重复 ID
    expect(document.querySelectorAll('#composer')).toHaveLength(1);

    await user.click(screen.getByRole('button', { name: '关闭拆分' }));
    await waitFor(() => {
      expect(screen.queryByTestId('split-view')).toBeNull();
    });
  });

  it('shows responsible Bot switcher on empty project session and updates session meta', async () => {
    const backend = new FakeBackend();
    const session = backend.createSession({ title: '空白新会话' });
    backend.workbench.setSessionMeta({
      sessionId: session.id,
      botId: 'dev-lead',
      projectId: 'ello',
      branch: 'master',
      pinned: false,
      unread: false,
      muted: false,
      archived: false,
      ctxTokens: 48,
      ctxPrevTokens: 48,
    });

    const user = userEvent.setup();
    const { container } = renderWithProviders(<RoutedApp />, {
      route: `/s/${session.id}`,
      shell: createTestShell(backend),
    });

    const log = await screen.findByRole('log', { name: '对话' });
    const ownerTrigger = await within(log).findByRole('button', {
      name: /负责 Bot @dev-lead/,
    });
    await user.click(ownerTrigger);
    await user.click(
      await screen.findByRole('menuitem', { name: /@qa-watch/ }),
    );

    await waitFor(() => {
      const meta = backend.workbench.sessionMeta.get(session.id);
      expect(meta?.botId).toBe('qa-watch');
      expect(meta?.model).toBe('GPT-5.5 Codex');
    });

    const result = await axe.run(container, {
      rules: { 'color-contrast': { enabled: false } },
    });
    expect(result.violations.map((v) => v.id)).toEqual([]);
  });
});
