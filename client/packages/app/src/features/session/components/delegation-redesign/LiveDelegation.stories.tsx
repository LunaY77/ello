import type { Meta, StoryObj } from '@storybook/react-vite';
import {
  ArrowDown,
  ArrowUp,
  Check,
  ChevronDown,
  FileText,
  GitBranch,
  HelpCircle,
  Loader2,
  MessageSquare,
  Plus,
  Sparkles,
} from 'lucide-react';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
} from 'react';
import { fn } from 'storybook/test';

import { DelegatedSessionPeekPane } from './DelegatedSessionPeekPane';
import {
  buildDelegationIndexMap,
  normalizeDelegationStatus,
  stripLeadingAtPrefix,
} from './live-delegation-helpers';
import type {
  DelegationDecisionOption,
  LiveDelegationItem,
} from './live-delegation-types';
import { LiveDelegationPill } from './LiveDelegationPill';

import { BotAvatar } from '@/components/bot-avatar';
import {
  RedesignLocaleContext,
  useRedesignI18n,
} from '@/components/layouts/redesign';
import { cn } from '@/utils/cn';

const BOT_FLOOR_STYLE = {
  '--bot-hue': '255',
  '--bot-chroma': '0.7',
} as CSSProperties;

function buildFourMixedDelegations(
  pick: (value: { zh: string; en: string }) => string,
): LiveDelegationItem[] {
  const leadName = pick({ zh: '主控', en: 'Lead' });
  return [
    {
      id: 'dlg-frontend',
      sessionId: 'sess-fe-10',
      botId: 'bot-frontend',
      botName: pick({ zh: '前端', en: 'Frontend' }),
      botAvatar: 'preset:frontend',
      title: pick({
        zh: '10-SessionWorkspace 补齐单测与双主题巡检',
        en: '10-SessionWorkspace tests & dual-theme audit',
      }),
      status: 'running',
      currentActivity: pick({
        zh: '运行 pnpm build-storybook',
        en: 'Running pnpm build-storybook',
      }),
      elapsedSeconds: 102,
      branch: 'feat/redesign-10',
      subWorkerCount: 1,
      originBotName: leadName,
      brief: pick({
        zh: '补齐 10-SessionWorkspace 交互单测并验证双主题 Storybook 产物',
        en: 'Complete 10-SessionWorkspace unit tests and verify dual-theme Storybook build',
      }),
      steps: [
        {
          id: 'fe-s1',
          label: pick({
            zh: '读取 SplitWorkbenchCanvas.tsx 与 SessionTasksBar.tsx',
            en: 'Read SplitWorkbenchCanvas.tsx & SessionTasksBar.tsx',
          }),
          durationLabel: '0.6s',
        },
        {
          id: 'fe-s2',
          label: pick({
            zh: '运行 vitest · 18/18 通过',
            en: 'Run vitest · 18/18 passed',
          }),
          fileName: 'SessionWorkspace.test.tsx',
          durationLabel: '14.2s',
        },
      ],
      narration: pick({
        zh: '单测与 TypeScript 严格校验均已通过，正在执行 storybook-static 生产构建并核对暗色纸面阶梯。',
        en: 'Unit tests and strict TypeScript checks passed. Building storybook-static and verifying dark paper elevation steps.',
      }),
      liveCommand: 'pnpm --filter @ello/app build-storybook',
      liveOutputLines: [
        {
          id: 'fe-l1',
          tone: 'muted',
          text: 'vite v6.2.1 building for production...',
        },
        {
          id: 'fe-l2',
          tone: 'success',
          text: '✓ 1428 modules transformed.',
        },
        {
          id: 'fe-l3',
          tone: 'default',
          text: 'dist/storybook-static/assets/SessionWorkspace.js  42.8 kB',
        },
        {
          id: 'fe-l4',
          tone: 'running',
          text: '● rendering Redesign/10-SessionWorkspace (light + dark)...',
        },
      ],
      diffStats: {
        additions: 148,
        deletions: 12,
        filesChangedCount: 3,
      },
      steerMessages: [],
    },
    {
      id: 'dlg-designer',
      sessionId: 'sess-design-412',
      botId: 'bot-designer',
      botName: pick({ zh: '设计', en: 'Designer' }),
      botAvatar: 'preset:designer',
      title: pick({
        zh: '视觉交叉复审 PR #412 (09-BotConfig v2.1)',
        en: 'Visual review PR #412 (09-BotConfig v2.1)',
      }),
      status: 'running',
      currentActivity: pick({
        zh: '核验暗色纸面与边框对比度',
        en: 'Auditing dark surface & border contrast',
      }),
      elapsedSeconds: 48,
      branch: 'pr-412-review',
      subWorkerCount: 1,
      originBotName: leadName,
      brief: pick({
        zh: '逐张复审 09-BotConfig v2.1 的 6 页签双主题 2x 截图与 720px 响应式边界',
        en: 'Inspect 09-BotConfig v2.1 6-tab Light/Dark 2x captures and 720px narrow layout',
      }),
      steps: [
        {
          id: 'ds-s1',
          label: pick({
            zh: '加载 6 组 Light/Dark 2x 实机截图',
            en: 'Loaded 6 Light/Dark 2x captures',
          }),
          durationLabel: '1.1s',
        },
        {
          id: 'ds-s2',
          label: pick({
            zh: '核验引擎与模型搜索弹层对齐',
            en: 'Verified engine & model popover alignment',
          }),
          durationLabel: '19.4s',
        },
      ],
      narration: pick({
        zh: '通用与权限页签在暗色纸面上分层清晰，正在复查连接器页签 720px 窄屏折行。',
        en: 'General and Permissions tabs read cleanly on dark paper. Checking Connectors wrap at 720px.',
      }),
      liveCommand: 'visual-audit --target 09-BotConfig --viewport 720x900',
      liveOutputLines: [
        {
          id: 'ds-l1',
          tone: 'success',
          text: '✓ general-dark: input inset contrast 5.8:1 (AA)',
        },
        {
          id: 'ds-l2',
          tone: 'success',
          text: '✓ permissions-dark: 0 amber fill blocks > 20px',
        },
        {
          id: 'ds-l3',
          tone: 'running',
          text: '● checking connectors-light & dark narrow wrap...',
        },
      ],
      diffStats: {
        additions: '5/6',
        summaryLabel: pick({ zh: '页签已完成核验', en: 'tabs audited' }),
      },
      steerMessages: [],
    },
    {
      id: 'dlg-backend',
      sessionId: 'sess-be-activity',
      botId: 'bot-backend',
      botName: pick({ zh: '后端', en: 'Backend' }),
      botAvatar: 'preset:backend',
      title: pick({
        zh: 'OpenAPI 补充 ActiveRunSummary 活态字段',
        en: 'Add live activity field to ActiveRunSummary',
      }),
      status: 'needs_you',
      currentActivity: pick({
        zh: '等待确认：是否默认随 SSE 摘要推送',
        en: 'Waiting: include in global SSE patch?',
      }),
      elapsedSeconds: 130,
      branch: 'feat/live-run-activity',
      originBotName: leadName,
      brief: pick({
        zh: '为 ActiveRunSummaryView 补齐 current_activity 节流投影并同步 openapi.json',
        en: 'Add throttled current_activity to ActiveRunSummaryView and sync openapi.json',
      }),
      steps: [
        {
          id: 'be-s1',
          label: pick({
            zh: '检查 ActiveRunSummaryView 与 SSE 补丁负载',
            en: 'Checked ActiveRunSummaryView & SSE patch payload',
          }),
          fileName: 'openapi.json',
          durationLabel: '2.3s',
        },
        {
          id: 'be-s2',
          label: pick({
            zh: '实现 1.5s 节流聚合与单测',
            en: 'Implemented 1.5s throttled aggregator & unit tests',
          }),
          durationLabel: '31.5s',
        },
      ],
      narration: pick({
        zh: '核心字段与节流逻辑已就绪，需要你拍板推送策略后再重新生成 openapi.json：',
        en: 'Core field and throttling are ready. Confirm the push strategy before regenerating openapi.json:',
      }),
      pendingDecision: {
        askId: 'ask-sse-activity',
        question: pick({
          zh: '是否把 current_activity 默认带入全局 /v1/events/stream？',
          en: 'Include current_activity in global /v1/events/stream by default?',
        }),
        options: [
          {
            id: 'opt-default-sse',
            shortcutKey: '1',
            label: pick({
              zh: '默认带入（1.5s 节流，主会话零额外连接）',
              en: 'Include by default (1.5s throttle, zero extra streams)',
            }),
            recommended: true,
          },
          {
            id: 'opt-session-only',
            shortcutKey: '2',
            label: pick({
              zh: '仅订阅单会话 SSE 时下发',
              en: 'Emit only on per-session SSE stream',
            }),
          },
        ],
      },
      steerMessages: [],
    },
    {
      id: 'dlg-reviewer',
      sessionId: 'sess-rev-409',
      botId: 'bot-reviewer',
      botName: pick({ zh: '审查', en: 'Reviewer' }),
      botAvatar: 'preset:backend-reviewer',
      title: pick({
        zh: '独立复审 PR #409 (08-MissionControl)',
        en: 'Independent review PR #409 (08-MissionControl)',
      }),
      status: 'completed',
      currentActivity: pick({
        zh: '已通过 18 项检查 · 刚刚完成',
        en: '18 checks passed · just now',
      }),
      elapsedSeconds: 185,
      branch: 'pr-409',
      originBotName: leadName,
      brief: pick({
        zh: '复审 08-MissionControl 全局任务页与联动一叠实现代码',
        en: 'Review 08-MissionControl page and linked Deck implementation',
      }),
      steps: [
        {
          id: 'rv-s1',
          label: pick({
            zh: '审查 14 个改动文件与类型守卫',
            en: 'Audited 14 changed files & type guards',
          }),
          durationLabel: '1m12s',
        },
        {
          id: 'rv-s2',
          label: pick({
            zh: '独立复跑 pnpm typecheck 与 vitest · 18/18 通过',
            en: 'Re-ran typecheck & vitest · 18/18 passed',
          }),
          durationLabel: '1m53s',
        },
      ],
      narration: pick({
        zh: '已完成 PR #409 独立复审：2 层父子任务树、暗色纸面台阶与联动一叠均无功能回退，已回传主控可进入合入验收。',
        en: 'PR #409 independent review complete: 2-level task tree, dark surface elevation, and linked Deck passed with zero regressions.',
      }),
      steerMessages: [],
    },
  ];
}

function buildEightDelegations(
  pick: (value: { zh: string; en: string }) => string,
): LiveDelegationItem[] {
  const leadName = pick({ zh: '主控', en: 'Lead' });
  const base = buildFourMixedDelegations(pick);
  const extra: LiveDelegationItem[] = [
    {
      id: 'dlg-ops',
      sessionId: 'sess-ops-ci',
      botId: 'bot-ops',
      botName: pick({ zh: '运维', en: 'Ops' }),
      botAvatar: 'preset:ops',
      title: pick({
        zh: '清理旧工作树并核验 Windows CI 缓存',
        en: 'Prune stale worktrees & verify Windows CI cache',
      }),
      status: 'failed',
      currentActivity: pick({
        zh: '失败：远程节点 SSH 握手超时',
        en: 'Failed: remote host SSH handshake timed out',
      }),
      elapsedSeconds: 74,
      branch: 'chore/ci-cache',
      originBotName: leadName,
      brief: pick({
        zh: '核对双平台 CI 缓存命中率并清理已合入的旧工作树',
        en: 'Audit dual-OS CI cache hit rate and prune merged worktrees',
      }),
      narration: pick({
        zh: '连接远程构建节点时发生握手超时，等待补充重试参数或切回本地校验。',
        en: 'Handshake timed out connecting to remote runner. Waiting for retry guidance.',
      }),
      liveCommand: 'ssh win-runner "pnpm store status"',
      liveOutputLines: [
        {
          id: 'ops-l1',
          tone: 'error',
          text: 'ssh: connect to host win-runner port 22: Operation timed out',
        },
      ],
      steerMessages: [],
    },
    {
      id: 'dlg-researcher',
      sessionId: 'sess-res-sse',
      botId: 'bot-researcher',
      botName: pick({ zh: '调研', en: 'Researcher' }),
      botAvatar: 'preset:researcher',
      title: pick({
        zh: '对比 SSE 增量补丁与本地节流延迟',
        en: 'Benchmark SSE delta patches vs local throttle latency',
      }),
      status: 'running',
      currentActivity: pick({
        zh: '采样 200 路并发事件内存占用',
        en: 'Sampling memory across 200 concurrent events',
      }),
      elapsedSeconds: 61,
      branch: 'docs/sse-bench',
      subWorkerCount: 2,
      originBotName: leadName,
      narration: pick({
        zh: '正在统计 1.5s 节流窗口下全局事件流的带宽与 GC 开销。',
        en: 'Measuring global SSE bandwidth and GC overhead under a 1.5s throttle window.',
      }),
      steerMessages: [],
    },
    {
      id: 'dlg-qa',
      sessionId: 'sess-qa-a11y',
      botId: 'bot-qa',
      botName: pick({ zh: '验收', en: 'QA' }),
      botAvatar: 'preset:acceptance',
      title: pick({
        zh: '四象限桌面实机巡检（Light/Dark × 中/EN）',
        en: 'Four-quadrant desktop QA (Light/Dark × ZH/EN)',
      }),
      status: 'running',
      currentActivity: pick({
        zh: '校验 720px 窄屏焦点归还链路',
        en: 'Verifying 720px focus-return flow',
      }),
      elapsedSeconds: 33,
      branch: 'qa/redesign-12',
      originBotName: leadName,
      narration: pick({
        zh: '已完成浅色中文与深色中文焦点环巡检，正在核验 720px 英文溢出边界。',
        en: 'Light/Dark ZH focus checks passed; verifying 720px EN overflow boundary.',
      }),
      steerMessages: [],
    },
    {
      id: 'dlg-fe-reviewer',
      sessionId: 'sess-fe-rev',
      botId: 'bot-fe-reviewer',
      botName: pick({ zh: '前端守门', en: 'FE Reviewer' }),
      botAvatar: 'preset:frontend-reviewer',
      title: pick({
        zh: '静态门禁扫描（颜色/动效/双语/像素）',
        en: 'Static guard sweep (color/motion/i18n/tokens)',
      }),
      status: 'completed',
      currentActivity: pick({
        zh: '4 项静态门禁 0 违规',
        en: '4 static guards passed with 0 violations',
      }),
      elapsedSeconds: 29,
      branch: 'pr-411',
      originBotName: leadName,
      narration: pick({
        zh: '全部 4 项静态守门与 88 组对比度断言均通过。',
        en: 'All 4 static guards and 88 contrast assertions passed.',
      }),
      steerMessages: [],
    },
  ];
  return [...base, ...extra];
}

function buildLongEnglishDelegations(): LiveDelegationItem[] {
  return [
    {
      id: 'dlg-en-be',
      sessionId: 'sess-en-be',
      botId: 'bot-backend',
      botName: '@BackendEngineeringBot',
      botAvatar: 'preset:backend',
      title:
        'Synchronize OpenAPI ActiveRunSummaryView live delegation projection schema and throttled global SSE delta emitter',
      status: 'needs_you',
      currentActivity:
        'Waiting for approval: publish throttled current_activity payload on global /v1/events/stream by default?',
      elapsedSeconds: 3725,
      branch: 'feat/global-sse-throttled-live-delegation-projection-v2',
      subWorkerCount: 2,
      originBotName: '@LeadOrchestrator',
      brief:
        'Unify direct delegation child sessions and SwarmTaskView records under a single zero-polling projection endpoint with 1.5s throttled activity patches.',
      steps: [
        {
          id: 'en-s1',
          label:
            'Inspected server/biz/service/session/delegation_projection.go and idl/public/session.proto',
          fileName: 'session_delegation_projection.proto',
          durationLabel: '3.4s',
        },
      ],
      narration:
        'The throttled aggregator and CLI JSON parity command passed all race detector checks. Confirm the global SSE default before regenerating docs/openapi.json.',
      pendingDecision: {
        askId: 'ask-en-sse',
        question:
          'Should throttled current_activity updates ride on global /v1/events/stream by default for parent sessions?',
        options: [
          {
            id: 'opt-en-1',
            shortcutKey: '1',
            label:
              'Yes — emit 1.5s throttled summaries on global SSE (zero per-peer stream fan-out)',
            recommended: true,
          },
          {
            id: 'opt-en-2',
            shortcutKey: '2',
            label: 'No — require explicit per-session stream subscription',
          },
        ],
      },
      steerMessages: [],
    },
    {
      id: 'dlg-en-fe',
      sessionId: 'sess-en-fe',
      botId: 'bot-frontend',
      botName: 'FrontendArchitectureSpecialist',
      botAvatar: 'preset:frontend',
      title:
        'Implement Redesign/12-LiveDelegation upward popover, keyboard roving highlight, and split peek drawer without horizontal overflow',
      status: 'running',
      currentActivity:
        'Running pnpm --filter @ello/app verify-storybook across light and dark themes with axe-core enforcement',
      elapsedSeconds: 194,
      branch:
        'feat/storybook-redesign-live-delegation-narrow-720px-verification',
      subWorkerCount: 1,
      originBotName: 'Lead',
      brief:
        'Deliver isolated LiveDelegation components under delegation-redesign/ with full keyboard accessibility, native browser occlusion balancing, and zero overflow at 720px.',
      steps: [
        {
          id: 'en-fe-s1',
          label: 'Verified zero raw pixel font-size and border-radius tokens',
          fileName: 'no-raw-radius-or-fontsize.test.ts',
          durationLabel: '1.8s',
        },
      ],
      narration:
        'All unit tests and static design-token guards are green. Running dual-theme Storybook verification and narrow viewport overflow probes.',
      liveCommand:
        'pnpm --filter @ello/app build-storybook && pnpm --filter @ello/app verify-storybook --viewport 720x820',
      liveOutputLines: [
        {
          id: 'en-l1',
          tone: 'success',
          text: '✓ client-check: typecheck, eslint, vitest, and production bundles passed',
        },
        {
          id: 'en-l2',
          tone: 'running',
          text: '● checking Redesign/12-LiveDelegation at 720px (0px horizontal overflow)...',
        },
      ],
      diffStats: {
        additions: 642,
        deletions: 18,
        filesChangedCount: 9,
      },
      steerMessages: [],
    },
    {
      id: 'dlg-en-rev',
      sessionId: 'sess-en-rev',
      botId: 'bot-reviewer',
      botName: 'IndependentCodeReviewer',
      botAvatar: 'preset:backend-reviewer',
      title:
        'Audit prototype-chain lookup safety, IME composition guards, and dark-mode contrast ratios',
      status: 'completed',
      currentActivity:
        'Completed all 24 accessibility, contrast, and keyboard focus-restoration assertions',
      elapsedSeconds: 245,
      branch: 'audit/redesign-12-security-and-a11y',
      originBotName: 'Lead',
      steerMessages: [],
    },
  ];
}

/**
 * 与 `features/approvals/components/redesign/ScrolledAwayDecisionPill` 视觉 1:1 对齐的 Story 共存演示胶囊
 * （不改动 `features/approvals/index.ts`，保持 PR 严格零侵入边界）。
 */
function StoryScrolledAwayPill({
  count = 1,
  onJump,
}: {
  count?: number;
  onJump: () => void;
}) {
  const { pick } = useRedesignI18n();
  if (count <= 0) return null;

  const shortPrefix =
    count === 1
      ? pick({ zh: '1 条待你决定', en: '1 waiting' })
      : pick({ zh: `${count} 条待你决定`, en: `${count} waiting` });
  const tailAction =
    count === 1
      ? pick({ zh: ' · 跳回提问', en: ' · Jump to question' })
      : pick({ zh: ' · 跳回最近提问', en: ' · Jump to latest' });

  return (
    <button
      type="button"
      data-testid="story-scrolled-away-decision-pill"
      onClick={onJump}
      className="ello-press ello-enter-chip inline-flex h-8 max-w-full min-w-0 shrink cursor-pointer items-center gap-1.5 rounded-full border border-border bg-popover px-2.5 text-xs font-medium whitespace-nowrap text-popover-foreground shadow-md transition-colors hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring @[520px]:gap-2 @[520px]:px-3"
    >
      <span
        aria-hidden="true"
        className="size-1.5 shrink-0 rounded-full bg-warning-dot"
      />
      <span className="min-w-0 truncate tabular-nums">
        {shortPrefix}
        <span className="sr-only @[520px]:not-sr-only">{tailAction}</span>
      </span>
      <ArrowDown
        aria-hidden="true"
        className="size-3.5 shrink-0 text-muted-foreground"
      />
    </button>
  );
}

/** 100% 纯净未侵入的主会话底部 Composer 外壳（用于真实还原胶囊与输入框的 `8px` 锚定间距）。 */
function StoryPureComposer() {
  const { pick } = useRedesignI18n();
  return (
    <div className="mx-auto w-full max-w-[680px]">
      <div
        data-testid="story-pure-composer"
        className="overflow-hidden rounded-xl border border-border bg-card"
      >
        <div className="min-h-10 px-3 pt-2.5 pb-1.5 text-sm text-muted-foreground">
          {pick({
            zh: '告诉主控要做什么…',
            en: 'Tell Lead what to do…',
          })}
        </div>
        <div className="flex items-center gap-1 px-2 pb-2 text-xs text-muted-foreground">
          <span className="inline-grid size-7 place-items-center rounded-sm">
            <Plus aria-hidden="true" className="size-3.5" />
          </span>
          <span className="inline-flex h-7 items-center gap-1.5 rounded-sm px-2 font-medium text-foreground">
            <Sparkles aria-hidden="true" className="size-3.5" />
            <span>Gemini Neon</span>
            <span className="font-normal text-muted-foreground">High</span>
            <ChevronDown aria-hidden="true" className="size-3" />
          </span>
          <div className="ml-auto flex items-center gap-1">
            <span className="inline-grid size-7 place-items-center rounded-sm">
              <HelpCircle aria-hidden="true" className="size-3.5" />
            </span>
            <span className="inline-grid size-7 place-items-center rounded-sm bg-primary text-primary-foreground">
              <ArrowUp
                aria-hidden="true"
                className="size-3.5"
                strokeWidth={2.2}
              />
            </span>
          </div>
        </div>
      </div>
      <div className="mt-1.5 flex items-center justify-between gap-2 px-1 text-2xs text-muted-foreground">
        <span className="inline-flex items-center gap-1.5">
          <GitBranch aria-hidden="true" className="size-3" />
          <span className="font-medium text-foreground">ello</span>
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

interface LiveDelegationWorkbenchHarnessProps {
  initialDelegations: readonly LiveDelegationItem[];
  defaultPopoverOpen?: boolean;
  initialHighlightedId?: string | null;
  initialPeekId?: string | null;
  showScrolledDecisionPill?: boolean;
  viewportWidth?: number;
  viewportHeight?: number;
  narrowStackMode?: boolean;
}

/**
 * 方案 1 交互式全工作台 Storybook 演示壳：
 * - 还原中性 `--floor` + 主会话 `--paper` + 可按需滑出的右侧分屏 `DelegatedSessionPeekPane`；
 * - 支持实时点开胶囊 -> 点选队友拉起右侧围观 -> 在右栏发送纠偏消息 -> 原位解决后端待确认决策 -> 关闭回单栏。
 */
function LiveDelegationWorkbenchHarness({
  initialDelegations,
  defaultPopoverOpen = false,
  initialHighlightedId = null,
  initialPeekId = null,
  showScrolledDecisionPill = true,
  viewportWidth = 1220,
  viewportHeight = 760,
  narrowStackMode = false,
}: LiveDelegationWorkbenchHarnessProps) {
  const { pick } = useRedesignI18n();
  const [delegations, setDelegations] = useState<LiveDelegationItem[]>(() => [
    ...initialDelegations,
  ]);
  const [popoverOpen, setPopoverOpen] = useState(defaultPopoverOpen);
  const [peekId, setPeekId] = useState<string | null>(initialPeekId);
  const [statusNotice, setStatusNotice] = useState<string | null>(null);

  const delegationById = useMemo(
    () => buildDelegationIndexMap(delegations),
    [delegations],
  );
  const activePeekItem = peekId ? (delegationById.get(peekId) ?? null) : null;
  const isSplitOpen = activePeekItem !== null;

  const handlePeekDelegation = useCallback((item: LiveDelegationItem) => {
    setPeekId(item.id);
    setPopoverOpen(false);
    setStatusNotice(null);
  }, []);

  const handleOpenFullSession = useCallback(
    (item: LiveDelegationItem) => {
      const pureName = stripLeadingAtPrefix(item.botName);
      setStatusNotice(
        pick({
          zh: `已跳转至 ${pureName} 完整独立会话（按 ⌘[ 返回主控）`,
          en: `Jumped to ${pureName} full session (press ⌘[ to return)`,
        }),
      );
    },
    [pick],
  );

  const handleSendSteer = useCallback(
    (item: LiveDelegationItem, text: string) => {
      setDelegations((prev) =>
        prev.map((entry) =>
          entry.id === item.id
            ? {
                ...entry,
                steerMessages: [
                  ...(entry.steerMessages ?? []),
                  {
                    id: `steer-${entry.id}-${(entry.steerMessages?.length ?? 0) + 1}`,
                    text,
                  },
                ],
              }
            : entry,
        ),
      );
    },
    [],
  );

  const handleStopDelegation = useCallback(
    (item: LiveDelegationItem) => {
      const pureName = stripLeadingAtPrefix(item.botName);
      setDelegations((prev) =>
        prev.map((entry) =>
          entry.id === item.id
            ? {
                ...entry,
                status: 'completed',
                currentActivity: pick({
                  zh: '已按要求停止运行',
                  en: 'Stopped on request',
                }),
              }
            : entry,
        ),
      );
      setStatusNotice(
        pick({
          zh: `已停止 ${pureName} 当前运行`,
          en: `Stopped ${pureName} current run`,
        }),
      );
    },
    [pick],
  );

  const handleResolveDecision = useCallback(
    (item: LiveDelegationItem, option: DelegationDecisionOption) => {
      const pureName = stripLeadingAtPrefix(item.botName);
      setDelegations((prev) =>
        prev.map((entry) =>
          entry.id === item.id
            ? {
                ...entry,
                status: 'running',
                currentActivity: pick({
                  zh: '已收到拍板，正在重新生成 docs/openapi.json',
                  en: 'Decision recorded — regenerating docs/openapi.json',
                }),
                pendingDecision: null,
                liveCommand:
                  'bash server/script/gen_idl.sh && go test ./biz/service/events/...',
                liveOutputLines: [
                  {
                    id: 'resolved-1',
                    tone: 'success',
                    text: `✓ selected: ${option.label}`,
                  },
                  {
                    id: 'resolved-2',
                    tone: 'running',
                    text: '● regenerating docs/openapi.json & running tests...',
                  },
                ],
              }
            : entry,
        ),
      );
      setStatusNotice(
        pick({
          zh: `已回复 ${pureName}，任务继续执行`,
          en: `Replied to ${pureName}; execution resumed`,
        }),
      );
    },
    [pick],
  );

  const frameRef = useRef<HTMLDivElement>(null);
  const [measuredWidth, setMeasuredWidth] = useState<number>(viewportWidth);

  useEffect(() => {
    const el = frameRef.current;
    if (!el) return;
    const syncWidth = (nextWidth: number) => {
      if (nextWidth > 0) {
        setMeasuredWidth((prev) =>
          Math.abs(prev - nextWidth) >= 1 ? nextWidth : prev,
        );
      }
    };
    syncWidth(el.getBoundingClientRect().width);
    if (typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver((entries) => {
      const entry = entries[0];
      if (entry) {
        syncWidth(entry.contentRect.width);
      }
    });
    observer.observe(el);
    return () => {
      observer.disconnect();
    };
  }, []);

  const isNarrow = measuredWidth <= 760;
  const hasActiveDelegations = useMemo(
    () =>
      delegations.some((item) => {
        const st = normalizeDelegationStatus(item.status);
        return st === 'running' || st === 'needs_you';
      }),
    [delegations],
  );

  return (
    <div
      ref={frameRef}
      data-bot-floor
      data-testid="live-delegation-story-frame"
      data-narrow={isNarrow ? 'true' : 'false'}
      style={{
        ...BOT_FLOOR_STYLE,
        width: `${viewportWidth}px`,
        maxWidth: '100%',
        height: `${viewportHeight}px`,
      }}
      className="mx-auto flex flex-col overflow-hidden rounded-[var(--radius-paper)] bg-floor p-2 text-foreground shadow-lg"
    >
      {/* 精简顶栏面包屑 */}
      <div className="flex h-9 shrink-0 items-center justify-between gap-2 px-2 text-xs text-muted-foreground">
        <div className="flex min-w-0 items-center gap-1.5">
          <span className="shrink-0">
            {pick({ zh: '所有 Bot', en: 'All Bots' })}
          </span>
          <span aria-hidden="true">›</span>
          <BotAvatar
            botId="bot-lead"
            avatar="preset:lead"
            name={pick({ zh: '主控', en: 'Lead' })}
            size="xs"
          />
          <span className="truncate font-semibold text-foreground">
            {pick({ zh: '主控 · 主对话', en: 'Lead · Home Chat' })}
          </span>
        </div>

        {statusNotice && (
          <span
            role="status"
            data-testid="story-status-notice"
            className="min-w-0 truncate rounded-md border border-border bg-popover px-2.5 py-1 text-2xs font-medium text-foreground shadow-sm"
          >
            {statusNotice}
          </span>
        )}
      </div>

      {/* 主会话纸面 + 按需右侧分屏围观工作区 */}
      <div
        className={cn(
          'relative flex min-h-0 flex-1 gap-2 overflow-hidden',
          narrowStackMode && isSplitOpen && 'flex-col',
        )}
      >
        <section
          aria-label={pick({ zh: '主控主会话', en: 'Lead home session' })}
          className={cn(
            'flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden rounded-[var(--radius-paper)] bg-paper shadow-paper-lift',
            isSplitOpen && !isNarrow && 'basis-[55%]',
          )}
        >
          {/* 分屏态下显示简洁主会话页头 */}
          {isSplitOpen && (
            <div className="flex h-10 shrink-0 items-center gap-2 border-b border-border-subtle px-3 text-xs font-semibold text-foreground">
              <MessageSquare
                aria-hidden="true"
                className="size-3.5 text-muted-foreground"
              />
              <span className="truncate">
                {pick({ zh: '主对话', en: 'Home Chat' })}
              </span>
              <span
                aria-hidden="true"
                className="size-1.5 rounded-full bg-running"
              />
            </div>
          )}

          {/* 顶部会话任务条（保持只服务 Work Items，互不干扰） */}
          <div className="flex shrink-0 flex-wrap items-center justify-center gap-1.5 border-b border-border-subtle px-4 py-2">
            <span className="inline-flex h-6.5 items-center gap-1.5 rounded-full border border-border px-2.5 text-xs text-foreground">
              <span
                aria-hidden="true"
                className="size-1.5 rounded-full bg-warning-dot"
              />
              <span>
                {pick({ zh: '12 月发布范围', en: 'Dec release scope' })}
              </span>
            </span>
            <span className="inline-flex h-6.5 items-center gap-1.5 rounded-full border border-border px-2.5 text-xs text-foreground">
              <span
                aria-hidden="true"
                className="size-1.5 rounded-full bg-running"
              />
              <span>
                {pick({ zh: '桌面端组件重构收口', en: 'Desktop UI redesign' })}
              </span>
            </span>
            <span className="inline-flex h-6.5 items-center rounded-full px-2 text-xs text-muted-foreground">
              {pick({ zh: '已完成 3', en: '3 done' })}
            </span>
          </div>

          {/* 中区对话流 */}
          <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4">
            <div className="mx-auto flex max-w-[680px] flex-col gap-3.5">
              <div className="max-w-[84%] self-end rounded-xl rounded-br-xs bg-paper-inset px-3.5 py-2 text-sm text-foreground">
                {pick({
                  zh: '把 10-SessionWorkspace 补测、09-BotConfig 暗色复审和 OpenAPI 活态字段一起并行推掉，有要我拍板的直接抛出来。',
                  en: 'Run 10-SessionWorkspace tests, 09-BotConfig dark audit, and the OpenAPI live activity field in parallel. Surface anything needing my call.',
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
                    zh: '已核对 dev 基线与 3 个关联 PR',
                    en: 'Checked dev baseline & 3 linked PRs',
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

              <div className="flex flex-col gap-2 text-sm leading-relaxed text-foreground">
                <p>
                  {pick({
                    zh: '已按当前 dev 分支基线并行派出三路协作者，审查也刚收尾了 PR #409：',
                    en: 'Dispatched three parallel teammates against current dev; Reviewer also just wrapped PR #409:',
                  })}
                </p>
                <ul className="flex list-disc flex-col gap-1 pl-5 text-sm">
                  <li>
                    <strong>{pick({ zh: '前端', en: 'Frontend' })}</strong>
                    {pick({
                      zh: '：在隔离工作树 feat/redesign-10 补齐交互单测与 Storybook 构建。',
                      en: ': completing unit tests and Storybook build on feat/redesign-10.',
                    })}
                  </li>
                  <li>
                    <strong>{pick({ zh: '设计', en: 'Designer' })}</strong>
                    {pick({
                      zh: '：对照暗色纸面规范交叉复审 PR #412 的 6 组页签截图。',
                      en: ': auditing PR #412 across 6 tabs against dark paper elevation rules.',
                    })}
                  </li>
                  <li>
                    <strong>{pick({ zh: '后端', en: 'Backend' })}</strong>
                    {pick({
                      zh: '：为 ActiveRunSummaryView 补齐节流活态摘要，抛出了 SSE 推送策略待你确认。',
                      en: ': adding throttled live activity summary; paused for your call on SSE push scope.',
                    })}
                  </li>
                </ul>
              </div>

              {hasActiveDelegations && (
                <div
                  data-testid="story-waiting-indicator"
                  className="inline-flex items-center gap-2 text-xs text-running"
                >
                  <Loader2
                    aria-hidden="true"
                    className="size-3.5 animate-progress-spin"
                  />
                  <span>
                    {pick({
                      zh: '等待各路协作者回传阶段结果…',
                      en: 'Waiting for delegated teammates to report…',
                    })}
                  </span>
                </div>
              )}
            </div>
          </div>

          {/* 底部悬浮锚定区：精准位于纯净 Composer 正上方 8px（pb-2） */}
          <div className="shrink-0 px-5 pb-2">
            <LiveDelegationPill
              delegations={delegations}
              open={popoverOpen}
              onOpenChange={setPopoverOpen}
              initialHighlightedId={initialHighlightedId}
              activePeekId={peekId}
              leadingSlot={
                showScrolledDecisionPill ? (
                  <StoryScrolledAwayPill
                    count={1}
                    onJump={() => {
                      setStatusNotice(
                        pick({
                          zh: '已平滑滚回原位待决提问卡',
                          en: 'Scrolled smoothly to inline decision card',
                        }),
                      );
                    }}
                  />
                ) : undefined
              }
              onPeekDelegation={handlePeekDelegation}
              onOpenFullSession={handleOpenFullSession}
              onReviewDecision={handlePeekDelegation}
            />
          </div>

          {/* 100% 纯净未侵入 Composer */}
          <div className="shrink-0 px-5 pb-3">
            <StoryPureComposer />
          </div>
        </section>

        {/* 右侧分屏实时围观面板（窄屏下作为可关闭覆盖层浮现，确保 0px 横向溢出） */}
        {activePeekItem && (
          <div
            data-testid="story-split-peek-wrapper"
            className={cn(
              isNarrow && !narrowStackMode
                ? 'absolute inset-0 z-[var(--z-deck)] bg-floor/95 p-0.5'
                : 'min-h-0 min-w-0 flex-1 basis-[45%]',
            )}
          >
            <DelegatedSessionPeekPane
              delegation={activePeekItem}
              peers={delegations}
              onSelectPeer={(peer) => {
                setPeekId(peer.id);
              }}
              onOpenFullSession={handleOpenFullSession}
              onClose={() => {
                setPeekId(null);
              }}
              onSendSteer={handleSendSteer}
              onStopDelegation={handleStopDelegation}
              onResolveDecision={handleResolveDecision}
              onReviewDecision={handlePeekDelegation}
            />
          </div>
        )}
      </div>
    </div>
  );
}

const meta = {
  title: 'Redesign/12-LiveDelegation',
  component: LiveDelegationPill,
  parameters: {
    layout: 'padded',
  },
  args: {
    delegations: [],
    onPeekDelegation: fn(),
    onOpenFullSession: fn(),
    onReviewDecision: fn(),
  },
} satisfies Meta<typeof LiveDelegationPill>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 1. 默认安静单栏折叠态：底部并排共存滚离决策胶囊与活态委派胶囊，点开清单并点击队友可拉起右侧分屏围观与纠偏插队。 */
export const InteractiveDefaultCollapsed: Story = {
  render: () => {
    function Inner() {
      const { pick } = useRedesignI18n();
      const items = useMemo(() => buildFourMixedDelegations(pick), [pick]);
      return (
        <LiveDelegationWorkbenchHarness
          initialDelegations={items}
          defaultPopoverOpen={false}
          showScrolledDecisionPill
        />
      );
    }
    return <Inner />;
  },
};

/** 2. 默认展开 4 路混合态（2 运行中 + 1 待确认 + 1 已完成）：1:1 复刻定稿方案 1 底部胶囊 + 上弹协作者清单。 */
export const ExpandedPopoverOverview: Story = {
  render: () => {
    function Inner() {
      const { pick } = useRedesignI18n();
      const items = useMemo(() => buildFourMixedDelegations(pick), [pick]);
      return (
        <LiveDelegationWorkbenchHarness
          initialDelegations={items}
          defaultPopoverOpen
          initialHighlightedId="dlg-frontend"
          showScrolledDecisionPill
        />
      );
    }
    return <Inner />;
  },
};

/** 3. 默认打开右侧分屏实时围观：左栏保持主控对话，右栏展示前端构建实时流 + Diff 统计 + 独立纠偏输入框，可自由切台或关闭回单栏。 */
export const SplitPaneLivePeek: Story = {
  render: () => {
    function Inner() {
      const { pick } = useRedesignI18n();
      const items = useMemo(() => buildFourMixedDelegations(pick), [pick]);
      return (
        <LiveDelegationWorkbenchHarness
          initialDelegations={items}
          defaultPopoverOpen={false}
          initialPeekId="dlg-frontend"
          showScrolledDecisionPill
        />
      );
    }
    return <Inner />;
  },
};

/** 4. 8 路并发（含失败态）：验证上弹清单 `max-h-[340px]` 平滑内部纵滚与状态权重排序。 */
export const ManyDelegationsScrollable: Story = {
  render: () => {
    function Inner() {
      const { pick } = useRedesignI18n();
      const items = useMemo(() => buildEightDelegations(pick), [pick]);
      return (
        <LiveDelegationWorkbenchHarness
          initialDelegations={items}
          defaultPopoverOpen
          initialHighlightedId="dlg-ops"
          showScrolledDecisionPill={false}
        />
      );
    }
    return <Inner />;
  },
};

/** 5. 全部已完成极轻安静绿勾胶囊态：点击仍可展开查阅已完成委派记录。 */
export const AllCompletedQuietPill: Story = {
  render: () => {
    function Inner() {
      const { pick } = useRedesignI18n();
      const completedItems = useMemo<LiveDelegationItem[]>(
        () => [
          {
            id: 'dlg-done-1',
            sessionId: 'sess-done-1',
            botId: 'bot-frontend',
            botName: pick({ zh: '前端', en: 'Frontend' }),
            botAvatar: 'preset:frontend',
            title: pick({
              zh: '10-SessionWorkspace 单测与构建',
              en: '10-SessionWorkspace tests & build',
            }),
            status: 'completed',
            currentActivity: pick({
              zh: '已通过 24 项检查 · 2 分钟前',
              en: '24 checks passed · 2m ago',
            }),
            elapsedSeconds: 118,
            branch: 'feat/redesign-10',
            originBotName: pick({ zh: '主控', en: 'Lead' }),
          },
          {
            id: 'dlg-done-2',
            sessionId: 'sess-done-2',
            botId: 'bot-designer',
            botName: pick({ zh: '设计', en: 'Designer' }),
            botAvatar: 'preset:designer',
            title: pick({
              zh: 'PR #412 双主题截图交叉复审',
              en: 'PR #412 dual-theme visual review',
            }),
            status: 'completed',
            currentActivity: pick({
              zh: '6/6 页签对比度通过',
              en: '6/6 tabs contrast verified',
            }),
            elapsedSeconds: 82,
            branch: 'pr-412-review',
            originBotName: pick({ zh: '主控', en: 'Lead' }),
          },
          {
            id: 'dlg-done-3',
            sessionId: 'sess-done-3',
            botId: 'bot-reviewer',
            botName: pick({ zh: '审查', en: 'Reviewer' }),
            botAvatar: 'preset:backend-reviewer',
            title: pick({
              zh: '独立复审 PR #409 (08-MissionControl)',
              en: 'Independent review PR #409 (08-MissionControl)',
            }),
            status: 'completed',
            currentActivity: pick({
              zh: '已通过 18 项检查 · 刚刚完成',
              en: '18 checks passed · just now',
            }),
            elapsedSeconds: 185,
            branch: 'pr-409',
            originBotName: pick({ zh: '主控', en: 'Lead' }),
          },
        ],
        [pick],
      );
      return (
        <LiveDelegationWorkbenchHarness
          initialDelegations={completedItems}
          defaultPopoverOpen={false}
          showScrolledDecisionPill={false}
        />
      );
    }
    return <Inner />;
  },
};

/** 6. 0 委派空态：整颗委派胶囊完全隐身零 DOM 占位，底部 Composer 保持绝对纯净。 */
export const EmptyNoDelegations: Story = {
  render: () => (
    <LiveDelegationWorkbenchHarness
      initialDelegations={[]}
      defaultPopoverOpen={false}
      showScrolledDecisionPill={false}
    />
  ),
};

/** 7. 720px 窄屏 + 英文超长任务名/分支名/动词短语：验证双胶囊安全共存、展开清单与右侧围观抽屉 0px 横向溢出。 */
export const Narrow720pxEnglishOverflow: Story = {
  render: () => {
    const items = buildLongEnglishDelegations();
    return (
      <RedesignLocaleContext.Provider value="en">
        <LiveDelegationWorkbenchHarness
          initialDelegations={items}
          defaultPopoverOpen
          initialHighlightedId="dlg-en-fe"
          showScrolledDecisionPill
          viewportWidth={720}
          viewportHeight={760}
        />
      </RedesignLocaleContext.Provider>
    );
  },
};
