import type { Meta, StoryObj } from '@storybook/react-vite';
import { Plus, RotateCcw } from 'lucide-react';
import { useMemo, useState } from 'react';
import { fn } from 'storybook/test';

import {
  formatSelectedOptionLabels,
  type DecisionAttachment,
  type DecisionSubmitPayload,
} from '../redesign/decision-types';

import {
  createLockedDeckQueue,
  getDeckQueueProgress,
  getNextDeckItemId,
  readDeckDraft,
  reconcileDeckQueue,
  writeDeckDraft,
  type DeckBotRef,
  type DeckDraftRecord,
  type DeckItem,
  type DeckOverflowAction,
  type DeckQueueState,
  type DeckSourceState,
} from './deck-types';
import { DeckDialog } from './DeckDialog';

import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

const meta = {
  title: 'Redesign/05-Deck',
  component: DeckDialog,
  parameters: {
    layout: 'padded',
  },
  args: {
    open: true,
    item: null,
    presentation: 'contained',
    autoFocusOnOpen: false,
    onClose: fn(),
  },
} satisfies Meta<typeof DeckDialog>;

export default meta;
type Story = StoryObj<typeof meta>;

function getTeamBots(
  pick: (v: { zh: string; en: string }) => string,
): DeckBotRef[] {
  return [
    {
      id: 'bot-lead',
      name: pick({ zh: '主控', en: 'Lead' }),
      avatar: 'preset:lead',
    },
    {
      id: 'bot-backend',
      name: pick({ zh: '后端', en: 'Backend' }),
      avatar: 'preset:backend',
    },
    {
      id: 'bot-frontend',
      name: pick({ zh: '前端', en: 'Frontend' }),
      avatar: 'preset:frontend',
    },
    {
      id: 'bot-designer',
      name: pick({ zh: '设计', en: 'Designer' }),
      avatar: 'preset:designer',
    },
    {
      id: 'bot-ops',
      name: pick({ zh: '运维', en: 'Ops' }),
      avatar: 'preset:ops',
    },
  ];
}

function createCrossBotSampleItems(
  pick: (v: { zh: string; en: string }) => string,
): DeckItem[] {
  return [
    {
      id: 'item-release-scope',
      title: pick({ zh: '12 月发布范围', en: 'December release scope' }),
      doneMeans: pick({
        zh: '锁定 0.9.2 发布清单并同步前后端分支排期',
        en: 'Lock the 0.9.2 scope and align frontend & backend release branches',
      }),
      status: 'needs_you',
      waitStartedAt: 1_700_000_000_000,
      waitLabel: pick({ zh: '40 分钟', en: '40m' }),
      bot: {
        id: 'bot-lead',
        name: pick({ zh: '主控', en: 'Lead' }),
        avatar: 'preset:lead',
      },
      sessionId: 'sess-lead-home',
      sessionTitle: pick({ zh: '主对话', en: 'Main chat' }),
      attachments: [
        {
          id: 'att-release-doc',
          name: pick({ zh: '0.9.2 版本说明.md', en: 'release-0.9.2.md' }),
          kind: 'file',
          meta: '4.2 KB',
        },
        {
          id: 'att-pr-396',
          name: 'PR #396',
          kind: 'pr',
          statusLabel: pick({ zh: '已合入', en: 'Merged' }),
        },
      ],
      activities: [
        {
          id: 'act-1',
          kind: 'comment',
          authorKind: 'user',
          authorName: pick({ zh: '我', en: 'You' }),
          text: pick({
            zh: '12 月这版打算放哪几件？',
            en: 'Which items are planned for the December cut?',
          }),
          timestampLabel: '11:02',
          source: {
            sessionId: 'sess-lead-home',
            nodeId: 'n-user-1',
            seq: 11,
            reachable: true,
          },
        },
        {
          id: 'act-2',
          kind: 'question',
          authorKind: 'bot',
          authorBotId: 'bot-lead',
          authorAvatar: 'preset:lead',
          authorName: pick({ zh: '主控', en: 'Lead' }),
          text: pick({
            zh: '设置页改版会撞上连接器拆分，建议挪到 1 月。',
            en: 'Settings overhaul overlaps connector split; recommend deferring to January.',
          }),
          timestampLabel: '11:40',
          source: {
            sessionId: 'sess-lead-home',
            nodeId: 'n-act-ask',
            seq: 18,
            runId: 'run-lead-2',
            reachable: true,
          },
        },
        {
          id: 'act-3',
          kind: 'system',
          authorKind: 'system',
          authorName: 'System',
          text: pick({
            zh: '状态已更新为「等你处理」',
            en: 'Status changed to Needs you',
          }),
          timestampLabel: '11:40',
          source: null,
        },
      ],
      question: {
        askId: 'ask-release-scope',
        prompt: pick({
          zh: '设置页改版放 12 月还是 1 月？',
          en: 'Ship settings overhaul in December or January?',
        }),
        options: [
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
        ],
        shortcutsEnabled: true,
      },
      sourceExcerpt: {
        sessionId: 'sess-lead-home',
        sessionTitle: pick({ zh: '主对话', en: 'Main chat' }),
        state: 'anchored',
        anchor: {
          sessionId: 'sess-lead-home',
          nodeId: 'n-act-ask',
          seq: 18,
          runId: 'run-lead-2',
          reachable: true,
        },
        hasEarlier: true,
        hasLater: false,
        messages: [
          {
            id: 'm-11',
            nodeId: 'n-user-1',
            seq: 11,
            role: 'user',
            content: pick({
              zh: '12 月这版放哪些？',
              en: 'Which deliverables are going into December?',
            }),
            timestampLabel: '11:02',
          },
          {
            id: 'm-12',
            nodeId: 'n-bot-1',
            seq: 12,
            runId: 'run-lead-1',
            role: 'assistant',
            content: pick({
              zh: '候选有三件：连接器拆分、发布流程、设置页改版。我先看它们会不会改到同一批文件。',
              en: 'Three candidates: connector split, release pipeline, and settings overhaul. Checking file overlap first.',
            }),
            attachments: [
              {
                id: 'tr-att-1',
                name: pick({ zh: '0.9.2 版本说明.md', en: 'release-0.9.2.md' }),
                kind: 'file',
              },
            ],
          },
          {
            id: 'm-12b',
            nodeId: 'n-user-2',
            seq: 13,
            role: 'user',
            content: pick({
              zh: '顺便把工作树清理规则也确认一下，别误删未提交改动。',
              en: 'Please also confirm the worktree cleanup rules so uncommitted edits are never deleted.',
            }),
            timestampLabel: '11:12',
          },
          {
            id: 'm-13',
            nodeId: 'n-bot-1b',
            seq: 14,
            runId: 'run-lead-1b',
            role: 'assistant',
            content: pick({
              zh: '好，合并后只提示一次并附上占用空间；有未提交改动的工作树永远不提示删除。',
              en: 'Got it — prompt once after merge with disk usage, and never suggest deleting dirty worktrees.',
            }),
          },
          {
            id: 'm-13b',
            nodeId: 'n-user-3',
            seq: 15,
            role: 'user',
            content: pick({
              zh: '发布说明以后都用中文写，附英文摘要。',
              en: 'Write future release notes in Chinese with an English summary.',
            }),
            timestampLabel: '11:24',
          },
          {
            id: 'm-14',
            nodeId: 'n-bot-2',
            seq: 16,
            runId: 'run-lead-1',
            role: 'assistant',
            content: pick({
              zh: '收到，从 0.9.2 开始照此执行。后端连接器拆分已经完成，24 项单测通过，只差默认连接方式待确认。',
              en: 'Noted for 0.9.2 onward. Backend connector split is done with 24 green tests; only default transport awaits confirmation.',
            }),
            attachments: [{ id: 'tr-att-2', name: 'onebot.go', kind: 'file' }],
          },
          {
            id: 'm-15',
            nodeId: 'n-bot-3',
            seq: 17,
            runId: 'run-lead-2',
            role: 'assistant',
            content: pick({
              zh: '查过了：设置页改版和连接器拆分会改到同一批文件，一起放要多花两天合并。\n我建议 12 月只放连接器拆分和发布流程。',
              en: 'Checked: settings overhaul and connector split touch the same files and add 2 merge days.\nI recommend shipping only connector split and release pipeline in December.',
            }),
          },
        ],
      },
    },
    {
      id: 'item-build-targets',
      title: pick({
        zh: '桌面打包目标平台',
        en: 'Desktop release build targets',
      }),
      doneMeans: pick({
        zh: '确认本次签名与公证覆盖的架构清单',
        en: 'Confirm the architectures covered by signing and notarization',
      }),
      status: 'needs_you',
      waitStartedAt: 1_700_000_600_000,
      waitLabel: pick({ zh: '18 分钟', en: '18m' }),
      bot: {
        id: 'bot-backend',
        name: pick({ zh: '后端', en: 'Backend' }),
        avatar: 'preset:backend',
      },
      sessionId: 'sess-backend-release',
      sessionTitle: pick({
        zh: '打包与签名流水线',
        en: 'Release signing pipeline',
      }),
      activities: [
        {
          id: 'act-b1',
          kind: 'question',
          authorKind: 'bot',
          authorBotId: 'bot-backend',
          authorAvatar: 'preset:backend',
          authorName: pick({ zh: '后端', en: 'Backend' }),
          text: pick({
            zh: 'macOS arm64 与 Windows x64 产物已就绪，请勾选今晚打包目标。',
            en: 'macOS arm64 and Windows x64 binaries are ready; pick tonight’s targets.',
          }),
          timestampLabel: '12:02',
          source: {
            sessionId: 'sess-backend-release',
            nodeId: 'nb-2',
            seq: 22,
            runId: 'run-be-1',
            reachable: true,
          },
        },
      ],
      question: {
        askId: 'ask-build-targets',
        prompt: pick({
          zh: '今晚预发包需要同时打哪些平台？',
          en: 'Which platforms should tonight’s staging build include?',
        }),
        multiSelect: true,
        options: [
          { id: 'mac-arm', label: 'macOS (Apple Silicon)', recommended: true },
          { id: 'win-x64', label: 'Windows (x64)', recommended: true },
          { id: 'linux-appimage', label: 'Linux (AppImage)' },
        ],
      },
      sourceExcerpt: {
        sessionId: 'sess-backend-release',
        sessionTitle: pick({
          zh: '打包与签名流水线',
          en: 'Release signing pipeline',
        }),
        state: 'anchored',
        anchor: {
          sessionId: 'sess-backend-release',
          nodeId: 'nb-2',
          seq: 22,
          runId: 'run-be-1',
          reachable: true,
        },
        messages: [
          {
            id: 'mb-1',
            nodeId: 'nb-1',
            seq: 21,
            role: 'user',
            content: pick({
              zh: '今晚能把桌面端预发包打出来吗？',
              en: 'Can we cut desktop staging builds tonight?',
            }),
            timestampLabel: '11:58',
          },
          {
            id: 'mb-2',
            nodeId: 'nb-2',
            seq: 22,
            runId: 'run-be-1',
            role: 'assistant',
            content: pick({
              zh: 'Go 三二进制交叉编译全绿。macOS 公证通道正常，Windows 签名证书有效；Linux AppImage 需额外 6 分钟构建。请多选目标平台。',
              en: 'All three Go binaries cross-compiled cleanly. macOS notarization and Windows signing are ready; Linux AppImage adds 6 minutes.',
            }),
          },
        ],
      },
    },
    {
      id: 'item-empty-state-copy',
      title: pick({
        zh: '连接器空态主标题定稿',
        en: 'Connector empty-state copy',
      }),
      doneMeans: pick({
        zh: '提供一句简洁中英主标题，无需选项直接敲定',
        en: 'Provide concise bilingual heading copy via free-text input',
      }),
      status: 'needs_you',
      waitStartedAt: 1_700_001_200_000,
      waitLabel: pick({ zh: '6 分钟', en: '6m' }),
      bot: {
        id: 'bot-frontend',
        name: pick({ zh: '前端', en: 'Frontend' }),
        avatar: 'preset:frontend',
      },
      sessionId: 'sess-fe-connectors',
      sessionTitle: pick({ zh: '连接器空态微调', en: 'Connector empty state' }),
      activities: [
        {
          id: 'act-f1',
          kind: 'question',
          authorKind: 'bot',
          authorBotId: 'bot-frontend',
          authorAvatar: 'preset:frontend',
          authorName: pick({ zh: '前端', en: 'Frontend' }),
          text: pick({
            zh: '未绑定任何连接器时的空白页主文案，请直接输入你偏好的措辞。',
            en: 'Type your preferred headline for the zero-connector empty state.',
          }),
          timestampLabel: '12:14',
          source: {
            sessionId: 'sess-fe-connectors',
            nodeId: 'nf-2',
            seq: 8,
            runId: 'run-fe-1',
            reachable: true,
          },
        },
      ],
      question: {
        askId: 'ask-empty-copy',
        prompt: pick({
          zh: '连接器空态主标题你想用哪一句？（自由输入）',
          en: 'What headline should we use for the empty connectors view?',
        }),
        options: [],
      },
      sourceExcerpt: {
        sessionId: 'sess-fe-connectors',
        sessionTitle: pick({
          zh: '连接器空态微调',
          en: 'Connector empty state',
        }),
        state: 'anchored',
        anchor: {
          sessionId: 'sess-fe-connectors',
          nodeId: 'nf-2',
          seq: 8,
          runId: 'run-fe-1',
          reachable: true,
        },
        messages: [
          {
            id: 'mf-2',
            nodeId: 'nf-2',
            seq: 8,
            runId: 'run-fe-1',
            role: 'assistant',
            content: pick({
              zh: '列表和授权开关都已接通。空态保持极简，仅留一句标题和一个「添加连接器」按钮，请直接给一句主标题。',
              en: 'List and scopes are wired. Keeping empty state minimal with one headline and an Add Connector button — please type the headline.',
            }),
          },
        ],
      },
    },
  ];
}

/** 1. 跨 3 个 Bot 完整队列：单选推荐 -> 自动聚焦下一件 -> 多选+附件 -> 自由输入 -> 都处理完了；支持新来排尾与原话 1.6s 定位。 */
export const InteractiveCrossBotQueue: Story = {
  render: function RenderInteractiveCrossBotQueue() {
    const { locale, pick } = useI18n();
    const teamBots = useMemo(() => getTeamBots(pick), [pick]);
    const initialItems = useMemo(() => createCrossBotSampleItems(pick), [pick]);

    const [items, setItems] = useState<DeckItem[]>(initialItems);
    const [queue, setQueue] = useState<DeckQueueState>(() =>
      createLockedDeckQueue(initialItems),
    );
    const [drafts, setDrafts] = useState<Record<string, DeckDraftRecord>>({});
    const [open, setOpen] = useState(true);
    const [eventLog, setEventLog] = useState<string>('');
    const [newcomerSeq, setNewcomerSeq] = useState(1);

    const reconciledQueue = useMemo(
      () => reconcileDeckQueue(queue, items),
      [items, queue],
    );
    const currentItem = useMemo(
      () =>
        items.find((entry) => entry.id === reconciledQueue.currentItemId) ??
        null,
      [items, reconciledQueue.currentItemId],
    );
    const nextItemId = useMemo(
      () => getNextDeckItemId(reconciledQueue, items),
      [items, reconciledQueue],
    );
    const nextItemPreview = useMemo(() => {
      const next = items.find((entry) => entry.id === nextItemId);
      return next ? { id: next.id, title: next.title } : null;
    }, [items, nextItemId]);
    const progress = useMemo(
      () => getDeckQueueProgress(reconciledQueue, items),
      [items, reconciledQueue],
    );
    const isAnswered = Boolean(
      currentItem && reconciledQueue.answeredIds.includes(currentItem.id),
    );

    const handleReset = () => {
      const fresh = createCrossBotSampleItems(pick);
      setItems(fresh);
      setQueue(createLockedDeckQueue(fresh));
      setDrafts({});
      setOpen(true);
      setEventLog('');
      setNewcomerSeq(1);
    };

    const handleAddIncoming = () => {
      const id = `item-incoming-${newcomerSeq}`;
      setNewcomerSeq((prev) => prev + 1);
      const newcomer: DeckItem = {
        id,
        title: pick({
          zh: `新到达任务 #${newcomerSeq}：夜间巡检阈值`,
          en: `Incoming task #${newcomerSeq}: Night patrol threshold`,
        }),
        status: 'needs_you',
        waitStartedAt: 1_699_000_000_000, // 即使等待起点更早，按「新来排尾」原则仍排在队尾！
        waitLabel: pick({ zh: '刚刚', en: 'Just now' }),
        bot: {
          id: 'bot-ops',
          name: pick({ zh: '运维', en: 'Ops' }),
          avatar: 'preset:ops',
        },
        activities: [
          {
            id: `act-${id}`,
            kind: 'question',
            authorKind: 'bot',
            authorBotId: 'bot-ops',
            authorAvatar: 'preset:ops',
            authorName: pick({ zh: '运维', en: 'Ops' }),
            text: pick({
              zh: '夜间 CI 失败重试次数设 1 次还是 2 次？',
              en: 'Retry failed nightly CI once or twice?',
            }),
            timestampLabel: '12:20',
          },
        ],
        question: {
          askId: `ask-${id}`,
          prompt: pick({
            zh: '夜间巡检自动重试上限选哪档？',
            en: 'Select max auto-retries for nightly patrol:',
          }),
          options: [
            {
              id: 'r1',
              label: pick({ zh: '最多 1 次', en: 'Max 1 retry' }),
              recommended: true,
            },
            { id: 'r2', label: pick({ zh: '最多 2 次', en: 'Max 2 retries' }) },
          ],
        },
        sourceExcerpt: { state: 'no_session', messages: [] },
      };
      setItems((prev) => [...prev, newcomer]);
      setEventLog(
        pick({
          zh: '新任务已排至队尾（当前锁定顺序不变）',
          en: 'Incoming task appended to queue tail (locked order preserved)',
        }),
      );
    };

    const handleDecisionSubmit = (
      itemId: string,
      payload: DecisionSubmitPayload,
    ) => {
      const target = items.find((entry) => entry.id === itemId);
      if (!target) return;

      if (payload.mode === 'note') {
        setItems((prev) =>
          prev.map((entry) =>
            entry.id !== itemId || !entry.question
              ? entry
              : {
                  ...entry,
                  question: {
                    ...entry.question,
                    notes: [
                      ...(entry.question.notes ?? []),
                      {
                        id: `note-${Date.now()}`,
                        author: pick({ zh: '我', en: 'You' }),
                        text: payload.text,
                        timestampLabel: pick({ zh: '刚刚', en: 'now' }),
                      },
                    ],
                  },
                },
          ),
        );
        setDrafts((prev) =>
          writeDeckDraft(prev, itemId, { text: '', attachments: [] }),
        );
        return;
      }

      const selectedText = target.question?.options
        ? formatSelectedOptionLabels(
            payload.selectedOptionIds,
            target.question.options,
            locale,
          )
        : '';
      const resolvedAnswer = [selectedText, payload.text]
        .filter(Boolean)
        .join(' · ');

      setItems((prev) =>
        prev.map((entry) =>
          entry.id !== itemId
            ? entry
            : {
                ...entry,
                status: 'in_progress',
                activities: [
                  ...entry.activities,
                  {
                    id: `ans-${Date.now()}`,
                    kind: 'answer',
                    authorKind: 'user',
                    authorName: pick({ zh: '我', en: 'You' }),
                    text: resolvedAnswer,
                    timestampLabel: pick({ zh: '刚刚', en: 'now' }),
                  },
                ],
                question: entry.question
                  ? { ...entry.question, resolvedAnswer }
                  : null,
              },
        ),
      );
      setQueue((prev) => ({
        ...reconcileDeckQueue(prev, items),
        answeredIds: [...new Set([...prev.answeredIds, itemId])],
      }));
      setDrafts((prev) =>
        writeDeckDraft(prev, itemId, {
          text: '',
          selectedOptionIds: [],
          attachments: [],
        }),
      );
      setEventLog(
        pick({
          zh: `已提交决定：${resolvedAnswer}`,
          en: `Submitted decision: ${resolvedAnswer}`,
        }),
      );
    };

    return (
      <div className="flex flex-col gap-3">
        <div className="flex flex-wrap items-center justify-between gap-2 text-[12px] text-muted-foreground">
          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              onClick={handleAddIncoming}
              className="ello-press inline-flex h-7 cursor-pointer items-center gap-1 rounded-[7px] border border-border bg-paper px-2.5 text-[12px] font-medium text-foreground hover:bg-paper-inset"
            >
              <Plus aria-hidden className="size-3.5" />
              <span>
                {pick({
                  zh: '模拟新来待处理（排尾）',
                  en: 'Append incoming item',
                })}
              </span>
            </button>
            <button
              type="button"
              onClick={handleReset}
              className="ello-press inline-flex h-7 cursor-pointer items-center gap-1 rounded-[7px] border border-border bg-paper px-2.5 text-[12px] font-medium text-foreground hover:bg-paper-inset"
            >
              <RotateCcw aria-hidden className="size-3" />
              <span>{pick({ zh: '重置队列', en: 'Reset queue' })}</span>
            </button>
            {!open && (
              <button
                type="button"
                onClick={() => {
                  setOpen(true);
                }}
                className="ello-press inline-flex h-7 cursor-pointer items-center rounded-[7px] bg-primary px-2.5 text-[12px] font-medium text-primary-foreground"
              >
                {pick({ zh: '重新打开一叠', en: 'Reopen Deck' })}
              </button>
            )}
          </div>
          {eventLog && <span className="truncate">{eventLog}</span>}
        </div>

        <DeckDialog
          open={open}
          presentation="contained"
          autoFocusOnOpen={false}
          item={currentItem}
          queueIndex={progress.currentPosition}
          queueTotal={progress.totalInQueue}
          remainingNeedsYouCount={progress.remainingOthersCount}
          nextItemPreview={nextItemPreview}
          answered={isAnswered}
          availableBots={teamBots}
          draft={
            currentItem ? readDeckDraft(drafts, currentItem.id) : undefined
          }
          onDraftChange={(id, next) => {
            setDrafts((prev) => writeDeckDraft(prev, id, next));
          }}
          onClose={() => {
            setOpen(false);
          }}
          onSelectItem={(id) => {
            setQueue((prev) => ({ ...prev, currentItemId: id }));
          }}
          onNextItem={() => {
            if (nextItemId) {
              setQueue((prev) => ({ ...prev, currentItemId: nextItemId }));
            }
          }}
          onDecisionSubmit={handleDecisionSubmit}
          onAddDecisionAttachment={(id) => {
            const current = readDeckDraft(drafts, id);
            const idx = current.attachments.length + 1;
            const nextAtt: DecisionAttachment = {
              id: `draft-att-${idx}`,
              name: `release-checklist-${idx}.md`,
              kind: 'file',
              removable: true,
            };
            setDrafts((prev) =>
              writeDeckDraft(prev, id, {
                attachments: [...current.attachments, nextAtt],
              }),
            );
          }}
          onJumpToSource={(sid, anchor) => {
            setEventLog(
              pick({
                zh: anchor
                  ? '已关闭一叠并回到原会话定位那一句'
                  : `已关闭一叠并打开会话 ${sid}`,
                en: anchor
                  ? 'Closed Deck and jumped straight to that message'
                  : `Closed Deck and opened session ${sid}`,
              }),
            );
          }}
          onLoadEarlierTranscript={() => {
            setEventLog(
              pick({
                zh: '已加载更早 10 条历史记录',
                en: 'Loaded 10 earlier messages',
              }),
            );
          }}
        />
      </div>
    );
  },
};

/** 2. 多选 + 附件增删 + 「只补充」不唤醒 Bot 模式。 */
export const MultiSelectAndAttachments: Story = {
  render: function RenderMultiSelectAndAttachments() {
    const { pick } = useI18n();
    const teamBots = useMemo(() => getTeamBots(pick), [pick]);
    const [notes, setNotes] = useState([
      {
        id: 'note-init',
        author: pick({ zh: '我', en: 'You' }),
        text: pick({
          zh: '公证证书刚刚续期，可以先准备安装包。',
          en: 'Notarization cert was just renewed; installers can be prepped.',
        }),
        timestampLabel: '11:55',
      },
    ]);
    const [draft, setDraft] = useState<DeckDraftRecord>({
      mode: 'decide',
      text: '',
      selectedOptionIds: ['mac-arm', 'win-x64'],
      attachments: [
        {
          id: 'att-sign-log',
          name: 'notarize-cert-2026.txt',
          kind: 'file',
          removable: true,
        },
        {
          id: 'att-pr-402',
          name: 'PR #402',
          kind: 'pr',
          removable: true,
        },
      ],
      followUpText: '',
      followUpAttachments: [],
    });

    const item: DeckItem = useMemo(
      () => ({
        id: 'item-multi',
        title: pick({
          zh: '选择发版产物与补充说明',
          en: 'Select release targets & add context notes',
        }),
        doneMeans: pick({
          zh: '确认发版目标架构，或切到「只补充」留背景信息暂不拍板',
          en: 'Confirm release architectures, or switch to Note only to leave context without deciding',
        }),
        status: 'needs_you',
        waitLabel: pick({ zh: '22 分钟', en: '22m' }),
        bot: {
          id: 'bot-backend',
          name: pick({ zh: '后端', en: 'Backend' }),
          avatar: 'preset:backend',
        },
        sessionId: 'sess-release-multi',
        sessionTitle: pick({ zh: '发版流水线', en: 'Release pipeline' }),
        activities: [
          {
            id: 'a-m1',
            kind: 'question',
            authorKind: 'bot',
            authorBotId: 'bot-backend',
            authorAvatar: 'preset:backend',
            authorName: pick({ zh: '后端', en: 'Backend' }),
            text: pick({
              zh: '请多选需要同步发布的安装包架构，可附带签名说明。',
              en: 'Select all release architectures to publish; attach any signing notes.',
            }),
            timestampLabel: '12:00',
            source: {
              sessionId: 'sess-release-multi',
              nodeId: 'nm-1',
              seq: 40,
              runId: 'run-multi-1',
              reachable: true,
            },
          },
        ],
        question: {
          askId: 'ask-multi',
          prompt: pick({
            zh: '本次发版包含哪些构建目标？（可多选或切「只补充」）',
            en: 'Which build targets should this release include?',
          }),
          multiSelect: true,
          contextAttachments: [
            { id: 'ctx-1', name: 'build-matrix.yml', kind: 'file', meta: 'CI' },
          ],
          notes,
          options: [
            { id: 'mac-arm', label: 'macOS arm64 (DMG)', recommended: true },
            { id: 'win-x64', label: 'Windows x64 (NSIS)', recommended: true },
            { id: 'linux-deb', label: 'Linux x64 (AppImage / deb)' },
          ],
        },
        sourceExcerpt: {
          sessionId: 'sess-release-multi',
          sessionTitle: pick({ zh: '发版流水线', en: 'Release pipeline' }),
          state: 'anchored',
          anchor: {
            sessionId: 'sess-release-multi',
            nodeId: 'nm-1',
            seq: 40,
            runId: 'run-multi-1',
            reachable: true,
          },
          messages: [
            {
              id: 'mm-1',
              nodeId: 'nm-1',
              seq: 40,
              runId: 'run-multi-1',
              role: 'assistant',
              content: pick({
                zh: '全部单元测试和 Go 交叉编译已经通过，等你勾选今晚要上传 GitHub Release 的安装包架构。',
                en: 'All unit tests and Go cross-builds are green. Pick which installer architectures to upload to GitHub Release.',
              }),
            },
          ],
        },
      }),
      [notes, pick],
    );

    return (
      <DeckDialog
        open
        presentation="contained"
        autoFocusOnOpen={false}
        item={item}
        queueIndex={1}
        queueTotal={2}
        remainingNeedsYouCount={1}
        availableBots={teamBots}
        draft={draft}
        onDraftChange={(_id, next) => {
          setDraft(next);
        }}
        onAddDecisionAttachment={() => {
          const n = draft.attachments.length + 1;
          setDraft((prev) => ({
            ...prev,
            attachments: [
              ...prev.attachments,
              {
                id: `extra-${n}`,
                name: `checksum-${n}.sha256`,
                kind: 'file',
                removable: true,
              },
            ],
          }));
        }}
        onDecisionSubmit={(_id, payload) => {
          if (payload.mode === 'note') {
            setNotes((prev) => [
              ...prev,
              {
                id: `note-${Date.now()}`,
                author: pick({ zh: '我', en: 'You' }),
                text:
                  payload.text ||
                  payload.attachments.map((a) => a.name).join(', '),
                timestampLabel: pick({ zh: '刚刚', en: 'now' }),
              },
            ]);
            setDraft((prev) => ({ ...prev, text: '', attachments: [] }));
          }
        }}
        onClose={fn()}
      />
    );
  },
};

/** 3. 子任务 / 前置阻塞依赖无缝切卡 + PR/文件/Honest Relay 芯片 + Swarm/watch-pr 经过时间线。 */
export const SubtasksDependenciesAndSwarm: Story = {
  render: function RenderSubtasksDependenciesAndSwarm() {
    const { pick } = useI18n();
    const teamBots = useMemo(() => getTeamBots(pick), [pick]);
    const [activeId, setActiveId] = useState<'parent' | 'sub-1' | 'dep-1'>(
      'parent',
    );

    const catalog: Record<'parent' | 'sub-1' | 'dep-1', DeckItem> = useMemo(
      () => ({
        parent: {
          id: 'parent',
          title: pick({
            zh: '桌面改版全量验收与合入',
            en: 'Desktop redesign end-to-end sign-off',
          }),
          doneMeans: pick({
            zh: '所有子组件 Storybook 双主题 0 违规且 PR CI 全绿',
            en: 'Zero light/dark Storybook axe violations and green CI across all PRs',
          }),
          status: 'needs_you',
          waitLabel: pick({ zh: '15 分钟', en: '15m' }),
          bot: {
            id: 'bot-lead',
            name: pick({ zh: '主控', en: 'Lead' }),
            avatar: 'preset:lead',
          },
          sessionId: 'sess-wave-orchestration',
          sessionTitle: pick({
            zh: '桌面端改版总控',
            en: 'Redesign orchestration',
          }),
          subtasks: [
            {
              id: 'sub-1',
              title: pick({
                zh: 'Redesign/05-Deck 一叠组件与 11 边界态',
                en: 'Redesign/05-Deck components & 11 edge states',
              }),
              status: 'in_progress',
              ownerBotName: pick({ zh: '前端', en: 'Frontend' }),
              targetItemId: 'sub-1',
            },
            {
              id: 'sub-2',
              title: pick({
                zh: 'Redesign/03-SessionDecision 共享表单',
                en: 'Redesign/03-SessionDecision shared block',
              }),
              status: 'done',
              ownerBotName: pick({ zh: '前端', en: 'Frontend' }),
              targetItemId: 'dep-1',
            },
          ],
          dependencies: [
            {
              id: 'dep-1',
              title: pick({
                zh: 'C1 任务原话锚点 source 契约迁移',
                en: 'C1 work-item source anchor contract migration',
              }),
              status: 'done',
              relation: 'blocked_by',
              targetItemId: 'dep-1',
            },
          ],
          attachments: [
            {
              id: 'p-pr',
              name: 'PR #401',
              kind: 'pr',
              statusLabel: pick({ zh: 'CI 绿', en: 'CI green' }),
            },
            {
              id: 'p-file',
              name: 'DeckDialog.tsx',
              kind: 'file',
              meta: '+420',
            },
            {
              id: 'p-relay',
              name: pick({
                zh: 'Honest Relay 飞书回执',
                en: 'Honest Relay Feishu sync',
              }),
              kind: 'relay',
              statusLabel: pick({ zh: '已送达', en: 'Delivered' }),
            },
          ],
          swarmLinks: [
            {
              id: 'sw-1',
              workerName: pick({ zh: '后端', en: 'Backend' }),
              label: pick({
                zh: 'OpenAPI 零漂移校验',
                en: 'OpenAPI drift check',
              }),
              state: 'done',
              targetItemId: 'dep-1',
            },
            {
              id: 'sw-2',
              workerName: pick({ zh: '前端', en: 'Frontend' }),
              label: pick({
                zh: 'Storybook 双主题巡检',
                en: 'Storybook dual-theme audit',
              }),
              state: 'running',
              targetItemId: 'sub-1',
            },
          ],
          activities: [
            {
              id: 'a-sw',
              kind: 'swarm',
              metaBadge: 'Swarm',
              authorKind: 'system',
              authorName: 'Swarm',
              text: pick({
                zh: '已并行派发后端契约校验与前端 Deck 交付',
                en: 'Dispatched backend contract verification and frontend Deck delivery in parallel',
              }),
              timestampLabel: '10:15',
              source: {
                sessionId: 'sess-wave-orchestration',
                nodeId: 'ns-1',
                seq: 3,
                runId: 'run-sw-1',
                reachable: true,
              },
            },
            {
              id: 'a-pr',
              kind: 'watch_pr',
              metaBadge: 'watch-pr',
              authorKind: 'system',
              authorName: 'watch-pr',
              text: pick({
                zh: 'PR #396 与 #397 远端双平台 CI 全部通过并已合入 dev',
                en: 'PR #396 & #397 passed cross-platform CI and merged into dev',
              }),
              timestampLabel: '11:32',
              source: null,
            },
          ],
          question: {
            askId: 'ask-merge-window',
            prompt: pick({
              zh: 'Phase 1 全量组件合入后，是否立即切入 Phase 2 路由接通？',
              en: 'Proceed directly to Phase 2 route integration after Phase 1 lands?',
            }),
            options: [
              {
                id: 'go-p2',
                label: pick({
                  zh: '立即启动 Phase 2',
                  en: 'Start Phase 2 immediately',
                }),
                recommended: true,
              },
              {
                id: 'pause-uat',
                label: pick({
                  zh: '先在 Storybook 逐项验收再开 Phase 2',
                  en: 'Run Storybook UAT first before Phase 2',
                }),
              },
            ],
          },
          sourceExcerpt: {
            sessionId: 'sess-wave-orchestration',
            sessionTitle: pick({
              zh: '桌面端改版总控',
              en: 'Redesign orchestration',
            }),
            state: 'anchored',
            anchor: {
              sessionId: 'sess-wave-orchestration',
              nodeId: 'ns-1',
              seq: 3,
              runId: 'run-sw-1',
              reachable: true,
            },
            messages: [
              {
                id: 'ms-1',
                nodeId: 'ns-1',
                seq: 3,
                runId: 'run-sw-1',
                role: 'assistant',
                content: pick({
                  zh: '已将桌面改版拆为独立目录并行推进：03-SessionDecision、04-BotOverview 已合入 dev，05-Deck 正在做最后收尾。',
                  en: 'Split the redesign into isolated directories: 03-SessionDecision and 04-BotOverview are merged into dev; 05-Deck is wrapping up.',
                }),
              },
            ],
          },
        },
        'sub-1': {
          id: 'sub-1',
          title: pick({
            zh: 'Redesign/05-Deck 一叠组件与 11 边界态',
            en: 'Redesign/05-Deck components & 11 edge states',
          }),
          doneMeans: pick({
            zh: '100% 复用 DecisionInputBlock，零 stderr 告警与零 axe 违规',
            en: '100% reuse of DecisionInputBlock with zero stderr or axe violations',
          }),
          status: 'in_progress',
          waitLabel: pick({ zh: '运行中', en: 'Active' }),
          bot: {
            id: 'bot-frontend',
            name: pick({ zh: '前端', en: 'Frontend' }),
            avatar: 'preset:frontend',
          },
          dependencies: [
            {
              id: 'back-parent',
              title: pick({
                zh: '返回父任务：桌面改版全量验收与合入',
                en: 'Back to parent: Desktop redesign sign-off',
              }),
              status: 'needs_you',
              relation: 'blocks',
              targetItemId: 'parent',
            },
          ],
          activities: [
            {
              id: 'a-sub-1',
              kind: 'comment',
              authorKind: 'bot',
              authorBotId: 'bot-frontend',
              authorAvatar: 'preset:frontend',
              authorName: pick({ zh: '前端', en: 'Frontend' }),
              text: pick({
                zh: '正在补齐 9 组 Storybook 边界态演示与 720px 响应式校验。',
                en: 'Finishing 9 Storybook boundary stories and 720px stacked layout checks.',
              }),
              timestampLabel: '12:08',
            },
          ],
          sourceExcerpt: { state: 'no_session', messages: [] },
        },
        'dep-1': {
          id: 'dep-1',
          title: pick({
            zh: 'C1 任务原话锚点 source 契约迁移',
            en: 'C1 work-item source anchor contract migration',
          }),
          doneMeans: pick({
            zh: 'IDL、OpenAPI 与前端 schema.d.ts 零漂移对齐',
            en: 'Zero-drift alignment across IDL, OpenAPI, and frontend schema.d.ts',
          }),
          status: 'done',
          bot: {
            id: 'bot-backend',
            name: pick({ zh: '后端', en: 'Backend' }),
            avatar: 'preset:backend',
          },
          dependencies: [
            {
              id: 'dep-back-parent',
              title: pick({
                zh: '返回父任务：桌面改版全量验收与合入',
                en: 'Back to parent: Desktop redesign sign-off',
              }),
              status: 'needs_you',
              relation: 'blocks',
              targetItemId: 'parent',
            },
          ],
          activities: [
            {
              id: 'a-dep-1',
              kind: 'status',
              authorKind: 'bot',
              authorBotId: 'bot-backend',
              authorAvatar: 'preset:backend',
              authorName: pick({ zh: '后端', en: 'Backend' }),
              text: pick({
                zh: '已合入 dev，所有 `reachable` 分支可达性单测全绿。',
                en: 'Merged to dev with all `reachable` branch tests passing.',
              }),
              timestampLabel: '09:42',
            },
          ],
          sourceExcerpt: { state: 'no_session', messages: [] },
        },
      }),
      [pick],
    );

    return (
      <DeckDialog
        open
        presentation="contained"
        autoFocusOnOpen={false}
        item={catalog[activeId]}
        queueIndex={1}
        queueTotal={3}
        remainingNeedsYouCount={2}
        availableBots={teamBots}
        onSelectItem={(targetId) => {
          if (
            targetId === 'parent' ||
            targetId === 'sub-1' ||
            targetId === 'dep-1'
          ) {
            setActiveId(targetId);
          }
        }}
        onClose={fn()}
      />
    );
  },
};

/** 4. 原话窗口三种降级态切换：`unanchored`（无锚点停末尾）、`retracted`（已撤回）、`no_session`（无会话居中单栏）。 */
export const SourceDegradedStates: Story = {
  render: function RenderSourceDegradedStates() {
    const { pick } = useI18n();
    const teamBots = useMemo(() => getTeamBots(pick), [pick]);
    const [mode, setMode] =
      useState<Exclude<DeckSourceState, 'anchored'>>('unanchored');

    const tabs: {
      id: Exclude<DeckSourceState, 'anchored'>;
      label: string;
    }[] = [
      {
        id: 'unanchored',
        label: pick({ zh: '1. 找不到原话', en: '1. No source link' }),
      },
      {
        id: 'retracted',
        label: pick({
          zh: '2. 原话已撤回',
          en: '2. Segment rewound',
        }),
      },
      {
        id: 'no_session',
        label: pick({ zh: '3. 无关联会话', en: '3. No linked session' }),
      },
    ];

    const item: DeckItem = useMemo(() => {
      if (mode === 'no_session') {
        return {
          id: 'item-no-session',
          title: pick({
            zh: '独立巡检工单：清理过期临时工作树',
            en: 'Standalone maintenance: prune stale worktrees',
          }),
          doneMeans: pick({
            zh: '无绑定对话时隐藏右栏，并将决策卡片居中呈现',
            en: 'When no session is bound, hide the right pane and center the card cleanly',
          }),
          status: 'needs_you',
          waitLabel: pick({ zh: '12 分钟', en: '12m' }),
          bot: {
            id: 'bot-ops',
            name: pick({ zh: '运维', en: 'Ops' }),
            avatar: 'preset:ops',
          },
          activities: [
            {
              id: 'a-ns-1',
              kind: 'system',
              authorKind: 'system',
              authorName: 'System',
              text: pick({
                zh: '由定时健康巡检创建（无关联会话）',
                en: 'Created by scheduled hygiene patrol (no linked session)',
              }),
              timestampLabel: '08:00',
            },
          ],
          question: {
            askId: 'ask-no-session',
            prompt: pick({
              zh: '检测到 3 个已合入超过 7 天的孤立工作树，是否立即清理？',
              en: 'Found 3 merged worktrees older than 7 days. Prune now?',
            }),
            options: [
              {
                id: 'prune',
                label: pick({
                  zh: '仅清理无未提交改动的工作树',
                  en: 'Prune clean worktrees only',
                }),
                recommended: true,
              },
              {
                id: 'keep',
                label: pick({ zh: '暂不清理，本周保留', en: 'Keep for now' }),
              },
            ],
          },
          sourceExcerpt: { state: 'no_session', messages: [] },
        };
      }

      if (mode === 'retracted') {
        return {
          id: 'item-retracted',
          title: pick({
            zh: '回溯前提出的 API 命名方案',
            en: 'API naming proposal before rewind',
          }),
          doneMeans: pick({
            zh: '原对话已执行时光倒流，无法再定位当时的原话',
            en: 'The original conversation was rewound so that segment is no longer reachable',
          }),
          status: 'needs_you',
          waitLabel: pick({ zh: '31 分钟', en: '31m' }),
          bot: {
            id: 'bot-backend',
            name: pick({ zh: '后端', en: 'Backend' }),
            avatar: 'preset:backend',
          },
          sessionId: 'sess-rewound',
          sessionTitle: pick({ zh: 'IDL 契约评审', en: 'IDL contract review' }),
          activities: [
            {
              id: 'a-ret-1',
              kind: 'question',
              authorKind: 'bot',
              authorBotId: 'bot-backend',
              authorAvatar: 'preset:backend',
              authorName: pick({ zh: '后端', en: 'Backend' }),
              text: pick({
                zh: '原讨论已时光倒流撤回，请决定是否沿用旧提案。',
                en: 'Original branch was rewound; decide whether to keep the earlier proposal.',
              }),
              timestampLabel: '10:40',
              source: {
                sessionId: 'sess-rewound',
                nodeId: 'n-gone',
                seq: 52,
                reachable: false,
              },
            },
          ],
          question: {
            askId: 'ask-retracted',
            prompt: pick({
              zh: '该议题的原话已被撤回，如何处理此任务？',
              en: 'The source discussion was rewound. How should we proceed?',
            }),
            options: [
              {
                id: 're-ask',
                label: pick({
                  zh: '按当前新分支重新评估',
                  en: 'Re-evaluate on current branch',
                }),
                recommended: true,
              },
              {
                id: 'cancel',
                label: pick({
                  zh: '已过时，直接作废',
                  en: 'Obsolete, cancel task',
                }),
              },
            ],
          },
          sourceExcerpt: {
            sessionId: 'sess-rewound',
            sessionTitle: pick({
              zh: 'IDL 契约评审',
              en: 'IDL contract review',
            }),
            state: 'retracted',
            anchor: {
              sessionId: 'sess-rewound',
              nodeId: 'n-gone',
              seq: 52,
              reachable: false,
            },
            messages: [],
          },
        };
      }

      return {
        id: 'item-unanchored',
        title: pick({
          zh: '旧版迁移任务：验证 SQLite WAL 检查点',
          en: 'Legacy task: verify SQLite WAL checkpoint',
        }),
        doneMeans: pick({
          zh: '早期创建的任务未记录原话位置，右栏停在会话末尾',
          en: 'Earlier task has no recorded source link; right pane rests at the end of the session',
        }),
        status: 'needs_you',
        waitLabel: pick({ zh: '2 小时', en: '2h' }),
        bot: {
          id: 'bot-lead',
          name: pick({ zh: '主控', en: 'Lead' }),
          avatar: 'preset:lead',
        },
        sessionId: 'sess-legacy',
        sessionTitle: pick({
          zh: '存储引擎升级',
          en: 'Storage engine upgrade',
        }),
        activities: [
          {
            id: 'a-un-1',
            kind: 'comment',
            authorKind: 'bot',
            authorBotId: 'bot-lead',
            authorAvatar: 'preset:lead',
            authorName: pick({ zh: '主控', en: 'Lead' }),
            text: pick({
              zh: '历史记录未保存精确原话锚点。',
              en: 'Legacy entry was created before source anchor recording.',
            }),
            timestampLabel: '09:10',
          },
        ],
        question: {
          askId: 'ask-unanchored',
          prompt: pick({
            zh: '是否在启动时执行一次被动 WAL 检查点？',
            en: 'Run a passive WAL checkpoint on server startup?',
          }),
          options: [
            {
              id: 'wal-yes',
              label: pick({
                zh: '开启被动检查点',
                en: 'Enable passive checkpoint',
              }),
              recommended: true,
            },
            {
              id: 'wal-no',
              label: pick({
                zh: '保持 SQLite 默认策略',
                en: 'Keep SQLite default',
              }),
            },
          ],
        },
        sourceExcerpt: {
          sessionId: 'sess-legacy',
          sessionTitle: pick({
            zh: '存储引擎升级',
            en: 'Storage engine upgrade',
          }),
          state: 'unanchored',
          anchor: null,
          messages: [
            {
              id: 'mu-1',
              nodeId: 'nu-1',
              seq: 101,
              role: 'user',
              content: pick({
                zh: '升级后如果断电重启，WAL 日志会不会膨胀？',
                en: 'Will the WAL grow after an unexpected restart?',
              }),
              timestampLabel: '09:05',
            },
            {
              id: 'mu-2',
              nodeId: 'nu-2',
              seq: 102,
              role: 'assistant',
              content: pick({
                zh: '我们已在写连接池上配置了 busy_timeout 与 immediate 事务，启动时加一次 PASSIVE checkpoint 风险极低。',
                en: 'The writer pool already uses busy_timeout and immediate transactions; a PASSIVE checkpoint on boot is safe.',
              }),
            },
          ],
        },
      };
    }, [mode, pick]);

    return (
      <div className="flex flex-col gap-3">
        <div
          role="tablist"
          aria-label={pick({
            zh: '选择原话降级态',
            en: 'Select source degraded state',
          })}
          className="inline-flex w-fit flex-wrap items-center gap-1 rounded-[8px] border border-border bg-paper-inset p-1"
        >
          {tabs.map((tab) => (
            <button
              key={tab.id}
              type="button"
              role="tab"
              aria-selected={mode === tab.id}
              onClick={() => {
                setMode(tab.id);
              }}
              className={cn(
                'h-7 cursor-pointer rounded-[6px] px-2.5 text-[12px] font-medium transition-colors',
                mode === tab.id
                  ? 'bg-paper text-foreground shadow-sm'
                  : 'text-muted-foreground hover:text-foreground',
              )}
            >
              {tab.label}
            </button>
          ))}
        </div>

        <DeckDialog
          open
          presentation="contained"
          autoFocusOnOpen={false}
          item={item}
          remainingNeedsYouCount={0}
          availableBots={teamBots}
          onJumpToSource={fn()}
          onClose={fn()}
        />
      </div>
    );
  },
};

/** 5. HTTP 409 他端已答无缝收敛 + 断网失败保留草稿可重试。 */
export const Conflict409AndNetworkRetry: Story = {
  render: function RenderConflict409AndNetworkRetry() {
    const { pick } = useI18n();
    const [scenario, setScenario] = useState<'error' | 'conflict'>('error');
    const [phase, setPhase] = useState<'error' | 'idle' | 'conflict'>('error');
    const [answered, setAnswered] = useState(false);
    const [draft, setDraft] = useState<DeckDraftRecord>({
      mode: 'decide',
      text: pick({
        zh: '先合入 dev，灰度 24 小时后再发正式版',
        en: 'Merge to dev first and soak 24h before tagging release',
      }),
      selectedOptionIds: ['opt-dev'],
      attachments: [
        {
          id: 'err-att',
          name: 'rollout-plan.md',
          kind: 'file',
          removable: true,
        },
      ],
      followUpText: '',
      followUpAttachments: [],
    });

    const switchScenario = (next: 'error' | 'conflict') => {
      setScenario(next);
      setAnswered(false);
      setPhase(next);
    };

    const item: DeckItem = useMemo(
      () => ({
        id: `item-${scenario}`,
        title: pick({
          zh: '灰度发布窗口确认',
          en: 'Canary rollout window confirmation',
        }),
        status: answered ? 'in_progress' : 'needs_you',
        waitLabel: pick({ zh: '19 分钟', en: '19m' }),
        bot: {
          id: 'bot-lead',
          name: pick({ zh: '主控', en: 'Lead' }),
          avatar: 'preset:lead',
        },
        sessionId: 'sess-rollout',
        sessionTitle: pick({ zh: '发布节奏', en: 'Release cadence' }),
        activities: [
          {
            id: 'a-c1',
            kind: 'question',
            authorKind: 'bot',
            authorBotId: 'bot-lead',
            authorAvatar: 'preset:lead',
            authorName: pick({ zh: '主控', en: 'Lead' }),
            text: pick({
              zh: '等待确认灰度窗口（支持他端已答同步与失败保留草稿重试）。',
              en: 'Awaiting rollout window (supports remote answer sync & retry with preserved draft).',
            }),
            timestampLabel: '14:05',
            source: {
              sessionId: 'sess-rollout',
              nodeId: 'nc-1',
              seq: 30,
              runId: 'run-c1',
              reachable: true,
            },
          },
        ],
        question: {
          askId: 'ask-rollout',
          prompt: pick({
            zh: '本次热更新走灰度窗口还是直接推全量？',
            en: 'Roll out this hotfix via canary window or directly to all users?',
          }),
          submitPhase: phase,
          errorMessage:
            phase === 'error'
              ? pick({
                  zh: '暂时无法连接服务，草稿与附件已保留，请重试',
                  en: 'Connection temporarily unavailable. Draft & attachments preserved.',
                })
              : null,
          conflictResolution:
            phase === 'conflict'
              ? {
                  answer: pick({
                    zh: '挪到 1 月，先发连接器拆分',
                    en: 'Move to Jan, ship connector split first',
                  }),
                  decidedBy: pick({ zh: '飞书', en: 'Feishu' }),
                  decidedAtLabel: '14:09',
                }
              : null,
          resolvedAnswer: answered
            ? pick({
                zh: '先合入 dev，灰度 24 小时后再发正式版',
                en: 'Merge to dev first and soak 24h before tagging release',
              })
            : null,
          options: [
            {
              id: 'opt-dev',
              label: pick({
                zh: '先发 24 小时灰度',
                en: '24h canary rollout first',
              }),
              recommended: true,
            },
            {
              id: 'opt-ga',
              label: pick({
                zh: '直接推全量正式版',
                en: 'Push directly to GA',
              }),
            },
          ],
        },
        sourceExcerpt: {
          sessionId: 'sess-rollout',
          sessionTitle: pick({ zh: '发布节奏', en: 'Release cadence' }),
          state: 'anchored',
          anchor: {
            sessionId: 'sess-rollout',
            nodeId: 'nc-1',
            seq: 30,
            runId: 'run-c1',
            reachable: true,
          },
          messages: [
            {
              id: 'mc-1',
              nodeId: 'nc-1',
              seq: 30,
              runId: 'run-c1',
              role: 'assistant',
              content: pick({
                zh: '回归套件已全绿，等你确认是先进 24 小时灰度还是直接发全量。',
                en: 'Regression suite is green. Confirm whether to soak 24h in canary or ship straight to GA.',
              }),
            },
          ],
        },
      }),
      [answered, phase, pick, scenario],
    );

    return (
      <div className="flex flex-col gap-3">
        <div
          role="tablist"
          aria-label={pick({
            zh: '切换异常场景',
            en: 'Select failure/conflict scenario',
          })}
          className="inline-flex w-fit items-center gap-1 rounded-[8px] border border-border bg-paper-inset p-1"
        >
          <button
            type="button"
            role="tab"
            aria-selected={scenario === 'error'}
            onClick={() => {
              switchScenario('error');
            }}
            className={cn(
              'h-7 cursor-pointer rounded-[6px] px-2.5 text-[12px] font-medium transition-colors',
              scenario === 'error'
                ? 'bg-paper text-foreground shadow-sm'
                : 'text-muted-foreground hover:text-foreground',
            )}
          >
            {pick({ zh: '断网失败保留草稿重试', en: 'Network error + Retry' })}
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={scenario === 'conflict'}
            onClick={() => {
              switchScenario('conflict');
            }}
            className={cn(
              'h-7 cursor-pointer rounded-[6px] px-2.5 text-[12px] font-medium transition-colors',
              scenario === 'conflict'
                ? 'bg-paper text-foreground shadow-sm'
                : 'text-muted-foreground hover:text-foreground',
            )}
          >
            {pick({
              zh: '已在别处答复',
              en: 'Answered elsewhere',
            })}
          </button>
        </div>

        <DeckDialog
          open
          presentation="contained"
          autoFocusOnOpen={false}
          item={item}
          answered={answered}
          remainingNeedsYouCount={1}
          nextItemPreview={{
            id: 'next-after-conflict',
            title: pick({
              zh: '桌面打包目标平台',
              en: 'Desktop build targets',
            }),
          }}
          draft={draft}
          onDraftChange={(_id, next) => {
            setDraft(next);
          }}
          onDecisionRetry={() => {
            setPhase('idle');
            setAnswered(true);
          }}
          onDecisionSubmit={() => {
            setPhase('idle');
            setAnswered(true);
          }}
          onClose={fn()}
        />
      </div>
    );
  },
};

/** 6. 非 `needs_you`（`in_progress` / `waiting`）审阅 + 「接着说」+ 右上角 `⋯` 菜单全套运维动作。 */
export const FollowUpNonNeedsYou: Story = {
  render: function RenderFollowUpNonNeedsYou() {
    const { pick } = useI18n();
    const teamBots = useMemo(() => getTeamBots(pick), [pick]);
    const [status, setStatus] = useState<DeckItem['status']>('in_progress');
    const [ownerId, setOwnerId] = useState<string>('bot-backend');
    const owner = useMemo(
      () =>
        teamBots.find((b) => b.id === ownerId) ??
        teamBots[1] ?? {
          id: 'bot-backend',
          name: pick({ zh: '后端', en: 'Backend' }),
          avatar: 'preset:backend',
        },
      [ownerId, pick, teamBots],
    );
    const [draft, setDraft] = useState<DeckDraftRecord>({
      mode: 'decide',
      text: '',
      selectedOptionIds: [],
      attachments: [],
      followUpText: '',
      followUpAttachments: [],
    });
    const [activities, setActivities] = useState<DeckItem['activities']>(() => [
      {
        id: 'af-1',
        kind: 'comment',
        authorKind: 'bot',
        authorBotId: 'bot-backend',
        authorAvatar: 'preset:backend',
        authorName: pick({ zh: '后端', en: 'Backend' }),
        text: pick({
          zh: '已完成连接池拆分与并发竞态测试，等待远端 Windows CI 完成。',
          en: 'Split writer/reader pools and passed race tests; waiting on Windows CI.',
        }),
        timestampLabel: '13:18',
        source: {
          sessionId: 'sess-db-pool',
          nodeId: 'ndb-1',
          seq: 18,
          runId: 'run-db-1',
          reachable: true,
        },
      },
    ]);
    const [lastOverflowLog, setLastOverflowLog] = useState('');

    const item: DeckItem = useMemo(
      () => ({
        id: 'item-in-progress',
        title: pick({
          zh: 'SQLite 读写连接池隔离与回归',
          en: 'SQLite writer/reader pool isolation',
        }),
        doneMeans: pick({
          zh: '双平台 `go test -race ./...` 全绿，且真实二进制 L1 回归通过',
          en: 'Cross-platform `go test -race ./...` and real-binary L1 regression green',
        }),
        status,
        waitLabel:
          status === 'waiting'
            ? pick({ zh: '等待 CI', en: 'Awaiting CI' })
            : pick({ zh: '运行中 8m', en: 'Running 8m' }),
        bot: owner,
        sessionId: 'sess-db-pool',
        sessionTitle: pick({ zh: '存储层重构', en: 'Storage refactor' }),
        activities,
        sourceExcerpt: {
          sessionId: 'sess-db-pool',
          sessionTitle: pick({ zh: '存储层重构', en: 'Storage refactor' }),
          state: 'anchored',
          anchor: {
            sessionId: 'sess-db-pool',
            nodeId: 'ndb-1',
            seq: 18,
            runId: 'run-db-1',
            reachable: true,
          },
          isBotTyping: status === 'in_progress',
          messages: [
            {
              id: 'mdb-1',
              nodeId: 'ndb-1',
              seq: 18,
              runId: 'run-db-1',
              role: 'assistant',
              content: pick({
                zh: '读写双池已上线，正在等待 GitHub Actions Windows runner 回传测试结果。随时可以在左侧「接着说」补充指令或通过右上角 ⋯ 调整状态/转交。',
                en: 'Writer/reader pools are wired and waiting on the Windows runner. Send a follow-up on the left or use the top-right ⋯ menu to change status or transfer.',
              }),
            },
          ],
        },
      }),
      [activities, owner, pick, status],
    );

    const handleOverflowAction = (action: DeckOverflowAction) => {
      switch (action.type) {
        case 'set_status':
          setStatus(action.status);
          setLastOverflowLog(
            pick({
              zh: `状态已改为 ${action.status}`,
              en: `Status changed to ${action.status}`,
            }),
          );
          break;
        case 'force_complete':
          setStatus('done');
          setLastOverflowLog(
            pick({
              zh: `已强制完成：${action.reason}`,
              en: `Force completed: ${action.reason}`,
            }),
          );
          break;
        case 'force_cancel':
          setStatus('cancelled');
          setLastOverflowLog(
            pick({
              zh: `已强制取消：${action.reason}`,
              en: `Force cancelled: ${action.reason}`,
            }),
          );
          break;
        case 'transfer_owner': {
          const nextBot = teamBots.find((b) => b.id === action.targetBotId);
          if (nextBot) {
            setOwnerId(nextBot.id);
            setLastOverflowLog(
              pick({
                zh: `已转交给 ${nextBot.name}`,
                en: `Transferred to ${nextBot.name}`,
              }),
            );
          }
          break;
        }
        case 'delete':
          setLastOverflowLog(
            pick({
              zh: '已触发删除确认回调',
              en: 'Delete confirmed callback fired',
            }),
          );
          break;
      }
    };

    return (
      <div className="flex flex-col gap-2.5">
        {lastOverflowLog && (
          <div className="text-[12px] text-muted-foreground">
            {lastOverflowLog}
          </div>
        )}
        <DeckDialog
          open
          presentation="contained"
          autoFocusOnOpen={false}
          item={item}
          availableBots={teamBots}
          draft={draft}
          onDraftChange={(_id, next) => {
            setDraft(next);
          }}
          onOverflowAction={handleOverflowAction}
          onFollowUpSubmit={(_id, payload) => {
            setActivities((prev) => [
              ...prev,
              {
                id: `fu-${Date.now()}`,
                kind: 'comment',
                authorKind: 'user',
                authorName: pick({ zh: '我', en: 'You' }),
                text: `${payload.text}${payload.wakeBot ? '' : pick({ zh: '（静默）', en: ' (quiet)' })}`,
                timestampLabel: pick({ zh: '刚刚', en: 'now' }),
                source: null,
              },
            ]);
            setDraft((prev) => ({
              ...prev,
              followUpText: '',
              followUpAttachments: [],
            }));
          }}
          onAddFollowUpAttachment={() => {
            const idx = draft.followUpAttachments.length + 1;
            setDraft((prev) => ({
              ...prev,
              followUpAttachments: [
                ...prev.followUpAttachments,
                {
                  id: `fu-att-${idx}`,
                  name: `windows-ci-log-${idx}.txt`,
                  kind: 'file',
                  removable: true,
                },
              ],
            }));
          }}
          onClose={fn()}
        />
      </div>
    );
  },
};

/** 7. 带草稿分级 `Esc` 失焦保草稿 + 跨题 `item:<id>` 草稿隔离 + `Tab` 焦点陷阱演示。 */
export const DraftPreservingEscAndFocusTrap: Story = {
  render: function RenderDraftPreservingEscAndFocusTrap() {
    const { pick } = useI18n();
    const teamBots = useMemo(() => getTeamBots(pick), [pick]);
    const pair = useMemo(
      () => createCrossBotSampleItems(pick).slice(0, 2),
      [pick],
    );
    const [activeIdx, setActiveIdx] = useState(0);
    const [open, setOpen] = useState(true);
    const [drafts, setDrafts] = useState<Record<string, DeckDraftRecord>>(() =>
      writeDeckDraft({}, pair[0]?.id ?? 'item-release-scope', {
        text: pick({
          zh: '未提交草稿：首次按 Esc 只失焦不丢字，再按 Esc 才关闭',
          en: 'Unsaved draft: 1st Esc blurs keeping text; 2nd Esc closes Deck',
        }),
      }),
    );

    const activeItem = pair[activeIdx] ?? pair[0] ?? null;
    const nextIdx = (activeIdx + 1) % pair.length;
    const nextItem = pair[nextIdx] ?? null;

    return (
      <div className="flex flex-col gap-3">
        <div className="flex flex-wrap items-center gap-2 text-[12px] text-muted-foreground">
          {!open && (
            <button
              type="button"
              onClick={() => {
                setOpen(true);
              }}
              className="ello-press inline-flex h-7 cursor-pointer items-center rounded-[7px] bg-primary px-2.5 text-[12px] font-medium text-primary-foreground"
            >
              {pick({
                zh: '重新打开一叠（草稿仍在）',
                en: 'Reopen Deck (draft preserved)',
              })}
            </button>
          )}
          <span>
            {pick({
              zh: '草稿按任务独立保存，切题不串稿',
              en: 'Drafts are isolated per task across switches',
            })}
          </span>
        </div>

        <DeckDialog
          open={open}
          presentation="contained"
          autoFocusOnOpen={false}
          item={activeItem}
          queueIndex={activeIdx + 1}
          queueTotal={pair.length}
          remainingNeedsYouCount={pair.length - 1}
          nextItemPreview={
            nextItem ? { id: nextItem.id, title: nextItem.title } : null
          }
          availableBots={teamBots}
          draft={activeItem ? readDeckDraft(drafts, activeItem.id) : undefined}
          onDraftChange={(id, next) => {
            setDrafts((prev) => writeDeckDraft(prev, id, next));
          }}
          onNextItem={() => {
            setActiveIdx(nextIdx);
          }}
          onClose={() => {
            setOpen(false);
          }}
        />
      </div>
    );
  },
};

/** 8. `720px` 窄屏上下排布 + 英文超长不可断串防横向溢出与零裁切验证。 */
export const Narrow720pxStackedLayout: Story = {
  render: function RenderNarrow720pxStackedLayout() {
    const { pick } = useI18n();
    const teamBots = useMemo(() => getTeamBots(pick), [pick]);
    const item: DeckItem = useMemo(
      () => ({
        id: 'item-narrow-overflow',
        title:
          'Verify_Electron40_Desktop_NarrowViewport_NoHorizontalOverflow_https://github.com/LunaY77/ello/pull/401/files#diff-0123456789abcdef0123456789abcdef',
        doneMeans:
          'Confirm_zero_overflow_across_720px_container_with_unbreakable_tokens_and_long_option_labels',
        status: 'needs_you',
        waitLabel: '47m',
        bot: {
          id: 'bot-frontend',
          name: 'FrontendEngineeringLead',
          avatar: 'preset:frontend',
        },
        sessionId: 'sess-narrow',
        sessionTitle:
          'NarrowViewportResponsiveAuditSessionWithExtremelyLongContinuousTitle',
        attachments: [
          {
            id: 'att-long',
            name: 'client/packages/app/src/features/approvals/components/deck/DeckDialog.tsx',
            kind: 'file',
            meta: '720px',
          },
        ],
        activities: [
          {
            id: 'act-narrow-1',
            kind: 'question',
            authorKind: 'bot',
            authorBotId: 'bot-frontend',
            authorAvatar: 'preset:frontend',
            authorName: 'Frontend',
            text: 'Checked responsive container query breakpoint at 720px; stacked transcript pane folds cleanly below the decision card.',
            timestampLabel: '15:10',
            source: {
              sessionId: 'sess-narrow',
              nodeId: 'nn-1',
              seq: 7,
              runId: 'run-narrow',
              reachable: true,
            },
          },
        ],
        question: {
          askId: 'ask-narrow',
          prompt:
            'Keep_stacked_transcript_expanded_by_default_at_720px_or_collapse_until_toggled?',
          options: [
            {
              id: 'opt-expanded',
              label:
                'Expanded_below_decision_pane_with_collapsible_toggle_header_at_720px',
              recommended: true,
            },
            {
              id: 'opt-collapsed',
              label: 'Collapsed_by_default_inside_narrow_720px_window',
            },
          ],
        },
        sourceExcerpt: {
          sessionId: 'sess-narrow',
          sessionTitle:
            'NarrowViewportResponsiveAuditSessionWithExtremelyLongContinuousTitle',
          state: 'anchored',
          anchor: {
            sessionId: 'sess-narrow',
            nodeId: 'nn-1',
            seq: 7,
            runId: 'run-narrow',
            reachable: true,
          },
          messages: [
            {
              id: 'mn-1',
              nodeId: 'nn-1',
              seq: 7,
              runId: 'run-narrow',
              role: 'assistant',
              content:
                'Verified https://github.com/LunaY77/ello/actions/runs/98765432109876543210/job/12345678901234567890 wraps cleanly without clipping buttons at 720px width.',
            },
          ],
        },
      }),
      [],
    );

    return (
      <div className="mx-auto w-[720px] max-w-full overflow-hidden rounded-[16px] border border-border">
        <DeckDialog
          open
          presentation="contained"
          autoFocusOnOpen={false}
          item={item}
          queueIndex={1}
          queueTotal={2}
          remainingNeedsYouCount={1}
          availableBots={teamBots}
          onJumpToSource={fn()}
          onClose={fn()}
        />
      </div>
    );
  },
};

/** 9. 队列清空完成态（「都处理完了 / All caught up」）。 */
export const EmptyAllCaughtUp: Story = {
  args: {
    open: true,
    item: null,
    presentation: 'contained',
    autoFocusOnOpen: false,
  },
};

function createLongActivityStressEntries(
  pick: (v: { zh: string; en: string }) => string,
): DeckItem['activities'] {
  const sessionId = 'sess-deck-stress';
  const entries: DeckItem['activities'][number][] = [];

  for (let idx = 1; idx <= 50; idx += 1) {
    const totalMinutes = 9 * 60 + (idx - 1) * 8;
    const hh = String(Math.floor(totalMinutes / 60)).padStart(2, '0');
    const mm = String(totalMinutes % 60).padStart(2, '0');
    const timestampLabel = `${hh}:${mm}`;

    if (idx === 3) {
      entries.push({
        id: 'act-long-3',
        kind: 'comment',
        authorKind: 'bot',
        authorBotId: 'bot-backend',
        authorAvatar: 'preset:backend',
        authorName: pick({ zh: '后端', en: 'Backend' }),
        text: pick({
          zh: '已完成连接池读写隔离基线排查，详见 Go 事务锁与路径沙盒代码片段。',
          en: 'Completed baseline audit for writer/reader pool isolation; see Go snippet in transcript.',
        }),
        timestampLabel,
        metaBadge: 'Go',
        source: {
          sessionId,
          nodeId: 'n-md-baseline',
          seq: 12,
          runId: 'run-md-1',
          reachable: true,
        },
      });
      continue;
    }

    if (idx === 18) {
      entries.push({
        id: 'act-long-18',
        kind: 'comment',
        authorKind: 'bot',
        authorBotId: 'bot-frontend',
        authorAvatar: 'preset:frontend',
        authorName: pick({ zh: '前端', en: 'Frontend' }),
        text: pick({
          zh: '已对比两种流式重连与表格渲染方案，并补充 TypeScript AST 解析基准。',
          en: 'Compared streaming reconnect and table rendering strategies with TypeScript AST notes.',
        }),
        timestampLabel,
        metaBadge: 'Spec',
        source: {
          sessionId,
          nodeId: 'n-md-compare',
          seq: 28,
          runId: 'run-md-2',
          reachable: true,
        },
      });
      continue;
    }

    if (idx === 48) {
      entries.push({
        id: 'act-long-48',
        kind: 'watch_pr',
        authorKind: 'system',
        authorName: 'CI',
        text: pick({
          zh: '双平台构建与 Race 单测全部通过（macOS arm64 + Windows x64）。',
          en: 'Cross-platform builds and race tests passed (macOS arm64 + Windows x64).',
        }),
        timestampLabel,
        metaBadge: 'CI',
        source: null,
      });
      continue;
    }

    if (idx === 49) {
      entries.push({
        id: 'act-long-49',
        kind: 'comment',
        authorKind: 'user',
        authorName: pick({ zh: '我', en: 'You' }),
        text: pick({
          zh: '把最终发布风险和灰度策略总结出来，确认后我直接拍板。',
          en: 'Summarize the final rollout risks and canary options so I can sign off.',
        }),
        timestampLabel,
        source: {
          sessionId,
          nodeId: 'n-md-user-final',
          seq: 49,
          reachable: true,
        },
      });
      continue;
    }

    if (idx === 50) {
      entries.push({
        id: 'act-long-50',
        kind: 'question',
        authorKind: 'bot',
        authorBotId: 'bot-lead',
        authorAvatar: 'preset:lead',
        authorName: pick({ zh: '主控', en: 'Lead' }),
        text: pick({
          zh: '最终方案汇总已整理完毕，请拍板今晚灰度切流比例与回滚阈值。',
          en: 'Final decision brief is ready — please confirm canary split and rollback threshold.',
        }),
        timestampLabel,
        source: {
          sessionId,
          nodeId: 'n-md-final',
          seq: 50,
          runId: 'run-md-3',
          reachable: true,
        },
      });
      continue;
    }

    const mod = idx % 5;
    if (mod === 0) {
      entries.push({
        id: `act-long-${idx}`,
        kind: 'watch_pr',
        authorKind: 'system',
        authorName: 'CI',
        text: pick({
          zh: `PR #418 第 ${idx} 轮自动巡检通过：OpenAPI 与前端契约零漂移。`,
          en: `PR #418 check round ${idx} green: zero OpenAPI and frontend contract drift.`,
        }),
        timestampLabel,
        metaBadge: 'watch-pr',
        source: null,
      });
    } else if (mod === 1) {
      entries.push({
        id: `act-long-${idx}`,
        kind: 'swarm',
        authorKind: 'bot',
        authorBotId: 'bot-backend',
        authorAvatar: 'preset:backend',
        authorName: pick({ zh: '后端', en: 'Backend' }),
        text: pick({
          zh: `完成子阶段 #${idx}：补齐 SSE 心跳保活与 WriterDB 事务边界单测。`,
          en: `Finished substep #${idx}: added SSE keepalive and WriterDB transaction tests.`,
        }),
        timestampLabel,
        metaBadge: 'Swarm',
        source: null,
      });
    } else if (mod === 2) {
      entries.push({
        id: `act-long-${idx}`,
        kind: 'status',
        authorKind: 'system',
        authorName: 'System',
        text: pick({
          zh: `工作流自动推进至校验节点 #${idx}（进行中）。`,
          en: `Workflow advanced to verification checkpoint #${idx} (In progress).`,
        }),
        timestampLabel,
        source: null,
      });
    } else if (mod === 3) {
      entries.push({
        id: `act-long-${idx}`,
        kind: 'comment',
        authorKind: 'user',
        authorName: pick({ zh: '我', en: 'You' }),
        text: pick({
          zh: `追问 #${idx}：确认 Windows 路径沙盒与窄屏 720px 零横向溢出。`,
          en: `Follow-up #${idx}: verify Windows path sandbox and 0px overflow at 720px.`,
        }),
        timestampLabel,
        source: null,
      });
    } else {
      entries.push({
        id: `act-long-${idx}`,
        kind: 'comment',
        authorKind: 'bot',
        authorBotId: 'bot-frontend',
        authorAvatar: 'preset:frontend',
        authorName: pick({ zh: '前端', en: 'Frontend' }),
        text: pick({
          zh: `阶段汇报 #${idx}：Storybook 亮暗双主题 axe-core 巡检零违规。`,
          en: `Progress #${idx}: Storybook light & dark axe-core sweep passed with 0 violations.`,
        }),
        timestampLabel,
        source: null,
      });
    }
  }

  return entries;
}

/**
 * 10. 压力验证：50 条长动态默认折起近 4 条 + 底部决策区固定贴底 + 右栏安全 Markdown 富排版与早期锚点联动。
 */
export const LongActivityAndMarkdownTranscript: Story = {
  render: function RenderLongActivityAndMarkdownTranscript() {
    const { locale, pick } = useI18n();
    const teamBots = useMemo(() => getTeamBots(pick), [pick]);
    const [answered, setAnswered] = useState(false);
    const [resolvedAnswer, setResolvedAnswer] = useState<string | null>(null);

    const item: DeckItem = useMemo(() => {
      const sessionId = 'sess-deck-stress';
      const activities = createLongActivityStressEntries(pick);
      return {
        id: 'item-long-activity-markdown',
        title: pick({
          zh: '0.9.3 灰度切流与一叠长动态升级拍板',
          en: '0.9.3 canary cutover & Deck long-activity sign-off',
        }),
        doneMeans: pick({
          zh: '锁定灰度切流比例与自动回滚阈值，并保持长动态下决策区贴底',
          en: 'Lock canary split & rollback threshold with pinned decision zone',
        }),
        status: answered ? 'in_progress' : 'needs_you',
        waitStartedAt: 1_700_000_000_000,
        waitLabel: pick({ zh: '52 分钟', en: '52m' }),
        bot: {
          id: 'bot-lead',
          name: pick({ zh: '主控', en: 'Lead' }),
          avatar: 'preset:lead',
        },
        sessionId,
        sessionTitle: pick({
          zh: '0.9.3 发布与架构评审',
          en: '0.9.3 release & architecture review',
        }),
        subtasks: [
          {
            id: 'sub-pool',
            title: pick({
              zh: 'SQLite WriterDB 写锁隔离与 L1 真机回归',
              en: 'SQLite WriterDB isolation & L1 binary regression',
            }),
            status: 'done',
            ownerBotName: pick({ zh: '后端', en: 'Backend' }),
          },
          {
            id: 'sub-deck-ui',
            title: pick({
              zh: 'Deck 左栏贴底决策区 + 右栏安全 Markdown',
              en: 'Deck pinned decision zone + safe Markdown transcript',
            }),
            status: 'in_progress',
            ownerBotName: pick({ zh: '前端', en: 'Frontend' }),
          },
        ],
        attachments: [
          {
            id: 'att-pr-418',
            name: 'PR #418',
            kind: 'pr',
            statusLabel: pick({ zh: 'CI 全绿', en: 'CI green' }),
          },
          {
            id: 'att-canary-plan',
            name: 'rollout-0.9.3.md',
            kind: 'file',
            meta: '6.8 KB',
          },
          {
            id: 'att-deck-md',
            name: 'DeckMarkdown.tsx',
            kind: 'file',
          },
        ],
        activities,
        question: {
          askId: 'ask-canary-cutover',
          prompt: pick({
            zh: '今晚 0.9.3 灰度切流采用哪一档放量与自动回滚策略？',
            en: 'Which canary rollout ramp and rollback policy should 0.9.3 use tonight?',
          }),
          resolvedAnswer,
          options: [
            {
              id: 'opt-canary-20',
              label: pick({
                zh: '先切 20% 灰度 12 小时，错误率 > 0.5% 自动回滚',
                en: 'Start at 20% canary for 12h, auto-rollback above 0.5% error rate',
              }),
              recommended: true,
            },
            {
              id: 'opt-canary-50',
              label: pick({
                zh: '直接切 50% 灰度，6 小时后全量',
                en: 'Jump to 50% canary, promote to GA after 6h',
              }),
            },
            {
              id: 'opt-hold-dev',
              label: pick({
                zh: '暂留 dev 观察一晚，明早再开灰度',
                en: 'Hold on dev overnight and start canary tomorrow morning',
              }),
            },
          ],
          shortcutsEnabled: true,
        },
        sourceExcerpt: {
          sessionId,
          sessionTitle: pick({
            zh: '0.9.3 发布与架构评审',
            en: '0.9.3 release & architecture review',
          }),
          state: 'anchored',
          anchor: {
            sessionId,
            nodeId: 'n-md-final',
            seq: 50,
            runId: 'run-md-3',
            reachable: true,
          },
          hasEarlier: true,
          hasLater: false,
          messages: [
            {
              id: 'msg-md-user-1',
              nodeId: 'n-md-user-1',
              seq: 10,
              role: 'user',
              content: pick({
                zh: '把 Go 存储层写锁基线和一叠 Markdown 渲染方案贴出来对照看。',
                en: 'Share the Go writer-pool baseline and Deck Markdown rendering comparison side by side.',
              }),
              timestampLabel: '09:10',
            },
            {
              id: 'msg-md-baseline',
              nodeId: 'n-md-baseline',
              seq: 12,
              runId: 'run-md-1',
              role: 'assistant',
              content: pick({
                zh: [
                  '# 一、基线排障结论',
                  '已完成 `WriterDB` 与 `ReaderDB` 并发隔离验证，标签 #release-0.9 已同步至巡检流水线。',
                  '',
                  '## 核心守卫不变量',
                  '- **单写多读隔离**：`WriterDB` 强制单连接并开启 `_txlock=immediate`，避免并发写锁竞争。',
                  '- **路径沙盒校验**：全部工作区访问经 Go 1.25 `os.Root` 拦截越界路径与 NTFS Junction。',
                  '- 诊断命令示例 `go test -race ./... | grep -E "FAIL|DATA RACE"` 输出 0 告警。',
                  '',
                  '```go',
                  'func OpenWriterPool(dsn string) (*gorm.DB, error) {',
                  '    db, err := gorm.Open(gormlite.Open(dsn+"?_txlock=immediate&_busy_timeout=5000"), &gorm.Config{})',
                  '    if err != nil {',
                  '        return nil, errno.Wrap(errno.ErrStorageInit, err)',
                  '    }',
                  '    return db, nil',
                  '}',
                  '```',
                ].join('\n'),
                en: [
                  '# 1. Baseline Audit Findings',
                  'Completed `WriterDB` and `ReaderDB` concurrency isolation under #release-0.9 verification.',
                  '',
                  '## Core Safety Invariants',
                  '- **Single-writer isolation**: `WriterDB` pins 1 connection with `_txlock=immediate` to prevent lock contention.',
                  '- **Path sandbox**: workspace I/O runs through Go 1.25 `os.Root` to block traversal and NTFS Junction escapes.',
                  '- Diagnostic pipeline `go test -race ./... | grep -E "FAIL|DATA RACE"` reported 0 issues.',
                  '',
                  '```go',
                  'func OpenWriterPool(dsn string) (*gorm.DB, error) {',
                  '    db, err := gorm.Open(gormlite.Open(dsn+"?_txlock=immediate&_busy_timeout=5000"), &gorm.Config{})',
                  '    if err != nil {',
                  '        return nil, errno.Wrap(errno.ErrStorageInit, err)',
                  '    }',
                  '    return db, nil',
                  '}',
                  '```',
                ].join('\n'),
              }),
              attachments: [
                {
                  id: 'tr-go-pool',
                  name: 'server/biz/dal/sqlite/pool.go',
                  kind: 'file',
                  meta: 'Go',
                },
              ],
            },
            {
              id: 'msg-md-compare',
              nodeId: 'n-md-compare',
              seq: 28,
              runId: 'run-md-2',
              role: 'assistant',
              content: pick({
                zh: [
                  '### 二、右栏 Markdown 渲染方案对比',
                  '',
                  '| 维度 | 纯 React AST（采用） | `dangerouslySetInnerHTML` |',
                  '| :--- | :---: | ---: |',
                  '| **XSS 安全边界** | 100% 文本转义 | 需额外清洗 |',
                  '| **窄屏 720px 溢出** | `0px` 独立横滚 | 易撑爆表格 |',
                  '| **打包增量体积** | `< 2 KB` | 偏重 |',
                  '',
                  '1. 仅在合法 `^#{1,6}` 标题与合法 `|---|` 分隔行处切块，普通 `|` 文本绝不丢失。',
                  '2. 围栏代码块使用语义 `bg-paper` 与 `--deck-inset-border`，亮暗双主题零融边。',
                  '',
                  '```ts',
                  'export const DEFAULT_VISIBLE_ACTIVITY_COUNT = 4;',
                  'const slice = sliceDeckActivities(item.activities, expanded, DEFAULT_VISIBLE_ACTIVITY_COUNT);',
                  '```',
                ].join('\n'),
                en: [
                  '### 2. Right-Pane Markdown Strategy Comparison',
                  '',
                  '| Dimension | Pure React AST (Chosen) | `dangerouslySetInnerHTML` |',
                  '| :--- | :---: | ---: |',
                  '| **XSS boundary** | 100% React-escaped | Needs sanitizer |',
                  '| **720px overflow** | `0px` isolated scroll | Table blowout risk |',
                  '| **Bundle footprint** | `< 2 KB` | Heavy |',
                  '',
                  '1. Break blocks only on valid ATX headings and `|---|` separators so plain `|` text is never dropped.',
                  '2. Fenced code uses semantic `bg-paper` + `--deck-inset-border` for crisp Light/Dark separation.',
                  '',
                  '```ts',
                  'export const DEFAULT_VISIBLE_ACTIVITY_COUNT = 4;',
                  'const slice = sliceDeckActivities(item.activities, expanded, DEFAULT_VISIBLE_ACTIVITY_COUNT);',
                  '```',
                ].join('\n'),
              }),
              attachments: [
                {
                  id: 'tr-deck-md-file',
                  name: 'DeckMarkdown.tsx',
                  kind: 'file',
                  meta: 'PR #418',
                },
              ],
            },
            {
              id: 'msg-md-user-final',
              nodeId: 'n-md-user-final',
              seq: 49,
              role: 'user',
              content: pick({
                zh: '把最终发布风险和灰度策略总结出来，确认后我直接拍板。',
                en: 'Summarize the final rollout risks and canary options so I can sign off.',
              }),
              timestampLabel: '15:24',
            },
            {
              id: 'msg-md-final',
              nodeId: 'n-md-final',
              seq: 50,
              runId: 'run-md-3',
              role: 'assistant',
              content: pick({
                zh: [
                  '#### 最终拍板摘要',
                  '> 推荐采用 **20% 灰度 12 小时 + 0.5% 自动回滚阈值**，兼顾验证充分度与零人工盯盘成本。',
                  '',
                  '- 全部 50 条任务经过已归档，默认折叠前 46 条以保持左栏决策区 **100% 固定贴底**。',
                  '- 展开后点击任意早期带锚点经过（如 `09:16` 基线排查或 `11:16` 方案对比），右栏均会精准滚至对应 Markdown 片段并触发 `1.6s` 高亮。',
                ].join('\n'),
                en: [
                  '#### Final Decision Summary',
                  '> Recommend **20% canary for 12h with automatic rollback above 0.5% error rate** for safe unattended verification.',
                  '',
                  '- All 50 task updates are preserved with the earliest 46 collapsed by default so the decision zone stays **100% pinned at the bottom**.',
                  '- Expanding lets you click any earlier anchored update (`09:16` baseline or `11:16` comparison) to scroll and flash the matching Markdown block.',
                ].join('\n'),
              }),
            },
          ],
        },
      };
    }, [answered, pick, resolvedAnswer]);

    return (
      <DeckDialog
        open
        presentation="contained"
        autoFocusOnOpen={false}
        item={item}
        queueIndex={1}
        queueTotal={3}
        remainingNeedsYouCount={answered ? 1 : 2}
        nextItemPreview={{
          id: 'item-next-after-stress',
          title: pick({
            zh: '桌面打包目标平台',
            en: 'Desktop release build targets',
          }),
        }}
        answered={answered}
        availableBots={teamBots}
        onDecisionSubmit={(_id, payload) => {
          const labels = item.question?.options
            ? formatSelectedOptionLabels(
                payload.selectedOptionIds,
                item.question.options,
                locale,
              )
            : '';
          const summary =
            [labels, payload.text].filter(Boolean).join(' · ') ||
            pick({ zh: '已答复', en: 'Answered' });
          setResolvedAnswer(summary);
          setAnswered(true);
        }}
        onOpenAttachment={fn()}
        onJumpToSource={fn()}
        onLoadEarlierTranscript={fn()}
        onClose={fn()}
      />
    );
  },
};
