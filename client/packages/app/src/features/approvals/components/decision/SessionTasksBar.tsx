import { Check, ChevronDown, CircleSlash } from 'lucide-react';
import { useState } from 'react';

import {
  partitionSessionTasks,
  type SessionTaskEntry,
  type SessionTaskStatus,
} from './decision-types';

import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface SessionTasksBarProps {
  /** 当前会话关联的全部任务；为空数组时不渲染任何 DOM。 */
  tasks: readonly SessionTaskEntry[];
  /**
   * 单任务为 `needs_you` 时是否已在对话流中呈现内联待决决策卡（默认 `true`）。
   * 为 `true` 且会话仅关联这 1 个待决任务时返回 `null`，避免顶栏浮条与对话内决策卡重复刷屏。
   */
  hasInlineDecisionCard?: boolean;
  /** 顶栏直接铺出的未完成任务胶囊上限（默认 `3`，其余收拢入「还有 N 个」弹出列表）。 */
  maxVisibleActive?: number;
  /** 点击任意任务胶囊或弹出列表中的任务条目时的回调（滚动定位待决决策卡或打开详情/一叠）。 */
  onSelectTask?: (task: SessionTaskEntry) => void;
  className?: string;
}

function ActiveStatusDot({ status }: { status: SessionTaskStatus }) {
  return (
    <span
      aria-hidden
      className={cn(
        'size-[6px] shrink-0 rounded-full',
        status === 'needs_you'
          ? 'bg-warning-dot'
          : status === 'in_progress'
            ? 'bg-running'
            : 'bg-muted-foreground',
      )}
    />
  );
}

/**
 * 会话顶部任务胶囊条：
 * - 无任务或仅关联 1 个正在对话流内呈现内联待决决策卡的 `needs_you` 任务时返回 `null`，保持零占位、零噪音；
 * - 存在 `>= 2` 个任务、或存在后台/已完成单任务需要快捷进 Deck 时按 `needs_you` -> `in_progress` -> `waiting` 展示最多 3 个描边胶囊，
 *   超出部分折叠为「还有 N 个」弹出列表；
 * - 已完成 / 已取消任务收敛为末尾安静的「已完成 N」弹出列表；
 * - 点击任意胶囊或弹出条目即触发 `onSelectTask`（定位当前会话内待决决策卡或打开工作项详情）。
 */
export function SessionTasksBar({
  tasks,
  hasInlineDecisionCard = true,
  maxVisibleActive = 3,
  onSelectTask,
  className,
}: SessionTasksBarProps) {
  const { pick } = useI18n();
  const [moreOpen, setMoreOpen] = useState(false);
  const [doneOpen, setDoneOpen] = useState(false);

  if (tasks.length === 0) return null;
  if (
    tasks.length === 1 &&
    tasks[0]?.status === 'needs_you' &&
    hasInlineDecisionCard
  ) {
    return null;
  }

  const { active, completed } = partitionSessionTasks(tasks);
  const limit = Math.max(0, maxVisibleActive);
  const visibleActive = active.slice(0, limit);
  const overflowActive = active.slice(limit);

  const handleSelect = (task: SessionTaskEntry) => {
    setMoreOpen(false);
    setDoneOpen(false);
    onSelectTask?.(task);
  };

  return (
    <div
      role="group"
      aria-label={pick({ zh: '当前会话任务', en: 'Session tasks' })}
      data-testid="session-tasks-bar"
      className={cn(
        'flex shrink-0 flex-wrap items-center justify-center gap-1.5 border-b border-border-subtle bg-paper px-4 py-2',
        className,
      )}
    >
      {visibleActive.map((task) => (
        <button
          key={task.id}
          type="button"
          data-testid={`session-task-pill-${task.id}`}
          data-task-status={task.status}
          title={task.title}
          onClick={() => {
            handleSelect(task);
          }}
          className="ello-press-subtle inline-flex h-[26px] max-w-[200px] cursor-pointer items-center gap-1.5 rounded-full border border-border bg-transparent px-2.5 text-xs text-foreground transition-colors hover:bg-foreground/[0.045] focus-visible:outline-2 focus-visible:outline-ring"
        >
          <ActiveStatusDot status={task.status} />
          <span className="min-w-0 truncate">{task.title}</span>
        </button>
      ))}

      {overflowActive.length > 0 && (
        <Popover open={moreOpen} onOpenChange={setMoreOpen}>
          <PopoverTrigger asChild>
            <button
              type="button"
              data-testid="session-tasks-overflow-trigger"
              className="ello-press-subtle inline-flex h-[26px] shrink-0 cursor-pointer items-center gap-1 rounded-full border border-border bg-transparent px-2.5 text-xs whitespace-nowrap text-muted-foreground tabular-nums transition-colors hover:bg-foreground/[0.045] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              <span>
                {pick({
                  zh: `还有 ${overflowActive.length} 个`,
                  en: `+${overflowActive.length} more`,
                })}
              </span>
              <ChevronDown aria-hidden className="size-3 shrink-0" />
            </button>
          </PopoverTrigger>
          <PopoverContent
            align="center"
            data-testid="session-tasks-overflow-popover"
            className="w-[260px] max-w-[calc(100vw-24px)] p-1.5"
          >
            <div className="flex flex-col gap-0.5">
              {overflowActive.map((task) => (
                <button
                  key={task.id}
                  type="button"
                  data-testid={`session-task-overflow-item-${task.id}`}
                  title={task.title}
                  onClick={() => {
                    handleSelect(task);
                  }}
                  className="flex min-h-[30px] w-full cursor-pointer items-center gap-2 rounded-[var(--radius-sm)] px-2 py-1 text-left text-xs text-foreground transition-colors hover:bg-foreground/[0.05] focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <ActiveStatusDot status={task.status} />
                  <span className="min-w-0 flex-1 truncate">{task.title}</span>
                  {task.ageLabel && (
                    <span className="shrink-0 font-mono text-2xs text-muted-foreground tabular-nums">
                      {task.ageLabel}
                    </span>
                  )}
                </button>
              ))}
            </div>
          </PopoverContent>
        </Popover>
      )}

      {completed.length > 0 && (
        <Popover open={doneOpen} onOpenChange={setDoneOpen}>
          <PopoverTrigger asChild>
            <button
              type="button"
              data-testid="session-tasks-completed-trigger"
              className="ello-press-subtle inline-flex h-[26px] shrink-0 cursor-pointer items-center gap-1 rounded-full border border-transparent bg-transparent px-2.5 text-xs whitespace-nowrap text-muted-foreground tabular-nums transition-colors hover:bg-foreground/[0.045] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              <span>
                {pick({
                  zh: `已完成 ${completed.length}`,
                  en: `Done ${completed.length}`,
                })}
              </span>
            </button>
          </PopoverTrigger>
          <PopoverContent
            align="center"
            data-testid="session-tasks-completed-popover"
            className="w-[260px] max-w-[calc(100vw-24px)] p-1.5"
          >
            <div className="flex flex-col gap-0.5">
              {completed.map((task) => (
                <button
                  key={task.id}
                  type="button"
                  data-testid={`session-task-completed-item-${task.id}`}
                  title={task.title}
                  onClick={() => {
                    handleSelect(task);
                  }}
                  className="flex min-h-[30px] w-full cursor-pointer items-center gap-2 rounded-[var(--radius-sm)] px-2 py-1 text-left text-xs text-muted-foreground transition-colors hover:bg-foreground/[0.05] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                >
                  {task.status === 'cancelled' ? (
                    <CircleSlash aria-hidden className="size-3.5 shrink-0" />
                  ) : (
                    <Check
                      aria-hidden
                      className="size-3.5 shrink-0 text-success"
                      strokeWidth={2.3}
                    />
                  )}
                  <span className="min-w-0 flex-1 truncate">{task.title}</span>
                  {task.ageLabel && (
                    <span className="shrink-0 font-mono text-2xs tabular-nums">
                      {task.ageLabel}
                    </span>
                  )}
                </button>
              ))}
            </div>
          </PopoverContent>
        </Popover>
      )}
    </div>
  );
}
