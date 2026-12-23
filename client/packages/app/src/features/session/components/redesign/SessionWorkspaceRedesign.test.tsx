import { render, screen, within } from '@testing-library/react';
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
    content:
      '[work_item_ask_answered item="wi-00009" question="00009 迁移脚本是否先合入？" answer="先合入 dev"]',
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

    // Raw [work_item_ask_answered] is normalized into borderless receipt, never a user bubble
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

  it('keeps Composer 100% pure without embedded decision cards and appends new user message on submit', async () => {
    const user = userEvent.setup();
    const onSendMessage = vi.fn();

    renderWorkspace({ onSendMessage });

    const composer = screen.getByTestId('session-workspace-composer');
    expect(
      within(composer).queryByTestId('in-session-decision-card'),
    ).toBeNull();
    expect(within(composer).queryByTestId('decision-input-block')).toBeNull();
    expect(within(composer).queryByRole('switch')).toBeNull();

    const input = screen.getByTestId('session-composer-input');
    await user.type(input, '请检查 00009 索引回滚脚本{Enter}');

    expect(onSendMessage).toHaveBeenCalledWith(
      '请检查 00009 索引回滚脚本',
      'send',
    );
    expect(input).toHaveValue('');
    expect(screen.getByText('请检查 00009 索引回滚脚本')).toBeInTheDocument();
  });

  it('toggles single-pane and split workbench via ? button and Cmd+\\ without clearing Composer draft', async () => {
    const user = userEvent.setup();

    renderWorkspace({ isMac: true });

    const canvas = screen.getByTestId('split-workbench-canvas');
    expect(canvas).toHaveAttribute('data-single-session-only', 'true');
    expect(canvas).toHaveAttribute('data-pane-count', '1');

    // Draft in main composer survives opening /btw split pane
    const input = screen.getByTestId('session-composer-input');
    await user.type(input, '保留这条草稿');
    await user.click(screen.getByTestId('composer-btw-trigger'));

    expect(canvas).toHaveAttribute('data-single-session-only', 'false');
    expect(canvas).toHaveAttribute('data-pane-count', '2');
    expect(screen.getByTestId('side-question-pane')).toBeInTheDocument();
    expect(input).toHaveValue('保留这条草稿');

    // Cmd+\ collapses back to single-pane focused chat
    await user.keyboard('{Meta>}\\{/Meta}');
    expect(canvas).toHaveAttribute('data-single-session-only', 'true');
    expect(canvas).toHaveAttribute('data-pane-count', '1');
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

    // Pending command approval hides 1-9 keycaps on coexisting decision card
    expect(
      screen.getByTestId('command-approval-card-app-push'),
    ).toBeInTheDocument();
    expect(screen.queryByTestId('decision-option-kbd-1')).toBeNull();

    // Resolving command approval converges approval receipt and restores 1-9 keycaps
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
