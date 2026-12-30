import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type {
  CommandStageFormation,
  CommandStageStandbyBot,
  CommandStageTriageEntry,
} from './command-stage-helpers';
import { CommandStagePage } from './CommandStagePage';
import { LiveCommandStagePage } from './LiveCommandStagePage';

import type { WorkItemView } from '@/lib/api';
import { getOverlaysState, resetOverlaysState } from '@/store/overlays';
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
  SEED_WORKTREE_IDS,
} from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function stubWorkItem(
  id: string,
  status: WorkItemView['status'],
): WorkItemView {
  return {
    id,
    title: id,
    description: '',
    done_means: '',
    status,
    priority: 'p1',
    owner_bot_id: 'bot_lead',
    owner_bot_name: 'lead',
    origin_bot_id: null,
    origin_bot_name: null,
    session_id: `sess_${id}`,
    project_id: null,
    worktree_id: null,
    worktree_branch: null,
    source: null,
    active_ask: null,
    pending_inbox_count: 0,
    pending_inbox_ids: [],
    pending_child_asks_count: 0,
    progress: {
      done: 0,
      total: 0,
      cancelled: 0,
      in_progress: 0,
      needs_you: 0,
      waiting: 0,
    },
    waiting_note: null,
    waiting_since: null,
    closed_at: null,
    created_at: '2026-12-20T08:00:00.000Z',
    updated_at: '2026-12-20T08:00:00.000Z',
    revision: 1,
  };
}

const SAMPLE_TRIAGE: CommandStageTriageEntry[] = [
  {
    id: 'work_item:wi_1',
    deckTargetId: 'wi_1',
    inboxKind: 'choice',
    kindLabel: '工作项提问',
    title: '确认灰度发布比例',
    botId: 'bot_rev',
    botName: 'reviewer',
    botAvatar: null,
    lineage: '来自 reviewer · 委派自 lead（第 2 层）',
    waitingSince: '2026-12-20T08:00:00.000Z',
    timeLabel: '6 分钟前',
  },
  {
    id: 'inbox:inb_cmd_1',
    deckTargetId: 'inbox:inb_cmd_1',
    inboxKind: 'cmd',
    kindLabel: '命令审批',
    title: '执行数据库迁移脚本',
    botId: 'bot_dev',
    botName: 'developer',
    botAvatar: null,
    lineage: '来自 developer · 权限策略：执行前人工确认',
    waitingSince: '2026-12-20T08:02:00.000Z',
    timeLabel: '4 分钟前',
  },
];

const SAMPLE_FORMATIONS: CommandStageFormation[] = [
  {
    id: 'wi_run',
    title: '核心路由收口交付',
    workItem: stubWorkItem('wi_run', 'in_progress'),
    ownerBotId: 'bot_lead',
    ownerBotName: 'lead',
    ownerBotAvatar: null,
    state: 'running',
    stateLabel: '运行中',
    branch: 'feat/command-stage',
    updatedAt: '2026-12-20T08:10:00.000Z',
    pendingChildAsksCount: 0,
    previewPort: 5173,
    previewUrl: 'http://127.0.0.1:5173',
    diffLabel: 'Branch Diff',
    sessionId: 'sess_wi_run',
    children: [
      {
        id: 'dlg_1',
        sessionId: 'sess_c1',
        botId: 'bot_rev',
        botName: 'reviewer',
        botAvatar: null,
        engineLabel: 'Claude',
        description: '核对安全边界',
        state: 'running',
        stateLabel: '运行中 01:30',
        depth: 1,
        pendingChildAsksCount: 0,
        pendingDeckTargetId: null,
      },
      {
        id: 'dlg_2',
        sessionId: 'sess_c2',
        botId: 'bot_qa',
        botName: 'qa',
        botAvatar: null,
        engineLabel: 'Codex',
        description: '等待确认慢测豁免',
        state: 'needs_you',
        stateLabel: '等你拍板',
        depth: 2,
        pendingChildAsksCount: 0,
        pendingDeckTargetId: 'inbox:inb_c2',
      },
    ],
  },
  {
    id: 'wi_done',
    title: '接口契约归档',
    workItem: stubWorkItem('wi_done', 'done'),
    ownerBotId: 'bot_dev',
    ownerBotName: 'developer',
    ownerBotAvatar: null,
    state: 'done',
    stateLabel: '已完成',
    branch: null,
    updatedAt: '2026-12-20T07:50:00.000Z',
    pendingChildAsksCount: 1,
    previewPort: null,
    previewUrl: null,
    diffLabel: null,
    sessionId: 'sess_wi_done',
    children: [],
  },
  {
    id: 'wi_cancel',
    title: '已放弃的旧方案',
    workItem: stubWorkItem('wi_cancel', 'cancelled'),
    ownerBotId: 'bot_dev',
    ownerBotName: 'developer',
    ownerBotAvatar: null,
    state: 'cancelled',
    stateLabel: '已取消',
    branch: null,
    updatedAt: '2026-12-20T07:30:00.000Z',
    pendingChildAsksCount: 0,
    previewPort: null,
    previewUrl: null,
    diffLabel: null,
    sessionId: null,
    children: [],
  },
];

const SAMPLE_STANDBY: CommandStageStandbyBot[] = [
  {
    id: 'bot_ops',
    name: 'ops',
    avatar: null,
    modelLabel: 'gpt-5 · Codex',
    targetSessionId: 'sess_ops_recent',
  },
];

describe('CommandStagePage', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
  });

  it('renders 3-band Global Command Stage, opens Deck on triage click, filters independent cancelled tab, and triggers quick status/standby actions', async () => {
    const user = userEvent.setup();
    const onOpenDeck = vi.fn();
    const onOpenFormation = vi.fn();
    const onOpenStandbyBot = vi.fn();
    const onMarkDone = vi.fn();
    const onCancel = vi.fn();

    renderWithProviders(
      <CommandStagePage
        triageEntries={SAMPLE_TRIAGE}
        formations={SAMPLE_FORMATIONS}
        standbyBots={SAMPLE_STANDBY}
        onOpenDeck={onOpenDeck}
        onOpenFormation={onOpenFormation}
        onOpenChildTrack={vi.fn()}
        onOpenPreview={vi.fn()}
        onOpenDiff={vi.fn()}
        onMarkFormationDone={onMarkDone}
        onCancelFormation={onCancel}
        onOpenStandbyBot={onOpenStandbyBot}
      />,
    );

    // Band 1: Triage Spotlight
    const spotlight = screen.getByTestId('command-stage-spotlight');
    expect(spotlight).toHaveTextContent('等你拍板');
    await user.click(screen.getByTestId('command-stage-quick-triage-btn'));
    expect(onOpenDeck).toHaveBeenCalledWith('wi_1');

    await user.click(
      screen.getByTestId('command-stage-triage-row-inbox:inb_cmd_1'),
    );
    expect(onOpenDeck).toHaveBeenCalledWith('inbox:inb_cmd_1');

    // Band 2: Active Formation Streams + depth=1->2 children + preview port + diff + done child asks pill
    const runCard = screen.getByTestId('command-stage-formation-wi_run');
    expect(runCard).toHaveTextContent('核心路由收口交付');
    expect(
      within(runCard).getByTestId('formation-preview-btn-wi_run'),
    ).toHaveTextContent(':5173');
    expect(
      within(runCard).getByTestId('formation-diff-btn-wi_run'),
    ).toHaveTextContent('Branch Diff');
    expect(
      within(runCard).getByTestId('formation-child-row-dlg_1'),
    ).toHaveAttribute('data-depth', '1');
    expect(
      within(runCard).getByTestId('formation-child-row-dlg_2'),
    ).toHaveAttribute('data-depth', '2');

    // Hover quick Mark Done
    await user.click(within(runCard).getByTestId('formation-done-btn-wi_run'));
    expect(onMarkDone).toHaveBeenCalledWith(SAMPLE_FORMATIONS[0]);

    // Done tab shows completed parent with amber pending child asks micro-pill (never cancelled item)
    await user.click(screen.getByTestId('command-stage-filter-done'));
    expect(
      screen.getByTestId('command-stage-formation-wi_done'),
    ).toHaveTextContent('含 1 项子提问待拍板');
    expect(
      screen.queryByTestId('command-stage-formation-wi_cancel'),
    ).toBeNull();

    // Cancelled tab shows cancelled item cleanly separated from done
    await user.click(screen.getByTestId('command-stage-filter-cancelled'));
    const cancelCard = screen.getByTestId('command-stage-formation-wi_cancel');
    expect(cancelCard).toHaveAttribute('data-formation-state', 'cancelled');
    expect(cancelCard).toHaveTextContent('已取消');

    // Band 3: Standby Specialist Roster
    await user.click(screen.getByTestId('command-stage-standby-bot-bot_ops'));
    expect(onOpenStandbyBot).toHaveBeenCalledWith(SAMPLE_STANDBY[0]);
  });

  it('converges triage spotlight to a calm single-line banner when zero blocking items exist', () => {
    renderWithProviders(
      <CommandStagePage
        triageEntries={[]}
        formations={[]}
        standbyBots={[]}
        onOpenDeck={vi.fn()}
        onOpenFormation={vi.fn()}
        onOpenChildTrack={vi.fn()}
        onOpenPreview={vi.fn()}
        onOpenDiff={vi.fn()}
        onMarkFormationDone={vi.fn()}
        onCancelFormation={vi.fn()}
        onOpenStandbyBot={vi.fn()}
      />,
    );

    expect(
      screen.getByTestId('command-stage-spotlight-calm'),
    ).toHaveTextContent('当前无阻塞拍板 · 编队自治推进中');
  });

  it('R1 P1-3: wires LiveCommandStagePage preview port and Branch Diff jumpers to open browser/diff split tabs and browser navigation request', async () => {
    resetWorkbenchState();
    resetOverlaysState();
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      id: 'sess_stage_jump',
      bot_id: SEED_BOT_IDS.devLead,
      worktree_id: SEED_WORKTREE_IDS.elloBench,
      branch: 'feat/command-stage',
      title: '舞台跳板会话',
    });
    backend.workItems = [
      {
        ...stubWorkItem('wi_stage_jump', 'in_progress'),
        title: '验证预览与 Diff 跳板',
        owner_bot_id: SEED_BOT_IDS.devLead,
        owner_bot_name: 'Dev Lead',
        session_id: session.id,
        worktree_id: SEED_WORKTREE_IDS.elloBench,
        worktree_branch: 'feat/command-stage',
      },
    ];
    backend.inbox = [];

    const shell = createTestShell(backend);
    const openToolTabSpy = vi.spyOn(getWorkbenchActions(), 'openToolTab');

    renderWithProviders(<LiveCommandStagePage />, { shell });

    const previewBtn = await screen.findByTestId(
      'formation-preview-btn-wi_stage_jump',
    );
    await user.click(previewBtn);

    expect(openToolTabSpy).toHaveBeenCalledWith(
      SEED_BOT_IDS.devLead,
      expect.objectContaining({
        kind: 'browser',
        sessionId: session.id,
        worktreeId: SEED_WORKTREE_IDS.elloBench,
        url: 'http://127.0.0.1:3000',
        reuseOrigin: true,
      }),
    );
    expect(getOverlaysState().browserNavRequest).toMatchObject({
      kind: 'navigate',
      url: 'http://127.0.0.1:3000',
    });

    const diffBtn = screen.getByTestId('formation-diff-btn-wi_stage_jump');
    await user.click(diffBtn);

    expect(openToolTabSpy).toHaveBeenCalledWith(
      SEED_BOT_IDS.devLead,
      expect.objectContaining({
        kind: 'file',
        sessionId: session.id,
        worktreeId: SEED_WORKTREE_IDS.elloBench,
        viewMode: 'diff',
      }),
    );

    await waitFor(() => {
      const space =
        getWorkbenchState().spacesByKey[botSpaceKey(SEED_BOT_IDS.devLead)];
      const tabs = Object.values(space?.tabsById ?? {});
      expect(tabs.some((t) => t.kind === 'browser')).toBe(true);
      expect(tabs.some((t) => t.kind === 'file' && t.viewMode === 'diff')).toBe(
        true,
      );
    });
  });
});
