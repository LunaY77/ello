/**
 * 新建标签页启动器（`NewTabLauncher`）：
 * - 统一承接顶栏 `+`、`⌘T` 与分屏标签栏 `+` 打开的瞬态启动页签；
 * - 支持自动聚焦 Pill Omnibox、实时过滤 4 项核心动作 / 当前 Bot 最近会话 / 工作区变更文件，
 *   以及输入 `localhost:*` / `http(s)://*` / 有效域名时动态置顶「打开网址」动作行；
 * - 键盘 `↑ / ↓` 严格 `0ms` 瞬切（`transition-none`），`Enter` / 单击原地替换当前页签，
 *   `⌘Click` / `⌘Enter` 或单栏行尾 `Columns2` 钮直接拆入右侧分屏并销毁瞬态页签；
 * - `Esc` 先清空非空输入、空输入时立即关闭当前瞬态页签；
 * - 响应式适配单栏全宽（`max-w-[520px]`）与分屏半宽紧凑态（`< 640px`，`max-w-[448px]`）。
 */

import {
  ChevronRight,
  Columns2,
  FileCode2,
  FileDiff,
  Globe,
  MessageSquare,
  MessageSquarePlus,
  Search,
  Terminal,
} from 'lucide-react';
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
  type MouseEvent as ReactMouseEvent,
} from 'react';

import {
  filterLauncherEntries,
  formatShortWorktreePath,
  type LauncherCoreActionItem,
  type LauncherFlatItem,
  type LauncherGitFlag,
  type LauncherRecentSession,
  type LauncherWorkspaceFile,
} from './new-tab-launcher-helpers';

import { Kbd } from '@/components/ui/kbd';
import { useI18n } from '@/hooks/use-i18n';
import { isImeComposingKeyEvent, primaryModifier } from '@/lib/keymap';
import { isMac as detectIsMac } from '@/lib/platform';
import { cn } from '@/utils/cn';

/** 触发分屏半宽紧凑态的面板宽度阈值（px）。 */
export const LAUNCHER_COMPACT_BREAKPOINT = 640;

export interface NewTabLauncherProps {
  /** 当前归属 Bot 的纯显示名（零 `@` 前缀）。 */
  botName: string;
  /** 当前 Bot 默认模型名（单栏全宽展示于「新对话」右侧元数据）。 */
  defaultModel?: string | null;
  /** 当前会话工作区路径（压缩后用于「终端」元数据）。 */
  worktreePath?: string | null;
  /** 当前工作区 Git 分支名（用于「终端」与「代码与变更」元数据）。 */
  branch?: string | null;
  /** 探测到的本机监听端口短地址（如 `localhost:5173`，无探测值时留空）。 */
  detectedPortLabel?: string | null;
  /** 当前 Bot 最近会话列表。 */
  recentSessions?: readonly LauncherRecentSession[];
  /** 当前 Bot 总会话数（展示于「最近会话」计数胶囊）。 */
  totalRecentCount?: number;
  /** 当前工作区变更文件列表。 */
  changedFiles?: readonly LauncherWorkspaceFile[];
  /** 当前工作区变更文件总数（展示于「工作区变更」计数胶囊与「代码与变更」元数据）。 */
  totalChangedCount?: number;
  /** 当前页签是否处于激活态（仅激活时自动抢占输入框焦点）。 */
  isActive?: boolean;
  /** 外部聚焦脉冲信号（重复点击 `+` 或 `⌘T` 递增，驱动 Omnibox 重新聚焦并全选）。 */
  focusSignal?: number;
  /** 可选覆盖紧凑态判定（供 Storybook 与确定性单测使用）。 */
  compactOverride?: boolean;
  /** 可选覆盖快捷键平台（macOS 显示 `⌘`，其他平台显示 `Ctrl+`）。 */
  isMac?: boolean;
  /** 选择「新对话」回调（强制绑定当前 `botId`）。 */
  onNewChat: (options: { openInRightSplit: boolean }) => void;
  /** 选择「终端」回调。 */
  onOpenTerminal: (options: { openInRightSplit: boolean }) => void;
  /** 选择「浏览器」或动态「打开网址」回调。 */
  onOpenBrowser: (options: { url?: string; openInRightSplit: boolean }) => void;
  /** 选择「代码与变更」或单个工作区变更文件回调。 */
  onOpenCode: (options: {
    filePath?: string;
    openInRightSplit: boolean;
  }) => void;
  /** 选择当前 Bot 的某条最近会话回调。 */
  onOpenRecentSession: (
    session: LauncherRecentSession,
    options: { openInRightSplit: boolean },
  ) => void;
  /** 点击「全部会话 ›」跳转 `/b/:botId` 回调。 */
  onViewAllChats?: () => void;
  /** 空输入按 `Esc` 关闭当前瞬态页签回调。 */
  onDismiss: () => void;
  className?: string;
}

function cleanBotName(raw: string): string {
  return raw.trim().replace(/^@+/, '');
}

function renderActionIcon(kind: LauncherCoreActionItem['kind']) {
  switch (kind) {
    case 'chat':
      return <MessageSquarePlus aria-hidden="true" className="size-[15px]" />;
    case 'terminal':
      return <Terminal aria-hidden="true" className="size-[15px]" />;
    case 'browser':
    case 'url':
      return <Globe aria-hidden="true" className="size-[15px]" />;
    case 'code':
      return <FileDiff aria-hidden="true" className="size-[15px]" />;
  }
}

function renderRecentStatusLead(status: LauncherRecentSession['status']) {
  if (status === 'needs_you') {
    return (
      <span
        aria-hidden="true"
        className="size-[6px] rounded-full bg-warning-dot"
      />
    );
  }
  if (status === 'running') {
    return (
      <span
        aria-hidden="true"
        className="size-[6px] animate-breathe rounded-full bg-running"
      />
    );
  }
  if (status === 'failed') {
    return (
      <span
        aria-hidden="true"
        className="size-[6px] rounded-full bg-destructive"
      />
    );
  }
  return <MessageSquare aria-hidden="true" className="size-[14px]" />;
}

function gitFlagClass(flag: LauncherGitFlag): string {
  switch (flag) {
    case 'M':
      return 'text-warning';
    case 'A':
      return 'text-success';
    case 'D':
      return 'text-destructive';
    case 'R':
      return 'text-running';
  }
}

export function NewTabLauncher({
  botName,
  defaultModel = null,
  worktreePath = null,
  branch = null,
  detectedPortLabel = null,
  recentSessions = [],
  totalRecentCount,
  changedFiles = [],
  totalChangedCount,
  isActive = true,
  focusSignal = 0,
  compactOverride,
  isMac,
  onNewChat,
  onOpenTerminal,
  onOpenBrowser,
  onOpenCode,
  onOpenRecentSession,
  onViewAllChats,
  onDismiss,
  className,
}: NewTabLauncherProps) {
  const { t } = useI18n();
  const mac = isMac ?? detectIsMac();
  const containerRef = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLInputElement>(null);

  const [query, setQuery] = useState('');
  const [activeIndex, setActiveIndex] = useState(0);
  const [measuredWidth, setMeasuredWidth] = useState(0);

  useLayoutEffect(() => {
    if (compactOverride !== undefined) return;
    const el = containerRef.current;
    if (!el) return;

    const measure = () => {
      const width = Math.round(el.getBoundingClientRect().width);
      if (width > 0) {
        setMeasuredWidth((prev) => (prev === width ? prev : width));
      }
    };

    measure();
    if (typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => {
      observer.disconnect();
    };
  }, [compactOverride]);

  const isCompact =
    compactOverride ??
    (measuredWidth > 0 && measuredWidth < LAUNCHER_COMPACT_BREAKPOINT);

  // 打开启动器或再次点击 `+` / `⌘T` 幂等聚焦时自动聚焦 Omnibox 并选中已有查询词
  useEffect(() => {
    if (!isActive) return;
    const input = inputRef.current;
    if (!input) return;
    input.focus();
    if (focusSignal > 0 && input.value.length > 0) {
      input.select();
    }
  }, [focusSignal, isActive]);

  const displayBotName = cleanBotName(botName);
  const shortPath = useMemo(
    () => formatShortWorktreePath(worktreePath),
    [worktreePath],
  );
  const cleanBranch = branch?.trim() ?? '';
  const cleanModel = defaultModel?.trim() ?? '';
  const cleanPort = detectedPortLabel?.trim() ?? '';
  const resolvedChangedCount = totalChangedCount ?? changedFiles.length;
  const resolvedRecentCount = totalRecentCount ?? recentSessions.length;

  const baseActions = useMemo<LauncherCoreActionItem[]>(() => {
    const newChatMeta =
      !isCompact && cleanModel
        ? `${displayBotName} · ${cleanModel}`
        : displayBotName;
    const terminalMeta = [shortPath, cleanBranch].filter(Boolean).join(' · ');
    const codeMetaParts: string[] = [];
    if (cleanBranch) codeMetaParts.push(cleanBranch);
    if (resolvedChangedCount > 0) {
      codeMetaParts.push(
        t('launcher.changedCount', { count: resolvedChangedCount }),
      );
    }

    return [
      {
        id: 'new-chat',
        kind: 'chat',
        label: t('launcher.actionNewChat'),
        meta: newChatMeta,
        monoMeta: false,
        shortcut: mac ? '⌘N' : 'Ctrl+N',
        canSplit: !isCompact,
      },
      {
        id: 'terminal',
        kind: 'terminal',
        label: t('launcher.actionTerminal'),
        meta: terminalMeta,
        monoMeta: true,
        shortcut: mac ? '⌘J' : 'Ctrl+J',
        canSplit: !isCompact,
      },
      {
        id: 'browser',
        kind: 'browser',
        label: t('launcher.actionBrowser'),
        meta: cleanPort,
        monoMeta: true,
        shortcut: mac ? '⌘⇧B' : 'Ctrl+Shift+B',
        canSplit: !isCompact,
      },
      {
        id: 'code',
        kind: 'code',
        label: t('launcher.actionCode'),
        meta: codeMetaParts.join(' · '),
        monoMeta: true,
        shortcut: mac ? '⌘⇧G' : 'Ctrl+Shift+G',
        canSplit: !isCompact,
      },
    ];
  }, [
    cleanBranch,
    cleanModel,
    cleanPort,
    displayBotName,
    isCompact,
    mac,
    resolvedChangedCount,
    shortPath,
    t,
  ]);

  const model = useMemo(
    () =>
      filterLauncherEntries({
        query,
        openUrlLabel: t('launcher.actionOpenUrl'),
        baseActions,
        recentSessions,
        changedFiles,
        isCompact,
      }),
    [baseActions, changedFiles, isCompact, query, recentSessions, t],
  );

  const clampedIndex =
    model.flat.length > 0
      ? Math.min(Math.max(0, activeIndex), model.flat.length - 1)
      : -1;

  const flatIndexByKey = useMemo(() => {
    const map = new Map<string, number>();
    model.flat.forEach((entry, idx) => {
      if (entry.section === 'action') {
        map.set(`action:${entry.item.id}`, idx);
      } else if (entry.section === 'recent') {
        map.set(`recent:${entry.item.id}`, idx);
      } else {
        map.set(`file:${entry.item.path}`, idx);
      }
    });
    return map;
  }, [model.flat]);

  const activateEntry = useCallback(
    (entry: LauncherFlatItem, openInRightSplit: boolean) => {
      if (entry.section === 'action') {
        switch (entry.item.kind) {
          case 'url':
            onOpenBrowser({ url: entry.item.url, openInRightSplit });
            return;
          case 'chat':
            onNewChat({ openInRightSplit });
            return;
          case 'terminal':
            onOpenTerminal({ openInRightSplit });
            return;
          case 'browser':
            onOpenBrowser({
              url: cleanPort
                ? /^https?:\/\//i.test(cleanPort)
                  ? cleanPort
                  : `http://${cleanPort}`
                : undefined,
              openInRightSplit,
            });
            return;
          case 'code':
            onOpenCode({ openInRightSplit });
            return;
        }
      }
      if (entry.section === 'recent') {
        onOpenRecentSession(entry.item, { openInRightSplit });
        return;
      }
      onOpenCode({ filePath: entry.item.path, openInRightSplit });
    },
    [
      cleanPort,
      onNewChat,
      onOpenBrowser,
      onOpenCode,
      onOpenRecentSession,
      onOpenTerminal,
    ],
  );

  const handleKeyDown = useCallback(
    (event: ReactKeyboardEvent<HTMLInputElement>) => {
      if (isImeComposingKeyEvent(event)) return;

      if (event.key === 'ArrowDown') {
        event.preventDefault();
        if (model.flat.length > 0) {
          setActiveIndex((prev) => {
            const base = Math.min(Math.max(0, prev), model.flat.length - 1);
            return (base + 1) % model.flat.length;
          });
        }
        return;
      }
      if (event.key === 'ArrowUp') {
        event.preventDefault();
        if (model.flat.length > 0) {
          setActiveIndex((prev) => {
            const base = Math.min(Math.max(0, prev), model.flat.length - 1);
            return (base - 1 + model.flat.length) % model.flat.length;
          });
        }
        return;
      }
      if (event.key === 'Escape') {
        event.preventDefault();
        event.stopPropagation();
        if (query.length > 0) {
          setQuery('');
          setActiveIndex(0);
        } else {
          onDismiss();
        }
        return;
      }
      if (event.key === 'Enter') {
        if (clampedIndex >= 0) {
          const target = model.flat[clampedIndex];
          if (target) {
            event.preventDefault();
            event.stopPropagation();
            activateEntry(target, event.metaKey || event.ctrlKey);
          }
        }
        return;
      }

      if (primaryModifier(event, mac)) {
        const lower = event.key.toLowerCase();
        if (!event.shiftKey && lower === 'n') {
          event.preventDefault();
          event.stopPropagation();
          onNewChat({ openInRightSplit: false });
          return;
        }
        if (!event.shiftKey && lower === 'j') {
          event.preventDefault();
          event.stopPropagation();
          onOpenTerminal({ openInRightSplit: false });
          return;
        }
        if (event.shiftKey && lower === 'b') {
          event.preventDefault();
          event.stopPropagation();
          onOpenBrowser({
            url: cleanPort
              ? /^https?:\/\//i.test(cleanPort)
                ? cleanPort
                : `http://${cleanPort}`
              : undefined,
            openInRightSplit: false,
          });
          return;
        }
        if (event.shiftKey && lower === 'g') {
          event.preventDefault();
          event.stopPropagation();
          onOpenCode({ openInRightSplit: false });
        }
      }
    },
    [
      activateEntry,
      clampedIndex,
      cleanPort,
      mac,
      model.flat,
      onDismiss,
      onNewChat,
      onOpenBrowser,
      onOpenCode,
      onOpenTerminal,
      query.length,
    ],
  );

  const handleContainerKeyDown = useCallback(
    (event: ReactKeyboardEvent<HTMLDivElement>) => {
      if (event.defaultPrevented || isImeComposingKeyEvent(event)) return;
      if (event.key !== 'Escape') return;
      event.preventDefault();
      event.stopPropagation();
      if (query.length > 0) {
        setQuery('');
        setActiveIndex(0);
        inputRef.current?.focus();
      } else {
        onDismiss();
      }
    },
    [onDismiss, query.length],
  );

  const isSplitModifierClick = (
    event: ReactMouseEvent<HTMLButtonElement>,
  ): boolean => event.metaKey || event.ctrlKey;

  const splitOpenLabel = t('launcher.openInSplit');

  return (
    <div
      ref={containerRef}
      data-testid="new-tab-launcher"
      data-compact={isCompact ? 'true' : 'false'}
      onKeyDown={handleContainerKeyDown}
      className={cn(
        'flex h-full min-h-0 flex-1 justify-center overflow-y-auto bg-paper text-foreground',
        isCompact
          ? 'px-[20px] pt-[32px] pb-[28px]'
          : 'px-[28px] pt-[58px] pb-[40px]',
        className,
      )}
    >
      <div
        className={cn(
          'flex w-full flex-col',
          isCompact ? 'max-w-[448px]' : 'max-w-[520px]',
        )}
      >
        {/* 顶部 Pill Omnibox（自动聚焦） */}
        <label
          data-testid="new-tab-launcher-omnibox"
          className={cn(
            'flex w-full items-center gap-[10px] rounded-full border border-border bg-card text-muted-foreground shadow-[0_1px_2px_rgb(0_0_0/0.04)] transition-[border-color,background-color] duration-[140ms] ease-[var(--ease-out)] focus-within:border-ring focus-within:bg-paper focus-within:text-foreground',
            isCompact ? 'h-[40px] px-[14px]' : 'h-[42px] px-[15px]',
          )}
        >
          <Search aria-hidden="true" className="size-[15px] shrink-0" />
          <input
            ref={inputRef}
            type="text"
            data-testid="new-tab-launcher-input"
            aria-label={t('launcher.omniboxLabel')}
            value={query}
            placeholder={t('launcher.omniboxPlaceholder')}
            autoComplete="off"
            spellCheck={false}
            onChange={(event) => {
              setQuery(event.target.value);
              setActiveIndex(0);
            }}
            onKeyDown={handleKeyDown}
            className="min-w-0 flex-1 border-0 bg-transparent text-sm text-foreground outline-none placeholder:text-muted-foreground focus-visible:outline-none"
          />
        </label>

        {/* 四大核心新建动作（单行紧凑 38px，零灰色解释副文案） */}
        {model.actions.length > 0 ? (
          <div
            data-testid="new-tab-launcher-actions"
            className="mt-[16px] flex flex-col gap-[2px]"
          >
            {model.actions.map((action) => {
              const idx = flatIndexByKey.get(`action:${action.id}`) ?? -1;
              const isSelected = idx === clampedIndex;
              const entry: LauncherFlatItem = {
                section: 'action',
                item: action,
              };
              return (
                <div
                  key={action.id}
                  data-testid={`launcher-row-action-${action.id}`}
                  data-selected={isSelected ? 'true' : 'false'}
                  onMouseEnter={() => {
                    if (idx >= 0 && idx !== activeIndex) {
                      setActiveIndex(idx);
                    }
                  }}
                  className={cn(
                    'group/row flex h-[38px] items-center rounded-[var(--radius-md)] pr-[6px] transition-none',
                    isSelected ? 'bg-accent' : 'hover:bg-accent/65',
                  )}
                >
                  <button
                    type="button"
                    data-testid={`launcher-action-${action.id}`}
                    onClick={(event) => {
                      activateEntry(entry, isSplitModifierClick(event));
                    }}
                    className="flex h-full min-w-0 flex-1 items-center gap-[10px] rounded-[var(--radius-md)] pr-[8px] pl-[10px] text-left focus-visible:outline-2 focus-visible:outline-ring"
                  >
                    <span
                      className={cn(
                        'inline-flex size-[16px] shrink-0 items-center justify-center',
                        isSelected
                          ? 'text-foreground'
                          : 'text-muted-foreground',
                      )}
                    >
                      {renderActionIcon(action.kind)}
                    </span>
                    <span className="shrink-0 text-sm font-medium text-foreground">
                      {action.label}
                    </span>
                    {action.meta ? (
                      <span
                        data-testid={`launcher-action-meta-${action.id}`}
                        className={cn(
                          'ml-auto min-w-0 truncate text-muted-foreground',
                          action.monoMeta ? 'font-mono text-2xs' : 'text-xs',
                        )}
                      >
                        {action.meta}
                      </span>
                    ) : (
                      <span className="ml-auto" />
                    )}
                    <span className="inline-flex min-w-[38px] shrink-0 items-center justify-end">
                      <Kbd aria-hidden="true">{action.shortcut}</Kbd>
                    </span>
                  </button>

                  {action.canSplit ? (
                    <button
                      type="button"
                      data-testid={`launcher-action-split-${action.id}`}
                      title={splitOpenLabel}
                      aria-label={`${splitOpenLabel}: ${action.label}`}
                      onClick={() => {
                        activateEntry(entry, true);
                      }}
                      className={cn(
                        'ello-press ml-[4px] inline-flex size-[24px] shrink-0 items-center justify-center rounded-[var(--radius-xs)] text-muted-foreground hover:bg-foreground/[0.10] hover:text-foreground focus-visible:opacity-100 focus-visible:outline-2 focus-visible:outline-ring',
                        isSelected
                          ? 'opacity-85 hover:opacity-100'
                          : 'opacity-0 group-hover/row:opacity-85 hover:opacity-100',
                      )}
                    >
                      <Columns2 aria-hidden="true" className="size-[13px]" />
                    </button>
                  ) : null}
                </div>
              );
            })}
          </div>
        ) : null}

        {/* 工作区变更（紧跟核心工作区工具，避免与 ⌘K 全局会话跳转重复） */}
        {model.files.length > 0 ? (
          <section
            data-testid="new-tab-launcher-changes"
            aria-label={t('launcher.workspaceChanges')}
            className={cn(
              'flex flex-col gap-[2px]',
              isCompact ? 'mt-[18px]' : 'mt-[22px]',
            )}
          >
            <div className="flex items-center justify-between px-[10px] pb-[6px]">
              <span className="flex items-center gap-[6px]">
                <span className="text-2xs font-medium text-muted-foreground">
                  {t('launcher.workspaceChanges')}
                </span>
                <span className="inline-flex h-[16px] min-w-[16px] items-center justify-center rounded-full bg-muted px-[5px] font-mono text-2xs text-muted-foreground tabular-nums">
                  {resolvedChangedCount}
                </span>
              </span>
            </div>

            {model.files.map((file) => {
              const idx = flatIndexByKey.get(`file:${file.path}`) ?? -1;
              const isSelected = idx === clampedIndex;
              const entry: LauncherFlatItem = { section: 'file', item: file };
              return (
                <div
                  key={file.path}
                  data-testid={`launcher-row-file-${file.path}`}
                  data-selected={isSelected ? 'true' : 'false'}
                  onMouseEnter={() => {
                    if (idx >= 0 && idx !== activeIndex) {
                      setActiveIndex(idx);
                    }
                  }}
                  className={cn(
                    'flex h-[34px] items-center rounded-[var(--radius-sm)] pr-[6px] transition-none',
                    isSelected ? 'bg-accent' : 'hover:bg-accent/65',
                  )}
                >
                  <button
                    type="button"
                    data-testid={`launcher-file-${file.path}`}
                    onClick={(event) => {
                      activateEntry(entry, isSplitModifierClick(event));
                    }}
                    className="flex h-full min-w-0 flex-1 items-center gap-[10px] rounded-[var(--radius-sm)] pr-[8px] pl-[10px] text-left focus-visible:outline-2 focus-visible:outline-ring"
                  >
                    <span
                      className={cn(
                        'inline-flex size-[16px] shrink-0 items-center justify-center',
                        isSelected
                          ? 'text-foreground'
                          : 'text-muted-foreground',
                      )}
                    >
                      <FileCode2 aria-hidden="true" className="size-[14px]" />
                    </span>
                    <span className="shrink-0 font-mono text-xs font-medium text-foreground">
                      {file.fileName}
                    </span>
                    {file.dirTail ? (
                      <span className="ml-auto min-w-0 truncate font-mono text-2xs text-muted-foreground">
                        {file.dirTail}
                      </span>
                    ) : (
                      <span className="ml-auto" />
                    )}
                    <span
                      className={cn(
                        'w-[14px] shrink-0 text-center font-mono text-2xs font-semibold',
                        gitFlagClass(file.flag),
                      )}
                    >
                      {file.flag}
                    </span>
                  </button>
                </div>
              );
            })}
          </section>
        ) : null}

        {/* 当前 Bot 紧凑续聊（上限 2 条，窄分屏默认隐去以聚焦工具流） */}
        {model.recents.length > 0 ? (
          <section
            data-testid="new-tab-launcher-recents"
            aria-label={t('launcher.recentChats', { bot: displayBotName })}
            className={cn(
              'flex flex-col gap-[2px]',
              isCompact ? 'mt-[18px]' : 'mt-[22px]',
            )}
          >
            <div className="flex items-center justify-between px-[10px] pb-[6px]">
              <span className="flex items-center gap-[6px]">
                <span className="text-2xs font-medium text-muted-foreground">
                  {t('launcher.recentChats', { bot: displayBotName })}
                </span>
                <span className="inline-flex h-[16px] min-w-[16px] items-center justify-center rounded-full bg-muted px-[5px] font-mono text-2xs text-muted-foreground tabular-nums">
                  {resolvedRecentCount}
                </span>
              </span>
              {onViewAllChats ? (
                <button
                  type="button"
                  data-testid="new-tab-launcher-all-chats"
                  onClick={onViewAllChats}
                  className="inline-flex items-center gap-[2px] rounded-[var(--radius-xs)] text-2xs font-medium text-muted-foreground hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <span>{t('launcher.allChats')}</span>
                  <ChevronRight aria-hidden="true" className="size-[11px]" />
                </button>
              ) : null}
            </div>

            {model.recents.map((session) => {
              const idx = flatIndexByKey.get(`recent:${session.id}`) ?? -1;
              const isSelected = idx === clampedIndex;
              const entry: LauncherFlatItem = {
                section: 'recent',
                item: session,
              };
              return (
                <div
                  key={session.id}
                  data-testid={`launcher-row-recent-${session.id}`}
                  data-selected={isSelected ? 'true' : 'false'}
                  onMouseEnter={() => {
                    if (idx >= 0 && idx !== activeIndex) {
                      setActiveIndex(idx);
                    }
                  }}
                  className={cn(
                    'flex h-[34px] items-center rounded-[var(--radius-sm)] pr-[6px] transition-none',
                    isSelected ? 'bg-accent' : 'hover:bg-accent/65',
                  )}
                >
                  <button
                    type="button"
                    data-testid={`launcher-recent-${session.id}`}
                    onClick={(event) => {
                      activateEntry(entry, isSplitModifierClick(event));
                    }}
                    className="flex h-full min-w-0 flex-1 items-center gap-[10px] rounded-[var(--radius-sm)] pr-[8px] pl-[10px] text-left focus-visible:outline-2 focus-visible:outline-ring"
                  >
                    <span
                      className={cn(
                        'inline-flex size-[16px] shrink-0 items-center justify-center',
                        isSelected
                          ? 'text-foreground'
                          : 'text-muted-foreground',
                      )}
                    >
                      {renderRecentStatusLead(session.status)}
                    </span>
                    <span className="min-w-0 flex-1 truncate text-sm font-medium text-foreground">
                      {session.title}
                    </span>
                    {session.ageLabel ? (
                      <span className="ml-auto shrink-0 text-2xs text-muted-foreground tabular-nums">
                        {session.ageLabel}
                      </span>
                    ) : null}
                  </button>
                </div>
              );
            })}
          </section>
        ) : null}

        {/* 空过滤态 */}
        {model.flat.length === 0 ? (
          <div
            data-testid="new-tab-launcher-empty"
            className="mt-[24px] px-[12px] text-xs text-muted-foreground"
          >
            {t('launcher.noMatches')}
          </div>
        ) : null}
      </div>
    </div>
  );
}
