import {
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from '@testing-library/react';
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

  it('supports Pointer Events tab drag: 4px threshold vs click/close, same-group and cross-group TabBar reorder, 918x756 live 3-pane split, center merge, protected tab drag, and Esc/pointercancel/blur cleanup', async () => {
    const user = userEvent.setup();
    const makeRect = (
      left: number,
      top: number,
      width: number,
      height: number,
    ): DOMRect => ({
      left,
      top,
      right: left + width,
      bottom: top + height,
      width,
      height,
      x: left,
      y: top,
      toJSON: () => ({}),
    });

    const dispatchWindowPointer = (
      type: 'pointermove' | 'pointerup' | 'pointercancel',
      init: { clientX?: number; clientY?: number; pointerId?: number } = {},
    ) => {
      const event = new MouseEvent(type, {
        bubbles: true,
        cancelable: true,
        clientX: init.clientX ?? 0,
        clientY: init.clientY ?? 0,
      });
      Object.defineProperty(event, 'pointerId', {
        value: init.pointerId ?? 1,
      });
      fireEvent(window, event);
    };

    const onReorderSpy = vi.fn();
    const onTabClosedSpy = vi.fn();

    function LiveCanvasHarness() {
      const [layout, setLayout] = useState<LayoutNode>({
        type: 'split',
        id: 's-1',
        dir: 'row',
        ratio: 0.5,
        a: {
          type: 'group',
          id: 'g-1',
          tabs: [SESSION_ID, COMPARE_ID],
          active: SESSION_ID,
        },
        b: {
          type: 'group',
          id: 'g-2',
          tabs: [FILE_ID, TERM_ID, WEB_ID],
          active: FILE_ID,
        },
      });
      return (
        <div>
          <span data-testid="g1-tabs">
            {layout.type === 'split' && layout.a.type === 'group'
              ? layout.a.tabs.join(',')
              : ''}
          </span>
          <span data-testid="g2-tabs">
            {layout.type === 'split' && layout.b.type === 'group'
              ? layout.b.tabs.join(',')
              : ''}
          </span>
          <SplitWorkbenchCanvas
            layout={layout}
            onLayoutChange={setLayout}
            onReorderTab={(groupId, fromTabId, targetIndex) => {
              onReorderSpy(groupId, fromTabId, targetIndex);
              setLayout((prev) => {
                if (prev.type !== 'split') return prev;
                const reorder = (g: typeof prev.a) => {
                  if (g.type !== 'group' || g.id !== groupId) return g;
                  const idx = g.tabs.indexOf(fromTabId);
                  if (idx < 0) return g;
                  const next = [...g.tabs];
                  next.splice(idx, 1);
                  next.splice(targetIndex, 0, fromTabId);
                  return { ...g, tabs: next };
                };
                return { ...prev, a: reorder(prev.a), b: reorder(prev.b) };
              });
            }}
            onTabClosed={onTabClosedSpy}
            tabs={BASE_TABS}
            protectedSessionTabId={SESSION_ID}
            renderTabContent={(tab) => <div>{tab.id}</div>}
          />
        </div>
      );
    }

    // 模拟 1200×800 默认桌面窗扣除侧栏后的 918×756 实时测量画布（不传 viewportOverride）
    const origGetRect = HTMLElement.prototype.getBoundingClientRect;
    const rectSpy = vi
      .spyOn(HTMLElement.prototype, 'getBoundingClientRect')
      .mockImplementation(function (this: HTMLElement) {
        const testId = this.getAttribute('data-testid');
        if (testId === 'split-workbench-canvas') {
          return makeRect(0, 0, 918, 756);
        }
        if (testId === 'split-pane-g-1') return makeRect(8, 8, 447, 740);
        if (testId === 'pane-header-g-1') return makeRect(8, 8, 447, 40);
        if (testId === 'split-pane-g-2') return makeRect(463, 8, 447, 740);
        if (testId === 'pane-header-g-2') return makeRect(463, 8, 447, 40);
        if (this.getAttribute('data-pane-tablist') === 'true') {
          const parentHeader =
            this.closest('header')?.getAttribute('data-testid');
          if (parentHeader === 'pane-header-g-1') {
            return makeRect(14, 14, 380, 28);
          }
          if (parentHeader === 'pane-header-g-2') {
            return makeRect(469, 14, 380, 28);
          }
        }
        const tabId = this.getAttribute('data-tab-id');
        if (tabId) {
          const siblings = Array.from(
            this.parentElement?.querySelectorAll('[data-tab-id]') ?? [],
          );
          const idx = siblings.indexOf(this);
          const inRight = Boolean(
            this.closest('[data-testid="pane-header-g-2"]'),
          );
          const baseLeft = inRight ? 470 : 16;
          return makeRect(baseLeft + idx * 100, 14, 96, 28);
        }
        return origGetRect.call(this);
      });

    try {
      renderWithTooltip(<LiveCanvasHarness />);

      // 918×756 实时画布进入 wide 模式（绝不被误锁为 compact 2 格）
      expect(screen.getByTestId('split-workbench-canvas')).toHaveAttribute(
        'data-viewport-mode',
        'wide',
      );

      // 1. 移动 < 4px 不启动拖拽、不挂护罩不推原生遮挡，普通点击正常切 Tab
      const termTab = screen.getByTestId(`pane-tab-${TERM_ID}`);
      fireEvent.pointerDown(termTab, {
        button: 0,
        pointerId: 1,
        clientX: 600,
        clientY: 24,
      });
      dispatchWindowPointer('pointermove', {
        pointerId: 1,
        clientX: 602,
        clientY: 24,
      });
      expect(
        screen.queryByTestId('workbench-drag-shield'),
      ).not.toBeInTheDocument();
      expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
      dispatchWindowPointer('pointerup', {
        pointerId: 1,
        clientX: 602,
        clientY: 24,
      });

      // 点击关闭按钮 × 不启动拖拽且正常关闭标签
      const webCloseBtn = screen.getByTestId(`pane-tab-close-${WEB_ID}`);
      fireEvent.pointerDown(webCloseBtn, {
        button: 0,
        pointerId: 2,
        clientX: 760,
        clientY: 24,
      });
      dispatchWindowPointer('pointermove', {
        pointerId: 2,
        clientX: 780,
        clientY: 24,
      });
      expect(
        screen.queryByTestId('workbench-drag-shield'),
      ).not.toBeInTheDocument();
      await user.click(webCloseBtn);
      expect(onTabClosedSpy).toHaveBeenCalledWith(WEB_ID);

      // 2. 同栏 Pointer 拖拽排序：在 g-2 把 term:go-test 拖到 file:onebot 左侧，显示 2px 竖向指示线并重排
      fireEvent.pointerDown(screen.getByTestId(`pane-tab-${TERM_ID}`), {
        button: 0,
        pointerId: 3,
        clientX: 610,
        clientY: 24,
      });
      dispatchWindowPointer('pointermove', {
        pointerId: 3,
        clientX: 480,
        clientY: 24,
      });
      expect(screen.getByTestId('workbench-drag-shield')).toBeInTheDocument();
      expect(screen.getByTestId('workbench-drag-ghost')).toBeInTheDocument();
      expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
      expect(
        screen.getByTestId('pane-tab-insert-indicator-g-2'),
      ).toHaveAttribute('data-insert-index', '0');

      dispatchWindowPointer('pointerup', {
        pointerId: 3,
        clientX: 480,
        clientY: 24,
      });
      expect(onReorderSpy).toHaveBeenCalledWith('g-2', TERM_ID, 0);
      expect(screen.getByTestId('g2-tabs')).toHaveTextContent(
        `${TERM_ID},${FILE_ID}`,
      );
      expect(
        screen.queryByTestId('workbench-drag-shield'),
      ).not.toBeInTheDocument();
      expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

      // 3. 受保护主会话标签可同栏拖拽排序且永不失去不可关闭保护
      fireEvent.pointerDown(screen.getByTestId(`pane-tab-${SESSION_ID}`), {
        button: 0,
        pointerId: 4,
        clientX: 50,
        clientY: 24,
      });
      dispatchWindowPointer('pointermove', {
        pointerId: 4,
        clientX: 220,
        clientY: 24,
      });
      dispatchWindowPointer('pointerup', {
        pointerId: 4,
        clientX: 220,
        clientY: 24,
      });
      expect(screen.getByTestId('g1-tabs')).toHaveTextContent(
        `${COMPARE_ID},${SESSION_ID}`,
      );
      expect(
        screen.queryByTestId(`pane-tab-close-${SESSION_ID}`),
      ).not.toBeInTheDocument();

      // 4. Esc 与 pointercancel 均干净取消拖拽，零残留护罩与遮挡计数
      fireEvent.pointerDown(screen.getByTestId(`pane-tab-${TERM_ID}`), {
        button: 0,
        pointerId: 5,
        clientX: 500,
        clientY: 24,
      });
      dispatchWindowPointer('pointermove', {
        pointerId: 5,
        clientX: 700,
        clientY: 660,
      });
      expect(screen.getByTestId('split-pane-g-2')).toHaveAttribute(
        'data-give-edge',
        'bottom',
      );
      fireEvent.keyDown(window, { key: 'Escape' });
      expect(
        screen.queryByTestId('workbench-drag-shield'),
      ).not.toBeInTheDocument();
      expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
      expect(screen.getByTestId('split-workbench-canvas')).toHaveAttribute(
        'data-pane-count',
        '2',
      );

      fireEvent.pointerDown(screen.getByTestId(`pane-tab-${TERM_ID}`), {
        button: 0,
        pointerId: 6,
        clientX: 500,
        clientY: 24,
      });
      dispatchWindowPointer('pointermove', {
        pointerId: 6,
        clientX: 700,
        clientY: 660,
      });
      dispatchWindowPointer('pointercancel', { pointerId: 6 });
      expect(
        screen.queryByTestId('workbench-drag-shield'),
      ).not.toBeInTheDocument();
      expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

      // 5. 跨栏 TabBar 指定位置插入：把 g-1 的对照会话插入 g-2 第 1 个标签前
      fireEvent.pointerDown(screen.getByTestId(`pane-tab-${COMPARE_ID}`), {
        button: 0,
        pointerId: 7,
        clientX: 50,
        clientY: 24,
      });
      dispatchWindowPointer('pointermove', {
        pointerId: 7,
        clientX: 480,
        clientY: 24,
      });
      expect(
        screen.getByTestId('pane-tab-insert-indicator-g-2'),
      ).toHaveAttribute('data-insert-index', '0');
      dispatchWindowPointer('pointerup', {
        pointerId: 7,
        clientX: 480,
        clientY: 24,
      });
      expect(screen.getByTestId('g1-tabs')).toHaveTextContent(SESSION_ID);
      expect(screen.getByTestId('g2-tabs')).toHaveTextContent(
        `${COMPARE_ID},${TERM_ID},${FILE_ID}`,
      );

      // 6. 在 918×756 实时画布下把 g-2 的 term:go-test 拖至 g-2 底部 25% 热区，成功拆出 3 格（左 1 + 右上下 2）！
      fireEvent.pointerDown(screen.getByTestId(`pane-tab-${TERM_ID}`), {
        button: 0,
        pointerId: 8,
        clientX: 600,
        clientY: 24,
      });
      dispatchWindowPointer('pointermove', {
        pointerId: 8,
        clientX: 700,
        clientY: 680,
      });
      expect(screen.getByTestId('split-pane-g-2')).toHaveAttribute(
        'data-give-edge',
        'bottom',
      );
      expect(screen.getByTestId('pane-drop-slot-g-2-bottom')).toBeVisible();
      dispatchWindowPointer('pointerup', {
        pointerId: 8,
        clientX: 700,
        clientY: 680,
      });
      expect(screen.getByTestId('split-workbench-canvas')).toHaveAttribute(
        'data-pane-count',
        '3',
      );
      expect(screen.getByTestId('split-pane-g-3')).toBeInTheDocument();
      expect(
        screen.queryByTestId('workbench-drag-shield'),
      ).not.toBeInTheDocument();
      expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    } finally {
      rectSpy.mockRestore();
    }
  });

  it('suppresses click after long drag or Esc cancel, never resurrects stale hover on out-of-bounds/self release, cancels on contextmenu, and aligns compact-mode reorder indices', () => {
    const makeRect = (
      left: number,
      top: number,
      width: number,
      height: number,
    ): DOMRect => ({
      left,
      top,
      right: left + width,
      bottom: top + height,
      width,
      height,
      x: left,
      y: top,
      toJSON: () => ({}),
    });

    const dispatchWindowPointer = (
      type: 'pointermove' | 'pointerup' | 'pointercancel',
      init: { clientX?: number; clientY?: number; pointerId?: number } = {},
    ) => {
      const event = new MouseEvent(type, {
        bubbles: true,
        cancelable: true,
        clientX: init.clientX ?? 0,
        clientY: init.clientY ?? 0,
      });
      Object.defineProperty(event, 'pointerId', {
        value: init.pointerId ?? 1,
      });
      fireEvent(window, event);
    };

    const origGetRect = HTMLElement.prototype.getBoundingClientRect;
    const rectSpy = vi
      .spyOn(HTMLElement.prototype, 'getBoundingClientRect')
      .mockImplementation(function (this: HTMLElement) {
        const testId = this.getAttribute('data-testid');
        if (testId === 'split-workbench-canvas') {
          return makeRect(0, 0, 918, 756);
        }
        if (testId === 'split-pane-g-1') return makeRect(8, 8, 447, 740);
        if (testId === 'pane-header-g-1') return makeRect(8, 8, 447, 40);
        if (testId === 'split-pane-g-2') return makeRect(463, 8, 447, 740);
        if (testId === 'pane-header-g-2') return makeRect(463, 8, 447, 40);
        if (this.getAttribute('data-pane-tablist') === 'true') {
          const parentHeader =
            this.closest('header')?.getAttribute('data-testid');
          if (parentHeader === 'pane-header-g-1') {
            return makeRect(14, 14, 380, 28);
          }
          if (parentHeader === 'pane-header-g-2') {
            return makeRect(469, 14, 380, 28);
          }
        }
        const tabId = this.getAttribute('data-tab-id');
        if (tabId) {
          const siblings = Array.from(
            this.parentElement?.querySelectorAll('[data-tab-id]') ?? [],
          );
          const idx = siblings.indexOf(this);
          const inRight = Boolean(
            this.closest('[data-testid="pane-header-g-2"]'),
          );
          const baseLeft = inRight ? 470 : 16;
          return makeRect(baseLeft + idx * 100, 14, 96, 28);
        }
        return origGetRect.call(this);
      });

    vi.useFakeTimers();

    try {
      function EdgeGuardHarness() {
        const [layout, setLayout] = useState<LayoutNode>({
          type: 'split',
          id: 's-1',
          dir: 'row',
          ratio: 0.5,
          a: {
            type: 'group',
            id: 'g-1',
            tabs: [SESSION_ID],
            active: SESSION_ID,
          },
          b: {
            type: 'group',
            id: 'g-2',
            tabs: [FILE_ID, TERM_ID],
            active: FILE_ID,
          },
        });
        return (
          <div>
            <span data-testid="g2-active">
              {layout.type === 'split' && layout.b.type === 'group'
                ? layout.b.active
                : ''}
            </span>
            <span data-testid="g2-order">
              {layout.type === 'split' && layout.b.type === 'group'
                ? layout.b.tabs.join(',')
                : ''}
            </span>
            <SplitWorkbenchCanvas
              layout={layout}
              onLayoutChange={setLayout}
              tabs={BASE_TABS}
              protectedSessionTabId={SESSION_ID}
              renderTabContent={(tab) => <div>{tab.id}</div>}
            />
          </div>
        );
      }

      const { unmount } = renderWithTooltip(<EdgeGuardHarness />);

      // 1. 耗时 >4ms 的拖拽后在原标签松手：随后的 click 必须被抑制，绝不误切 active 标签
      const termTab = screen.getByTestId(`pane-tab-${TERM_ID}`);
      const termBtn = termTab.querySelector('button');
      expect(termBtn).not.toBeNull();
      fireEvent.pointerDown(termTab, {
        button: 0,
        pointerId: 11,
        clientX: 600,
        clientY: 24,
      });
      dispatchWindowPointer('pointermove', {
        pointerId: 11,
        clientX: 480,
        clientY: 24,
      });
      expect(
        screen.getByTestId('pane-tab-insert-indicator-g-2'),
      ).toHaveAttribute('data-insert-index', '0');

      // 模拟真实用户按住拖动 120ms 后移回自身原位松手（绝不复活陈旧 insertIndex=0）
      vi.advanceTimersByTime(120);
      dispatchWindowPointer('pointerup', {
        pointerId: 11,
        clientX: 600,
        clientY: 24,
      });
      if (termBtn) fireEvent.click(termBtn);
      expect(screen.getByTestId('g2-order')).toHaveTextContent(
        `${FILE_ID},${TERM_ID}`,
      );
      expect(screen.getByTestId('g2-active')).toHaveTextContent(FILE_ID);

      // 下一宏任务自动复位后，正常点击可以切换到 term:go-test
      vi.advanceTimersByTime(1);
      if (termBtn) fireEvent.click(termBtn);
      expect(screen.getByTestId('g2-active')).toHaveTextContent(TERM_ID);

      // 切回 FILE_ID 以测试 Esc 取消 + 延迟松手误触拦截
      const fileBtn = screen
        .getByTestId(`pane-tab-${FILE_ID}`)
        .querySelector('button');
      if (fileBtn) fireEvent.click(fileBtn);
      expect(screen.getByTestId('g2-active')).toHaveTextContent(FILE_ID);

      // 2. 拖拽中按 Esc 取消，50ms 后在原标签松手产生 click：不得误切 active
      fireEvent.pointerDown(termTab, {
        button: 0,
        pointerId: 12,
        clientX: 600,
        clientY: 24,
      });
      dispatchWindowPointer('pointermove', {
        pointerId: 12,
        clientX: 700,
        clientY: 680,
      });
      expect(screen.getByTestId('split-pane-g-2')).toHaveAttribute(
        'data-give-edge',
        'bottom',
      );
      fireEvent.keyDown(window, { key: 'Escape' });
      vi.advanceTimersByTime(50);
      dispatchWindowPointer('pointerup', {
        pointerId: 12,
        clientX: 600,
        clientY: 24,
      });
      if (termBtn) fireEvent.click(termBtn);
      expect(screen.getByTestId('g2-active')).toHaveTextContent(FILE_ID);
      expect(screen.getByTestId('split-workbench-canvas')).toHaveAttribute(
        'data-pane-count',
        '2',
      );
      vi.advanceTimersByTime(1);

      // 3. 悬停有效底部拆格热区后拖出画布外松手：绝不复活陈旧 lastHover 拆格
      fireEvent.pointerDown(termTab, {
        button: 0,
        pointerId: 13,
        clientX: 600,
        clientY: 24,
      });
      dispatchWindowPointer('pointermove', {
        pointerId: 13,
        clientX: 700,
        clientY: 680,
      });
      expect(screen.getByTestId('split-pane-g-2')).toHaveAttribute(
        'data-give-edge',
        'bottom',
      );
      dispatchWindowPointer('pointerup', {
        pointerId: 13,
        clientX: 2000,
        clientY: 2000,
      });
      expect(screen.getByTestId('split-workbench-canvas')).toHaveAttribute(
        'data-pane-count',
        '2',
      );

      // 4. 拖拽期间触发 contextmenu 立即取消拖拽，释放护罩与原生遮挡计数
      fireEvent.pointerDown(termTab, {
        button: 0,
        pointerId: 14,
        clientX: 600,
        clientY: 24,
      });
      dispatchWindowPointer('pointermove', {
        pointerId: 14,
        clientX: 700,
        clientY: 680,
      });
      expect(screen.getByTestId('workbench-drag-shield')).toBeInTheDocument();
      expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
      fireEvent(window, new MouseEvent('contextmenu', { bubbles: true }));
      expect(
        screen.queryByTestId('workbench-drag-shield'),
      ).not.toBeInTheDocument();
      expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
      dispatchWindowPointer('pointerup', {
        pointerId: 14,
        clientX: 700,
        clientY: 680,
      });
      expect(screen.getByTestId('split-workbench-canvas')).toHaveAttribute(
        'data-pane-count',
        '2',
      );

      unmount();

      // 5. compact 模式下 3 格原树（g-2=[FILE], g-3=[TERM, BTW]）折入 2 格显示 [FILE, TERM, BTW]：
      //    把 BTW 拖到 TERM 前，准确映射回原树 g-3 的索引 0，变为 [BTW, TERM] 且不压扁 3 格
      function CompactReorderHarness() {
        const [layout, setLayout] = useState<LayoutNode>({
          type: 'split',
          id: 's-1',
          dir: 'row',
          ratio: 0.5,
          a: {
            type: 'group',
            id: 'g-1',
            tabs: [SESSION_ID],
            active: SESSION_ID,
          },
          b: {
            type: 'split',
            id: 's-2',
            dir: 'col',
            ratio: 0.5,
            a: {
              type: 'group',
              id: 'g-2',
              tabs: [FILE_ID],
              active: FILE_ID,
            },
            b: {
              type: 'group',
              id: 'g-3',
              tabs: [TERM_ID, BTW_ID],
              active: TERM_ID,
            },
          },
        });
        const g3Tabs =
          layout.type === 'split' &&
          layout.b.type === 'split' &&
          layout.b.b.type === 'group'
            ? layout.b.b.tabs.join(',')
            : '';
        return (
          <div>
            <span data-testid="compact-raw-panes">{countPanes(layout)}</span>
            <span data-testid="compact-g3-tabs">{g3Tabs}</span>
            <SplitWorkbenchCanvas
              layout={layout}
              onLayoutChange={setLayout}
              tabs={BASE_TABS}
              protectedSessionTabId={SESSION_ID}
              viewportOverride={{ width: 960, height: 700 }}
              renderTabContent={(tab) => <div>{tab.id}</div>}
            />
          </div>
        );
      }

      renderWithTooltip(<CompactReorderHarness />);
      expect(screen.getByTestId('split-workbench-canvas')).toHaveAttribute(
        'data-viewport-mode',
        'compact',
      );
      // compacted g-2 tabs: [FILE_ID (left=470..566), TERM_ID (570..666), BTW_ID (670..766)]
      // 把 BTW_ID 拖到 TERM_ID 左侧（clientX=580 < TERM_ID midpoint 618，且 > FILE_ID midpoint 518）
      const btwTab = screen.getByTestId(`pane-tab-${BTW_ID}`);
      fireEvent.pointerDown(btwTab, {
        button: 0,
        pointerId: 15,
        clientX: 700,
        clientY: 24,
      });
      dispatchWindowPointer('pointermove', {
        pointerId: 15,
        clientX: 580,
        clientY: 24,
      });
      expect(
        screen.getByTestId('pane-tab-insert-indicator-g-2'),
      ).toHaveAttribute('data-insert-index', '1');
      dispatchWindowPointer('pointerup', {
        pointerId: 15,
        clientX: 580,
        clientY: 24,
      });
      expect(screen.getByTestId('compact-raw-panes')).toHaveTextContent('3');
      expect(screen.getByTestId('compact-g3-tabs')).toHaveTextContent(
        `${BTW_ID},${TERM_ID}`,
      );
    } finally {
      vi.useRealTimers();
      rectSpy.mockRestore();
    }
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

  it('renders per-pane 26x26 + button to open launcher tabs and re-hides tab header when closing launcher in single-pane mode', async () => {
    const user = userEvent.setup();
    const LAUNCHER_ID = 'launcher:g-1';
    const onOpenNewTab = vi.fn();

    function LauncherCycleHarness() {
      const [layout, setLayout] = useState<LayoutNode>(() => ({
        type: 'group',
        id: 'g-1',
        tabs: [SESSION_ID, LAUNCHER_ID],
        active: LAUNCHER_ID,
      }));
      const tabs: Record<string, SplitWorkbenchTab> = {
        ...BASE_TABS,
        [LAUNCHER_ID]: {
          id: LAUNCHER_ID,
          kind: 'launcher',
          title: { zh: '新标签页', en: 'New Tab' },
        },
      };
      return (
        <SplitWorkbenchCanvas
          layout={layout}
          onLayoutChange={setLayout}
          tabs={tabs}
          protectedSessionTabId={SESSION_ID}
          viewportOverride={{ width: 1280, height: 720 }}
          onOpenNewTab={onOpenNewTab}
          renderTabContent={(tab) => (
            <div data-testid={`content-${tab.id}`}>{tab.id}</div>
          )}
        />
      );
    }

    renderWithTooltip(<LauncherCycleHarness />);

    // Single-pane with launcher tab reveals the 40px header and keeps main session protected
    expect(screen.getByTestId('split-workbench-canvas')).toHaveAttribute(
      'data-single-session-only',
      'false',
    );
    expect(screen.getByTestId('pane-header-g-1')).toBeInTheDocument();
    expect(
      screen.queryByTestId(`pane-tab-close-${SESSION_ID}`),
    ).not.toBeInTheDocument();
    expect(
      screen.getByTestId(`pane-tab-close-${LAUNCHER_ID}`),
    ).toBeInTheDocument();

    // Single-pane layout suppresses per-pane + button so only the top bar + exists
    expect(screen.queryByTestId('pane-add-tab-g-1')).not.toBeInTheDocument();

    // Closing the transient launcher tab collapses back to single-session pure chat mode (header hidden)
    await user.click(screen.getByTestId(`pane-tab-close-${LAUNCHER_ID}`));
    expect(screen.getByTestId('split-workbench-canvas')).toHaveAttribute(
      'data-single-session-only',
      'true',
    );
    expect(screen.queryByTestId('pane-header-g-1')).not.toBeInTheDocument();
  });

  it('renders per-pane + buttons only when >= 2 split panes exist and renders BotAvatar on delegated session tabs', async () => {
    const user = userEvent.setup();
    const onOpenNewTab = vi.fn();
    const COMPARE_ID = 'session:delegated-fe';
    const layout: LayoutNode = {
      type: 'split',
      id: 's-1',
      dir: 'row',
      ratio: 0.5,
      a: {
        type: 'group',
        id: 'g-1',
        tabs: [SESSION_ID],
        active: SESSION_ID,
      },
      b: {
        type: 'group',
        id: 'g-2',
        tabs: [COMPARE_ID],
        active: COMPARE_ID,
      },
    };
    const tabs: Record<string, SplitWorkbenchTab> = {
      ...BASE_TABS,
      [COMPARE_ID]: {
        id: COMPARE_ID,
        kind: 'compare_session',
        title: 'Frontend delegation',
        badge: 'Frontend',
        sessionId: 'delegated-fe',
        botId: 'bot-fe',
        botName: 'Frontend',
        botAvatar: 'preset:frontend',
      },
    };

    renderWithTooltip(
      <SplitWorkbenchCanvas
        layout={layout}
        onLayoutChange={() => undefined}
        tabs={tabs}
        protectedSessionTabId={SESSION_ID}
        viewportOverride={{ width: 1280, height: 720 }}
        onOpenNewTab={onOpenNewTab}
        renderTabContent={(tab) => (
          <div data-testid={`content-${tab.id}`}>{tab.id}</div>
        )}
      />,
    );

    const g1Plus = screen.getByTestId('pane-add-tab-g-1');
    const g2Plus = screen.getByTestId('pane-add-tab-g-2');
    expect(g1Plus.className).toContain('size-[26px]');
    expect(g2Plus.className).toContain('size-[26px]');
    await user.click(g1Plus);
    await user.click(g2Plus);
    expect(onOpenNewTab).toHaveBeenNthCalledWith(1, 'g-1');
    expect(onOpenNewTab).toHaveBeenNthCalledWith(2, 'g-2');

    // Delegated session tab displays pure bot badge and avatar without nested peek tabs
    const compareTab = screen.getByTestId(`pane-tab-${COMPARE_ID}`);
    expect(compareTab).toHaveTextContent('Frontend delegation');
    expect(compareTab).toHaveTextContent('Frontend');
    expect(compareTab.querySelector('img')).not.toBeNull();
  });

  it('resets narrow overlay, compactActiveByGroup overrides, and maximizedGroupId when external store opens or promotes NewTabLauncher', async () => {
    const user = userEvent.setup();
    const LAUNCHER_ID = 'launcher:g-1';
    const PROMOTED_TERM_ID = 'term:promoted-live';

    function ExternalStoreSyncHarness() {
      const [viewport, setViewport] = useState({ width: 720, height: 720 });
      const [revealSeq, setRevealSeq] = useState(0);
      const [focusedGroupId, setFocusedGroupId] = useState<string | null>(
        'g-1',
      );
      const [layout, setLayout] = useState<LayoutNode>(() => ({
        type: 'split',
        id: 's-1',
        dir: 'row',
        ratio: 0.5,
        a: {
          type: 'group',
          id: 'g-1',
          tabs: [SESSION_ID, FILE_ID],
          active: FILE_ID,
        },
        b: {
          type: 'group',
          id: 'g-2',
          tabs: [WEB_ID],
          active: WEB_ID,
        },
      }));
      const tabs: Record<string, SplitWorkbenchTab> = {
        ...BASE_TABS,
        [LAUNCHER_ID]: {
          id: LAUNCHER_ID,
          kind: 'launcher',
          title: { zh: '新标签页', en: 'New Tab' },
        },
        [PROMOTED_TERM_ID]: {
          id: PROMOTED_TERM_ID,
          kind: 'terminal',
          title: 'Promoted Terminal',
        },
      };

      return (
        <div>
          <button
            type="button"
            onClick={() => {
              setViewport({ width: 1024, height: 720 });
            }}
          >
            mode-compact
          </button>
          <button
            type="button"
            onClick={() => {
              setViewport({ width: 1400, height: 720 });
            }}
          >
            mode-wide
          </button>
          <button
            type="button"
            onClick={() => {
              // Simulate external store openSessionLauncherTab appending launcher:g-1
              setLayout((prev) =>
                prev.type === 'split' && prev.a.type === 'group'
                  ? {
                      ...prev,
                      a: {
                        ...prev.a,
                        tabs: prev.a.tabs.includes(LAUNCHER_ID)
                          ? prev.a.tabs
                          : [...prev.a.tabs, LAUNCHER_ID],
                        active: LAUNCHER_ID,
                      },
                    }
                  : prev,
              );
              setFocusedGroupId('g-1');
              setRevealSeq((n) => n + 1);
            }}
          >
            ext-open-launcher
          </button>
          <button
            type="button"
            onClick={() => {
              // Simulate external idempotent + click when launcher already exists
              setFocusedGroupId('g-1');
              setRevealSeq((n) => n + 1);
            }}
          >
            ext-refocus-launcher
          </button>
          <button
            type="button"
            onClick={() => {
              // Simulate external promoteSessionLauncherTab in-place
              setLayout((prev) =>
                prev.type === 'split' && prev.a.type === 'group'
                  ? {
                      ...prev,
                      a: {
                        ...prev.a,
                        tabs: prev.a.tabs.map((id) =>
                          id === LAUNCHER_ID ? PROMOTED_TERM_ID : id,
                        ),
                        active: PROMOTED_TERM_ID,
                      },
                    }
                  : prev,
              );
              setFocusedGroupId('g-1');
            }}
          >
            ext-promote-inplace
          </button>
          <button
            type="button"
            onClick={() => {
              // Simulate external promoteSessionLauncherTab splitting right into a brand-new g-3 pane
              setLayout({
                type: 'split',
                id: 's-1',
                dir: 'row',
                ratio: 0.5,
                a: {
                  type: 'split',
                  id: 's-2',
                  dir: 'row',
                  ratio: 0.5,
                  a: {
                    type: 'group',
                    id: 'g-1',
                    tabs: [SESSION_ID, FILE_ID],
                    active: SESSION_ID,
                  },
                  b: {
                    type: 'group',
                    id: 'g-3',
                    tabs: [PROMOTED_TERM_ID],
                    active: PROMOTED_TERM_ID,
                  },
                },
                b: {
                  type: 'group',
                  id: 'g-2',
                  tabs: [WEB_ID],
                  active: WEB_ID,
                },
              });
              setFocusedGroupId('g-3');
            }}
          >
            ext-promote-split-right
          </button>
          <SplitWorkbenchCanvas
            layout={layout}
            onLayoutChange={setLayout}
            tabs={tabs}
            protectedSessionTabId={SESSION_ID}
            viewportOverride={viewport}
            initialFocusedGroupId={focusedGroupId}
            externalRevealSignal={revealSeq}
            renderTabContent={(tab) => (
              <div data-testid={`sync-content-${tab.id}`}>{tab.id}</div>
            )}
          />
        </div>
      );
    }

    renderWithTooltip(<ExternalStoreSyncHarness />);

    // 1. Narrow (< 960px): dismiss overlay, then external open re-opens overlay on launcher
    expect(screen.getByTestId('narrow-side-overlay')).toBeVisible();
    await user.click(screen.getByTestId('narrow-close-overlay-btn'));
    expect(screen.queryByTestId('narrow-side-overlay')).not.toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'ext-open-launcher' }));
    expect(screen.getByTestId('narrow-side-overlay')).toBeVisible();
    expect(screen.getByTestId(`sync-content-${LAUNCHER_ID}`)).toBeVisible();

    // Dismiss again, then idempotent refocus re-opens overlay via externalRevealSignal
    await user.click(screen.getByTestId('narrow-close-overlay-btn'));
    expect(screen.queryByTestId('narrow-side-overlay')).not.toBeInTheDocument();
    await user.click(
      screen.getByRole('button', { name: 'ext-refocus-launcher' }),
    );
    expect(screen.getByTestId('narrow-side-overlay')).toBeVisible();

    // 2. Compact (1024px): user clicks main session (sets compactActiveByGroup['g-1'] = SESSION_ID),
    //    then external refocus/promote clears stale override so launcher & promoted tab show immediately
    await user.click(screen.getByRole('button', { name: 'mode-compact' }));
    const sessionTabBtn = screen
      .getByTestId(`pane-tab-${SESSION_ID}`)
      .querySelector('button');
    expect(sessionTabBtn).not.toBeNull();
    if (sessionTabBtn) {
      await user.click(sessionTabBtn);
    }
    expect(sessionTabBtn).toHaveAttribute('aria-current', 'page');

    await user.click(
      screen.getByRole('button', { name: 'ext-refocus-launcher' }),
    );
    expect(
      screen.getByTestId(`pane-tab-${LAUNCHER_ID}`).querySelector('button'),
    ).toHaveAttribute('aria-current', 'page');

    await user.click(
      screen.getByRole('button', { name: 'ext-promote-inplace' }),
    );
    expect(
      screen
        .getByTestId(`pane-tab-${PROMOTED_TERM_ID}`)
        .querySelector('button'),
    ).toHaveAttribute('aria-current', 'page');

    // 3. Wide mode maximized g-1: external split-right promotion exits maximize so new g-3 pane is immediately visible
    await user.click(screen.getByRole('button', { name: 'mode-wide' }));
    await user.click(screen.getByTestId('pane-maximize-g-1'));
    expect(screen.getByTestId('split-pane-g-1')).toHaveAttribute(
      'data-maximized',
      'true',
    );

    await user.click(
      screen.getByRole('button', { name: 'ext-promote-split-right' }),
    );
    expect(screen.getByTestId('split-pane-g-1')).toHaveAttribute(
      'data-maximized',
      'false',
    );
    expect(screen.getByTestId('split-pane-g-3')).toBeVisible();
    expect(
      screen.getByTestId(`sync-content-${PROMOTED_TERM_ID}`),
    ).toBeVisible();
  });

  it('renders seamless 0px radius panes, 1px split dividers, and single-row 36px headers with delegation origin, persistent preview badge, and inline terminal actions', async () => {
    const user = userEvent.setup();
    const onNavParent = vi.fn();
    const onOpenPreview = vi.fn();

    const layout: LayoutNode = {
      type: 'split',
      id: 's-seamless',
      dir: 'row',
      ratio: 0.5,
      a: {
        type: 'group',
        id: 'g-chat',
        tabs: [SESSION_ID],
        active: SESSION_ID,
      },
      b: {
        type: 'group',
        id: 'g-term',
        tabs: [TERM_ID],
        active: TERM_ID,
      },
    };

    const baseSessionTab = BASE_TABS[SESSION_ID];
    const baseTermTab = BASE_TABS[TERM_ID];
    if (!baseSessionTab || !baseTermTab) {
      throw new Error('missing base tabs');
    }
    const tabs: Record<string, SplitWorkbenchTab> = {
      [SESSION_ID]: {
        ...baseSessionTab,
        delegationParent: {
          label: '来自 主会话',
          onNavigate: onNavParent,
        },
        previewReady: {
          label: '预览就绪 :5173',
          url: 'http://localhost:5173',
          onOpen: onOpenPreview,
        },
      },
      [TERM_ID]: {
        ...baseTermTab,
        title: 'zsh · feat/demo',
        headerTooltip: '/Users/dev/code/ello',
        headerActions: (
          <span data-testid="inline-term-port">localhost:5173</span>
        ),
      },
    };

    renderWithTooltip(
      <SplitWorkbenchCanvas
        layout={layout}
        onLayoutChange={() => undefined}
        tabs={tabs}
        protectedSessionTabId={SESSION_ID}
        viewportOverride={{ width: 1280, height: 800 }}
        renderTabContent={(tab) => <div>{tab.id}</div>}
      />,
    );

    const canvas = screen.getByTestId('split-workbench-canvas');
    expect(canvas).toHaveClass('p-0');
    const divider = screen.getByTestId('split-resizer-s-seamless');
    expect(divider).toHaveClass('w-px', 'bg-border');

    // Both headers are single-row 36px (h-9) and panes are seamless 0px radius
    const chatHeader = screen.getByTestId('pane-header-g-chat');
    const termHeader = screen.getByTestId('pane-header-g-term');
    expect(chatHeader).toHaveClass('h-9');
    expect(termHeader).toHaveClass('h-9');
    expect(
      screen
        .getByTestId('split-pane-g-chat')
        .querySelector('[data-pane-surface="seamless"]'),
    ).toHaveClass('rounded-none', 'shadow-none');

    // Chat 36px header hosts delegation parent chip + persistent emerald preview badge
    await user.click(screen.getByTestId('pane-header-delegation-origin'));
    expect(onNavParent).toHaveBeenCalledTimes(1);
    await user.click(screen.getByTestId('pane-header-preview-ready'));
    expect(onOpenPreview).toHaveBeenCalledTimes(1);

    // Terminal 36px header carries full cwd tooltip attribute + inline port actions
    expect(screen.getByTestId(`pane-tab-${TERM_ID}`)).toHaveAttribute(
      'data-full-path',
      '/Users/dev/code/ello',
    );
    expect(screen.getByTestId('inline-term-port')).toHaveTextContent(
      'localhost:5173',
    );

    // Pane tab omits slow text color transition to eliminate light/dark theme toggle ghosts
    expect(screen.getByTestId(`pane-tab-${TERM_ID}`).className).not.toContain(
      'transition-colors',
    );
  });

  it('hosts linked WorkItem chip inside the 36px pane header with truncation and click handling', async () => {
    const user = userEvent.setup();
    const onSelectWorkItem = vi.fn();
    const layout: LayoutNode = {
      type: 'split',
      id: 's-wi',
      dir: 'row',
      ratio: 0.55,
      a: {
        type: 'group',
        id: 'g-chat-wi',
        tabs: [SESSION_ID],
        active: SESSION_ID,
      },
      b: { type: 'group', id: 'g-code-wi', tabs: [FILE_ID], active: FILE_ID },
    };
    const tabs: Record<string, SplitWorkbenchTab> = {
      [SESSION_ID]: {
        id: SESSION_ID,
        kind: 'session',
        title: '会话',
        linkedWorkItems: [
          {
            id: 'wi_split_1',
            title: '超长关联工作项标题验证截断不撑高 36px 面板头部',
            status: 'in_progress',
            onSelect: onSelectWorkItem,
          },
          {
            id: 'wi_split_2',
            title: '次要关联工作项',
            status: 'waiting',
            onSelect: vi.fn(),
          },
        ],
      },
      [FILE_ID]: {
        id: FILE_ID,
        kind: 'file',
        title: 'App.tsx',
      },
    };

    renderWithTooltip(
      <div className="h-[720px] w-[1280px]">
        <SplitWorkbenchCanvas
          layout={layout}
          onLayoutChange={vi.fn()}
          tabs={tabs}
          protectedSessionTabId={SESSION_ID}
          renderTabContent={(tab) => <div>{tab.id}</div>}
        />
      </div>,
    );

    const chatHeader = screen.getByTestId('pane-header-g-chat-wi');
    expect(chatHeader).toHaveClass('h-9');
    const chip = within(chatHeader).getByTestId('pane-header-work-item');
    expect(chip).toHaveAttribute('data-work-item-id', 'wi_split_1');
    expect(chip).toHaveTextContent('+1');
    await user.click(chip);
    expect(onSelectWorkItem).toHaveBeenCalledTimes(1);
  });
});
