/**
 * `10-SessionWorkspace` 右侧工作台标签内容渲染器（承载于真实 `SplitWorkbenchCanvas` 内）。
 *
 * 涵盖四类真实工作台视图：
 * 1. `/btw` 旁问面板：100% 直接复用 `@/features/workspace-panel` 的真实 `SideQuestionPane`（`hideCloseButton=true`）；
 * 2. 代码 Diff 面板：使用 `--diff-add-*` / `--diff-del-*` 语义 Token，长路径/代码严格横向滚动零页面溢出；
 * 3. 终端输出面板：使用 `--term-bg` / `--term-fg` 语义 Token，支持清屏交互与运行呼吸点；
 * 4. 预览 / 工具输出面板：展示服务地址与实时门禁清单。
 */

import {
  Check,
  CircleX,
  FileDiff,
  Globe,
  Terminal as TerminalIcon,
  Trash2,
} from 'lucide-react';
import { useState } from 'react';

import {
  SESSION_WORKSPACE_COPY,
  type WorkbenchDiffData,
  type WorkbenchPreviewData,
  type WorkbenchTabContentSpec,
  type WorkbenchTerminalData,
} from './session-workspace-types';

import { Breathing } from '@/components/status';
import { Button } from '@/components/ui/button';
import {
  SideQuestionPane,
  type SplitWorkbenchTab,
  type SplitWorkbenchTabRenderContext,
} from '@/features/workspace-panel';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

/** 右侧代码 Diff 面板。 */
function WorkbenchDiffPane({ data }: { data: WorkbenchDiffData }) {
  const { pick } = useI18n();

  return (
    <div
      data-testid="workbench-diff-pane"
      className="flex h-full min-h-0 flex-col bg-paper text-foreground"
    >
      <div className="flex min-w-0 items-center gap-2 border-b border-border-subtle px-3.5 py-2 text-xs">
        <FileDiff
          aria-hidden="true"
          className="size-3.5 shrink-0 text-muted-foreground"
        />
        <span
          title={data.filePath}
          className="min-w-0 flex-1 truncate font-mono font-medium text-foreground"
        >
          {data.filePath}
        </span>
        {data.branch ? (
          <span className="hidden shrink-0 rounded-sm bg-secondary px-1.5 py-0.5 font-mono text-2xs text-muted-foreground sm:inline-flex">
            {data.branch}
          </span>
        ) : null}
        <span
          aria-label={`${data.additions} ${pick(SESSION_WORKSPACE_COPY.diffHeaderAdditions)}`}
          className="shrink-0 font-mono text-2xs text-diff-add-fg tabular-nums"
        >
          +{data.additions}
        </span>
        <span
          aria-label={`${data.deletions} ${pick(SESSION_WORKSPACE_COPY.diffHeaderDeletions)}`}
          className="shrink-0 font-mono text-2xs text-diff-del-fg tabular-nums"
        >
          -{data.deletions}
        </span>
      </div>

      <div
        tabIndex={0}
        className="min-h-0 flex-1 overflow-auto py-2 font-mono text-xs leading-5 focus-visible:outline-2 focus-visible:outline-ring"
      >
        {data.lines.map((line, index) => (
          <div
            key={`${data.filePath}-${index}`}
            className={cn(
              'flex min-w-max items-baseline px-3.5',
              line.kind === 'add' && 'bg-diff-add-bg text-diff-add-fg',
              line.kind === 'del' && 'bg-diff-del-bg text-diff-del-fg',
              line.kind === 'ctx' && 'text-muted-foreground',
            )}
          >
            <span className="w-8 shrink-0 pr-2.5 text-right text-2xs tabular-nums select-none">
              {line.lineNo}
            </span>
            <span className="w-4 shrink-0 select-none">
              {line.kind === 'add' ? '+' : line.kind === 'del' ? '-' : ' '}
            </span>
            <span className="whitespace-pre">{line.code}</span>
          </div>
        ))}
      </div>
    </div>
  );
}

/** 右侧终端输出面板（纸面底色对齐 `--paper`，保留 `--term-fg` 与横向滚动防右缘裁切）。 */
function WorkbenchTerminalPane({ data }: { data: WorkbenchTerminalData }) {
  const { pick } = useI18n();
  const [cleared, setCleared] = useState(false);

  return (
    <div
      data-testid="workbench-terminal-pane"
      className="flex h-full min-h-0 flex-col bg-paper text-term-fg"
    >
      <div className="flex min-w-0 items-center gap-2 border-b border-border-subtle px-3.5 py-2 text-xs text-muted-foreground">
        <TerminalIcon aria-hidden="true" className="size-3.5 shrink-0" />
        <span className="shrink-0 font-mono font-medium text-foreground">
          {data.shellLabel}
        </span>
        <span title={data.cwd} className="min-w-0 flex-1 truncate font-mono">
          {data.cwd}
        </span>
        {data.running ? <Breathing /> : null}
        <Button
          type="button"
          size="xs"
          variant="ghost"
          data-testid="workbench-terminal-clear-btn"
          aria-label={pick(SESSION_WORKSPACE_COPY.clearTerminal)}
          onClick={() => {
            setCleared((prev) => !prev);
          }}
        >
          <Trash2 aria-hidden="true" className="size-3" />
          <span>{pick(SESSION_WORKSPACE_COPY.clearTerminal)}</span>
        </Button>
      </div>

      <div
        tabIndex={0}
        className="min-h-0 flex-1 overflow-auto p-3.5 font-mono text-xs leading-6 focus-visible:outline-2 focus-visible:outline-ring"
      >
        {cleared ? (
          <div className="text-muted-foreground">
            {pick(SESSION_WORKSPACE_COPY.terminalCleared)}
          </div>
        ) : (
          <div className="min-w-max pr-3.5">
            {data.lines.map((line) => (
              <div
                key={line.id}
                className={cn(
                  'whitespace-pre',
                  line.kind === 'cmd' && 'font-semibold text-foreground',
                  line.kind === 'success' && 'text-success',
                  line.kind === 'error' && 'text-destructive',
                  line.kind === 'muted' && 'text-muted-foreground',
                )}
              >
                {line.text}
              </div>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}

/** 右侧预览 / 工具输出面板。 */
function WorkbenchPreviewPane({ data }: { data: WorkbenchPreviewData }) {
  const { pick } = useI18n();

  return (
    <div
      data-testid="workbench-preview-pane"
      className="flex h-full min-h-0 flex-col bg-paper text-foreground"
    >
      <div className="flex min-w-0 items-center gap-2 border-b border-border-subtle px-3.5 py-2 text-xs">
        <Globe
          aria-hidden="true"
          className="size-3.5 shrink-0 text-muted-foreground"
        />
        <span
          title={data.url}
          className="min-w-0 flex-1 truncate font-mono text-muted-foreground"
        >
          {data.url}
        </span>
        <span className="shrink-0 rounded-sm bg-secondary px-1.5 py-0.5 text-2xs font-medium text-foreground">
          {pick(data.statusLabel)}
        </span>
      </div>

      <div className="min-h-0 flex-1 overflow-y-auto p-4">
        <div className="flex flex-col gap-3">
          <div className="text-sm font-semibold text-foreground">
            {pick(data.title)}
          </div>
          <p className="m-0 text-xs leading-relaxed text-muted-foreground">
            {pick(data.summary)}
          </p>

          <div className="rounded-lg border border-border bg-card p-3">
            <div className="mb-2 text-2xs font-semibold text-muted-foreground uppercase">
              {pick(SESSION_WORKSPACE_COPY.previewChecksTitle)}
            </div>
            <div className="flex flex-col gap-1.5">
              {data.checks.map((chk) => (
                <div
                  key={chk.id}
                  className="flex items-center gap-2 text-xs text-foreground"
                >
                  {chk.passed ? (
                    <Check
                      aria-hidden="true"
                      className="size-3.5 shrink-0 text-success"
                    />
                  ) : (
                    <CircleX
                      aria-hidden="true"
                      className="size-3.5 shrink-0 text-destructive"
                    />
                  )}
                  <span className="min-w-0 flex-1 [overflow-wrap:anywhere] break-words">
                    {pick(chk.label)}
                  </span>
                </div>
              ))}
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}

/** 校验运行时标签内容声明是否为合法结构化对象（免疫原型链属性误入）。 */
function isValidTabContentSpec(
  value: unknown,
): value is WorkbenchTabContentSpec {
  if (typeof value !== 'object' || value === null) return false;
  const kind: unknown = Reflect.get(value, 'kind');
  return (
    kind === 'btw' ||
    kind === 'diff' ||
    kind === 'terminal' ||
    kind === 'preview'
  );
}

/** 统一分发渲染右侧工作台标签内容（保活于 `SplitWorkbenchCanvas` Portal 内）。 */
export function WorkbenchSideTabContent({
  tab,
  spec,
  context,
  onSendBtwMessage,
  onMergeBtwConclusion,
  onPromoteBtw,
}: {
  tab: SplitWorkbenchTab;
  spec: WorkbenchTabContentSpec | undefined;
  context: SplitWorkbenchTabRenderContext;
  onSendBtwMessage: (tabId: string, text: string) => void;
  onMergeBtwConclusion: (tabId: string) => void;
  onPromoteBtw: (tabId: string) => void;
}) {
  const safeSpec = isValidTabContentSpec(spec) ? spec : undefined;
  if (!safeSpec || safeSpec.kind === 'btw') {
    const btwSpec = safeSpec?.kind === 'btw' ? safeSpec : undefined;
    return (
      <SideQuestionPane
        title={btwSpec?.title ?? tab.title}
        messages={btwSpec?.messages ?? []}
        status={btwSpec?.status ?? 'ready'}
        mergeBlockedReason={btwSpec?.mergeBlockedReason ?? null}
        hideCloseButton
        onClose={context.closeSelf}
        onSendMessage={(text) => {
          onSendBtwMessage(tab.id, text);
        }}
        onMergeConclusion={() => {
          onMergeBtwConclusion(tab.id);
        }}
        onPromote={() => {
          onPromoteBtw(tab.id);
        }}
      />
    );
  }

  if (safeSpec.kind === 'diff') {
    return <WorkbenchDiffPane data={safeSpec.data} />;
  }

  if (safeSpec.kind === 'terminal') {
    return <WorkbenchTerminalPane data={safeSpec.data} />;
  }

  return <WorkbenchPreviewPane data={safeSpec.data} />;
}
