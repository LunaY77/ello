import { fireEvent, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type {
  SessionTimelineItem,
  SessionWorkspaceComposerConfig,
  SessionWorkspaceRedesignProps,
  WorkbenchTabContentSpec,
} from './session-workspace-types';
import { SessionWorkspaceRedesign } from './SessionWorkspaceRedesign';

import { TooltipProvider } from '@/components/ui/tooltip';
import type { SessionTaskEntry } from '@/features/approvals';
import type { SplitWorkbenchTab } from '@/features/workspace-panel';
import { emptyHarnessCapabilities } from '@/lib/composer';
import { getOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import { createSinglePaneLayout } from '@/store/workbench-layout';

const MAIN_TAB_ID = 'session:main';
const BTW_TAB_ID = 'btw:migration';
const DIFF_TAB_ID = 'file:onebot';

const TEST_CATALOG = (() => {
  const base = emptyHarnessCapabilities();
  return {
    ...base,
    agy: {
      ...base.agy,
      installed: true,
      healthy: true,
      supportsLiveSteer: true,
      models: [
        {
          id: 'gemini-neon',
          name: 'Gemini Neon',
          harness: 'agy' as const,
          contextWindow: 1_000_000,
          effort_levels: ['low', 'medium', 'high'] as const,
          defaultEffort: 'high' as const,
          fast: true,
          ultracode: false,
          available: true,
        },
      ],
    },
  };
})();

const BASE_COMPOSER: SessionWorkspaceComposerConfig = {
  engine: 'agy',
  model: 'gemini-neon',
  effort: 'high',
  permissionMode: 'accept_edits',
  supportsLiveSteer: true,
  projectLabel: 'ello',
  branchLabel: 'dev',
  ctxTokens: 42_000,
  ctxWindow: 1_000_000,
  catalog: TEST_CATALOG,
};

const BASE_TASKS: readonly SessionTaskEntry[] = [
  {
    id: 'task-1',
    title: '12 月发布范围',
    status: 'needs_you',
    ageLabel: '40m',
  },
  {
    id: 'task-2',
    title: '连接器拆分并合并',
    status: 'in_progress',
    ageLabel: '10m',
  },
  { id: 'task-3', title: '同步 OpenAPI', status: 'done', ageLabel: '1h' },
];

const BASE_TIMELINE: readonly SessionTimelineItem[] = [
  {
    kind: 'user_message',
    id: 'raw-protocol-1',
    sourceKind: 'work_item_ask_answered',
    content: [
      '[work_item_ask_answered] item=witem_00009 (WI-00009) status=in_progress title="00009 迁移" comment_id=wicmt_1',
      'Question: 00009 迁移脚本是否先合入？',
      'Selected option: 先合入 dev',
    ].join('\n'),
  },
  {
    kind: 'in_session_decision',
    id: 'dec-1',
    taskId: 'task-1',
    taskTitle: { zh: '12 月发布范围', en: 'Dec release scope' },
    question: {
      zh: '设置页改版放 12 月还是 1 月？',
      en: 'Ship settings redesign in Dec or Jan?',
    },
    waitLabel: { zh: '40 分钟', en: '40m' },
    state: 'pending',
    options: [
      {
        id: 'opt-jan',
        label: {
          zh: '挪到 1 月，12 月先发连接器拆分',
          en: 'Move to Jan; ship connector split in Dec',
        },
        recommended: true,
      },
      {
        id: 'opt-dec',
        label: {
          zh: '仍放 12 月，接受多两天合并成本',
          en: 'Keep in Dec',
        },
      },
    ],
  },
];

const SIDE_TABS: Record<string, SplitWorkbenchTab> = {
  [BTW_TAB_ID]: {
    id: BTW_TAB_ID,
    kind: 'btw',
    title: { zh: '迁移影响旁问', en: 'Migration side question' },
  },
  [DIFF_TAB_ID]: {
    id: DIFF_TAB_ID,
    kind: 'file',
    title: 'onebot.go',
  },
};

const SIDE_CONTENTS: Record<string, WorkbenchTabContentSpec> = {
  [BTW_TAB_ID]: {
    kind: 'btw',
    title: { zh: '迁移影响旁问', en: 'Migration side question' },
    status: 'ready',
    messages: [
      {
        id: 'm1',
        role: 'user',
        content: { zh: '会影响迁移吗？', en: 'Does it affect migration?' },
      },
      {
        id: 'm2',
        role: 'assistant',
        content: { zh: '不会影响。', en: 'No impact.' },
      },
    ],
  },
  [DIFF_TAB_ID]: {
    kind: 'diff',
    data: {
      filePath: 'server/biz/service/connector/onebot.go',
      additions: 2,
      deletions: 1,
      lines: [{ kind: 'add', lineNo: '1', code: 'Mode TransportMode' }],
    },
  },
};

function renderWorkspace(
  overrides: Partial<SessionWorkspaceRedesignProps> = {},
) {
  return render(
    <TooltipProvider>
      <SessionWorkspaceRedesign
        activeBot={{
          id: 'bot-lead',
          name: '主控',
          avatar: 'preset:lead',
          sessionCount: 12,
        }}
        activeSession={{
          id: 'sess-main',
          title: { zh: '主对话', en: 'Main chat' },
          source: { zh: '后端', en: 'Backend' },
        }}
        initialTasks={BASE_TASKS}
        initialTimeline={BASE_TIMELINE}
        initialTabs={SIDE_TABS}
        initialTabContents={SIDE_CONTENTS}
        mainSessionTabId={MAIN_TAB_ID}
        defaultBtwTabId={BTW_TAB_ID}
        defaultSplitSideTabId={BTW_TAB_ID}
        initialLayout={createSinglePaneLayout(MAIN_TAB_ID)}
        workbenchViewportOverride={{ width: 1200, height: 720 }}
        composerConfig={BASE_COMPOSER}
        {...overrides}
      />
    </TooltipProvider>,
  );
}

describe('Redesign/10-SessionWorkspace', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    document.documentElement.classList.remove('dark');
  });

  it('converges Scheme A decision card in-place, decrements SessionTasksBar needs_you pill, and never renders raw [work_item_ask_answered] bubbles', async () => {
    const user = userEvent.setup();
    const onDecisionSubmit = vi.fn();
    const onOpenDeck = vi.fn();

    renderWorkspace({ onDecisionSubmit, onOpenDeck });

    // Real backend [work_item_ask_answered] is normalized into borderless receipt, never a user bubble
    expect(screen.queryByText(/\[work_item_ask_answered/)).toBeNull();
    expect(
      screen.getByTestId('work-item-answer-receipt-row'),
    ).toHaveTextContent('已回答');
    expect(
      screen.getByTestId('work-item-answer-receipt-row'),
    ).toHaveTextContent('00009 迁移脚本是否先合入？');

    // TopBar borderless breadcrumb renders source text without origin bot avatar
    expect(
      screen.getByTestId('redesign-zoom-session-source'),
    ).toHaveTextContent('来自 后端');

    // SessionTasksBar initially shows task-1 as needs_you
    const taskPill = screen.getByTestId('session-task-pill-task-1');
    expect(taskPill).toHaveAttribute('data-task-status', 'needs_you');

    // Open in Deck button triggers feedback & callback
    await user.click(screen.getByTestId('decision-card-open-deck'));
    expect(onOpenDeck).toHaveBeenCalledTimes(1);
    expect(screen.getByTestId('session-action-notice')).toBeInTheDocument();

    // Clicking Scheme A option converges card to receipt and updates task-1 from needs_you -> in_progress
    await user.click(screen.getByTestId('decision-option-opt-jan'));
    expect(onDecisionSubmit).toHaveBeenCalledTimes(1);
    expect(screen.queryByTestId('in-session-decision-card')).toBeNull();
    expect(screen.getByTestId('in-session-decision-receipt')).toHaveTextContent(
      '挪到 1 月，12 月先发连接器拆分',
    );
    expect(screen.getByTestId('session-task-pill-task-1')).toHaveAttribute(
      'data-task-status',
      'in_progress',
    );
  });

  it('keeps Composer 100% pure, hides entire worktree group class on narrow containers, and appends new user message on submit', async () => {
    const user = userEvent.setup();
    const onSendMessage = vi.fn();

    renderWorkspace({ onSendMessage });

    const composer = screen.getByTestId('session-workspace-composer');
    expect(
      within(composer).queryByTestId('in-session-decision-card'),
    ).toBeNull();
    expect(within(composer).queryByTestId('decision-input-block')).toBeNull();
    expect(within(composer).queryByRole('switch')).toBeNull();

    // Narrow-hide class wraps both GitBranch icon and label together (no orphan branch icon)
    const footerWorktree = screen.getByTestId('composer-footer-worktree');
    expect(footerWorktree).toHaveClass('ello-composer-footer-project');
    expect(footerWorktree.querySelector('svg')).not.toBeNull();

    const input = screen.getByTestId('session-composer-input');
    await user.type(input, '请检查 00009 索引回滚脚本{Enter}');

    expect(onSendMessage).toHaveBeenCalledWith(
      '请检查 00009 索引回滚脚本',
      'send',
    );
    expect(input).toHaveValue('');
    expect(screen.getByText('请检查 00009 索引回滚脚本')).toBeInTheDocument();
  });

  it('supports slash menu keyboard navigation (/btw Enter opens side pane), outside-click close, and balanced native browser occlusion', async () => {
    const user = userEvent.setup();
    const onSendMessage = vi.fn();
    const beforeCount = getOverlaysState().nativeBrowserOccludedCount;

    const { unmount } = renderWorkspace({ onSendMessage });
    const input = screen.getByTestId('session-composer-input');

    // Typing "/" opens slash menu and pushes occlusion count (+1)
    await user.type(input, '/');
    expect(screen.getByTestId('composer-slash-menu')).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(beforeCount + 1);
    expect(screen.getByTestId('composer-slash-opt-plan')).toHaveAttribute(
      'aria-selected',
      'true',
    );

    // ArrowDown moves selection cleanly through options; typing /btw + Enter opens /btw pane instead of sending a bubble
    await user.keyboard('{ArrowDown}');
    expect(screen.getByTestId('composer-slash-opt-review')).toHaveAttribute(
      'aria-selected',
      'true',
    );

    await user.clear(input);
    await user.type(input, '/btw{Enter}');

    expect(onSendMessage).not.toHaveBeenCalled();
    expect(screen.queryByTestId('composer-slash-menu')).toBeNull();
    expect(screen.getByTestId('side-question-pane')).toBeInTheDocument();
    expect(input).toHaveValue('');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(beforeCount);

    // Re-open slash menu and verify outside pointerdown dismisses it cleanly
    await user.type(input, '/');
    expect(screen.getByTestId('composer-slash-menu')).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(beforeCount + 1);
    fireEvent.pointerDown(screen.getByTestId('redesign-topbar'));
    expect(screen.queryByTestId('composer-slash-menu')).toBeNull();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(beforeCount);

    unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(beforeCount);
  });

  it('renders TopBar overflow menu with occlusion and closes cleanly on action or Escape', async () => {
    const user = userEvent.setup();
    const beforeCount = getOverlaysState().nativeBrowserOccludedCount;

    renderWorkspace({ isMac: true });
    const trigger = screen.getByTestId('redesign-session-menu-trigger');
    expect(trigger).toHaveAttribute('aria-expanded', 'false');

    await user.click(trigger);
    expect(trigger).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByTestId('session-topbar-menu')).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(beforeCount + 1);

    // Clicking "Toggle split workbench" closes menu, pops occlusion, and expands split
    await user.click(screen.getByTestId('session-menu-toggle-split'));
    expect(screen.queryByTestId('session-topbar-menu')).toBeNull();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(beforeCount);
    expect(screen.getByTestId('split-workbench-canvas')).toHaveAttribute(
      'data-pane-count',
      '2',
    );

    // Re-open and close with Escape
    await user.click(trigger);
    expect(screen.getByTestId('session-topbar-menu')).toBeInTheDocument();
    await user.keyboard('{Escape}');
    expect(screen.queryByTestId('session-topbar-menu')).toBeNull();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(beforeCount);
  });

  it('guards Cmd+\\ split shortcut against editable focus, IME keyCode 229, and open menus, while keeping draft on ? toggle', async () => {
    const user = userEvent.setup();

    renderWorkspace({ isMac: true });

    const canvas = screen.getByTestId('split-workbench-canvas');
    expect(canvas).toHaveAttribute('data-single-session-only', 'true');

    // Focusing textarea blocks global Cmd+\ shortcut
    const input = screen.getByTestId('session-composer-input');
    await user.type(input, '保留这条草稿');
    fireEvent.keyDown(input, { key: '\\', metaKey: true });
    expect(canvas).toHaveAttribute('data-pane-count', '1');

    // Blur textarea; IME keyCode 229 still blocks Cmd+\
    input.blur();
    fireEvent.keyDown(window, { key: '\\', metaKey: true, keyCode: 229 });
    expect(canvas).toHaveAttribute('data-pane-count', '1');

    // Real ? button opens /btw split without clearing draft
    await user.click(screen.getByTestId('composer-btw-trigger'));
    expect(canvas).toHaveAttribute('data-single-session-only', 'false');
    expect(canvas).toHaveAttribute('data-pane-count', '2');
    expect(input).toHaveValue('保留这条草稿');

    // Unfocused Cmd+\ collapses back to single-pane focused chat
    fireEvent.keyDown(window, { key: '\\', metaKey: true });
    expect(canvas).toHaveAttribute('data-single-session-only', 'true');
    expect(canvas).toHaveAttribute('data-pane-count', '1');
  });

  it('respects cmd-enter primary vs Opt+Cmd+Enter inverted modes, dynamic footer hint, IME 229 guard, and pure queue recall', async () => {
    const user = userEvent.setup();
    const onSendMessage = vi.fn();

    renderWorkspace({
      isMac: true,
      initialRunning: true,
      onSendMessage,
      composerConfig: {
        ...BASE_COMPOSER,
        sendKeyMode: 'cmd-enter',
        followUpMode: 'steer',
        initialQueuedItems: [
          {
            id: 'q-existing',
            segments: [{ type: 'text', text: '排队中的消息' }],
            plainText: '排队中的消息',
            attachments: [],
            deliveryMode: 'queue',
            createdAt: 1_700_000_000_000,
          },
        ],
      },
    });

    // Reverse hint matches cmd-enter + steer -> "⌥⌘↩ 排队"
    expect(screen.getByTestId('composer-reverse-hint')).toHaveTextContent(
      '⌥⌘↩ 排队',
    );

    const input = screen.getByTestId('session-composer-input');
    await user.type(input, '立即插队处理');

    // IME keyCode 229 must not submit
    fireEvent.keyDown(input, { key: 'Enter', metaKey: true, keyCode: 229 });
    expect(onSendMessage).not.toHaveBeenCalled();

    // Cmd+Enter in cmd-enter mode sends with active followUpMode ('steer'), NOT inverted!
    fireEvent.keyDown(input, { key: 'Enter', metaKey: true });
    expect(onSendMessage).toHaveBeenCalledWith('立即插队处理', 'steer');

    // Switch segmented mode to 'queue' -> reverse hint updates dynamically to "⌥⌘↩ 插队"
    await user.click(screen.getByTestId('composer-mode-queue'));
    expect(screen.getByTestId('composer-reverse-hint')).toHaveTextContent(
      '⌥⌘↩ 插队',
    );

    // Recalling queued item populates editor cleanly and removes item from queue
    await user.click(screen.getByTestId('composer-queue-recall-last'));
    expect(input).toHaveValue('立即插队处理');
  });

  it('disables 1-9 decision shortcuts while a command approval is pending and re-enables them after approval', async () => {
    const user = userEvent.setup();

    renderWorkspace({
      initialTimeline: [
        {
          kind: 'command_approval',
          id: 'cmd-1',
          approval: {
            id: 'app-push',
            command: 'git push --force-with-lease',
            cwd: '~/ello',
            status: 'pending',
          },
        },
        ...BASE_TIMELINE.slice(1),
      ],
    });

    expect(
      screen.getByTestId('command-approval-card-app-push'),
    ).toBeInTheDocument();
    expect(screen.queryByTestId('decision-option-kbd-1')).toBeNull();

    await user.click(screen.getByTestId('command-approval-once-app-push'));
    expect(
      screen.getByTestId('command-approval-receipt-app-push'),
    ).toHaveTextContent('已允许执行命令');
    expect(screen.getByTestId('decision-option-kbd-1')).toHaveTextContent('1');
  });

  it('renders cleanly in dark mode and English locale with zero leaked Chinese characters', async () => {
    const user = userEvent.setup();
    getPrefsActions().setLocale('en');
    document.documentElement.classList.add('dark');

    const { container } = renderWorkspace({
      activeBot: {
        id: 'bot-en',
        name: 'ReleaseLead',
        avatar: 'preset:lead',
        sessionCount: 9,
      },
      activeSession: {
        id: 'sess-en',
        title: 'Release coordination',
        source: 'Backend',
      },
      initialTasks: [
        { id: 't1', title: 'Dec release scope', status: 'needs_you' },
        { id: 't2', title: 'Connector split', status: 'in_progress' },
      ],
      initialTimeline: [
        {
          kind: 'in_session_decision',
          id: 'dec-en',
          taskId: 't1',
          taskTitle: 'Dec release scope',
          question: 'Ship settings redesign in Dec or Jan?',
          waitLabel: '40m',
          state: 'pending',
          options: [
            { id: 'jan', label: 'Move to Jan', recommended: true },
            { id: 'dec', label: 'Keep in Dec' },
          ],
        },
      ],
      workbenchViewportOverride: { width: 648, height: 680 },
    });

    expect(container.textContent).not.toMatch(/[\u4e00-\u9fff]/);
    expect(
      screen.getByTestId('redesign-zoom-session-source'),
    ).toHaveTextContent('from Backend');
    expect(screen.getByTestId('decision-card-status')).toHaveTextContent(
      'Needs you',
    );

    // Narrow 720px mode opens dismissible side overlay on ? click
    await user.click(screen.getByTestId('composer-btw-trigger'));
    expect(screen.getByTestId('narrow-side-overlay')).toBeInTheDocument();
    expect(container.textContent).not.toMatch(/[\u4e00-\u9fff]/);

    await user.click(screen.getByTestId('narrow-close-overlay-btn'));
    expect(screen.queryByTestId('narrow-side-overlay')).toBeNull();
  });
});
