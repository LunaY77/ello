import type { Meta, StoryObj } from '@storybook/react-vite';
import { useQueryClient } from '@tanstack/react-query';
import { useEffect, useState } from 'react';

import { storyShell } from '../../../.storybook/preview';

import { MissionControlPage } from './components/MissionControlPage';

import type { WorkItemView } from '@/lib/api';
import { SEED_BOT_IDS } from '@/testing/fake-backend';

function buildBaseItem(overrides: Partial<WorkItemView>): WorkItemView {
  return {
    id: 'witem_story_base',
    parent_item_id: null,
    depth: 1,
    owner_bot_id: SEED_BOT_IDS.devLead,
    owner_bot_handle: 'dev-lead',
    origin_bot_id: SEED_BOT_IDS.qaWatch,
    origin_bot_handle: 'qa-watch',
    project_id: null,
    worktree_id: null,
    worktree_branch: null,
    session_id: null,
    swarm_task_id: null,
    title: 'Story Work Item',
    description: '',
    done_means: 'All checks pass',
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
    created_at: '2026-12-01T10:00:00.000Z',
    updated_at: '2026-12-01T10:00:00.000Z',
    closed_at: null,
    ...overrides,
  };
}

function buildWorstCaseItems(): WorkItemView[] {
  const firstInbox = storyShell.backend.inbox[0];
  const items: WorkItemView[] = [
    // 1. Parent in In progress whose depth-2 child is needs_you -> cross-group projection to top of Needs you
    buildBaseItem({
      id: 'witem_wc_parent_proj',
      title:
        '发布跨平台 Electron 桌面端签名构建管线（含 macOS notarization 与 Windows Authenticode）',
      status: 'in_progress',
      priority: 'p0',
      progress: {
        total: 3,
        done: 1,
        in_progress: 1,
        needs_you: 1,
        waiting: 0,
        cancelled: 0,
      },
      updated_at: '2026-12-02T11:59:00.000Z',
    }),
    buildBaseItem({
      id: 'witem_wc_child_needs_you',
      parent_item_id: 'witem_wc_parent_proj',
      depth: 2,
      title: '授权生产签名证书上传至 GitHub Actions Secret',
      status: 'needs_you',
      priority: 'p0',
      pending_inbox_count: firstInbox ? 1 : 0,
      pending_inbox_ids: firstInbox ? [firstInbox.id] : [],
      updated_at: '2026-12-02T11:58:00.000Z',
    }),
    buildBaseItem({
      id: 'witem_wc_child_done',
      parent_item_id: 'witem_wc_parent_proj',
      depth: 2,
      title: '验证 universal2 DMG 安装包哈希一致性',
      status: 'done',
      updated_at: '2026-12-02T11:57:00.000Z',
    }),
    buildBaseItem({
      id: 'witem_wc_child_grand',
      parent_item_id: 'witem_wc_parent_proj',
      depth: 2,
      title: '打包自动更新 differential blockmap（含 3 个孙任务）',
      status: 'in_progress',
      progress: {
        total: 3,
        done: 2,
        in_progress: 1,
        needs_you: 0,
        waiting: 0,
        cancelled: 0,
      },
      updated_at: '2026-12-02T11:56:00.000Z',
    }),
    // 2. All cancelled progress (0/0)
    buildBaseItem({
      id: 'witem_wc_all_cancelled',
      title: '历史遗留 V1 协议兼容层（子项全部 cancelled，进度环 0/0）',
      status: 'in_progress',
      progress: {
        total: 4,
        done: 0,
        in_progress: 0,
        needs_you: 0,
        waiting: 0,
        cancelled: 4,
      },
      updated_at: '2026-12-02T11:55:00.000Z',
    }),
    // 3. Over-clamped progress ratio (done > denom)
    buildBaseItem({
      id: 'witem_wc_over_clamped',
      title: '超额钳制进度环校验（done 5 / denom 2 -> 钳制 100%）',
      status: 'in_progress',
      progress: {
        total: 3,
        done: 5,
        in_progress: 0,
        needs_you: 0,
        waiting: 0,
        cancelled: 1,
      },
      updated_at: '2026-12-02T11:54:00.000Z',
    }),
    // 4. Planned static gray ring + 5 upstream blockers (+4)
    buildBaseItem({
      id: 'witem_wc_5_blockers',
      title: '上线多区域只读副本自动故障切换演练（5 前置阻塞 +4）',
      status: 'planned',
      blocked_by_item_ids: [
        'witem_blk_01',
        'witem_blk_02',
        'witem_blk_03',
        'witem_blk_04',
        'witem_blk_05',
      ],
      updated_at: '2026-12-02T11:53:00.000Z',
    }),
    // 5. Waiting with long note
    buildBaseItem({
      id: 'witem_wc_waiting',
      title: '等待外部安全团队完成渗透测试复测签字',
      status: 'waiting',
      waiting_note: '等待第三方审计机构出具 SOC2 Type II 最终复测报告',
      updated_at: '2026-12-02T11:52:00.000Z',
    }),
  ];

  // Fill to 56 root items to exercise keyset cursor pagination (limit=50 + Load more)
  for (let i = 1; i <= 52; i += 1) {
    items.push(
      buildBaseItem({
        id: `witem_wc_page_${String(i).padStart(3, '0')}`,
        title: `游标分页压测工作项 #${i} · 验证键集翻页零重复`,
        status:
          i % 5 === 0 ? 'waiting' : i % 3 === 0 ? 'planned' : 'in_progress',
        waiting_note: i % 5 === 0 ? `等待批次 #${i} 校验窗口` : null,
        updated_at: new Date(
          Date.parse('2026-12-02T11:00:00.000Z') - i * 60_000,
        ).toISOString(),
      }),
    );
  }
  return items;
}

function SeededMissionControl({
  mode,
  width,
  initialSelectedItemId = null,
}: {
  mode: 'default' | 'worst-case' | 'empty';
  width: number;
  initialSelectedItemId?: string | null;
}) {
  const [ready, setReady] = useState(false);
  const queryClient = useQueryClient();

  useEffect(() => {
    const backend = storyShell.backend;
    if (mode === 'empty') {
      backend.setWorkItems([]);
    } else if (mode === 'worst-case') {
      backend.setWorkItems(buildWorstCaseItems());
    } else {
      // Restore rich default seed with a fresh FakeBackend snapshot
      backend.setWorkItems(buildWorstCaseItems().slice(0, 8));
    }
    void queryClient.invalidateQueries({
      queryKey: ['work-items'],
    });
    setReady(true);
  }, [mode, queryClient]);

  if (!ready) return null;

  return (
    <div
      style={{ width: `${width}px`, height: '680px' }}
      className="mx-auto flex overflow-hidden rounded-lg border border-border bg-background"
    >
      <MissionControlPage
        overrideViewportWidth={width}
        initialSelectedItemId={initialSelectedItemId}
      />
    </div>
  );
}

const meta: Meta<typeof SeededMissionControl> = {
  title: 'Features/MissionControl',
  component: SeededMissionControl,
  parameters: {
    layout: 'fullscreen',
  },
};

export default meta;
type Story = StoryObj<typeof SeededMissionControl>;

export const Default: Story = {
  args: {
    mode: 'default',
    width: 1200,
  },
};

export const SplitDrawerContainerCollapse: Story = {
  args: {
    mode: 'default',
    width: 1024,
    initialSelectedItemId: 'witem_wc_child_needs_you',
  },
};

export const CompactFilterPopover: Story = {
  args: {
    mode: 'default',
    width: 820,
  },
};

export const WorstCase: Story = {
  args: {
    mode: 'worst-case',
    width: 1024,
    initialSelectedItemId: 'witem_wc_5_blockers',
  },
};

export const Empty: Story = {
  args: {
    mode: 'empty',
    width: 1120,
  },
};
