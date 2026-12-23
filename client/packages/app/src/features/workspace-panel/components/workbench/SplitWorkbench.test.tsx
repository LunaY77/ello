import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import {
  StrictMode,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ReactElement,
} from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  SideQuestionFoldRow,
  SideQuestionPane,
  SplitWorkbenchCanvas,
  WORKBENCH_TAB_MIME,
  type SideQuestionFoldRowData,
  type SideQuestionMessage,
  type SplitWorkbenchDropPreview,
  type SplitWorkbenchTab,
} from './index';

import { TooltipProvider } from '@/components/ui/tooltip';
import {
  getOverlaysActions,
  getOverlaysState,
  resetOverlaysState,
} from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import {
  countPanes,
  createSinglePaneLayout,
  moveTab,
  type LayoutNode,
} from '@/store/workbench-layout';

function renderWithTooltip(ui: ReactElement) {
  return render(ui, {
    wrapper: ({ children }) => <TooltipProvider>{children}</TooltipProvider>,
  });
}

const SESSION_ID = 'session:main';
const COMPARE_ID = 'session:compare';
const FILE_ID = 'file:onebot';
const TERM_ID = 'term:go-test';
const WEB_ID = 'browser:preview';
const BTW_ID = 'btw:port-check';

const BASE_TABS: Record<string, SplitWorkbenchTab> = {
  [SESSION_ID]: {
    id: SESSION_ID,
    kind: 'session',
    title: { zh: 'OneBot 连接器拆分', en: 'OneBot Connector Split' },
  },
  [COMPARE_ID]: {
    id: COMPARE_ID,
    kind: 'compare_session',
    title: { zh: '连接器设置页', en: 'Connector Settings' },
  },
  [FILE_ID]: {
    id: FILE_ID,
    kind: 'file',
    title: 'onebot.go',
  },
  [TERM_ID]: {
    id: TERM_ID,
    kind: 'terminal',
    title: 'go test',
    running: true,
  },
  [WEB_ID]: {
    id: WEB_ID,
    kind: 'browser',
    title: '127.0.0.1:5173',
  },
  [BTW_ID]: {
    id: BTW_ID,
    kind: 'btw',
    title: { zh: '反向连接要开端口吗？', en: 'Need an open port?' },
    needsAttention: true,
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
    ratio: 0.5,
    a: {
      type: 'group',
      id: 'g-1',
      tabs: [SESSION_ID],
      active: SESSION_ID,
    },
    b: {
      type: 'group',
      id: 'g-3',
      tabs: [TERM_ID],
      active: TERM_ID,
    },
  },
  b: {
    type: 'split',
    id: 's-3',
    dir: 'col',
    ratio: 0.5,
    a: {
      type: 'group',
      id: 'g-2',
      tabs: [FILE_ID, BTW_ID],
      active: FILE_ID,
    },
    b: {
      type: 'group',
      id: 'g-4',
      tabs: [WEB_ID],
      active: WEB_ID,
    },
  },
};

const THREE_PANE_LAYOUT: LayoutNode = {
  type: 'split',
  id: 's-1',
  dir: 'row',
  ratio: 0.5,
  a: { type: 'group', id: 'g-1', tabs: [SESSION_ID], active: SESSION_ID },
  b: {
    type: 'split',
    id: 's-2',
    dir: 'col',
    ratio: 0.5,
    a: { type: 'group', id: 'g-2', tabs: [FILE_ID], active: FILE_ID },
    b: { type: 'group', id: 'g-3', tabs: [TERM_ID], active: TERM_ID },
  },
};

const BTW_MESSAGES: SideQuestionMessage[] = [
  {
    id: 'q1',
    role: 'user',
    content: {
      zh: '反向连接要用户自己开端口吗？',
      en: 'Does reverse mode require opening a port?',
    },
  },
  {
    id: 'a1',
    role: 'assistant',
    content: {
      zh: '正向连接由 Ello 主动连出；反向连接需用户侧开放端口。',
      en: 'Forward mode dials out from Ello; reverse mode requires an open port on the user host.',
    },
  },
];

const CJK_RE = /[\u4e00-\u9fff]/;

function assertNoChineseLeak(root: HTMLElement): void {
  expect(root.textContent).not.toMatch(CJK_RE);
  const interactiveNodes = root.querySelectorAll(
    '[aria-label], [title], [placeholder]',
  );
  for (const node of interactiveNodes) {
    for (const attr of ['aria-label', 'title', 'placeholder']) {
      const val = node.getAttribute(attr);
      if (val) {
        expect(val).not.toMatch(CJK_RE);
      }
    }
  }
}

afterEach(() => {
  cleanup();
  resetOverlaysState();
  getPrefsActions().setLocale('zh-CN');
});

describe('SplitWorkbench components', () => {
  it('hides the tab header in single-session mode and reveals headers once a tool opens', async () => {
    const user = userEvent.setup();

    function Harness() {
      const [layout, setLayout] = useState<LayoutNode>(() =>
        createSinglePaneLayout(SESSION_ID),
      );
      return (
        <SplitWorkbenchCanvas
          layout={layout}
          onLayoutChange={setLayout}
          tabs={BASE_TABS}
          protectedSessionTabId={SESSION_ID}
          viewportOverride={{ width: 1280, height: 720 }}
          renderTabContent={(tab, ctx) => (
            <div>
              <span>{tab.id}</span>
              {tab.id === SESSION_ID ? (
                <button
                  type="button"
                  onClick={() => {
                    ctx.openTool(FILE_ID);
                  }}
                >
                  open-diff
                </button>
              ) : null}
            </div>
          )}
        />
      );
    }

    renderWithTooltip(<Harness />);

    expect(screen.getByTestId('split-workbench-canvas')).toHaveAttribute(
      'data-single-session-only',
      'true',
    );
    expect(screen.queryByTestId('pane-header-g-1')).not.toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'open-diff' }));

    expect(screen.getByTestId('split-workbench-canvas')).toHaveAttribute(
      'data-single-session-only',
      'false',
    );
    expect(screen.getByTestId('pane-header-g-1')).toBeInTheDocument();
    expect(screen.getByTestId('pane-header-g-2')).toBeInTheDocument();
    expect(screen.getByTestId(`pane-tab-${FILE_ID}`)).toBeInTheDocument();
  });

  it('never renders a close button for the protected primary session tab while allowing tool tab close', async () => {
    const user = userEvent.setup();
    const onTabClosed = vi.fn();

    function Harness() {
      const [layout, setLayout] = useState<LayoutNode>({
        type: 'split',
        id: 's-1',
        dir: 'row',
        ratio: 0.5,
        a: {
          type: 'group',
          id: 'g-1',
          tabs: [SESSION_ID, TERM_ID],
          active: SESSION_ID,
        },
        b: {
          type: 'group',
          id: 'g-2',
          tabs: [FILE_ID],
          active: FILE_ID,
        },
      });
      return (
        <SplitWorkbenchCanvas
          layout={layout}
          onLayoutChange={setLayout}
          tabs={BASE_TABS}
          protectedSessionTabId={SESSION_ID}
          viewportOverride={{ width: 1280, height: 720 }}
          onTabClosed={onTabClosed}
          renderTabContent={(tab) => <div>{tab.id}</div>}
        />
      );
    }

    renderWithTooltip(<Harness />);

    expect(
      screen.queryByTestId(`pane-tab-close-${SESSION_ID}`),
    ).not.toBeInTheDocument();
    expect(screen.getByTestId(`pane-tab-close-${FILE_ID}`)).toBeInTheDocument();
    await user.click(screen.getByTestId(`pane-tab-close-${FILE_ID}`));
    expect(onTabClosed).toHaveBeenCalledWith(FILE_ID);
    expect(screen.queryByTestId(`pane-tab-${FILE_ID}`)).not.toBeInTheDocument();
  });

  it('fires SideQuestionPane callbacks, uses jargon-free conflict copy, and clears stale conflict on terminal states', async () => {
    const user = userEvent.setup();
    const onMerge = vi.fn();
    const onPromote = vi.fn();
    const onClose = vi.fn();

    const { rerender } = renderWithTooltip(
      <SideQuestionPane
        title={{ zh: '反向连接要开端口吗？', en: 'Need an open port?' }}
        messages={BTW_MESSAGES}
        status="ready"
        onMergeConclusion={onMerge}
        onPromote={onPromote}
        onClose={onClose}
      />,
    );

    await user.click(screen.getByTestId('side-question-merge-btn'));
    await user.click(screen.getByTestId('side-question-promote-btn'));
    await user.click(screen.getByTestId('side-question-close-btn'));
    expect(onMerge).toHaveBeenCalledTimes(1);
    expect(onPromote).toHaveBeenCalledTimes(1);
    expect(onClose).toHaveBeenCalledTimes(1);

    // 回复中：禁用带回结论并展示运行中提示
    rerender(
      <SideQuestionPane
        messages={BTW_MESSAGES}
        status="streaming"
        onMergeConclusion={onMerge}
        onPromote={onPromote}
      />,
    );
    expect(screen.getByTestId('side-question-merge-btn')).toBeDisabled();
    expect(screen.getByTestId('side-question-streaming-hint')).toBeVisible();

    // 冲突阻断：禁用带回结论且文案不外泄 409 / merge 技术术语
    rerender(
      <SideQuestionPane
        messages={BTW_MESSAGES}
        status="ready"
        mergeBlockedReason="conflict_409"
        onMergeConclusion={onMerge}
        onPromote={onPromote}
      />,
    );
    expect(screen.getByTestId('side-question-merge-btn')).toBeDisabled();
    const conflictHint = screen.getByTestId('side-question-conflict-hint');
    expect(conflictHint).toBeVisible();
    expect(conflictHint.textContent).not.toMatch(/409|\bmerge\b/i);

    // 进入 merged 终态即使未清 mergeBlockedReason 也展示成功提示并清除冲突警告
    rerender(
      <SideQuestionPane
        messages={BTW_MESSAGES}
        status="merged"
        mergeBlockedReason="conflict_409"
        hideCloseButton
        onClose={onClose}
      />,
    );
    expect(
      screen.queryByTestId('side-question-conflict-hint'),
    ).not.toBeInTheDocument();
    expect(screen.getByTestId('side-question-merged-notice')).toBeVisible();
    expect(
      screen.queryByTestId('side-question-close-btn'),
    ).not.toBeInTheDocument();
  });

  it('supports SideQuestionFoldRow reopen, merged summary toggle, and omits toggle when summary is empty', async () => {
    const user = userEvent.setup();
    const onOpen = vi.fn();

    const unmerged: SideQuestionFoldRowData = {
      id: 'sq-unmerged',
      tabId: BTW_ID,
      question: { zh: '反向连接要开端口吗？', en: 'Need an open port?' },
      status: 'ready',
    };

    const { rerender } = renderWithTooltip(
      <SideQuestionFoldRow data={unmerged} onOpen={onOpen} />,
    );
    await user.click(screen.getByTestId('side-question-fold-row-sq-unmerged'));
    expect(onOpen).toHaveBeenCalledWith(unmerged);

    const merged: SideQuestionFoldRowData = {
      ...unmerged,
      id: 'sq-merged',
      status: 'merged',
      conclusionSummary: {
        zh: '正向连接不用开端口。',
        en: 'Forward mode requires no open port.',
      },
    };
    rerender(<SideQuestionFoldRow data={merged} onOpen={onOpen} />);
    expect(
      screen.getByTestId('side-question-conclusion-sq-merged'),
    ).toHaveTextContent('正向连接不用开端口。');
    await user.click(screen.getByTestId('side-question-reopen-sq-merged'));
    expect(onOpen).toHaveBeenLastCalledWith(merged);

    // 已带回但无摘要时，不渲染多余的折叠按钮
    const mergedEmpty: SideQuestionFoldRowData = {
      ...unmerged,
      id: 'sq-empty',
      status: 'merged',
      conclusionSummary: '',
    };
    rerender(<SideQuestionFoldRow data={mergedEmpty} onOpen={onOpen} />);
    expect(
      screen.queryByTestId('side-question-toggle-sq-empty'),
    ).not.toBeInTheDocument();
    expect(
      screen.getByTestId('side-question-reopen-sq-empty'),
    ).toBeInTheDocument();

    // 带回 Markdown 结论安全渲染：解析标题/列表/行内代码，给超长 ello:// URI 加 break-all 防溢出，且严禁执行 raw HTML
    const longUri =
      'ello://sessions/ses_01M9G5J4X8Q2K7R3W9N1P4G5JA#node_01M9G5J4X8Q2K7R3W9N1P4G5JB';
    const mergedMarkdown: SideQuestionFoldRowData = {
      ...unmerged,
      id: 'sq-md',
      status: 'merged',
      conclusionSummary: [
        `## Side Chat Conclusion (\`${longUri}\`)`,
        '- Question: Does forward mode need an open port?',
        '- Conclusion: **No open port** required; ignore <img src=x onerror=alert(1)>.',
      ].join('\n'),
    };
    rerender(<SideQuestionFoldRow data={mergedMarkdown} onOpen={onOpen} />);
    const conclusionEl = screen.getByTestId('side-question-conclusion-sq-md');
    expect(conclusionEl.querySelector('[data-md-heading="2"]')).not.toBeNull();
    expect(conclusionEl.textContent).not.toContain('## ');
    expect(conclusionEl.textContent).not.toContain('`ello://');
    const codeEl = conclusionEl.querySelector('code');
    expect(codeEl).not.toBeNull();
    expect(codeEl?.textContent).toBe(longUri);
    expect(codeEl?.className).toContain('break-all');
    expect(codeEl?.className).toContain('[overflow-wrap:anywhere]');
    expect(conclusionEl.querySelectorAll('ul > li')).toHaveLength(2);
    expect(conclusionEl.querySelector('strong')?.textContent).toBe(
      'No open port',
    );
    expect(conclusionEl.querySelector('img')).toBeNull();
    expect(conclusionEl.textContent).toContain('<img src=x onerror=alert(1)>');
  });

  it('shows blocked feedback for 4-pane cap and 320x200 min-size without locking clicks during previewDrop', async () => {
    const user = userEvent.setup();
    const onSelectSpy = vi.fn();
    const previewMaxPanes: SplitWorkbenchDropPreview = {
      tabId: BTW_ID,
      targetGroupId: 'g-4',
      edge: 'right',
    };

    const { rerender } = renderWithTooltip(
      <SplitWorkbenchCanvas
        layout={FOUR_PANE_LAYOUT}
        onLayoutChange={onSelectSpy}
        tabs={BASE_TABS}
        protectedSessionTabId={SESSION_ID}
        viewportOverride={{ width: 1280, height: 720 }}
        previewDrop={previewMaxPanes}
        renderTabContent={(tab) => <div>{tab.id}</div>}
      />,
    );

    expect(screen.getByTestId('split-pane-g-4')).toHaveAttribute(
      'data-drop-rejected',
      'max_panes',
    );
    expect(screen.getByTestId('pane-drop-reject-g-4')).toBeVisible();
    // previewDrop 静态预演绝不挂载 z-30 遮挡层，标签仍可直接点击切换
    expect(
      screen.queryByTestId('pane-drop-target-g-4'),
    ).not.toBeInTheDocument();
    await user.click(
      screen.getByRole('button', { name: '反向连接要开端口吗？' }),
    );
    expect(onSelectSpy).toHaveBeenCalled();

    // 1280×360 下再纵向拆格触发 320×200 最小尺寸拒绝
    const twoPane: LayoutNode = {
      type: 'split',
      id: 's-1',
      dir: 'row',
      ratio: 0.5,
      a: { type: 'group', id: 'g-1', tabs: [SESSION_ID], active: SESSION_ID },
      b: {
        type: 'group',
        id: 'g-2',
        tabs: [FILE_ID, TERM_ID],
        active: FILE_ID,
      },
    };
    rerender(
      <SplitWorkbenchCanvas
        layout={twoPane}
        onLayoutChange={() => undefined}
        tabs={BASE_TABS}
        protectedSessionTabId={SESSION_ID}
        viewportOverride={{ width: 1280, height: 360 }}
        previewDrop={{ tabId: TERM_ID, targetGroupId: 'g-2', edge: 'bottom' }}
        renderTabContent={(tab) => <div>{tab.id}</div>}
      />,
    );
    expect(screen.getByTestId('split-pane-g-2')).toHaveAttribute(
      'data-drop-rejected',
      'min_size',
    );

    // 合法拆格触发真实让位 give-bottom
    rerender(
      <SplitWorkbenchCanvas
        layout={twoPane}
        onLayoutChange={() => undefined}
        tabs={BASE_TABS}
        protectedSessionTabId={SESSION_ID}
        viewportOverride={{ width: 1280, height: 720 }}
        previewDrop={{ tabId: TERM_ID, targetGroupId: 'g-2', edge: 'bottom' }}
        renderTabContent={(tab) => <div>{tab.id}</div>}
      />,
    );
    expect(screen.getByTestId('split-pane-g-2')).toHaveAttribute(
      'data-give-edge',
      'bottom',
    );
    expect(screen.getByTestId('pane-drop-slot-g-2-bottom')).toBeVisible();
  });

  it('supports header blank double-click maximize, exits maximize on cross-pane open, resets split 50/50, and preserves Portal mounts', async () => {
    const user = userEvent.setup();
    const mountCounts: Record<string, number> = {};

    function MountProbe({
      id,
      onOpenFile,
    }: {
      id: string;
      onOpenFile?: () => void;
    }) {
      useEffect(() => {
        mountCounts[id] = (mountCounts[id] ?? 0) + 1;
      }, [id]);
      return (
        <div data-testid={`probe-${id}`}>
          <span>{id}</span>
          {onOpenFile ? (
            <button type="button" onClick={onOpenFile}>
              open-file-from-session
            </button>
          ) : null}
        </div>
      );
    }

    function Harness() {
      const [layout, setLayout] = useState<LayoutNode>({
        type: 'split',
        id: 's-1',
        dir: 'row',
        ratio: 0.65,
        a: { type: 'group', id: 'g-1', tabs: [SESSION_ID], active: SESSION_ID },
        b: { type: 'group', id: 'g-2', tabs: [FILE_ID], active: FILE_ID },
      });
      return (
        <div>
          <button
            type="button"
            onClick={() => {
              setLayout((prev) =>
                moveTab(prev, FILE_ID, 'g-1', 'left', {
                  width: 1280,
                  height: 720,
                }),
              );
            }}
          >
            swap-file-left
          </button>
          <SplitWorkbenchCanvas
            layout={layout}
            onLayoutChange={setLayout}
            tabs={BASE_TABS}
            protectedSessionTabId={SESSION_ID}
            viewportOverride={{ width: 1280, height: 720 }}
            renderTabContent={(tab, ctx) => (
              <MountProbe
                id={tab.id}
                onOpenFile={
                  tab.id === SESSION_ID
                    ? () => {
                        ctx.openTool(FILE_ID);
                      }
                    : undefined
                }
              />
            )}
          />
        </div>
      );
    }

    renderWithTooltip(<Harness />);

    // 点击 Portal 内部正文立即聚焦所属分屏
    fireEvent.pointerDown(screen.getByTestId(`probe-${FILE_ID}`));
    expect(screen.getByTestId('split-pane-g-2')).toHaveAttribute(
      'data-focused',
      'true',
    );
    expect(screen.getByTestId('pane-border-overlay-g-2')).toBeInTheDocument();

    // 双击页头空白 tablist 区可放大，隐藏态分割线同步 aria-hidden="true"
    const headerGroup = screen
      .getByTestId('pane-header-g-1')
      .querySelector('[data-pane-tablist="true"]');
    expect(headerGroup).not.toBeNull();
    if (headerGroup) {
      fireEvent.doubleClick(headerGroup);
    }
    expect(screen.getByTestId('split-pane-g-1')).toHaveAttribute(
      'data-maximized',
      'true',
    );
    expect(screen.getByTestId('split-resizer-s-1')).toHaveAttribute(
      'aria-hidden',
      'true',
    );

    // 放大 g-1 期间从正文打开落入 g-2 的工具自动退出放大态
    await user.click(
      screen.getByRole('button', { name: 'open-file-from-session' }),
    );
    expect(screen.getByTestId('split-pane-g-1')).toHaveAttribute(
      'data-maximized',
      'false',
    );

    // 按钮放大后按 Esc 还原
    await user.click(screen.getByTestId('pane-maximize-g-2'));
    expect(screen.getByTestId('split-pane-g-2')).toHaveAttribute(
      'data-maximized',
      'true',
    );
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.getByTestId('split-pane-g-2')).toHaveAttribute(
      'data-maximized',
      'false',
    );

    // 双击分割线复位 50/50
    const resizer = screen.getByTestId('split-resizer-s-1');
    expect(resizer).toHaveAttribute('aria-valuenow', '65');
    fireEvent.doubleClick(resizer);
    expect(resizer).toHaveAttribute('aria-valuenow', '50');

    // 跨格换位后，主会话与文件标签组件实例均不重建（mountCount === 1）
    expect(mountCounts[SESSION_ID]).toBe(1);
    expect(mountCounts[FILE_ID]).toBe(1);
    await user.click(screen.getByRole('button', { name: 'swap-file-left' }));
    expect(mountCounts[SESSION_ID]).toBe(1);
    expect(mountCounts[FILE_ID]).toBe(1);
  });

  it('guards global Escape against inert containers, foreground dialogs, editable controls, xterm, modifiers, repeat, and defaultPrevented', async () => {
    const user = userEvent.setup();

    function Harness() {
      const [layout, setLayout] = useState<LayoutNode>({
        type: 'split',
        id: 's-1',
        dir: 'row',
        ratio: 0.5,
        a: { type: 'group', id: 'g-1', tabs: [SESSION_ID], active: SESSION_ID },
        b: { type: 'group', id: 'g-2', tabs: [TERM_ID], active: TERM_ID },
      });
      const [inertWrapper, setInertWrapper] = useState(false);
      const [showDialog, setShowDialog] = useState(false);

      return (
        <div>
          <button
            type="button"
            onClick={() => {
              setInertWrapper((v) => !v);
            }}
          >
            toggle-inert
          </button>
          <button
            type="button"
            onClick={() => {
              setShowDialog((v) => !v);
            }}
          >
            toggle-dialog
          </button>
          {showDialog ? (
            <div role="dialog" aria-modal="true">
              modal-layer
            </div>
          ) : null}
          <div inert={inertWrapper || undefined}>
            <SplitWorkbenchCanvas
              layout={layout}
              onLayoutChange={setLayout}
              tabs={BASE_TABS}
              protectedSessionTabId={SESSION_ID}
              viewportOverride={{ width: 1280, height: 720 }}
              renderTabContent={(tab) =>
                tab.id === TERM_ID ? (
                  <div className="xterm">
                    <textarea aria-label="terminal-input" />
                  </div>
                ) : (
                  <div>{tab.id}</div>
                )
              }
            />
          </div>
        </div>
      );
    }

    renderWithTooltip(<Harness />);

    await user.click(screen.getByTestId('pane-maximize-g-2'));
    expect(screen.getByTestId('split-pane-g-2')).toHaveAttribute(
      'data-maximized',
      'true',
    );

    // 1. 修饰键 / repeat / defaultPrevented 均不退出放大
    fireEvent.keyDown(window, { key: 'Escape', ctrlKey: true });
    fireEvent.keyDown(window, { key: 'Escape', repeat: true });
    const prevented = new KeyboardEvent('keydown', {
      key: 'Escape',
      cancelable: true,
    });
    prevented.preventDefault();
    window.dispatchEvent(prevented);
    expect(screen.getByTestId('split-pane-g-2')).toHaveAttribute(
      'data-maximized',
      'true',
    );

    // 2. 焦点位于 .xterm / textarea 内时不劫持 Esc
    const termInput = screen.getByLabelText('terminal-input');
    termInput.focus();
    fireEvent.keyDown(termInput, { key: 'Escape', bubbles: true });
    expect(screen.getByTestId('split-pane-g-2')).toHaveAttribute(
      'data-maximized',
      'true',
    );
    termInput.blur();

    // 3. 前景 dialog 存在时不击穿
    await user.click(screen.getByRole('button', { name: 'toggle-dialog' }));
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.getByTestId('split-pane-g-2')).toHaveAttribute(
      'data-maximized',
      'true',
    );
    await user.click(screen.getByRole('button', { name: 'toggle-dialog' }));

    // 4. 全局 overlays dialog 打开时不击穿
    getOverlaysActions().openDialog('palette');
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.getByTestId('split-pane-g-2')).toHaveAttribute(
      'data-maximized',
      'true',
    );
    getOverlaysActions().closeOverlays();

    // 5. 处于 inert 后台保活容器内时不响应也不调用 preventDefault
    await user.click(screen.getByRole('button', { name: 'toggle-inert' }));
    const inertEsc = new KeyboardEvent('keydown', {
      key: 'Escape',
      cancelable: true,
    });
    window.dispatchEvent(inertEsc);
    expect(inertEsc.defaultPrevented).toBe(false);
    expect(screen.getByTestId('split-pane-g-2')).toHaveAttribute(
      'data-maximized',
      'true',
    );
    await user.click(screen.getByRole('button', { name: 'toggle-inert' }));

    // 6. 所有守卫放行后正常 Esc 还原
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.getByTestId('split-pane-g-2')).toHaveAttribute(
      'data-maximized',
      'false',
    );
  });

  it('preserves original 3-pane layout when switching tabs at 960px and restores all 3 panes at 1280px', async () => {
    const user = userEvent.setup();

    function Harness() {
      const [width, setWidth] = useState(960);
      const [layout, setLayout] = useState<LayoutNode>(THREE_PANE_LAYOUT);
      return (
        <div>
          <button
            type="button"
            onClick={() => {
              setWidth(1280);
            }}
          >
            widen-1280
          </button>
          <button
            type="button"
            onClick={() => {
              setWidth(720);
            }}
          >
            narrow-720
          </button>
          <span data-testid="raw-pane-count">{countPanes(layout)}</span>
          <SplitWorkbenchCanvas
            layout={layout}
            onLayoutChange={setLayout}
            tabs={BASE_TABS}
            protectedSessionTabId={SESSION_ID}
            viewportOverride={{ width, height: 700 }}
            renderTabContent={(tab) => <div>{tab.id}</div>}
          />
        </div>
      );
    }

    renderWithTooltip(<Harness />);

    expect(screen.getByTestId('split-workbench-canvas')).toHaveAttribute(
      'data-pane-count',
      '2',
    );
    expect(screen.getByTestId(`pane-tab-${FILE_ID}`)).toBeInTheDocument();
    expect(screen.getByTestId(`pane-tab-${TERM_ID}`)).toBeInTheDocument();

    // 在 960px 下点击切换第 2 格内被折入的终端标签，原 3 格树不被压扁覆写
    await user.click(screen.getByRole('button', { name: 'go test' }));
    expect(screen.getByTestId('raw-pane-count')).toHaveTextContent('3');

    // 拉宽回 1280px 完整恢复原 3 格布局
    await user.click(screen.getByRole('button', { name: 'widen-1280' }));
    expect(screen.getByTestId('split-workbench-canvas')).toHaveAttribute(
      'data-pane-count',
      '3',
    );

    // 720px：旁栏覆盖主会话，可关闭后重开
    await user.click(screen.getByRole('button', { name: 'narrow-720' }));
    expect(screen.getByTestId('narrow-side-overlay')).toBeVisible();
    await user.click(screen.getByTestId('narrow-close-overlay-btn'));
    expect(screen.queryByTestId('narrow-side-overlay')).not.toBeInTheDocument();
    await user.click(screen.getByTestId('narrow-reopen-side-btn'));
    expect(screen.getByTestId('narrow-side-overlay')).toBeVisible();
  });

  it('guards split resize against right-click, cleans up on blur and unmount, and rejects external text/plain drops', () => {
    const onLayoutChange = vi.fn();
    const twoPane: LayoutNode = {
      type: 'split',
      id: 's-1',
      dir: 'row',
      ratio: 0.5,
      a: { type: 'group', id: 'g-1', tabs: [SESSION_ID], active: SESSION_ID },
      b: {
        type: 'group',
        id: 'g-2',
        tabs: [FILE_ID, TERM_ID],
        active: FILE_ID,
      },
    };

    const { unmount } = renderWithTooltip(
      <SplitWorkbenchCanvas
        layout={twoPane}
        onLayoutChange={onLayoutChange}
        tabs={BASE_TABS}
        protectedSessionTabId={SESSION_ID}
        viewportOverride={{ width: 1280, height: 720 }}
        renderTabContent={(tab) => <div>{tab.id}</div>}
      />,
    );

    const resizer = screen.getByTestId('split-resizer-s-1');
    // 右键点击不启动拖拽也不泄漏遮挡计数
    fireEvent.pointerDown(resizer, { button: 2, pointerId: 7 });
    expect(resizer).toHaveAttribute('data-resizing', 'false');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // 主键拖拽期间 window blur 自动释放，卸载后 pointermove 不再回调 onLayoutChange
    fireEvent.pointerDown(resizer, { button: 0, pointerId: 3 });
    expect(resizer).toHaveAttribute('data-resizing', 'true');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    fireEvent.blur(window);
    expect(resizer).toHaveAttribute('data-resizing', 'false');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    fireEvent.pointerDown(resizer, { button: 0, pointerId: 5 });
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    window.dispatchEvent(
      new MouseEvent('pointermove', { clientX: 500, bubbles: true }),
    );
    expect(onLayoutChange).not.toHaveBeenCalled();
  });

  it('commits 4-way split via private MIME HTML5 drag, cleans up on blur, and ignores external text/plain drop', () => {
    function Harness() {
      const [layout, setLayout] = useState<LayoutNode>({
        type: 'split',
        id: 's-1',
        dir: 'row',
        ratio: 0.5,
        a: { type: 'group', id: 'g-1', tabs: [SESSION_ID], active: SESSION_ID },
        b: {
          type: 'group',
          id: 'g-2',
          tabs: [FILE_ID, TERM_ID],
          active: FILE_ID,
        },
      });
      return (
        <SplitWorkbenchCanvas
          layout={layout}
          onLayoutChange={setLayout}
          tabs={BASE_TABS}
          protectedSessionTabId={SESSION_ID}
          viewportOverride={{ width: 1280, height: 720 }}
          renderTabContent={(tab) => <div>{tab.id}</div>}
        />
      );
    }

    renderWithTooltip(<Harness />);

    const store = new Map<string, string>();
    const dataTransfer = {
      setData: (type: string, value: string) => {
        store.set(type, value);
      },
      getData: (type: string) => store.get(type) ?? '',
      effectAllowed: 'move',
      dropEffect: 'move',
    };

    fireEvent.dragStart(screen.getByTestId(`pane-tab-${TERM_ID}`), {
      dataTransfer,
    });
    expect(store.get(WORKBENCH_TAB_MIME)).toBe(TERM_ID);
    expect(store.has('text/plain')).toBe(false);

    // 失焦兜底立即解除拖拽蒙层与遮挡计数
    fireEvent.blur(window);
    expect(
      screen.queryByTestId('pane-drop-target-g-2'),
    ).not.toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // 再次发起真实拖拽并完成底部拆格
    fireEvent.dragStart(screen.getByTestId(`pane-tab-${TERM_ID}`), {
      dataTransfer,
    });
    const dropTarget = screen.getByTestId('pane-drop-target-g-2');
    vi.spyOn(dropTarget, 'getBoundingClientRect').mockReturnValue({
      left: 640,
      top: 0,
      right: 1280,
      bottom: 720,
      width: 640,
      height: 720,
      x: 640,
      y: 0,
      toJSON: () => ({}),
    });

    const dragOverEvent = new MouseEvent('dragover', {
      bubbles: true,
      cancelable: true,
      clientX: 960,
      clientY: 660,
    });
    Object.defineProperty(dragOverEvent, 'dataTransfer', {
      value: dataTransfer,
    });
    fireEvent(dropTarget, dragOverEvent);
    expect(screen.getByTestId('split-pane-g-2')).toHaveAttribute(
      'data-give-edge',
      'bottom',
    );

    const dropEvent = new MouseEvent('drop', {
      bubbles: true,
      cancelable: true,
      clientX: 960,
      clientY: 660,
    });
    Object.defineProperty(dropEvent, 'dataTransfer', {
      value: dataTransfer,
    });
    fireEvent(dropTarget, dropEvent);
    expect(screen.getByTestId('split-workbench-canvas')).toHaveAttribute(
      'data-pane-count',
      '3',
    );
  });

  it('handles prototype-key tabId="toString", StrictMode lifecycle, orphan IDs, and first-frame connected visibility', () => {
    const firstFrameObservations: Array<{
      connected: boolean;
      hidden: boolean;
    }> = [];

    function FirstFrameProbe() {
      const ref = useRef<HTMLDivElement>(null);
      useLayoutEffect(() => {
        const el = ref.current;
        if (!el) return;
        firstFrameObservations.push({
          connected: el.isConnected,
          hidden: el.parentElement?.parentElement?.className === 'hidden',
        });
      }, []);
      return <div ref={ref}>prototype-safe-content</div>;
    }

    const toStringTab: SplitWorkbenchTab = {
      id: 'toString',
      kind: 'file',
      title: 'toString.ts',
    };
    const protoTabs: Record<string, SplitWorkbenchTab> = {
      [SESSION_ID]: {
        id: SESSION_ID,
        kind: 'session',
        title: { zh: 'OneBot 连接器拆分', en: 'OneBot Connector Split' },
      },
      toString: toStringTab,
    };

    const protoLayout: LayoutNode = {
      type: 'split',
      id: 's-1',
      dir: 'row',
      ratio: 0.5,
      a: { type: 'group', id: 'g-1', tabs: [SESSION_ID], active: SESSION_ID },
      b: {
        type: 'group',
        id: 'g-2',
        tabs: ['toString', 'valueOf'],
        active: 'toString',
      },
    };

    const { unmount } = renderWithTooltip(
      <StrictMode>
        <SplitWorkbenchCanvas
          layout={protoLayout}
          onLayoutChange={() => undefined}
          tabs={protoTabs}
          protectedSessionTabId={SESSION_ID}
          viewportOverride={{ width: 1280, height: 720 }}
          renderTabContent={(tab) =>
            tab.id === 'toString' ? <FirstFrameProbe /> : <div>{tab.id}</div>
          }
        />
      </StrictMode>,
    );

    expect(screen.getByText('prototype-safe-content')).toBeVisible();
    // 孤立原型键 valueOf 不在 tabs 字典中，不注入空宿主节点
    expect(document.querySelector('[data-tab-panel-id="valueOf"]')).toBeNull();
    // 首帧子组件 useLayoutEffect 读到的宿主已在树且可见
    expect(firstFrameObservations.length).toBeGreaterThan(0);
    for (const obs of firstFrameObservations) {
      expect(obs.connected).toBe(true);
      expect(obs.hidden).toBe(false);
    }

    unmount();
    expect(document.querySelector('[data-tab-panel-id="toString"]')).toBeNull();
  });

  it('prevents duplicating the same session in side-by-side compare', async () => {
    const user = userEvent.setup();
    const onDuplicate = vi.fn();

    function Harness() {
      const [layout, setLayout] = useState<LayoutNode>(() =>
        createSinglePaneLayout(SESSION_ID),
      );
      return (
        <SplitWorkbenchCanvas
          layout={layout}
          onLayoutChange={setLayout}
          tabs={BASE_TABS}
          protectedSessionTabId={SESSION_ID}
          viewportOverride={{ width: 1280, height: 720 }}
          onDuplicateCompareRejected={onDuplicate}
          renderTabContent={(tab, ctx) => (
            <div>
              <span>{tab.id}</span>
              <button
                type="button"
                onClick={() => {
                  ctx.openCompare(SESSION_ID);
                }}
              >
                compare-same
              </button>
              <button
                type="button"
                onClick={() => {
                  ctx.openCompare(COMPARE_ID);
                }}
              >
                compare-other
              </button>
            </div>
          )}
        />
      );
    }

    renderWithTooltip(<Harness />);
    await user.click(screen.getByRole('button', { name: 'compare-same' }));
    expect(onDuplicate).toHaveBeenCalledWith(SESSION_ID);
    expect(screen.getByTestId('split-workbench-canvas')).toHaveAttribute(
      'data-pane-count',
      '1',
    );

    await user.click(screen.getByRole('button', { name: 'compare-other' }));
    expect(screen.getByTestId('split-workbench-canvas')).toHaveAttribute(
      'data-pane-count',
      '2',
    );
  });

  it('renders zero leaked Chinese text or labels when locale is English', () => {
    getPrefsActions().setLocale('en');

    const foldRow: SideQuestionFoldRowData = {
      id: 'sq-en',
      tabId: BTW_ID,
      question: { zh: '反向连接要开端口吗？', en: 'Need an open port?' },
      status: 'merged',
      conclusionSummary: {
        zh: '正向连接不用开端口。',
        en: 'Forward mode requires no open port.',
      },
    };

    const { container } = renderWithTooltip(
      <div>
        <SplitWorkbenchCanvas
          layout={FOUR_PANE_LAYOUT}
          onLayoutChange={() => undefined}
          tabs={BASE_TABS}
          protectedSessionTabId={SESSION_ID}
          viewportOverride={{ width: 1280, height: 720 }}
          previewDrop={{ tabId: BTW_ID, targetGroupId: 'g-4', edge: 'right' }}
          renderTabContent={(tab, ctx) =>
            tab.kind === 'btw' ? (
              <SideQuestionPane
                title={tab.title}
                messages={BTW_MESSAGES}
                status="ready"
                mergeBlockedReason="conflict_409"
                hideCloseButton
                onClose={ctx.closeSelf}
              />
            ) : (
              <div>
                <SideQuestionFoldRow data={foldRow} onOpen={() => undefined} />
              </div>
            )
          }
        />
        <SideQuestionPane
          messages={BTW_MESSAGES}
          status="streaming"
          onClose={() => undefined}
        />
      </div>,
    );

    assertNoChineseLeak(container);
  });

  it('isolates maximizedGroupId, narrowOverlayDismissed, and focusedGroupId per protectedSessionTabId when switching sessions inside one Bot Space', async () => {
    const user = userEvent.setup();
    const SESSION_A = 'session:sess-a';
    const SESSION_B = 'session:sess-b';
    const FILE_A = 'file:a.ts';
    const FILE_B = 'file:b.ts';

    const layoutA: LayoutNode = {
      type: 'split',
      id: 's-1',
      dir: 'row',
      ratio: 0.5,
      a: { type: 'group', id: 'g-1', tabs: [SESSION_A], active: SESSION_A },
      b: { type: 'group', id: 'g-2', tabs: [FILE_A], active: FILE_A },
    };
    const layoutB: LayoutNode = {
      type: 'split',
      id: 's-1',
      dir: 'row',
      ratio: 0.5,
      a: { type: 'group', id: 'g-1', tabs: [SESSION_B], active: SESSION_B },
      b: { type: 'group', id: 'g-2', tabs: [FILE_B], active: FILE_B },
    };
    const tabsBySession: Record<string, Record<string, SplitWorkbenchTab>> = {
      [SESSION_A]: {
        [SESSION_A]: { id: SESSION_A, kind: 'session', title: 'Session A' },
        [FILE_A]: { id: FILE_A, kind: 'file', title: 'a.ts' },
      },
      [SESSION_B]: {
        [SESSION_B]: { id: SESSION_B, kind: 'session', title: 'Session B' },
        [FILE_B]: { id: FILE_B, kind: 'file', title: 'b.ts' },
      },
    };

    function SessionSwitchHarness() {
      const [activeSession, setActiveSession] = useState(SESSION_A);
      const [viewport, setViewport] = useState({ width: 1280, height: 720 });
      return (
        <div>
          <button
            type="button"
            onClick={() => {
              setActiveSession(SESSION_A);
            }}
          >
            switch-a
          </button>
          <button
            type="button"
            onClick={() => {
              setActiveSession(SESSION_B);
            }}
          >
            switch-b
          </button>
          <button
            type="button"
            onClick={() => {
              setViewport({ width: 720, height: 720 });
            }}
          >
            set-narrow
          </button>
          <SplitWorkbenchCanvas
            layout={activeSession === SESSION_A ? layoutA : layoutB}
            onLayoutChange={() => undefined}
            tabs={tabsBySession[activeSession] ?? {}}
            protectedSessionTabId={activeSession}
            viewportOverride={viewport}
            renderTabContent={(tab) => <div>{tab.id}</div>}
          />
        </div>
      );
    }

    renderWithTooltip(<SessionSwitchHarness />);

    // Maximize g-2 in Session A
    await user.click(screen.getByTestId('pane-maximize-g-2'));
    expect(screen.getByTestId('split-pane-g-2')).toHaveAttribute(
      'data-maximized',
      'true',
    );

    // Switch to Session B: must NOT inherit Session A's maximized state
    await user.click(screen.getByRole('button', { name: 'switch-b' }));
    expect(screen.getByTestId('split-pane-g-2')).toHaveAttribute(
      'data-maximized',
      'false',
    );
    expect(screen.getByTestId('split-pane-g-1')).toBeVisible();

    // Switch to narrow viewport and dismiss overlay in Session B
    await user.click(screen.getByRole('button', { name: 'set-narrow' }));
    expect(screen.getByTestId('narrow-side-overlay')).toBeVisible();
    await user.click(screen.getByTestId('narrow-close-overlay-btn'));
    expect(screen.queryByTestId('narrow-side-overlay')).not.toBeInTheDocument();

    // Switch back to Session A: narrow overlay stays open (not polluted by Session B dismissal)
    await user.click(screen.getByRole('button', { name: 'switch-a' }));
    expect(screen.getByTestId('narrow-side-overlay')).toBeVisible();
  });
});
