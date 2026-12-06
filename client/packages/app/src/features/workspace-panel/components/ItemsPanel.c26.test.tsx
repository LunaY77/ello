import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { extractMarkdownHeadings } from './artifacts-helpers';
import { ArtifactsPanel } from './ArtifactsPanel';
import { BotInfoPanel } from './BotInfoPanel';
import { ItemsPanel } from './ItemsPanel';

import { getPrefsState } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('C26 ItemsPanel, ItemDetail, BotInfoPanel & ArtifactsPanel', () => {
  beforeEach(() => {
    HTMLElement.prototype.hasPointerCapture = () => false;
    HTMLElement.prototype.releasePointerCapture = () => undefined;
    HTMLElement.prototype.scrollIntoView = () => undefined;
    getPrefsState().setLocale('zh-CN');
  });

  it('renders frameless grouped Items with explicit attribution and keyset cursor pagination', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const botId = backend.bots[0]?.id ?? SEED_BOT_IDS.devLead;

    renderWithProviders(<ItemsPanel botId={botId} pageSize={2} />, {
      shell: createTestShell(backend),
    });

    // First page loads 2 items via keyset cursor pagination
    await screen.findByText('确认 Batch 7B Changes Diff 面板权限与合并策略');
    expect(
      screen.getByText('落地 C26 无框 Items 列表与原地 ItemDetail 钻取'),
    ).toBeInTheDocument();

    // Verify explicit attribution format (@owner · from @origin / from Owner)
    expect(screen.getByText(/@dev-lead · from Owner/)).toBeInTheDocument();

    // Load next page with cursor
    const loadMoreBtn = screen.getByRole('button', { name: '加载更多' });
    await user.click(loadMoreBtn);

    expect(
      await screen.findByText('等待后端 BE-Wave 2 OpenAPI 正式合入 dev'),
    ).toBeInTheDocument();

    // Verify GET /v1/items used cursor (never offset)
    const itemReqs = backend.requests.filter(
      (r) => r.method === 'GET' && r.path === '/v1/items',
    );
    expect(itemReqs.length).toBeGreaterThanOrEqual(2);
    expect(itemReqs[1]?.query.get('cursor')).toBeTruthy();
    expect(itemReqs[1]?.query.get('offset')).toBeNull();

    // Closed group is collapsed by default, clicking expands it
    const closedGroup = document.querySelector('[data-items-group="closed"]');
    expect(closedGroup).not.toBeNull();
    expect(
      screen.queryByText('完成 Batch 7A C24 终端主题同步与保活修复'),
    ).toBeNull();
    await user.click(
      within(closedGroup as HTMLElement).getByRole('button', {
        name: /已关闭/,
      }),
    );
    expect(
      screen.getByText('完成 Batch 7A C24 终端主题同步与保活修复'),
    ).toBeInTheDocument();
  });

  it('drills into ItemDetail, handles expected_revision 409 auto-refresh, resolves projected inbox via /v1/inbox/{id}/resolve, and submits comment with Idempotency-Key', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const botId = backend.bots[0]?.id ?? SEED_BOT_IDS.devLead;
    const targetItem = backend.workItems[0];
    if (!targetItem) throw new Error('expected seed work item');

    renderWithProviders(<ItemsPanel botId={botId} />, {
      shell: createTestShell(backend),
    });

    await user.click(await screen.findByText(targetItem.title));
    const detail = await screen.findByTestId('item-detail-view');
    expect(detail).toBeInTheDocument();

    // 1. Zero dual-track approval projection: .security-surface card calls POST /v1/inbox/{id}/resolve
    const firstInboxId = targetItem.pending_inbox_ids[0];
    if (firstInboxId) {
      const projected = await screen.findByTestId(
        `projected-inbox-${firstInboxId}`,
      );
      expect(projected).toHaveClass('security-surface');
      await user.click(
        within(projected).getByRole('button', { name: '允许本次' }),
      );
      await waitFor(() => {
        expect(
          backend.requests.some(
            (r) =>
              r.method === 'POST' &&
              r.path === `/v1/inbox/${firstInboxId}/resolve`,
          ),
        ).toBe(true);
      });
    }

    // 2. Simulate concurrent revision bump -> PATCH /v1/items/{id} returns 409 REVISION_CONFLICT & auto-refreshes
    targetItem.revision += 5;
    const statusTrigger = within(detail).getByRole('combobox', {
      name: '工作项状态',
    });
    await user.click(statusTrigger);
    await user.click(await screen.findByRole('option', { name: '进行中' }));

    expect(
      await screen.findByTestId('item-revision-conflict'),
    ).toBeInTheDocument();
    expect(screen.getByText(`rev.${targetItem.revision}`)).toBeInTheDocument();

    // 3. Post comment with Idempotency-Key
    const replyBox = within(detail).getByLabelText('添加评论');
    await user.type(replyBox, '已核验三门禁准备提交');
    await user.click(within(detail).getByRole('button', { name: '回复' }));

    expect(
      await within(detail).findByText('已核验三门禁准备提交'),
    ).toBeInTheDocument();
    const commentPost = backend.requests.find(
      (r) =>
        r.method === 'POST' && r.path === `/v1/items/${targetItem.id}/comments`,
    );
    expect(commentPost?.headers?.['idempotency-key']).toBeTruthy();

    // 4. Esc returns to Items list
    detail.focus();
    await user.keyboard('{Escape}');
    expect(await screen.findByTestId('items-panel')).toBeInTheDocument();
  });

  it('replaces native <select> in BotInfoPanel with Radix ui/select', async () => {
    const backend = new FakeBackend();
    const botId = backend.bots[0]?.id ?? SEED_BOT_IDS.devLead;

    const { container } = renderWithProviders(<BotInfoPanel botId={botId} />, {
      shell: createTestShell(backend),
    });

    expect(await screen.findByRole('combobox')).toBeInTheDocument();
    expect(container.querySelectorAll('select')).toHaveLength(0);
  });

  it('renders ArtifactsPanel with heading TOC toggle and markdown body', async () => {
    const user = userEvent.setup();
    const md = '# Title One\n\n## Section A\n\nBody text\n\n### Sub B\n';
    expect(extractMarkdownHeadings(md)).toHaveLength(3);

    renderWithProviders(
      <ArtifactsPanel
        title="spec.md"
        filePath="docs/spec.md"
        contentOverride={md}
      />,
    );

    expect(screen.getByTestId('artifacts-panel')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: /目录/ }));
    const toc = screen.getByTestId('artifacts-toc');
    expect(
      within(toc).getByRole('button', { name: 'Section A' }),
    ).toBeVisible();
  });
});
