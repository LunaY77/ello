import { describe, expect, it, vi } from 'vitest';

import { resolveBotAvatarWithFallback } from '@/components/bot-avatar';
import { AppSidebar, TopBar } from '@/components/layouts/chrome';
import {
  MissionControlFilterBar,
  MissionControlRow,
  type MissionControlRowEntry,
} from '@/features/mission-control';
import type { Bot, Session, WorkItemView } from '@/lib/api';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

/**
 * 选出一组 (botId, name)，确保两者在 avatar 为空时解析到不同的 C04 预设，
 * 以严格验证任何组件漏传 botId 都会立即暴露。
 */
function findDivergentBotIdentity(): { botId: string; name: string } {
  const name = '克劳德 工程师';
  const nameSrc = resolveBotAvatarWithFallback(null, name);
  for (let i = 1; i <= 50; i += 1) {
    const candidateId = `bot_divergent_${i}`;
    if (resolveBotAvatarWithFallback(null, candidateId) !== nameSrc) {
      return { botId: candidateId, name };
    }
  }
  throw new Error('Failed to find divergent botId/name pair for avatar test');
}

describe('Cross-surface BotAvatar fallback consistency (botId propagation)', () => {
  it('resolves identical fallback avatar across AppSidebar, TopBar, MissionControlFilterBar, and MissionControlRow when avatar_ref is null', () => {
    const { botId, name } = findDivergentBotIdentity();
    const expectedSrc = resolveBotAvatarWithFallback(null, botId);
    const nameOnlySrc = resolveBotAvatarWithFallback(null, name);
    expect(expectedSrc).not.toBe(nameOnlySrc);

    const backend = new FakeBackend();
    const seedBot = backend.bots[0];
    if (!seedBot) throw new Error('expected seed bot');
    const bot: Bot = {
      ...seedBot,
      id: botId,
      name,
      avatar_ref: null,
    };
    backend.bots = [bot];

    const childSession: Session = backend.addSession({
      id: 'sess_child_avatar_test',
      bot_id: bot.id,
      session_kind: 'project',
      title: '子会话',
    });

    const workItem: WorkItemView = {
      id: 'witem_avatar_1',
      parent_item_id: null,
      depth: 1,
      owner_bot_id: bot.id,
      owner_bot_name: bot.name,
      origin_bot_id: bot.id,
      origin_bot_name: bot.name,
      project_id: null,
      worktree_id: null,
      worktree_branch: null,
      session_id: childSession.id,
      swarm_task_id: null,
      title: '核对头像一致性',
      description: '',
      done_means: '',
      status: 'in_progress',
      waiting_note: null,
      priority: 'p2',
      pending_inbox_count: 0,
      pending_inbox_ids: [],
      blocked_by_item_ids: [],
      progress: {
        total: 0,
        done: 0,
        in_progress: 0,
        needs_you: 0,
        waiting: 0,
        cancelled: 0,
      },
      revision: 1,
      created_at: '2026-12-12T00:00:00Z',
      updated_at: '2026-12-12T00:00:00Z',
      closed_at: null,
    };

    const rowEntry: MissionControlRowEntry = {
      rowKey: workItem.id,
      bucket: 'in_progress',
      variant: 'parent',
      item: workItem,
      isLastChild: false,
    };

    // 1. AppSidebar bot row
    const sidebarView = renderWithProviders(
      <AppSidebar
        pinned
        onPinnedChange={vi.fn()}
        host={{ id: 'local', label: 'local', status: 'online' }}
        needsYouItems={[]}
        onSelectNeedsYou={vi.fn()}
        ungroupedBots={[
          {
            id: bot.id,
            name: bot.name,
            avatar: null,
            status: 'idle',
            pendingCount: 0,
          },
        ]}
        groups={[]}
        activeBotId={bot.id}
        onSelectBot={vi.fn()}
        themeMode="light"
        onToggleTheme={vi.fn()}
        dndEnabled={false}
        onToggleDnd={vi.fn()}
        onOpenSettings={vi.fn()}
      />,
      { shell: createTestShell(backend) },
    );
    const sidebarImg = sidebarView.container.querySelector(
      '[data-slot="bot-avatar"] img',
    );
    expect(sidebarImg).toHaveAttribute('src', expectedSrc);
    sidebarView.unmount();

    // 2. TopBar breadcrumb active Bot avatar
    const topBarView = renderWithProviders(
      <TopBar
        sidebarVisualState="pinned"
        onToggleSidebar={vi.fn()}
        canGoBack={false}
        canGoForward={false}
        onGoBack={vi.fn()}
        onGoForward={vi.fn()}
        zoomLevel="session"
        activeBot={{
          id: bot.id,
          name: bot.name,
          avatar: null,
          sessionCount: 2,
        }}
        activeSession={{
          id: childSession.id,
          title: childSession.title,
        }}
      />,
      { shell: createTestShell(backend) },
    );
    const topBarImg = topBarView.container.querySelector(
      '[data-slot="bot-avatar"] img',
    );
    expect(topBarImg).toHaveAttribute('src', expectedSrc);
    topBarView.unmount();

    // 3. MissionControl MissionControlFilterBar active bot pill
    const barView = renderWithProviders(
      <MissionControlFilterBar
        activeRootCount={1}
        bots={[bot]}
        allItems={[workItem]}
        selectedBotIds={[bot.id]}
        onToggleBot={vi.fn()}
        onClearBots={vi.fn()}
        pickerOpen={false}
        onPickerOpenChange={vi.fn()}
        searchText=""
        onSearchChange={vi.fn()}
        scope="active"
        onScopeChange={vi.fn()}
      />,
      { shell: createTestShell(backend) },
    );
    const barImgs = barView.container.querySelectorAll(
      '[data-slot="bot-avatar"] img',
    );
    expect(barImgs.length).toBeGreaterThan(0);
    for (const img of barImgs) {
      expect(img).toHaveAttribute('src', expectedSrc);
    }
    barView.unmount();

    // 4. MissionControl MissionControlRow owner avatar
    const rowView = renderWithProviders(
      <MissionControlRow
        entry={rowEntry}
        ownerBot={bot}
        isSelected={false}
        isExpanded={false}
        hasChildren={false}
        showBottomDivider={false}
        onSelect={vi.fn()}
        onToggleExpand={vi.fn()}
      />,
      { shell: createTestShell(backend) },
    );
    const mcRowImg = rowView.container.querySelector(
      '[data-slot="bot-avatar"] img',
    );
    expect(mcRowImg).toHaveAttribute('src', expectedSrc);
    rowView.unmount();
  });
});
