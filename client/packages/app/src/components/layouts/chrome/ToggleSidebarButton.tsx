import { useChromeI18n } from './chrome-i18n';
import type { SidebarVisualState } from './chrome-types';

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { isMac as detectIsMac } from '@/lib/platform';
import { cn } from '@/utils/cn';

export interface ToggleSidebarButtonProps {
  /** 当前侧栏三态，决定空心/实心左侧槽图标、高亮底、`aria-pressed` 与双语 Tooltip。 */
  visualState: SidebarVisualState;
  onClick?: () => void;
  /** 覆盖平台判断以控制快捷键显示（macOS `⌘B`，其他 `Ctrl+B`）。 */
  isMac?: boolean;
  /** 可选 `data-testid` 前缀（默认 `'chrome'`）。 */
  testIdPrefix?: string;
  className?: string;
}

/**
 * 原生 macOS 风格 `Toggle Sidebar` 三态按钮：
 * - `collapsed`（居主顶栏最左）：空心 `PanelLeft`，Tooltip「展开并固定侧栏 ⌘B」；
 * - `hover-peek`（居侧栏顶栏最右 `right: 10px`）：空心 `PanelLeft`，Tooltip「固定侧栏 ⌘B」；
 * - `pinned`（居侧栏顶栏最右 `right: 10px`）：实心左侧槽 `PanelLeftPinned` + 轻高亮底，Tooltip「收起侧栏 ⌘B」。
 * 图标形态切换使用 `.ello-enter-morph` 柔和过渡，并遵循 `prefers-reduced-motion: reduce`。
 */
export function ToggleSidebarButton({
  visualState,
  onClick,
  isMac,
  testIdPrefix = 'chrome',
  className,
}: ToggleSidebarButtonProps) {
  const { pick } = useChromeI18n();
  const mac = isMac ?? detectIsMac();
  const shortcut = mac ? '⌘B' : 'Ctrl+B';
  const ariaShortcut = mac ? 'Meta+B' : 'Control+B';

  const isPinned = visualState === 'pinned';
  const label =
    visualState === 'collapsed'
      ? pick({ zh: '展开并固定侧栏', en: 'Expand & pin sidebar' })
      : visualState === 'hover-peek'
        ? pick({ zh: '固定侧栏', en: 'Keep sidebar open' })
        : pick({ zh: '收起侧栏', en: 'Collapse sidebar' });

  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <button
          type="button"
          data-testid={`${testIdPrefix}-toggle-sidebar`}
          data-sidebar-toggle-state={visualState}
          aria-label={label}
          aria-pressed={isPinned}
          aria-keyshortcuts={ariaShortcut}
          onClick={onClick}
          className={cn(
            'app-no-drag ello-press inline-flex size-[28px] shrink-0 items-center justify-center rounded-[var(--radius-sm)] transition-colors duration-[120ms]',
            isPinned
              ? 'bg-foreground/[0.085] text-foreground hover:bg-foreground/[0.12]'
              : 'text-muted-foreground hover:bg-foreground/[0.05] hover:text-foreground',
            className,
          )}
        >
          <span
            key={isPinned ? 'pinned' : 'hollow'}
            className="ello-enter-morph inline-flex items-center justify-center"
          >
            {isPinned ? (
              <svg
                width="16"
                height="16"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                strokeWidth="1.7"
                strokeLinecap="round"
                strokeLinejoin="round"
                aria-hidden="true"
                data-icon="panel-left-pinned"
              >
                <rect width="18" height="18" x="3" y="3" rx="2.5" />
                <path
                  d="M5.5 3.5h3.5v17H5.5a2 2 0 0 1-2-2v-13a2 2 0 0 1 2-2Z"
                  fill="currentColor"
                  stroke="none"
                />
                <path d="M9 3v18" />
              </svg>
            ) : (
              <svg
                width="16"
                height="16"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                strokeWidth="1.7"
                strokeLinecap="round"
                strokeLinejoin="round"
                aria-hidden="true"
                data-icon="panel-left-hollow"
              >
                <rect width="18" height="18" x="3" y="3" rx="2.5" />
                <path d="M9 3v18" />
              </svg>
            )}
          </span>
        </button>
      </TooltipTrigger>
      <TooltipContent side="bottom">
        <span>{label}</span>
        <kbd
          data-slot={`${testIdPrefix}-tooltip-kbd`}
          className="pointer-events-none inline-flex h-[18px] w-fit min-w-[18px] items-center justify-center rounded-[var(--radius-xs)] border border-border bg-paper-inset px-1 font-mono text-2xs font-medium text-muted-foreground tabular-nums select-none"
        >
          {shortcut}
        </kbd>
      </TooltipContent>
    </Tooltip>
  );
}
