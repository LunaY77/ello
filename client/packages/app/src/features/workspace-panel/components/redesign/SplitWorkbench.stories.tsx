import type { Meta, StoryObj } from '@storybook/react-vite';
import {
  ArrowUp,
  Check,
  Columns2,
  FileDiff,
  Globe,
  MessageCircleQuestion,
  RotateCw,
  Terminal as TerminalIcon,
} from 'lucide-react';
import { useState, type CSSProperties } from 'react';

import {
  SideQuestionFoldRow,
  SideQuestionPane,
  SplitWorkbenchCanvas,
  type SideQuestionFoldRowData,
  type SideQuestionMergeBlockReason,
  type SideQuestionMessage,
  type SideQuestionStatus,
  type SplitWorkbenchDropPreview,
  type SplitWorkbenchTab,
  type SplitWorkbenchTabRenderContext,
} from './index';

import { BotAvatar } from '@/components/bot-avatar';
import { Button } from '@/components/ui/button';
import { useI18n } from '@/hooks/use-i18n';
import type { LocalizedText } from '@/lib/i18n';
import {
  createSinglePaneLayout,
  type LayoutNode,
  type ViewportSize,
} from '@/store/workbench-layout';
import { cn } from '@/utils/cn';

const MAIN_SESSION_TAB_ID = 'session:backend-onebot';
const COMPARE_SESSION_TAB_ID = 'session:frontend-connectors';
const THIRD_SESSION_TAB_ID = 'session:reviewer-pr-audit';
const DIFF_TAB_ID = 'file:onebot-go';
const TERMINAL_TAB_ID = 'term:go-test';
const BROWSER_TAB_ID = 'browser:connectors-preview';
const BTW_TAB_ID = 'btw:reverse-port';

const DEMO_TABS: Record<string, SplitWorkbenchTab> = {
  [MAIN_SESSION_TAB_ID]: {
    id: MAIN_SESSION_TAB_ID,
    kind: 'session',
    title: { zh: 'OneBot 连接器拆分', en: 'OneBot Connector Split' },
    sessionId: 'sess-backend-onebot',
    botName: '后端',
    botAvatar: 'preset-3',
  },
  [COMPARE_SESSION_TAB_ID]: {
    id: COMPARE_SESSION_TAB_ID,
    kind: 'compare_session',
    title: { zh: '连接器设置页重构', en: 'Connector Settings Redesign' },
    badge: { zh: '前端', en: 'Frontend' },
    sessionId: 'sess-frontend-connectors',
    botName: '前端',
    botAvatar: 'preset-5',
  },
  [THIRD_SESSION_TAB_ID]: {
    id: THIRD_SESSION_TAB_ID,
    kind: 'compare_session',
    title: { zh: 'PR 边界门禁审查', en: 'PR Boundary Audit' },
    badge: { zh: '评审', en: 'Reviewer' },
    sessionId: 'sess-reviewer-audit',
    botName: '评审',
    botAvatar: 'preset-2',
  },
  [DIFF_TAB_ID]: {
    id: DIFF_TAB_ID,
    kind: 'file',
    title: 'onebot.go',
  },
  [TERMINAL_TAB_ID]: {
    id: TERMINAL_TAB_ID,
    kind: 'terminal',
    title: 'go test',
    running: true,
  },
  [BROWSER_TAB_ID]: {
    id: BROWSER_TAB_ID,
    kind: 'browser',
    title: '127.0.0.1:5173',
  },
  [BTW_TAB_ID]: {
    id: BTW_TAB_ID,
    kind: 'btw',
    title: {
      zh: '反向连接要用户自己开端口吗？',
      en: 'Does reverse mode require opening a port?',
    },
    sessionId: 'sess-backend-onebot',
    needsAttention: true,
  },
};

const INITIAL_BTW_MESSAGES: SideQuestionMessage[] = [
  {
    id: 'btw-m1',
    role: 'user',
    content: {
      zh: '反向连接要用户自己开端口吗？',
      en: 'Does reverse mode require opening a port on the user side?',
    },
  },
  {
    id: 'btw-m2',
    role: 'assistant',
    content: {
      zh: '正向连接不用开放端口，是 Ello 主动连出去；反向连接要在用户那边开一个端口。',
      en: 'Forward mode needs no exposed port because Ello dials out; reverse mode requires opening a listening port on the user host.',
    },
  },
];

const DIFF_LINES: ReadonlyArray<{
  kind: 'ctx' | 'add' | 'del';
  lineNo: string;
  code: string;
}> = [
  { kind: 'ctx', lineNo: '1', code: 'type Config struct {' },
  { kind: 'ctx', lineNo: '2', code: '  Endpoint string' },
  { kind: 'add', lineNo: '3', code: '  Mode     Mode // forward | reverse' },
  { kind: 'ctx', lineNo: '4', code: '}' },
  { kind: 'del', lineNo: '', code: 'func New(cfg Config) *Client {' },
  { kind: 'add', lineNo: '6', code: 'func New(cfg Config) (*Client, error) {' },
  { kind: 'add', lineNo: '7', code: '  if cfg.Mode == "" {' },
  { kind: 'add', lineNo: '8', code: '    cfg.Mode = DefaultMode' },
  { kind: 'add', lineNo: '9', code: '  }' },
  { kind: 'ctx', lineNo: '10', code: '  c := &Client{cfg: cfg}' },
  { kind: 'del', lineNo: '', code: '  return c' },
  { kind: 'add', lineNo: '11', code: '  return c, c.dial()' },
  { kind: 'ctx', lineNo: '12', code: '}' },
];

const TWO_PANE_TOOL_LAYOUT: LayoutNode = {
  type: 'split',
  id: 's-1',
  dir: 'row',
  ratio: 0.5,
  a: {
    type: 'group',
    id: 'g-1',
    tabs: [MAIN_SESSION_TAB_ID],
    active: MAIN_SESSION_TAB_ID,
  },
  b: {
    type: 'group',
    id: 'g-2',
    tabs: [DIFF_TAB_ID, TERMINAL_TAB_ID, BROWSER_TAB_ID],
    active: DIFF_TAB_ID,
  },
};

const FOUR_PANE_LAYOUT: LayoutNode = {
  type: 'split',
  id: 's-1',
  dir: 'row',
  ratio: 0.5,
  a: {
    type: 'split',
    id: 's-2',
    dir: 'col',
    ratio: 0.55,
    a: {
      type: 'group',
      id: 'g-1',
      tabs: [MAIN_SESSION_TAB_ID],
      active: MAIN_SESSION_TAB_ID,
    },
    b: {
      type: 'group',
      id: 'g-3',
      tabs: [TERMINAL_TAB_ID],
      active: TERMINAL_TAB_ID,
    },
  },
  b: {
    type: 'split',
    id: 's-3',
    dir: 'col',
    ratio: 0.52,
    a: {
      type: 'group',
      id: 'g-2',
      tabs: [DIFF_TAB_ID, BTW_TAB_ID],
      active: DIFF_TAB_ID,
    },
    b: {
      type: 'group',
      id: 'g-4',
      tabs: [BROWSER_TAB_ID],
      active: BROWSER_TAB_ID,
    },
  },
};

const THREE_PANE_LAYOUT: LayoutNode = {
  type: 'split',
  id: 's-1',
  dir: 'row',
  ratio: 0.46,
  a: {
    type: 'group',
    id: 'g-1',
    tabs: [MAIN_SESSION_TAB_ID],
    active: MAIN_SESSION_TAB_ID,
  },
  b: {
    type: 'split',
    id: 's-2',
    dir: 'col',
    ratio: 0.52,
    a: {
      type: 'group',
      id: 'g-2',
      tabs: [DIFF_TAB_ID],
      active: DIFF_TAB_ID,
    },
    b: {
      type: 'group',
      id: 'g-3',
      tabs: [TERMINAL_TAB_ID, BTW_TAB_ID],
      active: TERMINAL_TAB_ID,
    },
  },
};

const STORY_FLOOR_STYLE = {
  '--bot-hue': '268',
  '--bot-chroma': '1',
} as CSSProperties;

interface StoryTranscriptMessage {
  id: string;
  role: 'user' | 'assistant';
  text: LocalizedText | string;
}

function DemoSessionView({
  botLabel,
  avatar,
  title,
  initialMessages,
  foldRows,
  activeFoldTabId,
  onOpenFoldRow,
  ctx,
  showToolChips = true,
}: {
  botLabel: LocalizedText;
  avatar: string;
  title: LocalizedText;
  initialMessages: readonly StoryTranscriptMessage[];
  foldRows?: readonly SideQuestionFoldRowData[];
  activeFoldTabId?: string | null;
  onOpenFoldRow?: (row: SideQuestionFoldRowData) => void;
  ctx: SplitWorkbenchTabRenderContext;
  showToolChips?: boolean;
}) {
  const { pick } = useI18n();
  const [messages, setMessages] = useState<StoryTranscriptMessage[]>([
    ...initialMessages,
  ]);
  const [draft, setDraft] = useState('');

  const submit = () => {
    const trimmed = draft.trim();
    if (!trimmed) return;
    setDraft('');
    setMessages((prev) => [
      ...prev,
      { id: `u-${prev.length + 1}`, role: 'user', text: trimmed },
    ]);
  };

  return (
    <div className="flex h-full min-h-0 flex-col bg-paper text-foreground">
      <div className="min-h-0 flex-1 overflow-y-auto px-6 py-5">
        <div className="mx-auto flex w-full max-w-[min(64ch,100%)] flex-col gap-3.5">
          <div className="flex items-center gap-2 text-xs text-muted-foreground">
            <BotAvatar
              botId={avatar}
              avatar={avatar}
              name={pick(botLabel)}
              size="xs"
            />
            <span className="font-medium text-foreground">
              {pick(botLabel)}
            </span>
            <span>·</span>
            <span className="truncate">{pick(title)}</span>
          </div>

          {showToolChips ? (
            <div className="flex flex-col gap-1.5 text-xs text-muted-foreground">
              <div className="flex flex-wrap items-center gap-2">
                <Check
                  aria-hidden="true"
                  className="size-3.5 text-muted-foreground"
                />
                <span>
                  {pick({ zh: '新建 onebot.go', en: 'Created onebot.go' })}
                </span>
                <button
                  type="button"
                  onClick={() => {
                    ctx.openTool(DIFF_TAB_ID);
                  }}
                  className="inline-flex h-6 items-center gap-1.5 rounded-[7px] border border-border bg-paper px-2 text-xs text-foreground hover:bg-accent"
                >
                  <FileDiff aria-hidden="true" className="size-3.5" />
                  <span>onebot.go</span>
                </button>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <Check
                  aria-hidden="true"
                  className="size-3.5 text-muted-foreground"
                />
                <span>
                  {pick({
                    zh: '跑了 24 项测试，全部通过',
                    en: 'Ran 24 tests, all passed',
                  })}
                </span>
                <button
                  type="button"
                  onClick={() => {
                    ctx.openTool(TERMINAL_TAB_ID);
                  }}
                  className="inline-flex h-6 items-center gap-1.5 rounded-[7px] border border-border bg-paper px-2 text-xs text-foreground hover:bg-accent"
                >
                  <TerminalIcon aria-hidden="true" className="size-3.5" />
                  <span>go test</span>
                </button>
              </div>
            </div>
          ) : null}

          {messages.map((msg) => (
            <div
              key={msg.id}
              className={cn(
                msg.role === 'user'
                  ? 'ml-auto max-w-[85%] rounded-[14px_14px_4px_14px] bg-muted px-3.5 py-2 text-sm leading-relaxed text-foreground'
                  : 'text-sm leading-relaxed text-foreground',
              )}
            >
              {pick(msg.text)}
            </div>
          ))}

          {foldRows?.map((row) => (
            <SideQuestionFoldRow
              key={row.id}
              data={row}
              active={activeFoldTabId === row.tabId}
              onOpen={(item) => {
                onOpenFoldRow?.(item);
                ctx.openTool(item.tabId);
              }}
            />
          ))}
        </div>
      </div>

      <div className="shrink-0 px-5 pb-4">
        <div className="mx-auto flex w-full max-w-[min(64ch,100%)] items-end gap-2 rounded-[var(--radius-paper)] border border-border bg-paper px-3 py-2 shadow-[var(--paper-lift)] focus-within:border-ring">
          <textarea
            rows={1}
            value={draft}
            aria-label={`${pick(botLabel)} ${pick({ zh: '消息输入', en: 'message input' })}`}
            placeholder={pick({
              zh: `告诉${pick(botLabel)}要做什么`,
              en: `Tell ${pick(botLabel)} what to do`,
            })}
            onChange={(event) => {
              setDraft(event.target.value);
            }}
            onKeyDown={(event) => {
              if (
                event.key === 'Enter' &&
                !event.shiftKey &&
                !event.nativeEvent.isComposing
              ) {
                event.preventDefault();
                submit();
              }
            }}
            className="max-h-28 min-w-0 flex-1 resize-none bg-transparent py-1 text-sm leading-5 text-foreground outline-none placeholder:text-muted-foreground"
          />
          <Button
            type="button"
            size="icon-sm"
            variant="ghost"
            aria-label={pick({ zh: '打开旁问', en: 'Open side question' })}
            onClick={() => {
              ctx.openTool(BTW_TAB_ID);
            }}
          >
            <MessageCircleQuestion aria-hidden="true" className="size-4" />
          </Button>
          <Button
            type="button"
            size="icon-sm"
            variant="default"
            disabled={!draft.trim()}
            aria-label={pick({ zh: '发送', en: 'Send' })}
            onClick={submit}
          >
            <ArrowUp aria-hidden="true" className="size-3.5" />
          </Button>
        </div>
      </div>
    </div>
  );
}

function DemoDiffView() {
  return (
    <div className="flex h-full min-h-0 flex-col bg-paper font-mono text-xs text-foreground">
      <div className="flex items-center justify-between border-b border-border/60 px-4 py-2 text-muted-foreground">
        <span>connectors/onebot/onebot.go</span>
        <span className="flex items-center gap-2 font-medium">
          <span className="text-diff-add-fg">+6</span>
          <span className="text-diff-del-fg">-2</span>
        </span>
      </div>
      <div className="min-h-0 flex-1 overflow-auto py-2">
        {DIFF_LINES.map((line, index) => (
          <div
            key={index}
            className={cn(
              'flex px-4 leading-6 whitespace-pre',
              line.kind === 'add' && 'bg-diff-add-bg',
              line.kind === 'del' && 'bg-diff-del-bg',
            )}
          >
            <span className="w-7 shrink-0 pr-3 text-right text-muted-foreground select-none">
              {line.lineNo}
            </span>
            <span className="w-4 shrink-0 text-muted-foreground select-none">
              {line.kind === 'add' ? '+' : line.kind === 'del' ? '-' : ' '}
            </span>
            <code>{line.code}</code>
          </div>
        ))}
      </div>
    </div>
  );
}

function DemoTerminalView() {
  const { pick } = useI18n();
  return (
    <div className="flex h-full min-h-0 flex-col bg-term-bg p-4 font-mono text-xs leading-6 text-term-fg">
      <div className="font-semibold">
        $ go test -race ./connectors/onebot/...
      </div>
      <div className="text-success">
        ok github.com/LunaY77/ello/connectors/onebot 0.418s (24 passed)
      </div>
      <div className="mt-2 text-muted-foreground">
        {pick({
          zh: '# 进程保活中：换位与切会话不会中断终端输出',
          en: '# Process stays alive across pane swaps and session switches',
        })}
      </div>
    </div>
  );
}

function DemoBrowserView() {
  const { pick } = useI18n();
  const bots = [
    { id: 'lead', name: pick({ zh: '主控', en: 'Lead' }), enabled: true },
    { id: 'backend', name: pick({ zh: '后端', en: 'Backend' }), enabled: true },
    {
      id: 'reviewer',
      name: pick({ zh: '评审', en: 'Reviewer' }),
      enabled: false,
    },
  ];
  return (
    <div className="flex h-full min-h-0 flex-col bg-paper text-foreground">
      <div className="flex items-center gap-2 border-b border-border/60 px-3 py-2">
        <RotateCw
          aria-hidden="true"
          className="size-3.5 text-muted-foreground"
        />
        <div className="flex-1 truncate rounded-[7px] bg-muted px-2.5 py-1 text-xs text-muted-foreground">
          http://127.0.0.1:5173/connectors/onebot
        </div>
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto p-5">
        <div className="mx-auto max-w-md space-y-3">
          <div className="flex items-center gap-2 text-sm font-semibold">
            <Globe
              aria-hidden="true"
              className="size-4 text-muted-foreground"
            />
            <span>
              {pick({
                zh: 'OneBot 连接器预览',
                en: 'OneBot Connector Preview',
              })}
            </span>
          </div>
          {bots.map((bot) => (
            <div
              key={bot.id}
              className="flex items-center justify-between border-b border-border/60 py-2.5 text-sm"
            >
              <span>{bot.name}</span>
              <span className="text-xs text-muted-foreground">
                {bot.enabled
                  ? pick({ zh: '已启用', en: 'Enabled' })
                  : pick({ zh: '未启用', en: 'Off' })}
              </span>
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}

function StoryFrame({
  toolbar,
  width,
  children,
}: {
  toolbar?: React.ReactNode;
  width?: number;
  children: React.ReactNode;
}) {
  return (
    <div
      data-bot-floor
      style={STORY_FLOOR_STYLE}
      className="flex h-screen min-h-0 w-full flex-col overflow-hidden bg-floor text-foreground"
    >
      {toolbar ? (
        <div className="flex shrink-0 flex-wrap items-center gap-2 border-b border-border/60 bg-background/80 px-4 py-2 text-xs">
          {toolbar}
        </div>
      ) : null}
      <div className="flex min-h-0 flex-1 items-stretch justify-center overflow-hidden p-2">
        <div
          style={width ? { width } : undefined}
          className={cn(
            'h-full min-h-0',
            width
              ? 'shrink-0 rounded-[var(--radius-paper)] border border-border/80'
              : 'w-full',
          )}
        >
          {children}
        </div>
      </div>
    </div>
  );
}

const MAIN_MESSAGES: StoryTranscriptMessage[] = [
  {
    id: 'm1',
    role: 'assistant',
    text: {
      zh: '主控交给我：把 OneBot 连接器拆成独立模块，跑通测试。',
      en: 'Lead assigned this: split the OneBot connector into an isolated module and pass all tests.',
    },
  },
  {
    id: 'm2',
    role: 'assistant',
    text: {
      zh: '模块拆出来了，还差一个默认值：正向连接由 Ello 主动连过去，反向连接需要用户侧开放端口。',
      en: 'The module is split. Only the default mode remains: forward mode dials out from Ello, while reverse mode listens on a user-exposed port.',
    },
  },
];

const COMPARE_MESSAGES: StoryTranscriptMessage[] = [
  {
    id: 'c1',
    role: 'assistant',
    text: {
      zh: '前端设置页已同步切换为「正向连接 / 反向连接」双模式，默认选中正向连接。',
      en: 'Frontend settings now expose forward and reverse connection modes with forward selected by default.',
    },
  },
  {
    id: 'c2',
    role: 'user',
    text: {
      zh: '对照后端 onebot.go 的配置字段名，确认两边一致。',
      en: 'Cross-check field names against backend onebot.go to make sure both sides match.',
    },
  },
];

const THIRD_MESSAGES: StoryTranscriptMessage[] = [
  {
    id: 't1',
    role: 'assistant',
    text: {
      zh: '已核对 OpenAPI 与双端契约，零漂移。',
      en: 'Verified OpenAPI and dual-end contract with zero drift.',
    },
  },
];

function SingleSessionPaperStory() {
  const [layout, setLayout] = useState<LayoutNode>(() =>
    createSinglePaneLayout(MAIN_SESSION_TAB_ID),
  );
  const { pick } = useI18n();

  return (
    <StoryFrame
      toolbar={
        <>
          <span className="font-medium text-foreground">
            {pick({
              zh: '单会话纯纸面（无标签头）',
              en: 'Single session paper (no tab header)',
            })}
          </span>
          <Button
            type="button"
            size="xs"
            variant="outline"
            onClick={() => {
              setLayout(createSinglePaneLayout(MAIN_SESSION_TAB_ID));
            }}
          >
            {pick({ zh: '还原单格', en: 'Reset single pane' })}
          </Button>
        </>
      }
    >
      <SplitWorkbenchCanvas
        layout={layout}
        onLayoutChange={setLayout}
        tabs={DEMO_TABS}
        protectedSessionTabId={MAIN_SESSION_TAB_ID}
        viewportOverride={{ width: 1240, height: 680 }}
        renderTabContent={(tab, ctx) => {
          if (tab.kind === 'file') return <DemoDiffView />;
          if (tab.kind === 'terminal') return <DemoTerminalView />;
          if (tab.kind === 'btw') {
            return (
              <SideQuestionPane
                title={tab.title}
                messages={INITIAL_BTW_MESSAGES}
                status="ready"
                hideCloseButton
                onClose={ctx.closeSelf}
              />
            );
          }
          return (
            <DemoSessionView
              botLabel={{ zh: '后端', en: 'Backend' }}
              avatar="preset-3"
              title={{ zh: 'OneBot 连接器拆分', en: 'OneBot Connector Split' }}
              initialMessages={MAIN_MESSAGES}
              ctx={ctx}
            />
          );
        }}
      />
    </StoryFrame>
  );
}

function SessionWithToolsStory() {
  const { pick } = useI18n();
  const [layout, setLayout] = useState<LayoutNode>(TWO_PANE_TOOL_LAYOUT);
  const [previewDrop, setPreviewDrop] =
    useState<SplitWorkbenchDropPreview | null>(null);
  const [viewport, setViewport] = useState<ViewportSize>({
    width: 1280,
    height: 680,
  });

  return (
    <StoryFrame
      width={viewport.width < 1200 ? viewport.width : undefined}
      toolbar={
        <>
          <Button
            type="button"
            size="xs"
            variant="outline"
            onClick={() => {
              setLayout(TWO_PANE_TOOL_LAYOUT);
              setPreviewDrop(null);
              setViewport({ width: 1280, height: 680 });
            }}
          >
            {pick({ zh: '2 格默认', en: '2-pane default' })}
          </Button>
          <Button
            type="button"
            size="xs"
            variant="outline"
            onClick={() => {
              setLayout(TWO_PANE_TOOL_LAYOUT);
              setViewport({ width: 1280, height: 680 });
              setPreviewDrop({
                tabId: TERMINAL_TAB_ID,
                targetGroupId: 'g-2',
                edge: 'bottom',
              });
            }}
          >
            {pick({ zh: '预演拖拽让位', en: 'Preview drag give-way' })}
          </Button>
          <Button
            type="button"
            size="xs"
            variant="outline"
            onClick={() => {
              setLayout(FOUR_PANE_LAYOUT);
              setViewport({ width: 1280, height: 680 });
              setPreviewDrop({
                tabId: BTW_TAB_ID,
                targetGroupId: 'g-4',
                edge: 'right',
              });
            }}
          >
            {pick({ zh: '4 格上限不可放', en: '4-pane cap blocked' })}
          </Button>
          <Button
            type="button"
            size="xs"
            variant="outline"
            onClick={() => {
              setLayout({
                type: 'split',
                id: 's-1',
                dir: 'row',
                ratio: 0.5,
                a: {
                  type: 'group',
                  id: 'g-1',
                  tabs: [MAIN_SESSION_TAB_ID],
                  active: MAIN_SESSION_TAB_ID,
                },
                b: {
                  type: 'split',
                  id: 's-2',
                  dir: 'row',
                  ratio: 0.5,
                  a: {
                    type: 'group',
                    id: 'g-2',
                    tabs: [DIFF_TAB_ID, TERMINAL_TAB_ID],
                    active: DIFF_TAB_ID,
                  },
                  b: {
                    type: 'group',
                    id: 'g-3',
                    tabs: [BROWSER_TAB_ID],
                    active: BROWSER_TAB_ID,
                  },
                },
              });
              setViewport({ width: 1280, height: 680 });
              setPreviewDrop({
                tabId: TERMINAL_TAB_ID,
                targetGroupId: 'g-2',
                edge: 'right',
              });
            }}
          >
            {pick({
              zh: '320×200 空间不足',
              en: '320×200 min-size blocked',
            })}
          </Button>
        </>
      }
    >
      <SplitWorkbenchCanvas
        layout={layout}
        onLayoutChange={(next) => {
          setPreviewDrop(null);
          setLayout(next);
        }}
        tabs={DEMO_TABS}
        protectedSessionTabId={MAIN_SESSION_TAB_ID}
        viewportOverride={viewport}
        previewDrop={previewDrop}
        renderTabContent={(tab, ctx) => {
          if (tab.kind === 'file') return <DemoDiffView />;
          if (tab.kind === 'terminal') return <DemoTerminalView />;
          if (tab.kind === 'browser') return <DemoBrowserView />;
          if (tab.kind === 'btw') {
            return (
              <SideQuestionPane
                title={tab.title}
                messages={INITIAL_BTW_MESSAGES}
                status="ready"
                hideCloseButton
                onClose={ctx.closeSelf}
              />
            );
          }
          return (
            <DemoSessionView
              botLabel={{ zh: '后端', en: 'Backend' }}
              avatar="preset-3"
              title={{ zh: 'OneBot 连接器拆分', en: 'OneBot Connector Split' }}
              initialMessages={MAIN_MESSAGES}
              ctx={ctx}
            />
          );
        }}
      />
    </StoryFrame>
  );
}

function SideQuestionFlowStory() {
  const { pick } = useI18n();
  const [layout, setLayout] = useState<LayoutNode>({
    type: 'split',
    id: 's-btw',
    dir: 'row',
    ratio: 0.5,
    a: {
      type: 'group',
      id: 'g-1',
      tabs: [MAIN_SESSION_TAB_ID],
      active: MAIN_SESSION_TAB_ID,
    },
    b: {
      type: 'group',
      id: 'g-2',
      tabs: [BTW_TAB_ID],
      active: BTW_TAB_ID,
    },
  });
  const [status, setStatus] = useState<SideQuestionStatus>('ready');
  const [blockReason, setBlockReason] =
    useState<SideQuestionMergeBlockReason | null>(null);
  const [messages, setMessages] =
    useState<SideQuestionMessage[]>(INITIAL_BTW_MESSAGES);

  const foldRow: SideQuestionFoldRowData = {
    id: 'sq-1',
    tabId: BTW_TAB_ID,
    question: {
      zh: '反向连接要用户自己开端口吗？',
      en: 'Does reverse mode require opening a port?',
    },
    status,
    conclusionSummary:
      status === 'merged'
        ? {
            zh: '正向连接不用开放端口，是 Ello 主动连出去；反向连接要在用户那边开一个端口。',
            en: 'Forward mode needs no exposed port because Ello dials out; reverse mode requires opening a port on the user host.',
          }
        : undefined,
  };

  return (
    <StoryFrame
      toolbar={
        <>
          <Button
            type="button"
            size="xs"
            variant={status === 'ready' && !blockReason ? 'default' : 'outline'}
            onClick={() => {
              setStatus('ready');
              setBlockReason(null);
            }}
          >
            {pick({ zh: '就绪可带回', en: 'Ready to bring back' })}
          </Button>
          <Button
            type="button"
            size="xs"
            variant={status === 'streaming' ? 'default' : 'outline'}
            onClick={() => {
              setStatus('streaming');
              setBlockReason(null);
            }}
          >
            {pick({ zh: '回复中禁用', en: 'Streaming (disabled)' })}
          </Button>
          <Button
            type="button"
            size="xs"
            variant={blockReason === 'conflict_409' ? 'default' : 'outline'}
            onClick={() => {
              setStatus('ready');
              setBlockReason('conflict_409');
            }}
          >
            {pick({ zh: '并发冲突禁用', en: 'Busy conflict (disabled)' })}
          </Button>
          <Button
            type="button"
            size="xs"
            variant={status === 'merged' ? 'default' : 'outline'}
            onClick={() => {
              setStatus('merged');
              setBlockReason(null);
            }}
          >
            {pick({ zh: '已带回折叠行', en: 'Conclusion brought back' })}
          </Button>
        </>
      }
    >
      <SplitWorkbenchCanvas
        layout={layout}
        onLayoutChange={setLayout}
        tabs={DEMO_TABS}
        protectedSessionTabId={MAIN_SESSION_TAB_ID}
        viewportOverride={{ width: 1280, height: 680 }}
        renderTabContent={(tab, ctx) => {
          if (tab.kind === 'btw') {
            return (
              <SideQuestionPane
                title={tab.title}
                messages={messages}
                status={status}
                mergeBlockedReason={blockReason}
                hideCloseButton
                onMergeConclusion={() => {
                  setStatus('merged');
                  setBlockReason(null);
                }}
                onPromote={() => {
                  setStatus('promoted');
                  setBlockReason(null);
                }}
                onClose={ctx.closeSelf}
                onSendMessage={(text) => {
                  setMessages((prev) => [
                    ...prev,
                    { id: `u-${prev.length + 1}`, role: 'user', content: text },
                  ]);
                }}
              />
            );
          }
          return (
            <DemoSessionView
              botLabel={{ zh: '后端', en: 'Backend' }}
              avatar="preset-3"
              title={{ zh: 'OneBot 连接器拆分', en: 'OneBot Connector Split' }}
              initialMessages={MAIN_MESSAGES}
              foldRows={[foldRow]}
              activeFoldTabId={BTW_TAB_ID}
              ctx={ctx}
            />
          );
        }}
      />
    </StoryFrame>
  );
}

function CompareTwoSessionsStory() {
  const { pick } = useI18n();
  const [layout, setLayout] = useState<LayoutNode>({
    type: 'split',
    id: 's-cmp',
    dir: 'row',
    ratio: 0.5,
    a: {
      type: 'group',
      id: 'g-1',
      tabs: [MAIN_SESSION_TAB_ID],
      active: MAIN_SESSION_TAB_ID,
    },
    b: {
      type: 'group',
      id: 'g-2',
      tabs: [COMPARE_SESSION_TAB_ID],
      active: COMPARE_SESSION_TAB_ID,
    },
  });
  const [duplicateNotice, setDuplicateNotice] = useState<string | null>(null);

  return (
    <StoryFrame
      toolbar={
        <>
          <span className="inline-flex items-center gap-1.5 font-medium text-foreground">
            <Columns2 aria-hidden="true" className="size-3.5" />
            <span>
              {pick({ zh: '双会话对照', en: 'Side-by-side compare' })}
            </span>
          </span>
          {duplicateNotice ? (
            <span
              role="status"
              className="rounded-full border border-border bg-popover px-2.5 py-0.5 text-xs text-muted-foreground"
            >
              {duplicateNotice}
            </span>
          ) : null}
        </>
      }
    >
      <SplitWorkbenchCanvas
        layout={layout}
        onLayoutChange={setLayout}
        tabs={DEMO_TABS}
        protectedSessionTabId={MAIN_SESSION_TAB_ID}
        viewportOverride={{ width: 1280, height: 680 }}
        onDuplicateCompareRejected={() => {
          setDuplicateNotice(
            pick({
              zh: '同一会话已在工作台中，不再重复打开',
              en: 'Session is already open — duplicate compare prevented',
            }),
          );
        }}
        renderTabContent={(tab, ctx) => {
          if (tab.id === COMPARE_SESSION_TAB_ID) {
            return (
              <DemoSessionView
                botLabel={{ zh: '前端', en: 'Frontend' }}
                avatar="preset-5"
                title={{
                  zh: '连接器设置页重构',
                  en: 'Connector Settings Redesign',
                }}
                initialMessages={COMPARE_MESSAGES}
                showToolChips={false}
                ctx={ctx}
              />
            );
          }
          if (tab.id === THIRD_SESSION_TAB_ID) {
            return (
              <DemoSessionView
                botLabel={{ zh: '评审', en: 'Reviewer' }}
                avatar="preset-2"
                title={{ zh: 'PR 边界门禁审查', en: 'PR Boundary Audit' }}
                initialMessages={THIRD_MESSAGES}
                showToolChips={false}
                ctx={ctx}
              />
            );
          }
          return (
            <div className="flex h-full min-h-0 flex-col">
              <div className="flex flex-wrap items-center gap-2 border-b border-border/60 px-4 py-2">
                <Button
                  type="button"
                  size="xs"
                  variant="outline"
                  onClick={() => {
                    ctx.openCompare(MAIN_SESSION_TAB_ID);
                  }}
                >
                  {pick({
                    zh: '尝试重复对照当前会话',
                    en: 'Try duplicate compare (blocked)',
                  })}
                </Button>
                <Button
                  type="button"
                  size="xs"
                  variant="outline"
                  onClick={() => {
                    setDuplicateNotice(null);
                    ctx.openCompare(THIRD_SESSION_TAB_ID);
                  }}
                >
                  {pick({
                    zh: '放到旁边：PR 审查',
                    en: 'Compare: PR Audit',
                  })}
                </Button>
              </div>
              <div className="min-h-0 flex-1">
                <DemoSessionView
                  botLabel={{ zh: '后端', en: 'Backend' }}
                  avatar="preset-3"
                  title={{
                    zh: 'OneBot 连接器拆分',
                    en: 'OneBot Connector Split',
                  }}
                  initialMessages={MAIN_MESSAGES}
                  showToolChips={false}
                  ctx={ctx}
                />
              </div>
            </div>
          );
        }}
      />
    </StoryFrame>
  );
}

function NarrowViewportStory({ initialWidth }: { initialWidth: 960 | 720 }) {
  const { pick } = useI18n();
  const [width, setWidth] = useState<960 | 720>(initialWidth);
  const [layout, setLayout] = useState<LayoutNode>(THREE_PANE_LAYOUT);

  return (
    <StoryFrame
      width={width}
      toolbar={
        <>
          <Button
            type="button"
            size="xs"
            variant={width === 960 ? 'default' : 'outline'}
            onClick={() => {
              setWidth(960);
            }}
          >
            {pick({
              zh: '960px（最多 2 格不丢标签）',
              en: '960px (max 2 panes, zero lost tabs)',
            })}
          </Button>
          <Button
            type="button"
            size="xs"
            variant={width === 720 ? 'default' : 'outline'}
            onClick={() => {
              setWidth(720);
            }}
          >
            {pick({
              zh: '720px（旁栏覆盖会话可关闭）',
              en: '720px (dismissible side overlay)',
            })}
          </Button>
        </>
      }
    >
      <SplitWorkbenchCanvas
        layout={layout}
        onLayoutChange={setLayout}
        tabs={DEMO_TABS}
        protectedSessionTabId={MAIN_SESSION_TAB_ID}
        viewportOverride={{ width, height: 680 }}
        renderTabContent={(tab, ctx) => {
          if (tab.kind === 'file') return <DemoDiffView />;
          if (tab.kind === 'terminal') return <DemoTerminalView />;
          if (tab.kind === 'btw') {
            return (
              <SideQuestionPane
                title={tab.title}
                messages={INITIAL_BTW_MESSAGES}
                status="ready"
                hideCloseButton
                onClose={ctx.closeSelf}
              />
            );
          }
          return (
            <DemoSessionView
              botLabel={{ zh: '后端', en: 'Backend' }}
              avatar="preset-3"
              title={{ zh: 'OneBot 连接器拆分', en: 'OneBot Connector Split' }}
              initialMessages={MAIN_MESSAGES}
              ctx={ctx}
            />
          );
        }}
      />
    </StoryFrame>
  );
}

const meta: Meta<typeof SplitWorkbenchCanvas> = {
  title: 'Redesign/04-SplitWorkbench',
  component: SplitWorkbenchCanvas,
  parameters: {
    layout: 'fullscreen',
  },
};

export default meta;
type Story = StoryObj<typeof meta>;

export const SingleSessionPaper: Story = {
  render: () => <SingleSessionPaperStory />,
};

export const SessionWithTools: Story = {
  render: () => <SessionWithToolsStory />,
};

export const SideQuestionFlow: Story = {
  render: () => <SideQuestionFlowStory />,
};

export const CompareTwoSessions: Story = {
  render: () => <CompareTwoSessionsStory />,
};

export const Compact960px: Story = {
  render: () => <NarrowViewportStory initialWidth={960} />,
};

export const Narrow720pxOverlay: Story = {
  render: () => <NarrowViewportStory initialWidth={720} />,
};
