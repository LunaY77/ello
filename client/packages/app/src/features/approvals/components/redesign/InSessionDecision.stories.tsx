import type { Meta, StoryObj } from '@storybook/react-vite';
import {
  ArrowLeft,
  ArrowRight,
  ArrowUp,
  Check,
  FileText,
  GitBranch,
  HelpCircle,
  LayoutGrid,
  PanelLeft,
  RotateCcw,
} from 'lucide-react';
import { useState, type CSSProperties } from 'react';
import { fn } from 'storybook/test';

import { ApprovalCallCard } from '../ApprovalCallCard';
import { StoryShell } from '../StoryShell';

import {
  formatSelectedOptionLabels,
  type DecisionAttachment,
  type DecisionNoteEntry,
  type DecisionOption,
  type DecisionSubmitPayload,
  type SessionTaskEntry,
} from './decision-types';
import { DecisionInputBlock } from './DecisionInputBlock';
import { InSessionDecisionCard } from './InSessionDecisionCard';
import { InSessionDecisionStrip } from './InSessionDecisionStrip';
import { ScrolledAwayDecisionPill } from './ScrolledAwayDecisionPill';
import { SessionTasksBar } from './SessionTasksBar';

import { useI18n } from '@/hooks/use-i18n';
import { SEED_BOT_IDS } from '@/testing/fake-backend';

const meta = {
  title: 'Redesign/03-SessionDecision',
  component: InSessionDecisionCard,
  parameters: {
    layout: 'padded',
  },
  args: {
    question: '',
    onOpenDeck: fn(),
    onSubmit: fn(),
  },
} satisfies Meta<typeof InSessionDecisionCard>;

export default meta;
type Story = StoryObj<typeof meta>;

const BOT_FLOOR_STYLE = {
  '--bot-hue': '255',
  '--bot-chroma': '0.7',
} as CSSProperties;

/** 纯净未侵入的桌面 Composer 外观（用于对比场景验证 Composer 零入侵红线）。 */
function PureComposerFrame() {
  const { pick } = useI18n();
  return (
    <div
      data-testid="story-pure-composer"
      className="flex flex-col gap-2 rounded-[12px] border border-border bg-card px-3 pt-2.5 pb-2 dark:bg-[color-mix(in_srgb,var(--background)_38%,var(--paper))]"
    >
      <div className="min-h-[22px] text-[13.5px] text-muted-foreground">
        {pick({
          zh: '告诉主控要做什么…',
          en: 'Tell Lead what to do…',
        })}
      </div>
      <div className="flex flex-wrap items-center gap-1.5 text-[11.5px] text-muted-foreground">
        <span className="inline-flex h-6 items-center gap-1.5 rounded-[6px] px-1.5">
          <span
            aria-hidden
            className="size-2.5 rounded-full bg-[var(--brand-claude)]"
          />
          <span>Sonnet 4.5</span>
        </span>
        <span className="inline-flex h-6 items-center rounded-[6px] px-1.5">
          {pick({
            zh: '改文件，命令先问',
            en: 'Edit files, ask before cmd',
          })}
        </span>
        <span className="inline-flex h-6 items-center gap-1 rounded-[6px] px-1.5">
          <GitBranch aria-hidden className="size-3" />
          <span>dev</span>
        </span>
        <div className="ml-auto flex items-center gap-1.5">
          <span className="tabular-nums">38%</span>
          <HelpCircle aria-hidden className="size-3.5" />
          <span
            aria-hidden
            className="inline-flex size-[26px] items-center justify-center rounded-[7px] bg-secondary text-muted-foreground"
          >
            <ArrowUp className="size-3.5" strokeWidth={2.2} />
          </span>
        </div>
      </div>
    </div>
  );
}

/** 方案对比卡片复用的精简会话壳层（顶栏面包屑 + 任务条 + 真实语境对话 + 100% 纯净 Composer）。 */
function ComparisonSessionShell({
  badge,
  badgePrimary,
  heading,
  metaLabel,
  tasks,
  botLeadIn,
  decisionSlot,
}: {
  badge: string;
  badgePrimary?: boolean;
  heading: string;
  metaLabel: string;
  tasks: readonly SessionTaskEntry[];
  botLeadIn: string;
  decisionSlot: React.ReactNode;
}) {
  const { pick } = useI18n();
  return (
    <div className="flex h-full min-w-0 flex-col gap-2.5">
      <div className="flex flex-wrap items-baseline justify-between gap-2 px-0.5">
        <h2 className="flex items-center gap-2 text-[14px] font-semibold tracking-[-0.01em] text-foreground">
          <span
            className={
              badgePrimary
                ? 'inline-flex h-5 items-center rounded-[5px] bg-primary px-2 text-[11px] font-semibold text-primary-foreground'
                : 'inline-flex h-5 items-center rounded-[5px] border border-border bg-secondary px-2 text-[11px] font-semibold text-muted-foreground'
            }
          >
            {badge}
          </span>
          <span>{heading}</span>
        </h2>
        <span className="text-[12px] text-muted-foreground">{metaLabel}</span>
      </div>

      <div
        data-bot-floor
        style={BOT_FLOOR_STYLE}
        className="flex flex-1 flex-col rounded-[16px] bg-floor p-2 shadow-lg"
      >
        <div className="flex h-9 shrink-0 items-center gap-1.5 px-1 pb-1.5 text-[12px] text-muted-foreground">
          <span className="inline-flex size-[26px] items-center justify-center rounded-[7px]">
            <PanelLeft aria-hidden className="size-3.5" />
          </span>
          <span className="inline-flex size-[26px] items-center justify-center rounded-[7px]">
            <ArrowLeft aria-hidden className="size-3.5" />
          </span>
          <span className="inline-flex size-[26px] items-center justify-center rounded-[7px] opacity-40">
            <ArrowRight aria-hidden className="size-3.5" />
          </span>
          <span className="inline-flex h-7 items-center gap-1.5 rounded-[8px] bg-paper px-2.5 text-[12px] font-medium text-muted-foreground shadow-paper-lift">
            <LayoutGrid aria-hidden className="size-3" />
            <span>{pick({ zh: '所有 Bot', en: 'All Bots' })}</span>
          </span>
          <span className="inline-flex h-7 items-center gap-1.5 rounded-[8px] bg-paper px-2.5 text-[12px] font-medium text-muted-foreground shadow-paper-lift">
            <span>{pick({ zh: '主控的会话', en: 'Lead sessions' })}</span>
            <span className="text-[11px] tabular-nums">10</span>
          </span>
          <span className="ml-1 truncate text-[13px] font-semibold text-foreground">
            {pick({ zh: '主对话', en: 'Main chat' })}
          </span>
        </div>

        <div className="flex flex-1 flex-col overflow-hidden rounded-[14px] bg-paper shadow-paper-lift">
          <SessionTasksBar tasks={tasks} />

          <div className="flex flex-1 flex-col gap-3.5 px-6 pt-4 pb-3.5">
            <div className="flex flex-col gap-2 text-[13.5px] leading-[1.65] text-foreground">
              <div className="flex flex-wrap items-center gap-1.5 text-[12px] text-muted-foreground">
                <Check aria-hidden className="size-3.5 shrink-0" />
                <span>
                  {pick({
                    zh: '已核对 4 个改动分支与发布日程',
                    en: 'Verified 4 change branches and release schedule',
                  })}
                </span>
                <span className="inline-flex h-[24px] items-center gap-1 rounded-[6px] border border-border bg-card px-2 text-[11.5px] text-foreground">
                  <FileText aria-hidden className="size-3 shrink-0" />
                  <span>
                    {pick({
                      zh: '0.9.2 版本说明.md',
                      en: 'release-0.9.2.md',
                    })}
                  </span>
                </span>
              </div>
              <p>
                {pick({
                  zh: '查过了：设置页改版和连接器拆分会改到同一批文件，一起放要多花两天合并。我建议 12 月只放连接器拆分和发布流程。',
                  en: 'Checked: the settings overhaul and connector split touch the same files and would add two days of merge cost. I suggest shipping only the connector split in December.',
                })}
              </p>
            </div>

            <div className="max-w-[82%] self-end rounded-[12px] rounded-br-[4px] bg-paper-inset px-3 py-2 text-[13.5px] leading-[1.55] text-foreground">
              {pick({
                zh: '下午我不在，需要我拍板的留条清晰的决定，晚上回来直接选。',
                en: 'I will be away this afternoon. Leave a crisp decision for me to pick when I return.',
              })}
            </div>

            <p className="text-[13.5px] leading-[1.65] text-foreground">
              {botLeadIn}
            </p>

            {decisionSlot}
          </div>

          <div className="px-5 pt-2 pb-3.5">
            <PureComposerFrame />
          </div>
        </div>
      </div>
    </div>
  );
}

/** 1. 方案 A（原位决策卡）vs 方案 B（44px 极简条）并排对比，内嵌真实纯净 Composer 语境。 */
export const SchemeComparison: Story = {
  render: function SchemeComparisonStory() {
    const { locale, pick } = useI18n();
    const [schemeAAnswer, setSchemeAAnswer] = useState<string | null>(null);
    const [schemeBDeckCount, setSchemeBDeckCount] = useState(0);

    const tasks: SessionTaskEntry[] = [
      {
        id: 't-release',
        title: pick({ zh: '12 月发布范围', en: 'Dec release scope' }),
        status: 'needs_you',
      },
      {
        id: 't-connector',
        title: pick({ zh: '连接器拆分并合并', en: 'Split & merge connectors' }),
        status: 'in_progress',
      },
      {
        id: 't-done-1',
        title: pick({ zh: '补齐迁移脚本单测', en: 'Add migration unit tests' }),
        status: 'done',
      },
      {
        id: 't-done-2',
        title: pick({ zh: '生成 OpenAPI 契约', en: 'Sync OpenAPI schema' }),
        status: 'done',
      },
      {
        id: 't-done-3',
        title: pick({
          zh: '核验 Electron 40 签名',
          en: 'Verify Electron 40 signing',
        }),
        status: 'done',
      },
    ];

    const options: DecisionOption[] = [
      {
        id: 'opt-jan',
        label: pick({
          zh: '挪到 1 月，12 月先发连接器拆分',
          en: 'Move to Jan; ship connector split in Dec',
        }),
        recommended: true,
      },
      {
        id: 'opt-dec',
        label: pick({
          zh: '仍放 12 月，接受多两天合并成本',
          en: 'Keep in Dec and absorb 2 extra merge days',
        }),
      },
    ];

    const question = pick({
      zh: '设置页改版放 12 月还是 1 月？',
      en: 'Ship the settings overhaul in Dec or Jan?',
    });

    const handleSchemeASubmit = (payload: DecisionSubmitPayload) => {
      if (payload.mode === 'note') return;
      const picked = formatSelectedOptionLabels(
        payload.selectedOptionIds,
        options,
        locale,
      );
      setSchemeAAnswer(picked || payload.text);
    };

    return (
      <div className="mx-auto grid max-w-[1380px] grid-cols-1 gap-6 xl:grid-cols-2">
        <ComparisonSessionShell
          badge={pick({ zh: '推荐', en: 'Recommended' })}
          badgePrimary
          heading={pick({
            zh: '方案 A · 对话流原位决策卡 + 右上角一键展开「一叠」',
            en: 'Scheme A · Inline decision card + Open in Deck',
          })}
          metaLabel={pick({
            zh: 'Composer 100% 纯净 · 零跳转直拍 · 共享一叠表单',
            en: 'Pure Composer · Instant decide · Shared Deck form',
          })}
          tasks={tasks}
          botLeadIn={pick({
            zh: '好的，已整理成一条决定，直接在这里选或打开一叠看完整依赖即可。',
            en: 'Done — choose directly here or open Deck to inspect dependencies.',
          })}
          decisionSlot={
            <div className="flex flex-col gap-2">
              <InSessionDecisionCard
                question={question}
                state={schemeAAnswer ? 'answered' : 'pending'}
                resolvedAnswer={schemeAAnswer}
                taskTitle={pick({
                  zh: '12 月发布范围',
                  en: 'Dec release scope',
                })}
                waitLabel={pick({ zh: '40 分钟', en: '40m' })}
                options={options}
                onSubmit={handleSchemeASubmit}
                onOpenDeck={() => {
                  setSchemeAAnswer(null);
                }}
              />
              {schemeAAnswer && (
                <button
                  type="button"
                  onClick={() => {
                    setSchemeAAnswer(null);
                  }}
                  className="inline-flex w-fit cursor-pointer items-center gap-1 text-[11.5px] text-muted-foreground hover:text-foreground"
                >
                  <RotateCcw aria-hidden className="size-3" />
                  <span>
                    {pick({ zh: '重置为待处理态', en: 'Reset to pending' })}
                  </span>
                </button>
              )}
            </div>
          }
        />

        <ComparisonSessionShell
          badge={pick({ zh: '备选', en: 'Alternative' })}
          heading={pick({
            zh: '方案 B · 对话流极简提示条 → 统一入「一叠」决策',
            en: 'Scheme B · Compact 44px strip → Decide in Deck',
          })}
          metaLabel={pick({
            zh: '对话流极简 · 仅一套表单 · 需多点一次弹出一叠',
            en: 'Minimal stream · Single form · One extra click',
          })}
          tasks={tasks}
          botLeadIn={pick({
            zh: '好的，已整理成一条决定，点下方提示条在「一叠」中完成拍板。',
            en: 'Done — click the strip below to decide in Deck.',
          })}
          decisionSlot={
            <div className="flex flex-col gap-2">
              <InSessionDecisionStrip
                question={question}
                optionCount={2}
                waitLabel="40m"
                onOpenDeck={() => {
                  setSchemeBDeckCount((c) => c + 1);
                }}
              />
              <div className="flex items-center gap-3 rounded-[10px] border border-dashed border-border bg-paper-inset/50 px-3.5 py-3 text-[12px] text-muted-foreground">
                <div
                  aria-hidden
                  className="grid h-12 w-[78px] shrink-0 grid-cols-2 gap-1 rounded-[7px] border border-border bg-paper p-1 shadow-sm"
                >
                  <div className="flex flex-col gap-1 p-1">
                    <span className="block h-[3px] w-2/3 rounded-full bg-warning-dot" />
                    <span className="block h-[3px] w-full rounded-full bg-border" />
                    <span className="block h-[3px] w-4/5 rounded-full bg-border" />
                  </div>
                  <div className="rounded-[4px] bg-paper-inset" />
                </div>
                <div className="min-w-0 flex-1">
                  <div className="font-medium text-foreground">
                    {pick({
                      zh: '点击整行或「去决定」弹出一叠（Deck）',
                      en: 'Click the row or "Decide" to open Deck',
                    })}
                    {schemeBDeckCount > 0 && (
                      <span className="ml-2 font-mono text-[11px] text-muted-foreground tabular-nums">
                        ({schemeBDeckCount})
                      </span>
                    )}
                  </div>
                  <div>
                    {pick({
                      zh: '左栏展示选项 / 多选 / 自由输入与只补充，右栏只读锚定当前原话。',
                      en: 'Left pane shows options & input; right pane anchors the source thread.',
                    })}
                  </div>
                </div>
              </div>
            </div>
          }
        />
      </div>
    );
  },
};

/** 2. 单选推荐态（含 1–9 键帽、推荐星标与草稿附件预览移除）。 */
export const SingleSelectRecommended: Story = {
  render: function SingleSelectRecommendedStory() {
    const { locale, pick } = useI18n();
    const [resolved, setResolved] = useState<string | null>(null);
    const [attachments, setAttachments] = useState<DecisionAttachment[]>([
      {
        id: 'att-plan',
        name: 'release-scope-notes.md',
        kind: 'file',
        removable: true,
      },
      {
        id: 'att-pr',
        name: 'PR #392',
        kind: 'pr',
        removable: true,
      },
    ]);

    const options: DecisionOption[] = [
      {
        id: 'jan',
        label: pick({
          zh: '挪到 1 月，12 月先发连接器拆分',
          en: 'Move to Jan; ship connector split in Dec',
        }),
        recommended: true,
      },
      {
        id: 'dec',
        label: pick({
          zh: '仍放 12 月，接受多两天合并成本',
          en: 'Keep in Dec and absorb 2 extra merge days',
        }),
      },
      {
        id: 'split-flag',
        label: pick({
          zh: '合入但默认通过特性开关隐藏',
          en: 'Merge behind a disabled feature flag',
        }),
      },
    ];

    return (
      <div className="mx-auto flex w-full max-w-[660px] flex-col gap-3 rounded-[14px] border border-border bg-paper p-5">
        <InSessionDecisionCard
          question={pick({
            zh: '设置页改版放 12 月还是 1 月？',
            en: 'Ship the settings overhaul in Dec or Jan?',
          })}
          state={resolved ? 'answered' : 'pending'}
          resolvedAnswer={resolved}
          taskTitle={pick({ zh: '12 月发布范围', en: 'Dec release scope' })}
          waitLabel={pick({ zh: '40 分钟', en: '40m' })}
          options={options}
          draftAttachments={attachments}
          onRemoveDraftAttachment={(id) => {
            setAttachments((prev) => prev.filter((item) => item.id !== id));
          }}
          onSubmit={(payload) => {
            if (payload.mode === 'note') return;
            const summary = formatSelectedOptionLabels(
              payload.selectedOptionIds,
              options,
              locale,
            );
            setResolved(summary || payload.text);
          }}
          onOpenDeck={() => {
            setResolved(null);
          }}
        />
      </div>
    );
  },
};

/** 3. 多选复选框 + 「确认选择 (N)」主钮确认态（不绑定 1–9 数字快捷键）。 */
export const MultiSelectConfirm: Story = {
  render: function MultiSelectConfirmStory() {
    const { locale, pick } = useI18n();
    const [resolved, setResolved] = useState<string | null>(null);
    const options: DecisionOption[] = [
      {
        id: 'macos',
        label: 'macOS (Apple Silicon · dmg)',
        recommended: true,
      },
      {
        id: 'windows',
        label: 'Windows (x64 · NSIS)',
      },
      {
        id: 'linux',
        label: 'Linux (AppImage · x86_64)',
      },
    ];

    return (
      <div className="mx-auto flex w-full max-w-[660px] flex-col gap-3 rounded-[14px] border border-border bg-paper p-5">
        <InSessionDecisionCard
          question={pick({
            zh: '本次 0.9.2 预发布需要构建哪些桌面端安装包？',
            en: 'Which desktop installers should we build for 0.9.2 pre-release?',
          })}
          state={resolved ? 'answered' : 'pending'}
          resolvedAnswer={resolved}
          taskTitle={pick({ zh: '0.9.2 打包目标', en: '0.9.2 build targets' })}
          waitLabel={pick({ zh: '18 分钟', en: '18m' })}
          options={options}
          multiSelect
          defaultSelectedOptionIds={['macos', 'windows']}
          onSubmit={(payload) => {
            if (payload.mode === 'note') return;
            const labels = formatSelectedOptionLabels(
              payload.selectedOptionIds,
              options,
              locale,
            );
            setResolved(payload.text ? `${labels} · ${payload.text}` : labels);
          }}
          onOpenDeck={() => {
            setResolved(null);
          }}
        />
      </div>
    );
  },
};

/** 4. 自由输入（无选项）+ 「只补充」模式（不唤醒 Bot、保留 Needs you 状态）。 */
export const FreeInputAndNoteOnly: Story = {
  render: function FreeInputAndNoteOnlyStory() {
    const { pick } = useI18n();
    const [notes, setNotes] = useState<DecisionNoteEntry[]>([]);
    const [draft, setDraft] = useState(() =>
      pick({
        zh: '先参考飞书连接器的 1s → 30s 指数退避，明早我再确认上限',
        en: 'Reference Feishu 1s → 30s exponential backoff; I will confirm cap tomorrow',
      }),
    );

    const contextAttachments: DecisionAttachment[] = [
      { id: 'f1', name: 'onebot_ws.go', kind: 'file' },
      {
        id: 'f2',
        name: pick({ zh: '重连压测数据.md', en: 'reconnect-bench.md' }),
        kind: 'file',
      },
    ];

    return (
      <div className="mx-auto flex w-full max-w-[660px] flex-col gap-3 rounded-[14px] border border-border bg-paper p-5">
        <InSessionDecisionCard
          question={pick({
            zh: '生产环境反向 WebSocket 断线重连间隔和最大退避时间怎么定？',
            en: 'What retry interval and max backoff should production reverse WebSocket use?',
          })}
          taskTitle={pick({
            zh: 'OneBot 连接器拆分',
            en: 'OneBot connector split',
          })}
          waitLabel={pick({ zh: '4 分钟', en: '4m' })}
          options={[]}
          contextAttachments={contextAttachments}
          defaultMode="note"
          draftText={draft}
          onDraftTextChange={setDraft}
          notes={notes}
          onSubmit={(payload) => {
            if (payload.mode === 'note' && payload.text) {
              setNotes((prev) => [
                ...prev,
                {
                  id: `note-${prev.length + 1}`,
                  author: pick({ zh: '我', en: 'You' }),
                  text: payload.text,
                  timestampLabel: pick({ zh: '刚刚', en: 'Just now' }),
                },
              ]);
              setDraft('');
            }
          }}
          onOpenDeck={fn()}
        />
      </div>
    );
  },
};

/** 5. 与 `.security-surface` 命令授权卡同会话共存（安全互斥：强制隐藏 1–9 键帽并禁键）。 */
export const CoexistenceWithCommandApproval: Story = {
  render: function CoexistenceWithCommandApprovalStory() {
    const { pick } = useI18n();
    const options: DecisionOption[] = [
      {
        id: 'feishu-bilingual',
        label: pick({
          zh: '同步发送中文与英文摘要',
          en: 'Send bilingual Chinese & English summary',
        }),
        recommended: true,
      },
      {
        id: 'gh-only',
        label: pick({
          zh: '仅更新 GitHub Release',
          en: 'Update GitHub Release only',
        }),
      },
    ];

    return (
      <div className="mx-auto flex w-full max-w-[660px] flex-col gap-3.5 rounded-[14px] border border-border bg-paper p-5">
        <InSessionDecisionCard
          question={pick({
            zh: '发布后是否同步向团队飞书群发更新公告？',
            en: 'Post the release announcement to the team Feishu group after shipping?',
          })}
          taskTitle={pick({ zh: '推送 0.9.2 标签', en: 'Push v0.9.2 tag' })}
          waitLabel={pick({ zh: '9 分钟', en: '9m' })}
          options={options}
          shortcutsEnabled={false}
          compactOptions
          onOpenDeck={fn()}
          onSubmit={fn()}
        />

        <StoryShell
          setup={(backend) => {
            const session = backend.addSession({
              title: 'Release v0.9.2 tag push',
            });
            backend.inbox.unshift({
              id: 'inb_01COEXIST9A4C',
              kind: 'cmd',
              bot_id: SEED_BOT_IDS.devLead,
              session_id: session.id,
              run_id: null,
              state: 'pending',
              outcome: null,
              title: 'Push v0.9.2 release tag',
              summary: 'git push origin v0.9.2 --tags',
              payload: {
                tool: 'bash',
                command: 'git push origin v0.9.2 --tags',
                timeout: 30,
              },
              resolution: null,
              args_hash: 'e'.repeat(64),
              revision: 1,
              created_at: backend.stamp(),
              resolved_at: null,
            });
          }}
        >
          <ApprovalCallCard
            approvalId="inb_01COEXIST9A4C"
            tool="bash"
            args={JSON.stringify({
              command: 'git push origin v0.9.2 --tags',
              timeout: 30,
            })}
          />
        </StoryShell>
      </div>
    );
  },
};

/** 6. 409 他端已答（无缝收敛不报错）与断网失败重试（草稿完整保留）。 */
export const ConflictAndRetryStates: Story = {
  render: function ConflictAndRetryStatesStory() {
    const { pick } = useI18n();
    const [retryPhase, setRetryPhase] = useState<'error' | 'idle'>('error');
    const [retriedAnswer, setRetriedAnswer] = useState<string | null>(null);

    const retryOptions: DecisionOption[] = [
      {
        id: 'canary-10',
        label: pick({
          zh: '先灰度 10% 观察 2 小时',
          en: 'Roll out to 10% canary for 2 hours',
        }),
        recommended: true,
      },
      {
        id: 'full-release',
        label: pick({
          zh: '直接全量推送',
          en: 'Roll out to 100% immediately',
        }),
      },
    ];

    return (
      <div className="mx-auto grid max-w-[1200px] grid-cols-1 gap-5 lg:grid-cols-2">
        <div className="flex flex-col gap-3 rounded-[14px] border border-border bg-paper p-5">
          <h2 className="text-[13.5px] font-semibold text-foreground">
            {pick({
              zh: '提交失败重试（保留草稿与勾选项）',
              en: 'Network failure retry (draft preserved)',
            })}
          </h2>
          <InSessionDecisionCard
            question={pick({
              zh: '本次客户端热更新采用灰度还是直接全量？',
              en: 'Use canary rollout or full rollout for this desktop update?',
            })}
            state={retriedAnswer ? 'answered' : 'pending'}
            resolvedAnswer={retriedAnswer}
            taskTitle={pick({ zh: '热更新策略', en: 'Rollout policy' })}
            waitLabel={pick({ zh: '6 分钟', en: '6m' })}
            options={retryOptions}
            multiSelect
            defaultSelectedOptionIds={['canary-10']}
            defaultDraftText={pick({
              zh: '灰度期间重点看 crash-free 指标',
              en: 'Watch crash-free rate closely during canary',
            })}
            submitPhase={retryPhase}
            errorMessage={
              retryPhase === 'error'
                ? pick({
                    zh: '网络连接中断，未能送达决策（草稿已保留）',
                    en: 'Network unreachable. Decision not sent (draft preserved).',
                  })
                : null
            }
            onRetry={(payload) => {
              setRetryPhase('idle');
              setRetriedAnswer(payload.text || '10% canary');
            }}
            onSubmit={(payload) => {
              setRetryPhase('idle');
              setRetriedAnswer(payload.text || '10% canary');
            }}
            onOpenDeck={() => {
              setRetriedAnswer(null);
              setRetryPhase('error');
            }}
          />
        </div>

        <div className="flex flex-col gap-4 rounded-[14px] border border-border bg-paper p-5">
          <h2 className="text-[13.5px] font-semibold text-foreground">
            {pick({
              zh: 'HTTP 409 他端已答（无缝收敛，零红错）',
              en: 'HTTP 409 answered elsewhere (seamless morph)',
            })}
          </h2>

          <InSessionDecisionCard
            question={pick({
              zh: '是否暂停夜间的自动清理作业？',
              en: 'Pause the nightly cleanup cron job?',
            })}
            submitPhase="conflict"
            conflictResolution={{
              answer: pick({
                zh: '仅今晚暂停，明早恢复',
                en: 'Pause tonight only, resume tomorrow morning',
              }),
              decidedBy: pick({ zh: '飞书', en: 'Feishu' }),
            }}
            onOpenDeck={fn()}
          />

          <div className="rounded-[10px] border border-border bg-card p-3">
            <DecisionInputBlock
              surfaceVariant="deck"
              submitPhase="conflict"
              conflictResolution={{
                answer: pick({
                  zh: '保留 7 天热备快照后再归档',
                  en: 'Keep 7-day hot snapshot before archiving',
                }),
                decidedBy: pick({ zh: '另一台 Mac', en: 'MacBook Air' }),
                decidedAtLabel: '14:22',
              }}
            />
          </div>
        </div>
      </div>
    );
  },
};

/** 7. 超长无空格字符串防撑爆（360px 窄容器 + 超长标识符与 URL）。 */
export const LongUnbreakableStrings: Story = {
  render: function LongUnbreakableStringsStory() {
    const { pick } = useI18n();
    const options: DecisionOption[] = [
      {
        id: 'long-1',
        label:
          'https://deployments.internal.example.com/releases/2026-12-23/sha256_9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08/artifacts',
        recommended: true,
      },
      {
        id: 'long-2',
        label:
          'ROLLBACK_TO_PREVIOUS_IMMUTABLE_ARTIFACT_DIGEST_SHA256_E3B0C44298FC1C149AFBF4C8996FB92427AE41E4649B934CA495991B7852B855',
      },
    ];

    return (
      <div className="w-full max-w-[360px] rounded-[14px] border border-border bg-paper p-3">
        <InSessionDecisionCard
          question="PRODUCTION_CANARY_ROLLOUT_PIPELINE_2026_12_23_SHA256_9F86D081884C7D659A2FEAA0C55AD015?"
          taskTitle="SUPER_LONG_WORK_ITEM_IDENTIFIER_WITHOUT_SPACES_2026_Q4_RELEASE"
          waitLabel={pick({ zh: '2 小时', en: '2h' })}
          options={options}
          multiSelect
          defaultSelectedOptionIds={['long-1']}
          onOpenDeck={fn()}
          onSubmit={fn()}
        />
      </div>
    );
  },
};

/** 8. 已答收敛四态（已答复 / 已取代折叠 / 已作废 / 已取消）+ 独立悬浮 32px 跳回胶囊。 */
export const ConvergedReceiptsAndScrolledAwayPill: Story = {
  render: function ConvergedReceiptsAndScrolledAwayPillStory() {
    const { pick } = useI18n();
    const [jumpCount, setJumpCount] = useState(0);

    return (
      <div className="mx-auto flex w-full max-w-[660px] flex-col gap-5 rounded-[14px] border border-border bg-paper p-5">
        <div className="flex flex-col gap-2">
          <InSessionDecisionCard
            question={pick({
              zh: '设置页改版放 12 月还是 1 月？',
              en: 'Ship the settings overhaul in Dec or Jan?',
            })}
            state="answered"
            resolvedAnswer={pick({ zh: '挪到 1 月', en: 'Move to January' })}
            onOpenDeck={fn()}
          />

          <InSessionDecisionCard
            question={pick({
              zh: '旧提问已被取代',
              en: 'Superseded decision',
            })}
            state="superseded"
            defaultSupersededOpen
            supersededItems={[
              {
                id: 'sup-1',
                question: pick({
                  zh: '是否先验证后端契约再动前端？',
                  en: 'Verify backend contract before frontend?',
                }),
                state: 'superseded',
              },
            ]}
            onOpenDeck={fn()}
          />

          <InSessionDecisionCard
            question={pick({
              zh: '是否开启临时调试开关',
              en: 'Enable temporary debug toggle',
            })}
            state="voided"
            onOpenDeck={fn()}
          />

          <InSessionDecisionCard
            question={pick({
              zh: '确认旧版同步任务迁移时间窗口',
              en: 'Confirm legacy sync migration window',
            })}
            state="cancelled"
            onOpenDeck={fn()}
          />
        </div>

        <div className="flex flex-col gap-2.5 border-t border-dashed border-border pt-4">
          <div className="flex justify-center">
            <ScrolledAwayDecisionPill
              count={1}
              onJump={() => {
                setJumpCount((n) => n + 1);
              }}
            />
          </div>
          {jumpCount > 0 && (
            <div className="text-center text-[11.5px] text-muted-foreground tabular-nums">
              {pick({
                zh: `已触发跳回提问 (${jumpCount})`,
                en: `Jumped to decision (${jumpCount})`,
              })}
            </div>
          )}
          <PureComposerFrame />
        </div>
      </div>
    );
  },
};

/** 9. SessionTasksBar 多态矩阵：0 任务（零渲染）/ 2 任务 + 已完成 / 6 任务截断溢出 + 已完成。 */
export const SessionTasksBarStates: Story = {
  render: function SessionTasksBarStatesStory() {
    const { pick } = useI18n();
    const [selectedLabel, setSelectedLabel] = useState<string | null>(null);

    const twoTasksWithDone: SessionTaskEntry[] = [
      {
        id: 't1',
        title: pick({ zh: '12 月发布范围', en: 'Dec release scope' }),
        status: 'needs_you',
        ageLabel: '40m',
      },
      {
        id: 't2',
        title: pick({ zh: '连接器拆分并合并', en: 'Split & merge connectors' }),
        status: 'in_progress',
        ageLabel: '12m',
      },
      {
        id: 't3',
        title: pick({ zh: '同步 OpenAPI 契约', en: 'Sync OpenAPI schema' }),
        status: 'done',
        ageLabel: '1h',
      },
      {
        id: 't4',
        title: pick({ zh: '清理旧配置迁移脚本', en: 'Prune legacy migration' }),
        status: 'done',
        ageLabel: '2h',
      },
      {
        id: 't5',
        title: pick({ zh: '废弃实验分支', en: 'Discard experiment branch' }),
        status: 'cancelled',
        ageLabel: '3h',
      },
    ];

    const sixActiveWithDone: SessionTaskEntry[] = [
      {
        id: 'a1',
        title: pick({ zh: '12 月发布范围', en: 'Dec release scope' }),
        status: 'needs_you',
        ageLabel: '40m',
      },
      {
        id: 'a2',
        title: pick({ zh: '桌面打包目标确认', en: 'Desktop build targets' }),
        status: 'needs_you',
        ageLabel: '18m',
      },
      {
        id: 'a3',
        title: pick({ zh: '连接器拆分并合并', en: 'Split & merge connectors' }),
        status: 'in_progress',
        ageLabel: '12m',
      },
      {
        id: 'a4',
        title: pick({
          zh: '更新发布日志与截图',
          en: 'Update release notes & shots',
        }),
        status: 'in_progress',
        ageLabel: '9m',
      },
      {
        id: 'a5',
        title: pick({ zh: '等待远端 CI 巡检', en: 'Await remote CI checks' }),
        status: 'waiting',
        ageLabel: '5m',
      },
      {
        id: 'a6',
        title: pick({ zh: '核对双语溢出回归', en: 'Check bilingual overflow' }),
        status: 'waiting',
        ageLabel: '2m',
      },
      {
        id: 'd1',
        title: pick({ zh: '补齐组件单测', en: 'Add component tests' }),
        status: 'done',
        ageLabel: '1h',
      },
      {
        id: 'd2',
        title: pick({ zh: '更新语义令牌文档', en: 'Update token docs' }),
        status: 'done',
        ageLabel: '2h',
      },
    ];

    return (
      <div className="mx-auto flex w-full max-w-[780px] flex-col gap-5">
        <div className="overflow-hidden rounded-[12px] border border-border bg-paper">
          <div className="border-b border-border-subtle px-4 py-2 text-[12px] font-medium text-muted-foreground">
            {pick({
              zh: '0 个任务（不渲染任务条）',
              en: '0 tasks (renders nothing)',
            })}
          </div>
          <SessionTasksBar tasks={[]} />
          <div className="px-4 py-3 text-[12px] text-muted-foreground">
            {pick({
              zh: '对话内容直接顶格展示',
              en: 'Transcript starts immediately with zero bar height',
            })}
          </div>
        </div>

        <div className="overflow-hidden rounded-[12px] border border-border bg-paper">
          <div className="border-b border-border-subtle px-4 py-2 text-[12px] font-medium text-muted-foreground">
            {pick({
              zh: '2 个未完成 + 3 个已完成',
              en: '2 active + 3 completed',
            })}
          </div>
          <SessionTasksBar
            tasks={twoTasksWithDone}
            onSelectTask={(task) => {
              setSelectedLabel(task.title);
            }}
          />
        </div>

        <div className="overflow-hidden rounded-[12px] border border-border bg-paper">
          <div className="border-b border-border-subtle px-4 py-2 text-[12px] font-medium text-muted-foreground">
            {pick({
              zh: '6 个未完成（展示前 3 个 + 还有 3 个弹出）+ 已完成 2',
              en: '6 active (shows 3 + "+3 more" popover) + Done 2',
            })}
          </div>
          <SessionTasksBar
            tasks={sixActiveWithDone}
            onSelectTask={(task) => {
              setSelectedLabel(task.title);
            }}
          />
        </div>

        {selectedLabel && (
          <div className="text-[12px] text-muted-foreground">
            {pick({
              zh: `已点击任务：${selectedLabel}`,
              en: `Selected task: ${selectedLabel}`,
            })}
          </div>
        )}
      </div>
    );
  },
};
