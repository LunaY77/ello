import {
  AlertCircle,
  CornerDownLeft,
  FolderPlus,
  Loader2,
  Plus,
  RefreshCw,
  Search,
  X,
} from 'lucide-react';
import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type SyntheticEvent,
} from 'react';

import {
  MAX_BOT_FOLDER_NAME_LENGTH,
  validateBotFolderName,
} from '../model/all-bots-canvas-mappers';
import {
  useLiveAllBotsCanvas,
  type UseLiveAllBotsCanvasOptions,
} from '../model/use-live-all-bots-canvas';

import type { AllBotsVirtualizationConfig } from './all-bots-types';
import { AllBotsCanvas } from './AllBotsCanvas';

import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Skeleton } from '@/components/ui/skeleton';
import { useShell, type ConnectionSession } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import { describeError } from '@/lib/errors';
import { isImeComposingKeyEvent } from '@/lib/keymap';
import {
  useDeckOverlay,
  useDialog,
  useNativeBrowserOccludedCount,
} from '@/store/overlays';
import { cn } from '@/utils/cn';

/** `LiveAllBotsCanvas` 容器 Props。 */
export interface LiveAllBotsCanvasProps extends UseLiveAllBotsCanvasOptions {
  /** 可选确定性基准时间（测试或预览使用）。 */
  readonly now?: number;
  /** 可选视口懒渲染配置。 */
  readonly virtualization?: AllBotsVirtualizationConfig;
  readonly className?: string;
}

function LiveAllBotsLoadingSkeleton({
  className,
}: {
  readonly className?: string;
}) {
  return (
    <div
      data-testid="live-all-bots-loading"
      aria-busy="true"
      className={cn(
        'flex min-h-full w-full min-w-0 flex-col bg-floor px-6 pt-4 pb-10 text-foreground',
        className,
      )}
    >
      <div className="mx-auto flex w-full max-w-[1520px] min-w-0 flex-1 flex-col gap-5">
        <div className="flex flex-wrap items-center justify-between gap-2.5">
          <Skeleton className="h-8 w-64 rounded-[var(--radius-md)] bg-paper shadow-[var(--paper-lift)]" />
          <div className="flex items-center gap-2">
            <Skeleton className="h-8 w-24 rounded-[var(--radius-md)] bg-paper shadow-[var(--paper-lift)]" />
            <Skeleton className="h-8 w-24 rounded-[var(--radius-md)] bg-paper shadow-[var(--paper-lift)]" />
          </div>
        </div>

        <div className="flex flex-col gap-3">
          <Skeleton className="h-4 w-24 rounded-[var(--radius-xs)] bg-paper" />
          <div className="grid grid-cols-[repeat(auto-fill,minmax(min(672px,100%),1fr))] gap-x-[26px] gap-y-4">
            {[0, 1, 2, 3].map((idx) => (
              <div key={idx} className="flex flex-col gap-2">
                <div className="flex h-9 items-center gap-2.5">
                  <Skeleton className="size-8 rounded-[var(--radius-md)] bg-paper shadow-[var(--paper-lift)]" />
                  <Skeleton className="h-4 w-28 rounded-[var(--radius-xs)] bg-paper" />
                </div>
                <div className="flex items-start gap-2.5 overflow-hidden pt-1">
                  <Skeleton className="h-[116px] w-[184px] shrink-0 rounded-[var(--radius-xl)] bg-paper shadow-[var(--paper-lift)]" />
                  <Skeleton className="h-[116px] w-[184px] shrink-0 rounded-[var(--radius-xl)] bg-paper shadow-[var(--paper-lift)]" />
                </div>
              </div>
            ))}
          </div>
        </div>
      </div>
    </div>
  );
}

interface FolderNameDialogProps {
  readonly open: boolean;
  readonly mode: 'create' | 'rename';
  readonly initialName: string;
  readonly activeShell: ConnectionSession | null;
  readonly onOpenChange: (open: boolean) => void;
  readonly onSubmit: (name: string) => Promise<void>;
}

/**
 * 新建 / 重命名文件夹受控弹窗：
 * - 对称接入 `useNativeBrowserOcclusion(open)` 避让 Electron 原生浏览器视图；
 * - 使用同步 `submittingRef` 互斥锁防止同帧连击，并在切换 `activeShell` 或卸载时自动失效旧回包。
 */
function FolderNameDialog({
  open,
  mode,
  initialName,
  activeShell,
  onOpenChange,
  onSubmit,
}: FolderNameDialogProps) {
  const { locale, pick } = useI18n();
  const uid = useId();
  const [prevOpen, setPrevOpen] = useState(open);
  const [prevInitialName, setPrevInitialName] = useState(initialName);
  const [prevShell, setPrevShell] = useState<ConnectionSession | null>(
    activeShell,
  );
  const [draft, setDraft] = useState(initialName);
  const [submitting, setSubmitting] = useState(false);
  const [errorText, setErrorText] = useState<string | null>(null);

  const submittingRef = useRef(false);
  const shellRef = useRef<ConnectionSession | null>(activeShell);
  const mountedRef = useRef(true);

  if (activeShell !== prevShell) {
    setPrevShell(activeShell);
    setSubmitting(false);
    setErrorText(null);
  }

  if (open !== prevOpen || (open && initialName !== prevInitialName)) {
    setPrevOpen(open);
    setPrevInitialName(initialName);
    if (open) {
      setDraft(initialName);
      setErrorText(null);
    }
  }

  useEffect(() => {
    shellRef.current = activeShell;
    submittingRef.current = false;
  }, [activeShell]);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      submittingRef.current = false;
    };
  }, []);

  useNativeBrowserOcclusion(open);

  const handleOpenChange = (nextOpen: boolean) => {
    if (submittingRef.current || submitting) return;
    if (!nextOpen) {
      setErrorText(null);
    }
    onOpenChange(nextOpen);
  };

  const handleFormSubmit = (event: SyntheticEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (submittingRef.current || submitting) return;
    const submitShell = shellRef.current;
    if (!submitShell || submitShell.signal.aborted) return;

    const checked = validateBotFolderName(draft);
    if (!checked.ok) {
      setErrorText(
        checked.reason === 'empty'
          ? pick({
              zh: '请输入文件夹名称',
              en: 'Folder name is required',
            })
          : pick({
              zh: '文件夹名称最多 64 个字符',
              en: 'Folder name must be 64 characters or fewer',
            }),
      );
      return;
    }

    submittingRef.current = true;
    setSubmitting(true);
    setErrorText(null);
    void onSubmit(checked.name)
      .then(() => {
        if (
          !mountedRef.current ||
          shellRef.current !== submitShell ||
          submitShell.signal.aborted
        ) {
          return;
        }
        onOpenChange(false);
      })
      .catch((err: unknown) => {
        if (
          !mountedRef.current ||
          shellRef.current !== submitShell ||
          submitShell.signal.aborted
        ) {
          return;
        }
        setErrorText(describeError(err, locale).text);
      })
      .finally(() => {
        if (shellRef.current === submitShell) {
          submittingRef.current = false;
          if (mountedRef.current) {
            setSubmitting(false);
          }
        }
      });
  };

  const isCreate = mode === 'create';

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent
        data-testid={
          isCreate
            ? 'live-all-bots-create-folder-dialog'
            : 'live-all-bots-rename-folder-dialog'
        }
        className="sm:max-w-[400px]"
      >
        <DialogHeader>
          <DialogTitle className="text-base font-semibold">
            {isCreate
              ? pick({ zh: '新建文件夹', en: 'New folder' })
              : pick({ zh: '重命名文件夹', en: 'Rename folder' })}
          </DialogTitle>
        </DialogHeader>

        <form onSubmit={handleFormSubmit} className="grid gap-3">
          <div className="grid gap-1.5">
            <label
              htmlFor={`${uid}-folder-name`}
              className="text-xs font-medium text-foreground"
            >
              {pick({ zh: '文件夹名称', en: 'Folder name' })}
            </label>
            <input
              id={`${uid}-folder-name`}
              data-testid="live-all-bots-folder-name-input"
              type="text"
              autoFocus
              maxLength={MAX_BOT_FOLDER_NAME_LENGTH}
              value={draft}
              onChange={(event) => {
                setDraft(event.target.value);
                if (errorText) setErrorText(null);
              }}
              placeholder={pick({
                zh: '例如：产品研发',
                en: 'e.g. Engineering',
              })}
              autoComplete="off"
              className="h-9 rounded-[var(--radius-md)] border border-border bg-background px-3 text-sm text-foreground outline-none focus:border-ring focus:ring-2 focus:ring-ring/30"
            />
            {errorText ? (
              <p
                role="alert"
                data-testid="live-all-bots-folder-name-error"
                className="text-xs text-destructive"
              >
                {errorText}
              </p>
            ) : null}
          </div>

          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={submitting}
              onClick={() => {
                handleOpenChange(false);
              }}
            >
              {pick({ zh: '取消', en: 'Cancel' })}
            </Button>
            <Button
              type="submit"
              size="sm"
              data-testid="live-all-bots-folder-name-submit"
              disabled={submitting}
            >
              {submitting ? (
                <Loader2 aria-hidden="true" className="size-3.5 animate-spin" />
              ) : null}
              <span>
                {isCreate
                  ? pick({ zh: '创建', en: 'Create' })
                  : pick({ zh: '保存', en: 'Save' })}
              </span>
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

const OPEN_OVERLAY_DOM_SELECTOR =
  '[role="dialog"]:not([data-state="closed"]), [role="alertdialog"]:not([data-state="closed"]), [role="menu"]:not([data-state="closed"]), [aria-modal="true"]:not([data-state="closed"])';

function hasOpenDomOverlay(): boolean {
  if (typeof document === 'undefined') return false;
  return Boolean(document.querySelector(OPEN_OVERLAY_DOM_SELECTOR));
}

function isEditableOrTerminalElement(el: HTMLElement | null): boolean {
  if (!el) return false;
  if (
    el.tagName === 'INPUT' ||
    el.tagName === 'TEXTAREA' ||
    el.tagName === 'SELECT'
  ) {
    return true;
  }
  if (
    el.isContentEditable ||
    el.closest(
      '[contenteditable=""], [contenteditable="true"], [contenteditable="plaintext-only"]',
    )
  ) {
    return true;
  }
  const role = el.getAttribute('role');
  if (role === 'textbox' || role === 'combobox' || role === 'searchbox') {
    return true;
  }
  if (el.closest('[role="textbox"], [role="combobox"], [role="searchbox"]')) {
    return true;
  }
  if (el.classList.contains('xterm-helper-textarea') || el.closest('.xterm')) {
    return true;
  }
  return false;
}

/**
 * 判断按键事件是否命中可编辑输入框、富文本编辑区或终端（同时检查 `event.target` 与 `document.activeElement`）。
 */
function isEditableOrTerminalTarget(target: EventTarget | null): boolean {
  if (target instanceof HTMLElement && isEditableOrTerminalElement(target)) {
    return true;
  }
  if (
    typeof document !== 'undefined' &&
    document.activeElement instanceof HTMLElement &&
    isEditableOrTerminalElement(document.activeElement)
  ) {
    return true;
  }
  return false;
}

/**
 * 判断 `Enter` 按键目标是否属于交互控件或弹层（避免劫持按钮、链接、菜单项、对话框或输入框自身回车语义）。
 */
function isInteractiveOrEditableTarget(target: EventTarget | null): boolean {
  if (isEditableOrTerminalTarget(target)) return true;
  if (!(target instanceof HTMLElement)) return false;
  if (target.tagName === 'BUTTON' || target.tagName === 'A') {
    return true;
  }
  return Boolean(
    target.closest(
      'button, a[href], [role="menuitem"], [role="option"], [role="menu"], [role="dialog"], [role="alertdialog"], [aria-modal="true"]',
    ),
  );
}

/**
 * 「所有 Bot」画布真实后端容器（`LiveAllBotsCanvas`）：
 * - 完整接线 `useBots()`、`useBotFolders()`、`GET /v1/sessions`、`useAttention()`（`GET /v1/items` + `GET /v1/inbox`）与全局 `openDeckItem`；
 * - 完整覆盖加载骨架态、0-Bot 首次引导空态、搜索零命中态、错误重试态、断线缓存可读横幅与中/英双语；
 * - 内置搜索过滤、浏览态 `↑` / `↓`（及 `j` / `k`）焦点 Bot 漫游与 `Enter` 直达提示（全局变焦 `⌘↑`/`⌘↓` 归属顶层快捷键）、
 *   文件夹新建 / 重命名 / 解散与 Bot 分组归类，所有弹层均受控接入 `useNativeBrowserOcclusion` 并在跨主机切换时自动复位。
 */
export function LiveAllBotsCanvas({
  now,
  virtualization,
  className,
  ...hookOptions
}: LiveAllBotsCanvasProps = {}) {
  const { pick } = useI18n();
  const shell = useShell();
  const activeDialog = useDialog();
  const activeDeck = useDeckOverlay();
  const nativeBrowserOccludedCount = useNativeBrowserOccludedCount();
  const live = useLiveAllBotsCanvas(hookOptions);

  const [trackedShell, setTrackedShell] = useState<ConnectionSession | null>(
    shell,
  );
  const [createFolderOpen, setCreateFolderOpen] = useState(false);
  const [renamingFolderId, setRenamingFolderId] = useState<string | null>(null);

  // 跨主机切换时立即关闭本页残留弹窗并释放对应原生浏览器遮罩计数
  if (shell !== trackedShell) {
    setTrackedShell(shell);
    if (createFolderOpen) setCreateFolderOpen(false);
    if (renamingFolderId !== null) setRenamingFolderId(null);
  }

  const renamingFolder = useMemo(
    () =>
      renamingFolderId
        ? (live.folders.find((entry) => entry.id === renamingFolderId) ?? null)
        : null,
    [live.folders, renamingFolderId],
  );

  const hasOpenOverlayState =
    createFolderOpen ||
    renamingFolder !== null ||
    activeDialog !== null ||
    activeDeck !== null ||
    nativeBrowserOccludedCount > 0;

  const {
    status: liveStatus,
    totalBotCount: liveTotalBotCount,
    visibleOrderedBotIds,
    focusedBotId,
    stepFocus,
    openFocusedBot,
    setFocusedBotId,
  } = live;

  // 浏览态无修饰键 ↑ / ↓（及 j / k）漫游焦点 Bot；Enter 进入当前焦点 Bot；Esc 清除焦点（⌘↑/⌘↓ 归属全局三层变焦）
  useEffect(() => {
    if (liveStatus !== 'ready' || liveTotalBotCount === 0) return;

    const handleKeyDown = (event: KeyboardEvent) => {
      if (
        event.repeat ||
        isImeComposingKeyEvent(event) ||
        event.defaultPrevented ||
        hasOpenOverlayState ||
        hasOpenDomOverlay()
      ) {
        return;
      }

      const noModifier =
        !event.metaKey && !event.ctrlKey && !event.altKey && !event.shiftKey;

      if (
        noModifier &&
        (event.key === 'ArrowDown' ||
          event.key === 'ArrowUp' ||
          event.key === 'j' ||
          event.key === 'k')
      ) {
        if (
          isEditableOrTerminalTarget(event.target) ||
          visibleOrderedBotIds.length === 0
        ) {
          return;
        }
        event.preventDefault();
        stepFocus(
          event.key === 'ArrowDown' || event.key === 'j' ? 'next' : 'prev',
        );
        return;
      }

      if (
        noModifier &&
        event.key === 'Enter' &&
        focusedBotId &&
        !isInteractiveOrEditableTarget(event.target)
      ) {
        event.preventDefault();
        openFocusedBot();
        return;
      }

      if (
        event.key === 'Escape' &&
        !event.metaKey &&
        !event.ctrlKey &&
        !event.altKey &&
        focusedBotId
      ) {
        setFocusedBotId(null);
      }
    };

    window.addEventListener('keydown', handleKeyDown);
    return () => {
      window.removeEventListener('keydown', handleKeyDown);
    };
  }, [
    focusedBotId,
    hasOpenOverlayState,
    liveStatus,
    liveTotalBotCount,
    openFocusedBot,
    setFocusedBotId,
    stepFocus,
    visibleOrderedBotIds.length,
  ]);

  if (live.status === 'loading') {
    return <LiveAllBotsLoadingSkeleton className={className} />;
  }

  if (live.status === 'error') {
    return (
      <div
        data-testid="live-all-bots-error"
        className={cn(
          'flex min-h-full w-full min-w-0 flex-1 items-center justify-center bg-floor px-6 py-12 text-foreground',
          className,
        )}
      >
        <div className="flex w-full max-w-[420px] flex-col items-center rounded-[var(--radius-paper)] bg-paper px-7 py-8 text-center shadow-[var(--paper-lift)]">
          <span
            aria-hidden="true"
            className="mb-3.5 grid size-11 place-items-center rounded-[var(--radius-xl)] bg-paper-inset text-destructive"
          >
            <AlertCircle className="size-5" />
          </span>
          <h2 className="text-base font-semibold text-foreground">
            {pick({ zh: '无法加载 Bot 列表', en: 'Could not load bots' })}
          </h2>
          {live.errorMessage ? (
            <p className="mt-1.5 text-xs leading-relaxed text-muted-foreground">
              {live.errorMessage}
            </p>
          ) : null}
          <button
            type="button"
            data-testid="live-all-bots-retry-btn"
            onClick={live.retry}
            className="ello-press mt-5 inline-flex h-9 cursor-pointer items-center gap-1.5 rounded-[var(--radius-md)] bg-primary px-4 text-sm font-medium text-primary-foreground transition-[opacity] duration-[120ms] ease-[var(--ease-out)] hover:opacity-90 focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
          >
            <RefreshCw aria-hidden="true" className="size-3.5" />
            <span>{pick({ zh: '重试', en: 'Retry' })}</span>
          </button>
        </div>
      </div>
    );
  }

  const topBar =
    live.totalBotCount > 0 ? (
      <div
        data-slot="live-all-bots-toolbar"
        data-testid="live-all-bots-toolbar"
        className="flex flex-wrap items-center justify-between gap-2.5"
      >
        <div className="flex min-w-[min(240px,100%)] flex-[1_1_240px] flex-wrap items-center gap-2.5">
          {/* 搜索框：窄容器下随工具栏自动换行占满首行，避免与右侧按钮碰撞；宽容器下维持紧凑 300px 单行 */}
          <div className="relative flex w-full min-w-0 items-center @[520px]/all-bots:max-w-[300px]">
            <Search
              aria-hidden="true"
              className="pointer-events-none absolute left-2.5 size-3.5 text-muted-foreground"
            />
            <input
              type="search"
              data-testid="live-all-bots-search"
              aria-label={pick({
                zh: '搜索 Bot、文件夹或会话',
                en: 'Filter bots, folders, or sessions',
              })}
              value={live.searchQuery}
              onChange={(event) => {
                live.setSearchQuery(event.target.value);
              }}
              placeholder={pick({
                zh: '搜索 Bot、分组或会话…',
                en: 'Filter bots, folders, or sessions…',
              })}
              className="h-8 w-full rounded-[var(--radius-md)] bg-paper pr-7 pl-8 text-xs text-foreground shadow-[var(--paper-lift)] outline-none placeholder:text-muted-foreground focus:ring-2 focus:ring-ring"
            />
            {live.searchQuery ? (
              <button
                type="button"
                data-testid="live-all-bots-search-clear"
                aria-label={pick({ zh: '清空搜索', en: 'Clear search' })}
                onClick={() => {
                  live.setSearchQuery('');
                }}
                className="ello-press absolute right-1.5 inline-flex size-5 cursor-pointer items-center justify-center rounded-[var(--radius-xs)] text-muted-foreground transition-[background-color,color] duration-[120ms] ease-[var(--ease-out)] hover:bg-foreground/[0.06] hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
              >
                <X aria-hidden="true" className="size-3" />
              </button>
            ) : null}
          </div>

          {/* ↑ / ↓（及 J / K）切换焦点 Bot，Enter 进入当前焦点 Bot；按画布容器宽度门控，窄容器不挤占工具栏 */}
          <div
            data-testid="live-all-bots-focus-hint"
            className="hidden items-center gap-1.5 text-xs text-muted-foreground @[780px]/all-bots:flex"
          >
            <kbd className="inline-flex h-5 items-center rounded-[var(--radius-xs)] bg-paper px-1.5 font-mono text-2xs text-foreground shadow-[var(--paper-lift)]">
              ↑
            </kbd>
            <kbd className="inline-flex h-5 items-center rounded-[var(--radius-xs)] bg-paper px-1.5 font-mono text-2xs text-foreground shadow-[var(--paper-lift)]">
              ↓
            </kbd>
            {live.focusedBotId && live.focusedBotName ? (
              <button
                type="button"
                data-testid="live-all-bots-enter-focused-btn"
                onClick={() => {
                  live.openFocusedBot();
                }}
                className="ello-press inline-flex h-5 cursor-pointer items-center gap-1 rounded-[var(--radius-xs)] bg-paper px-2 text-2xs font-medium text-foreground shadow-[var(--paper-lift)] transition-[background-color] duration-[120ms] ease-[var(--ease-out)] hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
              >
                <CornerDownLeft aria-hidden="true" className="size-3" />
                <span className="max-w-[160px] truncate">
                  {pick({
                    zh: `Enter 进入 ${live.focusedBotName}`,
                    en: `Enter open ${live.focusedBotName}`,
                  })}
                </span>
              </button>
            ) : (
              <span>
                {pick({
                  zh: '切换焦点 Bot · Enter 进入',
                  en: 'Focus bot · Enter to open',
                })}
              </span>
            )}
          </div>
        </div>

        {/* 右侧：新建文件夹 + 新建 Bot */}
        <div className="flex max-w-full shrink-0 flex-wrap items-center gap-2">
          <button
            type="button"
            data-testid="live-all-bots-new-folder-btn"
            onClick={() => {
              setCreateFolderOpen(true);
            }}
            className="ello-press inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-[var(--radius-md)] bg-paper px-3 text-xs font-medium text-foreground shadow-[var(--paper-lift)] transition-[background-color] duration-[120ms] ease-[var(--ease-out)] hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
          >
            <FolderPlus aria-hidden="true" className="size-3.5" />
            <span>{pick({ zh: '新建文件夹', en: 'New folder' })}</span>
          </button>

          <button
            type="button"
            data-testid="live-all-bots-new-bot-btn"
            onClick={live.openCreateBot}
            className="ello-press inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-[var(--radius-md)] bg-primary px-3 text-xs font-medium text-primary-foreground transition-[opacity] duration-[120ms] ease-[var(--ease-out)] hover:opacity-90 focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
          >
            <Plus aria-hidden="true" className="size-3.5" />
            <span>{pick({ zh: '新建 Bot', en: 'New Bot' })}</span>
          </button>
        </div>
      </div>
    ) : null;

  const isSearchEmpty =
    live.totalBotCount > 0 && live.hasSearchQuery && live.matchedBotCount === 0;

  return (
    <>
      {isSearchEmpty ? (
        <div
          data-testid="live-all-bots-search-empty"
          className={cn(
            '@container/all-bots flex min-h-full w-full min-w-0 flex-col bg-floor px-6 pt-4 pb-10 text-foreground',
            className,
          )}
        >
          <div className="mx-auto flex w-full max-w-[1520px] min-w-0 flex-1 flex-col gap-5">
            {topBar}
            <div className="flex flex-1 items-center justify-center py-12">
              <div className="flex w-full max-w-[380px] flex-col items-center rounded-[var(--radius-paper)] bg-paper px-7 py-8 text-center shadow-[var(--paper-lift)]">
                <span
                  aria-hidden="true"
                  className="mb-3 grid size-10 place-items-center rounded-[var(--radius-xl)] bg-paper-inset text-muted-foreground"
                >
                  <Search className="size-4" />
                </span>
                <h2 className="text-sm font-semibold text-foreground">
                  {pick({
                    zh: '没有匹配的 Bot 或会话',
                    en: 'No matching bots or sessions',
                  })}
                </h2>
                <button
                  type="button"
                  data-testid="live-all-bots-clear-search-btn"
                  onClick={() => {
                    live.setSearchQuery('');
                  }}
                  className="ello-press mt-4 inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-[var(--radius-md)] bg-paper-inset px-3.5 text-xs font-medium text-foreground transition-[background-color] duration-[120ms] ease-[var(--ease-out)] hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
                >
                  <X aria-hidden="true" className="size-3.5" />
                  <span>{pick({ zh: '清空搜索', en: 'Clear search' })}</span>
                </button>
              </div>
            </div>
          </div>
        </div>
      ) : (
        <AllBotsCanvas
          groups={live.groups}
          attentionItems={live.attentionItems}
          totalAttentionCount={live.totalAttentionCount}
          connectionState={live.connectionState}
          onReconnect={live.reconnect}
          onOpenItem={live.openAttentionItem}
          onOpenAllTasks={live.openAllTasks}
          onOpenBot={live.openBot}
          onOpenSession={live.openSession}
          onStartNewChat={live.startNewChat}
          onCreateFirstBot={live.openCreateBot}
          collapsedFolderIds={live.collapsedFolderIds}
          onToggleFolderCollapse={live.toggleFolderCollapse}
          preserveEmptyFolders={!live.hasSearchQuery}
          focusedBotId={live.focusedBotId}
          folderOptions={live.folderOptions}
          onRenameFolder={(folderId) => {
            setRenamingFolderId(folderId);
          }}
          onDeleteFolder={(folderId) => {
            void live.deleteFolder(folderId);
          }}
          onMoveBotToFolder={(botId, folderId) => {
            void live.moveBotToFolder(botId, folderId);
          }}
          topBar={topBar}
          now={now}
          virtualization={virtualization}
          className={className}
        />
      )}

      {/* 受控新建文件夹弹窗（接入 useNativeBrowserOcclusion） */}
      <FolderNameDialog
        open={createFolderOpen}
        mode="create"
        initialName=""
        activeShell={shell}
        onOpenChange={setCreateFolderOpen}
        onSubmit={async (name) => {
          await live.createFolder(name);
        }}
      />

      {/* 受控重命名文件夹弹窗（接入 useNativeBrowserOcclusion） */}
      <FolderNameDialog
        open={renamingFolder !== null}
        mode="rename"
        initialName={renamingFolder?.name ?? ''}
        activeShell={shell}
        onOpenChange={(nextOpen) => {
          if (!nextOpen) {
            setRenamingFolderId(null);
          }
        }}
        onSubmit={async (name) => {
          if (!renamingFolder) return;
          await live.renameFolder(renamingFolder.id, name);
        }}
      />
    </>
  );
}
