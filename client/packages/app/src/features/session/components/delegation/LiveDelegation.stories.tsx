import type { Meta, StoryObj } from '@storybook/react-vite';
import {
  ArrowDown,
  ArrowUp,
  Check,
  ChevronDown,
  FileText,
  GitBranch,
  HelpCircle,
  MessageSquare,
  Plus,
  Sparkles,
  X,
} from 'lucide-react';
import { useMemo, useState, type CSSProperties } from 'react';
import { fn } from 'storybook/test';

import type { LiveDelegationItem } from './live-delegation-types';
import { LiveDelegationPill } from './LiveDelegationPill';

import { BotAvatar } from '@/components/bot-avatar';
import {
  ChromeLocaleContext,
  useChromeI18n,
} from '@/components/layouts/chrome';
import { cn } from '@/utils/cn';

const BOT_FLOOR_STYLE = {
  '--bot-hue': '255',
  '--bot-chroma': '0.7',
} as CSSProperties;

function buildActiveAndCompletedDelegations(
  pick: (value: { zh: string; en: string }) => string,
): LiveDelegationItem[] {
  return [
    {
      id: 'dlg-backend',
      sessionId: 'sess-be-ts',
      botId: 'bot-backend',
      botName: pick({ zh: '后端', en: 'Backend' }),
      botAvatar: 'preset:backend',
      title: pick({
        zh: 'OpenAPI 补充 completed_at 终态字段',
        en: 'Add completed_at terminal timestamp to OpenAPI',
      }),
      status: 'needs_you',
      currentActivity: pick({
        zh: '等待确认：是否保留 elapsed_seconds 兼容字段',
        en: 'Waiting: keep elapsed_seconds field?',
      }),
      elapsedSeconds: 130,
      startedAt: '2026-12-25T08:00:00.000Z',
      branch: 'feat/delegation-ts',
    },
    {
      id: 'dlg-frontend',
      sessionId: 'sess-fe-list',
      botId: 'bot-frontend',
      botName: pick({ zh: '前端', en: 'Frontend' }),
      botAvatar: 'preset:frontend',
      title: pick({
        zh: '接入一级分屏标签与已完成收起状态',
        en: 'Wire flat session split tabs and completed lifecycle',
      }),
      status: 'running',
      currentActivity: pick({
        zh: '运行 pnpm vitest run delegation',
        en: 'Running pnpm vitest run delegation',
      }),
      elapsedSeconds: 102,
      startedAt: '2026-12-25T08:01:00.000Z',
      branch: 'feat/delegation-list',
      subWorkerCount: 1,
    },
    {
      id: 'dlg-ops',
      sessionId: 'sess-ops-cache',
      botId: 'bot-ops',
      botName: pick({ zh: '运维', en: 'Ops' }),
      botAvatar: 'preset:ops',
      title: pick({
        zh: '核验 Windows 构建节点缓存',
        en: 'Verify Windows build node cache',
      }),
      status: 'failed',
      currentActivity: pick({
        zh: '失败：远程节点 SSH 握手超时',
        en: 'Failed: remote node SSH handshake timeout',
      }),
      elapsedSeconds: 74,
      startedAt: '2026-12-25T08:02:00.000Z',
      branch: 'chore/ci-cache',
    },
    {
      id: 'dlg-designer',
      sessionId: 'sess-design-spec',
      botId: 'bot-designer',
      botName: pick({ zh: '设计', en: 'Designer' }),
      botAvatar: 'preset:designer',
      title: pick({
        zh: '交付委派浮层交互规格与双主题视觉稿',
        en: 'Deliver popover spec & dual-theme mockups',
      }),
      status: 'completed',
      currentActivity: pick({
        zh: '4 张双主题视觉稿复核通过',
        en: '4 dual-theme captures verified',
      }),
      elapsedSeconds: 185,
      startedAt: '2026-12-25T08:05:00.000Z',
      branch: 'docs/delegation-spec',
    },
    {
      id: 'dlg-reviewer',
      sessionId: 'sess-rev-409',
      botId: 'bot-reviewer',
      botName: pick({ zh: '审查', en: 'Reviewer' }),
      botAvatar: 'preset:backend-reviewer',
      title: pick({
        zh: '独立复审 PR #409 总控台与一叠联动',
        en: 'Independent review PR #409 Mission Control & Deck',
      }),
      status: 'completed',
      currentActivity: pick({
        zh: '18 项门禁检查全部通过',
        en: 'All 18 gate checks passed',
      }),
      elapsedSeconds: 148,
      startedAt: '2026-12-25T08:03:00.000Z',
      branch: 'pr-409',
    },
    {
      id: 'dlg-research',
      sessionId: 'sess-research-tabs',
      botId: 'bot-research',
      botName: pick({ zh: '调研', en: 'Researcher' }),
      botAvatar: 'preset:researcher',
      title: pick({
        zh: '盘点 SessionWorkbench 一级会话分屏入口',
        en: 'Audit SessionWorkbench first-class split entries',
      }),
      status: 'completed',
      currentActivity: pick({
        zh: '已输出 4 处引用路径与回归清单',
        en: 'Published 4 call sites and regression checklist',
      }),
      elapsedSeconds: 68,
      startedAt: '2026-12-25T08:01:30.000Z',
    },
  ];
}

function buildManyCompletedDelegations(
  pick: (value: { zh: string; en: string }) => string,
): LiveDelegationItem[] {
  const presets = [
    {
      botId: 'bot-designer',
      avatar: 'preset:designer',
      zh: '设计',
      en: 'Designer',
    },
    {
      botId: 'bot-reviewer',
      avatar: 'preset:backend-reviewer',
      zh: '审查',
      en: 'Reviewer',
    },
    {
      botId: 'bot-research',
      avatar: 'preset:researcher',
      zh: '调研',
      en: 'Researcher',
    },
    {
      botId: 'bot-frontend',
      avatar: 'preset:frontend',
      zh: '前端',
      en: 'Frontend',
    },
    {
      botId: 'bot-backend',
      avatar: 'preset:backend',
      zh: '后端',
      en: 'Backend',
    },
    { botId: 'bot-ops', avatar: 'preset:ops', zh: '运维', en: 'Ops' },
    { botId: 'bot-qa', avatar: 'preset:qa', zh: '测试', en: 'QA' },
  ];
  return presets.map((p, idx) => ({
    id: `dlg-done-${idx + 1}`,
    sessionId: `sess-done-${idx + 1}`,
    botId: p.botId,
    botName: pick({ zh: p.zh, en: p.en }),
    botAvatar: p.avatar,
    title: pick({
      zh: `完成子任务 #${idx + 1} 并回传交付结论`,
      en: `Completed delegated task #${idx + 1}`,
    }),
    status: 'completed',
    currentActivity: pick({
      zh: '全部校验通过并归档结论',
      en: 'All checks passed and summarized',
    }),
    elapsedSeconds: 45 + idx * 25,
    startedAt: new Date(
      Date.parse('2026-12-25T08:00:00.000Z') + idx * 90_000,
    ).toISOString(),
  }));
}

function StoryScrolledAwayPill({
  count,
  onJump,
}: {
  count: number;
  onJump: () => void;
}) {
  const { pick } = useChromeI18n();
  return (
    <button
      type="button"
      onClick={onJump}
      className="ello-press inline-flex h-8 shrink-0 cursor-pointer items-center gap-1.5 rounded-full border border-border bg-popover px-3 text-xs font-medium whitespace-nowrap text-popover-foreground shadow-md transition-colors hover:border-[color-mix(in_srgb,var(--foreground)_24%,var(--border))] focus-visible:outline-2 focus-visible:outline-ring"
    >
      <span
        aria-hidden="true"
        className="size-1.5 shrink-0 rounded-full bg-warning-dot"
      />
      <span className="tabular-nums">
        {pick({ zh: `${count} 项待确认`, en: `${count} needs you` })}
      </span>
      <ArrowDown
        aria-hidden="true"
        className="size-3.5 shrink-0 text-muted-foreground"
      />
    </button>
  );
}

function StoryPureComposer({ onSend }: { onSend?: () => void }) {
  const { pick } = useChromeI18n();
  return (
    <div className="mx-auto w-full max-w-[720px]">
      <div className="rounded-xl border border-border bg-card shadow-sm">
        <div className="px-3.5 pt-3 pb-2 text-sm text-muted-foreground">
          {pick({ zh: '告诉主控要做什么…', en: 'Tell Lead what to do…' })}
        </div>
        <div className="flex items-center justify-between gap-2 px-2.5 pb-2">
          <div className="flex items-center gap-1">
            <span
              aria-hidden="true"
              className="inline-grid size-7 place-items-center rounded-md text-muted-foreground"
            >
              <Plus className="size-4" />
            </span>
            <span className="inline-flex h-7 items-center gap-1.5 rounded-md px-2 text-xs text-muted-foreground">
              <Sparkles aria-hidden="true" className="size-3.5" />
              <span>Gemini Neon</span>
              <span className="text-2xs">{pick({ zh: '高', en: 'High' })}</span>
              <ChevronDown aria-hidden="true" className="size-3" />
            </span>
          </div>
          <div className="flex items-center gap-1.5">
            <span
              aria-hidden="true"
              className="inline-grid size-7 place-items-center rounded-md text-muted-foreground"
            >
              <HelpCircle className="size-4" />
            </span>
            <button
              type="button"
              onClick={onSend}
              aria-label={pick({ zh: '发送新轮次消息', en: 'Send next turn' })}
              className="inline-grid size-7 cursor-pointer place-items-center rounded-md bg-primary text-primary-foreground"
            >
              <ArrowUp className="size-4" />
            </button>
          </div>
        </div>
      </div>
      <div className="mt-1.5 flex items-center justify-between px-1 text-2xs text-muted-foreground">
        <span className="inline-flex items-center gap-1">
          <GitBranch aria-hidden="true" className="size-3" />
          <span>ello</span>
          <span>/</span>
          <span className="font-mono">dev</span>
        </span>
        <span className="font-mono">
          {pick({ zh: 'Enter 发送', en: 'Enter to send' })}
        </span>
      </div>
    </div>
  );
}

interface WorkbenchHarnessProps {
  initialDelegations: LiveDelegationItem[];
  defaultPopoverOpen?: boolean;
  initialHighlightedId?: string | null;
  initialOpenSessionIds?: string[];
  showScrolledDecisionPill?: boolean;
  containerWidthClass?: string;
}

function LiveDelegationWorkbenchHarness({
  initialDelegations,
  defaultPopoverOpen = false,
  initialHighlightedId = null,
  initialOpenSessionIds = [],
  showScrolledDecisionPill = false,
  containerWidthClass = 'w-full max-w-[1160px]',
}: WorkbenchHarnessProps) {
  const { pick } = useChromeI18n();
  const [delegations, setDelegations] = useState(initialDelegations);
  const [popoverOpen, setPopoverOpen] = useState(defaultPopoverOpen);
  const [openTabs, setOpenTabs] = useState<LiveDelegationItem[]>(() =>
    initialDelegations.filter((item) =>
      initialOpenSessionIds.includes(item.sessionId),
    ),
  );
  const [undoBackup, setUndoBackup] = useState<LiveDelegationItem[] | null>(
    null,
  );

  const openSessionIdSet = useMemo(
    () => new Set(openTabs.map((item) => item.sessionId)),
    [openTabs],
  );

  const handleOpenDelegationTab = (item: LiveDelegationItem) => {
    setOpenTabs((prev) =>
      prev.some((tab) => tab.sessionId === item.sessionId)
        ? prev
        : [...prev, item],
    );
  };

  const handleDismissDelegation = (item: LiveDelegationItem) => {
    setDelegations((prev) => prev.filter((entry) => entry.id !== item.id));
  };

  const handleClearCompleted = () => {
    const completed = delegations.filter((item) => item.status === 'completed');
    if (completed.length === 0) return;
    setUndoBackup(delegations);
    setDelegations((prev) =>
      prev.filter((item) => item.status !== 'completed'),
    );
  };

  const handleNextTurnSubmit = () => {
    setUndoBackup(null);
    setDelegations((prev) =>
      prev.filter((item) => item.status !== 'completed'),
    );
  };

  return (
    <div
      data-bot-floor="true"
      style={BOT_FLOOR_STYLE}
      className={cn(
        'relative mx-auto flex h-[640px] gap-2 overflow-hidden rounded-[var(--radius-paper)] bg-floor p-2',
        containerWidthClass,
      )}
    >
      {/* 主会话一级分屏纸面 */}
      <section className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden rounded-[var(--radius-paper)] bg-paper shadow-paper-lift">
        {openTabs.length > 0 && (
          <header className="flex h-10 shrink-0 items-center gap-1.5 border-b border-border-subtle px-3 text-xs font-medium text-foreground">
            <MessageSquare
              aria-hidden="true"
              className="size-3.5 text-muted-foreground"
            />
            <span>{pick({ zh: '主对话', en: 'Main chat' })}</span>
          </header>
        )}

        <div className="min-h-0 flex-1 overflow-y-auto px-5 py-5">
          <div className="mx-auto flex max-w-[680px] flex-col gap-3.5">
            <div className="max-w-[84%] self-end rounded-xl rounded-br-xs bg-paper-inset px-3.5 py-2 text-sm text-foreground">
              {pick({
                zh: '把前端分屏标签、终态时间戳和构建缓存检查一起并行推掉，需要我拍板的直接抛出来。',
                en: 'Ship flat split session tabs, terminal timestamp, and build cache check in parallel. Surface anything needing my call.',
              })}
            </div>
            <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
              <Check
                aria-hidden="true"
                className="size-3.5 text-success"
                strokeWidth={2.4}
              />
              <span>
                {pick({
                  zh: '已核对 dev 基线与 3 个关联工作树',
                  en: 'Verified dev baseline & 3 linked worktrees',
                })}
              </span>
              <span className="inline-flex items-center gap-1 rounded-xs border border-border bg-card px-1.5 py-0.5 font-mono text-2xs text-foreground">
                <FileText aria-hidden="true" className="size-3" />
                <span>openapi.json</span>
              </span>
              <span className="ml-auto font-mono text-2xs tabular-nums">
                1.4s
              </span>
            </div>
            <p className="text-sm leading-relaxed text-foreground">
              {pick({
                zh: '已按当前 dev 基线并行派出三路协作者，前一批设计、审查与调研已收口。点击任一条目即可直接打开对应一级工作台会话标签页。',
                en: 'Dispatched three parallel teammates against dev while earlier design, review, and research work finished. Click any row to open its first-class split session tab.',
              })}
            </p>
          </div>
        </div>

        {/* 撤回演示条 */}
        {undoBackup && (
          <div className="mx-auto mb-2 inline-flex items-center gap-2 rounded-full border border-border bg-popover px-3 py-1 text-xs text-popover-foreground shadow-sm">
            <span>
              {pick({
                zh: '已收起已完成委派',
                en: 'Cleared completed delegations',
              })}
            </span>
            <button
              type="button"
              onClick={() => {
                setDelegations(undoBackup);
                setUndoBackup(null);
              }}
              className="cursor-pointer font-medium text-link hover:underline"
            >
              {pick({ zh: '撤销', en: 'Undo' })}
            </button>
          </div>
        )}

        {/* 底部锚定触发胶囊与上弹纵向列表 */}
        <div className="shrink-0 px-5 pb-2">
          <LiveDelegationPill
            delegations={delegations}
            open={popoverOpen}
            onOpenChange={setPopoverOpen}
            initialHighlightedId={initialHighlightedId}
            openSessionIds={openSessionIdSet}
            leadingSlot={
              showScrolledDecisionPill ? (
                <StoryScrolledAwayPill count={1} onJump={() => undefined} />
              ) : undefined
            }
            onSelectDelegation={handleOpenDelegationTab}
            onReviewDecision={handleOpenDelegationTab}
            onOpenFullSession={handleOpenDelegationTab}
            onDismissDelegation={handleDismissDelegation}
            onClearCompleted={handleClearCompleted}
          />
        </div>

        <div className="shrink-0 px-5 pb-3">
          <StoryPureComposer onSend={handleNextTurnSubmit} />
        </div>
      </section>

      {/* 一级分屏标准会话标签页示例（零嵌套子标签页） */}
      {openTabs.length > 0 && (
        <section className="flex min-h-0 min-w-0 flex-1 basis-[44%] flex-col overflow-hidden rounded-[var(--radius-paper)] bg-paper shadow-paper-lift">
          <header className="flex h-10 shrink-0 items-center gap-1 border-b border-border-subtle px-2">
            {openTabs.map((tab) => (
              <div
                key={tab.sessionId}
                className="flex h-7 items-center gap-1.5 rounded-md bg-accent px-2 text-xs font-medium text-foreground"
              >
                <BotAvatar
                  botId={tab.botId}
                  avatar={tab.botAvatar}
                  name={tab.botName}
                  size="2xs"
                  className="size-4 shrink-0"
                />
                <span className="max-w-[140px] truncate">{tab.title}</span>
                <span className="rounded-xs bg-secondary px-1 py-px text-2xs text-muted-foreground">
                  {tab.botName}
                </span>
                <button
                  type="button"
                  aria-label={pick({ zh: '关闭标签', en: 'Close tab' })}
                  onClick={() => {
                    setOpenTabs((prev) =>
                      prev.filter((t) => t.sessionId !== tab.sessionId),
                    );
                  }}
                  className="grid size-4 cursor-pointer place-items-center rounded-xs text-muted-foreground hover:text-foreground"
                >
                  <X aria-hidden="true" className="size-3" />
                </button>
              </div>
            ))}
          </header>
          <div className="flex flex-1 flex-col justify-center gap-2 px-6 text-xs text-muted-foreground">
            <p className="font-medium text-foreground">
              {openTabs[0]?.botName} · {openTabs[0]?.title}
            </p>
            <p>{openTabs[0]?.currentActivity}</p>
          </div>
        </section>
      )}
    </div>
  );
}

const meta = {
  title: 'Session/LiveDelegation',
  component: LiveDelegationPill,
  parameters: {
    layout: 'padded',
  },
  args: {
    delegations: [],
    onSelectDelegation: fn(),
    onOpenFullSession: fn(),
    onReviewDecision: fn(),
    onDismissDelegation: fn(),
    onClearCompleted: fn(),
  },
} satisfies Meta<typeof LiveDelegationPill>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 1. 活跃/异常与已完成并存展开态：叠放头像严格仅取未收口队友，列表分层展示并支持单条 × 与清除已完成。 */
export const ExpandedActiveAndCompleted: Story = {
  render: () => {
    function Inner() {
      const { pick } = useChromeI18n();
      const items = useMemo(
        () => buildActiveAndCompletedDelegations(pick),
        [pick],
      );
      return (
        <LiveDelegationWorkbenchHarness
          initialDelegations={items}
          defaultPopoverOpen
          initialHighlightedId="dlg-reviewer"
          initialOpenSessionIds={['sess-fe-list']}
        />
      );
    }
    return <Inner />;
  },
};

/** 2. 全部已完成极轻收口态：h-7 零阴影细边分体胶囊，去头像 + 右侧独立 × 快捷收起。 */
export const AllDoneQuietSplitPill: Story = {
  render: () => {
    function Inner() {
      const { pick } = useChromeI18n();
      const items = useMemo(
        () => buildManyCompletedDelegations(pick).slice(0, 3),
        [pick],
      );
      return (
        <LiveDelegationWorkbenchHarness
          initialDelegations={items}
          defaultPopoverOpen={false}
        />
      );
    }
    return <Inner />;
  },
};

/** 3. 仅剩已完成展开态 + 超过 5 条折叠展开行：省略二级分隔头，「清除已完成」直置顶栏右侧去重。 */
export const ManyCompletedCollapsible: Story = {
  render: () => {
    function Inner() {
      const { pick } = useChromeI18n();
      const items = useMemo(() => buildManyCompletedDelegations(pick), [pick]);
      return (
        <LiveDelegationWorkbenchHarness
          initialDelegations={items}
          defaultPopoverOpen
        />
      );
    }
    return <Inner />;
  },
};

/** 4. 窄容器并排紧凑态（< 520px）：与滚离决策胶囊单行共存零折行溢出。 */
export const NarrowCompactCoexisting: Story = {
  render: () => {
    function Inner() {
      const { pick } = useChromeI18n();
      const items = useMemo(
        () => buildActiveAndCompletedDelegations(pick),
        [pick],
      );
      return (
        <LiveDelegationWorkbenchHarness
          initialDelegations={items}
          defaultPopoverOpen={false}
          showScrolledDecisionPill
          containerWidthClass="w-[420px]"
        />
      );
    }
    return <Inner />;
  },
};

/** 5. 空态 / 全部清空后的清爽输入区：0px 占位、零 DOM。 */
export const EmptyClearedWhitespace: Story = {
  render: () => (
    <LiveDelegationWorkbenchHarness
      initialDelegations={[]}
      defaultPopoverOpen={false}
    />
  ),
};

/** 6. 英文双语核验态：验证全英文文案零中文残留。 */
export const EnglishLocaleOverview: Story = {
  render: () => {
    function Inner() {
      const { pick } = useChromeI18n();
      const items = useMemo(
        () => buildActiveAndCompletedDelegations(pick),
        [pick],
      );
      return (
        <LiveDelegationWorkbenchHarness
          initialDelegations={items}
          defaultPopoverOpen
          initialHighlightedId="dlg-frontend"
        />
      );
    }
    return (
      <ChromeLocaleContext.Provider value="en">
        <Inner />
      </ChromeLocaleContext.Provider>
    );
  },
};
