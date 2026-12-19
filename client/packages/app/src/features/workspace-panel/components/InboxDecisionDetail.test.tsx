import { useQueryClient, type QueryClient } from '@tanstack/react-query';
import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { InboxDecisionDetail } from './InboxDecisionDetail';
import { WorkspacePanel } from './WorkspacePanel';

import type { InboxItem } from '@/lib/api';
import { getPrefsActions } from '@/store/prefs';
import {
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
} from '@/store/workbench';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function makeStandaloneChoice(overrides: Partial<InboxItem> = {}): InboxItem {
  return {
    id: 'inb_01MA5WQPWR7RW9HCXZ9YYB7YJF',
    kind: 'choice',
    state: 'pending',
    bot_id: SEED_BOT_IDS.devLead,
    session_id: 's_demo',
    run_id: 'run_demo_1',
    title: '五轮增量快验已全绿（热环境已保留），是否确认终验通过并放行发布？',
    summary: '全部 48 项真机冒烟与视觉回归测试均已通过。',
    payload: {
      question:
        '五轮增量快验已全绿（热环境已保留），是否确认终验通过并放行发布？',
      options: [
        { id: 'ship', label: '确认终验通过并放行发布', recommended: true },
        {
          id: 'hold',
          label: '暂缓发布，继续保留热环境复测',
          recommended: false,
        },
        { id: 'reject', label: '退回修复后再审', recommended: false },
      ],
    },
    resolution: null,
    args_hash: null,
    created_at: '2026-12-19T08:00:00.000Z',
    resolved_at: null,
    expires_at: null,
    revision: 1,
    ...overrides,
  };
}

describe('InboxDecisionDetail & workbench mutual exclusion', () => {
  beforeEach(() => {
    localStorage.clear();
    resetWorkbenchState();
    getPrefsActions().setLocale('zh-CN');
    getPrefsActions().setRightPanelOpen(true);
  });

  it('enforces mutual exclusion between selectedInboxId and selectedItemId in workbench store', () => {
    const actions = getWorkbenchActions();
    actions.setInspectorTab('memory');

    actions.selectItem('witem_100');
    expect(getWorkbenchState().selectedItemId).toBe('witem_100');
    expect(getWorkbenchState().selectedInboxId).toBeNull();
    expect(getWorkbenchState().inspectorTab).toBe('home');

    actions.selectInbox('inb_01TEST');
    expect(getWorkbenchState().selectedInboxId).toBe('inb_01TEST');
    expect(getWorkbenchState().selectedItemId).toBeNull();
    expect(getWorkbenchState().inspectorTab).toBe('home');

    actions.selectItem('witem_200');
    expect(getWorkbenchState().selectedItemId).toBe('witem_200');
    expect(getWorkbenchState().selectedInboxId).toBeNull();
  });

  it('mounts InboxDecisionDetail in WorkspacePanel without raw ULID exposure, supports IME guard, resolves via POST /v1/inbox/:id/resolve, and invalidates bots', async () => {
    const backend = new FakeBackend();
    const choice = makeStandaloneChoice();
    backend.inbox.unshift(choice);
    getWorkbenchActions().selectInbox(choice.id);

    const user = userEvent.setup();
    renderWithProviders(<WorkspacePanel botId={SEED_BOT_IDS.devLead} />, {
      shell: createTestShell(backend),
    });

    const detail = await screen.findByTestId('inbox-decision-detail');
    expect(within(detail).getByTestId('inbox-detail-title')).toHaveTextContent(
      choice.title,
    );
    expect(
      within(detail).getByTestId('inbox-detail-context'),
    ).toHaveTextContent('全部 48 项真机冒烟与视觉回归测试均已通过。');
    // 绝不向用户暴露裸 inb_... ULID，也绝不带 @ 前缀
    expect(detail.textContent).not.toContain(choice.id);
    expect(detail.textContent).not.toContain('@Dev Lead');
    expect(within(detail).getByTestId('inbox-detail-meta')).toHaveTextContent(
      'Dev Lead',
    );
    expect(
      within(detail).getByTestId('inbox-detail-recommended-ship'),
    ).toHaveTextContent('推荐');

    // 键盘 1-9 速选（非输入焦点态）：按 "2" 选中第 2 项
    detail.focus();
    fireEvent.keyDown(detail, { key: '2' });
    expect(
      within(detail).getByTestId('inbox-detail-option-hold'),
    ).toHaveAttribute('aria-checked', 'true');

    // 中文 IME 组字态 Cmd+Enter 守卫：绝不误提交
    const noteBox = within(detail).getByTestId('inbox-detail-note');
    fireEvent.change(noteBox, { target: { value: '先保留半小时' } });
    fireEvent.keyDown(noteBox, {
      key: 'Enter',
      metaKey: true,
      isComposing: true,
      keyCode: 229,
    });
    expect(
      backend.requests.filter(
        (req) =>
          req.method === 'POST' &&
          req.path === `/v1/inbox/${choice.id}/resolve`,
      ),
    ).toHaveLength(0);

    // 聚焦 textarea 时按数字键不触发选项切换
    fireEvent.keyDown(noteBox, { key: '1' });
    expect(
      within(detail).getByTestId('inbox-detail-option-hold'),
    ).toHaveAttribute('aria-checked', 'true');

    const botsRequestsBefore = backend.requests.filter(
      (req) => req.method === 'GET' && req.path === '/v1/bots',
    ).length;

    // 点击单色主按钮「发送回答」提交
    await user.click(within(detail).getByTestId('inbox-detail-submit'));

    await waitFor(() => {
      expect(backend.inbox.find((i) => i.id === choice.id)?.state).toBe(
        'resolved',
      );
    });
    const resolveReq = backend.requests.find(
      (req) =>
        req.method === 'POST' && req.path === `/v1/inbox/${choice.id}/resolve`,
    );
    expect(resolveReq?.body).toMatchObject({
      kind: 'choice',
      decision: 'selected',
      selected_option_ids: ['hold'],
      note: '先保留半小时',
      decided_via: 'app',
      expected_revision: 1,
    });
    expect(
      resolveReq?.headers?.['idempotency-key'] ??
        resolveReq?.headers?.['Idempotency-Key'],
    ).toBeTruthy();

    // 提交后原位切为只读摘要盒，不残留输入框或提交按钮
    const summary = await within(detail).findByTestId(
      'inbox-detail-resolved-summary',
    );
    expect(summary).toHaveTextContent('暂缓发布，继续保留热环境复测');
    expect(
      within(detail).getByTestId('inbox-detail-resolved-note'),
    ).toHaveTextContent('先保留半小时');
    expect(within(detail).queryByTestId('inbox-detail-note')).toBeNull();
    expect(within(detail).queryByTestId('inbox-detail-submit')).toBeNull();

    // 同步刷新 ['bots'] 清零侧栏计数
    await waitFor(() => {
      const botsRequestsAfter = backend.requests.filter(
        (req) => req.method === 'GET' && req.path === '/v1/bots',
      ).length;
      expect(botsRequestsAfter).toBeGreaterThan(botsRequestsBefore);
    });

    // 点击顶部「← 返回」清空 selectedInboxId 并回到 Bot Home 列表
    await user.click(within(detail).getByTestId('inbox-detail-back'));
    expect(getWorkbenchState().selectedInboxId).toBeNull();
    expect(await screen.findByTestId('bot-home-header')).toBeInTheDocument();
  });

  it('supports multi-select checkboxes and Cmd+Enter submit, and gracefully converges on 409 conflict', async () => {
    const backend = new FakeBackend();
    const multiChoice = makeStandaloneChoice({
      id: 'inb_01MULTI_CONFLICT',
      title: '同步开启哪些检查？',
      summary: '',
      payload: {
        multi_select: true,
        options: [
          { id: 'unit', label: '单测', recommended: true },
          { id: 'sb', label: 'Storybook', recommended: false },
        ],
      },
    });
    backend.inbox.unshift(multiChoice);

    const onBack = vi.fn();
    const user = userEvent.setup();
    renderWithProviders(
      <InboxDecisionDetail inboxId={multiChoice.id} onBack={onBack} />,
      { shell: createTestShell(backend) },
    );

    const detail = await screen.findByTestId('inbox-decision-detail');
    // 多选初始仅推荐项被选中，再勾选第二项
    await user.click(within(detail).getByTestId('inbox-detail-option-sb'));
    expect(
      within(detail).getByTestId('inbox-detail-option-unit'),
    ).toHaveAttribute('aria-pressed', 'true');
    expect(
      within(detail).getByTestId('inbox-detail-option-sb'),
    ).toHaveAttribute('aria-pressed', 'true');

    // 模拟另一端先一步处理导致 409 冲突 -> 静默收敛为只读态而不报错崩溃
    backend.failNext(
      (req) => req.path === `/v1/inbox/${multiChoice.id}/resolve`,
      { status: 409, code: 'B2013' },
    );
    const noteBox = within(detail).getByTestId('inbox-detail-note');
    fireEvent.keyDown(noteBox, {
      key: 'Enter',
      ctrlKey: true,
      isComposing: false,
    });

    const summary = await within(detail).findByTestId(
      'inbox-detail-resolved-summary',
    );
    expect(summary).toHaveTextContent('已在其他端处理');
    expect(screen.queryByRole('alert')).toBeNull();

    // 非输入焦点下按 Esc 关闭详情
    detail.focus();
    fireEvent.keyDown(detail, { key: 'Escape' });
    expect(onBack).toHaveBeenCalledTimes(1);
  });

  it('switches cleanly between WorkItem detail and InboxDecisionDetail without stale ItemDetail flash on Back', async () => {
    const backend = new FakeBackend();
    const targetItem = backend.workItems[0];
    if (!targetItem) throw new Error('expected seed work item');
    const standalone = makeStandaloneChoice({ id: 'inb_01SWITCH_TEST' });
    backend.inbox.unshift(standalone);

    const user = userEvent.setup();
    renderWithProviders(<WorkspacePanel botId={SEED_BOT_IDS.devLead} />, {
      shell: createTestShell(backend),
    });

    // 1. 先打开 WorkItem 详情
    act(() => {
      getWorkbenchActions().selectItem(targetItem.id);
    });
    expect(await screen.findByTestId('item-detail-view')).toBeInTheDocument();

    // 2. 再点击独立 ello ask -> 互斥切换至 InboxDecisionDetail
    act(() => {
      getWorkbenchActions().selectInbox(standalone.id);
    });
    const detail = await screen.findByTestId('inbox-decision-detail');
    expect(screen.queryByTestId('item-detail-view')).toBeNull();

    // 3. 点击返回 -> 回到列表，不会回闪旧的 ItemDetailView
    await user.click(within(detail).getByTestId('inbox-detail-back'));
    expect(await screen.findByTestId('bot-home-header')).toBeInTheDocument();
    expect(screen.queryByTestId('item-detail-view')).toBeNull();
  });

  it('clears selectedInboxId when switching bots and guards against cross-bot stale inbox hijacking', async () => {
    const backend = new FakeBackend();
    const botA = backend.bots[0];
    const botB = backend.bots[1];
    if (!botA || !botB) throw new Error('expected at least 2 seed bots');

    const botAChoice = makeStandaloneChoice({
      id: 'inb_01BOT_A_ONLY',
      bot_id: botA.id,
      title: '仅属于 Bot A 的独立决策',
      payload: {
        question: '仅属于 Bot A 的独立决策',
        options: [{ id: 'ok', label: '确认', recommended: true }],
      },
    });
    backend.inbox.unshift(botAChoice);
    getWorkbenchActions().selectInbox(botAChoice.id);

    const botAId = botA.id;
    const botBId = botB.id;
    const shell = createTestShell(backend);
    function SwitchHarness() {
      const [activeBotId, setActiveBotId] = useState(botAId);
      return (
        <>
          <button
            type="button"
            data-testid="switch-to-bot-b"
            onClick={() => {
              setActiveBotId(botBId);
            }}
          >
            Switch Bot B
          </button>
          <WorkspacePanel botId={activeBotId} />
        </>
      );
    }

    const user = userEvent.setup();
    const { unmount } = renderWithProviders(<SwitchHarness />, { shell });

    // 1. Bot A 正常展示其独立决策详情
    expect(await screen.findByTestId('inbox-detail-title')).toHaveTextContent(
      '仅属于 Bot A 的独立决策',
    );

    // 2. 切换右侧栏至 Bot B -> 立即清空 selectedInboxId，展示 Bot B 主页而不被 Bot A 劫持
    await user.click(screen.getByTestId('switch-to-bot-b'));
    expect(await screen.findByTestId('bot-home-header')).toBeInTheDocument();
    expect(screen.queryByTestId('inbox-decision-detail')).toBeNull();
    await waitFor(() => {
      expect(getWorkbenchState().selectedInboxId).toBeNull();
    });

    // 3. 冷挂载兜底：若 store 中已滞留 Bot A 的 selectedInboxId，挂载 Bot B 时 expectedBotId 校验自动退回列表
    unmount();
    getWorkbenchActions().selectInbox(botAChoice.id);
    renderWithProviders(<WorkspacePanel botId={botB.id} />, {
      shell: createTestShell(backend),
    });
    expect(await screen.findByTestId('bot-home-header')).toBeInTheDocument();
    await waitFor(() => {
      expect(getWorkbenchState().selectedInboxId).toBeNull();
    });
  });

  it('prefers untruncated payload.question over truncated title and avoids duplicating it in context', async () => {
    const fullQuestion =
      '当五轮增量快验在 Mac ARM64 与 Windows 双端全部通过且 Storybook 930 态双主题零告警时，请确认是否立即放行正式发版并归档当前热环境？';
    const truncated = `${fullQuestion.slice(0, 48)}...`;
    const item = makeStandaloneChoice({
      id: 'inb_01LONG_QUESTION',
      title: truncated,
      summary: truncated,
      payload: {
        question: fullQuestion,
        options: [{ id: 'ship', label: '立即放行', recommended: true }],
      },
    });

    renderWithProviders(
      <InboxDecisionDetail
        inboxId={item.id}
        itemOverride={item}
        onBack={vi.fn()}
      />,
      { shell: createTestShell(new FakeBackend()) },
    );

    expect(await screen.findByTestId('inbox-detail-title')).toHaveTextContent(
      fullQuestion,
    );
    expect(screen.queryByTestId('inbox-detail-context')).toBeNull();
  });

  it('synchronously patches inbox list cache on resolve so transcript choice row never vanishes', async () => {
    const backend = new FakeBackend();
    const choice = makeStandaloneChoice({
      id: 'inb_01OPTIMISTIC_SYNC',
      title: '同步回写缓存防闪烁校验？',
    });
    backend.inbox.unshift(choice);

    const shell = createTestShell(backend);
    let capturedClient: QueryClient | null = null;
    function Harness() {
      capturedClient = useQueryClient();
      return <InboxDecisionDetail inboxId={choice.id} onBack={vi.fn()} />;
    }

    const user = userEvent.setup();
    renderWithProviders(<Harness />, { shell });

    const detail = await screen.findByTestId('inbox-decision-detail');
    const qc = capturedClient as QueryClient | null;
    if (!qc) throw new Error('expected QueryClient');

    // 预先确保 pending 与 history 两个 inbox 列表缓存均包含该待决项
    act(() => {
      qc.setQueryData(['inbox', { state: 'pending', limit: 100 }], {
        pages: [{ items: [choice], has_more: false, next_cursor: null }],
        pageParams: [null],
      });
      qc.setQueryData(['inbox', { limit: 100 }], {
        pages: [{ items: [choice], has_more: false, next_cursor: null }],
        pageParams: [null],
      });
    });

    await user.click(within(detail).getByTestId('inbox-detail-submit'));
    await within(detail).findByTestId('inbox-detail-resolved-summary');

    // pending 列表已移除该项，而 history 列表中该项已同步更新为 resolved（零空白帧）
    const pendingCache = qc.getQueryData<{
      pages: { items: InboxItem[] }[];
    }>(['inbox', { state: 'pending', limit: 100 }]);
    const historyCache = qc.getQueryData<{
      pages: { items: InboxItem[] }[];
    }>(['inbox', { limit: 100 }]);
    expect(
      pendingCache?.pages[0]?.items.some((entry) => entry.id === choice.id),
    ).toBe(false);
    const updatedHistory = historyCache?.pages[0]?.items.find(
      (entry) => entry.id === choice.id,
    );
    expect(updatedHistory?.state).toBe('resolved');
  });
});
