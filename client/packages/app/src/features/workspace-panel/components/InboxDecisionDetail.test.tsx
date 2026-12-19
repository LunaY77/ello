import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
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
});
