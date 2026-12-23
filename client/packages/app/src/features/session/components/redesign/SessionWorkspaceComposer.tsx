/**
 * `10-SessionWorkspace` 纯净受控输入器（`SessionWorkspaceComposer`）。
 *
 * 硬性架构与视觉不变量：
 * 1. 100% 复用真实 `ComposerCard` / `ComposerToolbar` / `ComposerActionButton` / `ComposerQueueBar` /
 *    `AttachMenu` / `ReferenceChip` / `ModelPickerPopover` / `ContextPopover` / `PermissionPopover` 原语，
 *    保持与主对话列严格 `0px` 左右对齐；
 * 2. 100% 纯净：绝不内联或挂载任何 `Needs you` 决策卡，绝不出现已废除的 `web`/`browser`/`terminal` 布尔工具开关，
 *    绝不在控件下方堆砌灰色解释小字；
 * 3. 斜杠命令弹层接入 `useNativeBrowserOcclusion`，支持 `ArrowUp`/`ArrowDown`/`Enter` 键盘导航、
 *    点击外部与 `Esc` 关闭，键入 `/btw` 回车直接触发右侧旁问而不发送普通消息；
 * 4. 严格守卫 IME 组合态（含 Safari/WebKit `keyCode === 229`），`enter` / `cmd-enter` 快捷键与底栏提示
 *    1:1 匹配运行态 `steer`/`queue` 实际投递行为；窄容器整组隐藏分支图标与目录名，零孤立图标残留。
 */

import '../composer/composer.css';

import {
  GitBranch,
  ListEnd,
  MessageCircleQuestion,
  Square,
  Terminal,
} from 'lucide-react';
import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
  type RefObject,
} from 'react';

import { ComposerActionButton } from '../composer/ComposerActionButton';
import {
  AttachMenu,
  PermissionPopover,
  ReferenceChip,
  type SlashCommand,
} from '../composer/ComposerMenus';
import { ComposerQueueBar } from '../composer/ComposerQueueBar';
import { ComposerCard, ComposerToolbar } from '../composer/ComposerShell';
import { ContextPopover } from '../composer/ContextPopover';
import {
  ModelPickerPopover,
  type ModelSelection,
} from '../composer/ModelPickerPopover';

import {
  formatComposerReverseDeliveryHint,
  formatPureBotName,
  isImeComposingKeyboardEvent,
  resolveComposerEnterDelivery,
} from './session-workspace-helpers';
import {
  SESSION_WORKSPACE_COPY,
  type SessionWorkspaceComposerConfig,
} from './session-workspace-types';

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import type {
  ComposerPermissionMode,
  FollowUpDeliveryMode,
  QueuedComposerItem,
} from '@/lib/composer';
import { isMac as detectIsMac } from '@/lib/platform';
import type { ComposerChip } from '@/store/composer-drafts';
import { cn } from '@/utils/cn';

interface SlashMenuOption {
  command: SlashCommand | '/btw';
  descKey:
    | 'slashCmdPlanDesc'
    | 'slashCmdReviewDesc'
    | 'slashCmdCompactDesc'
    | 'slashCmdBtwDesc';
}

const SLASH_MENU_OPTIONS: readonly SlashMenuOption[] = [
  { command: '/plan', descKey: 'slashCmdPlanDesc' },
  { command: '/review', descKey: 'slashCmdReviewDesc' },
  { command: '/compact', descKey: 'slashCmdCompactDesc' },
  { command: '/btw', descKey: 'slashCmdBtwDesc' },
];

export interface SessionWorkspaceComposerProps {
  /** 归属 Bot 纯名（用于极简占位文案）。 */
  botName: string;
  /** 模型、权限、上下文与工作目录等配置。 */
  config: SessionWorkspaceComposerConfig;
  /** 受控输入草稿。 */
  draft: string;
  onDraftChange: (next: string) => void;
  /** 受控引用芯片列表（如 `layout-math.ts`）。 */
  chips: readonly Exclude<ComposerChip, { type: 'bot' }>[];
  onAddFileChip: (path: string) => void;
  onRemoveChip: (id: string) => void;
  /** 当前模型与权限状态。 */
  modelSelection: ModelSelection;
  onModelChange: (next: ModelSelection) => void;
  permissionMode: ComposerPermissionMode;
  onPermissionChange: (next: ComposerPermissionMode) => void;
  /** 当前会话是否处于流式运行中。 */
  running: boolean;
  /** 运行中追问投递模式（`steer` / `queue`）。 */
  followUpMode: FollowUpDeliveryMode;
  onFollowUpModeChange: (next: FollowUpDeliveryMode) => void;
  /** 运行中排队追问列表。 */
  queuedItems: readonly QueuedComposerItem[];
  onPromoteQueueHead: () => void;
  onPromoteQueueItemToFront: (id: string) => void;
  onRecallQueueItem: (id: string) => void;
  onRemoveQueueItem: (id: string) => void;
  /** 右侧 `/btw` 旁问面板当前是否打开（用于高亮工具栏 `?` 按钮）。 */
  btwOpen: boolean;
  onToggleBtw: () => void;
  /** 提交草稿（空闲直接发送；运行中按 `followUpMode` 插队或排队）。 */
  onSubmitDraft: (modeOverride?: FollowUpDeliveryMode) => void;
  /** 停止当前运行。 */
  onStop: () => void;
  /** 可选压缩上下文或打开提示词检查回调。 */
  onCompactContext?: () => void;
  onOpenContextInspector?: () => void;
  /** 覆盖平台快捷键符号。 */
  isMac?: boolean;
  /** 可选输入框 ref，方便外部空态起步指令聚焦。 */
  inputRef?: RefObject<HTMLTextAreaElement | null>;
  className?: string;
}

/**
 * 纯净受控主会话 Composer：严格与对话流同宽 `0px` 对齐，零内联决策卡、零废弃工具开关、零解释副文案。
 */
export function SessionWorkspaceComposer({
  botName,
  config,
  draft,
  onDraftChange,
  chips,
  onAddFileChip,
  onRemoveChip,
  modelSelection,
  onModelChange,
  permissionMode,
  onPermissionChange,
  running,
  followUpMode,
  onFollowUpModeChange,
  queuedItems,
  onPromoteQueueHead,
  onPromoteQueueItemToFront,
  onRecallQueueItem,
  onRemoveQueueItem,
  btwOpen,
  onToggleBtw,
  onSubmitDraft,
  onStop,
  onCompactContext,
  onOpenContextInspector,
  isMac,
  inputRef: externalInputRef,
  className,
}: SessionWorkspaceComposerProps) {
  const { locale, pick } = useI18n();
  const wrapperRef = useRef<HTMLDivElement>(null);
  const internalInputRef = useRef<HTMLTextAreaElement>(null);
  const textareaRef = externalInputRef ?? internalInputRef;
  const slashMenuId = useId();
  const [focusModality, setFocusModality] = useState<'pointer' | 'keyboard'>(
    'pointer',
  );
  const [slashDismissed, setSlashDismissed] = useState(false);
  const [activeSlashIndex, setActiveSlashIndex] = useState(0);

  const mac = isMac ?? detectIsMac();
  const sendKeyMode = config.sendKeyMode ?? 'enter';
  const supportsLiveSteer = config.supportsLiveSteer ?? true;
  const supportsSmartAuto = config.supportsSmartAuto ?? true;
  const cleanBotName = formatPureBotName(botName);

  const hasContent = draft.trim().length > 0 || chips.length > 0;
  const effectiveFollowUpMode: FollowUpDeliveryMode = supportsLiveSteer
    ? followUpMode
    : 'queue';

  // 键入 `/` 前缀时浮现轻盈斜杠命令提示，支持键盘导航、点击外部与 Esc 关闭。
  const slashQuery = useMemo(() => {
    const trimmed = draft.trimStart();
    if (!trimmed.startsWith('/') || trimmed.includes(' ')) return null;
    return trimmed.toLowerCase();
  }, [draft]);

  const matchingSlashOptions = useMemo(() => {
    if (!slashQuery || slashDismissed) return [];
    return SLASH_MENU_OPTIONS.filter((opt) =>
      opt.command.startsWith(slashQuery),
    );
  }, [slashDismissed, slashQuery]);

  const slashMenuOpen = matchingSlashOptions.length > 0;
  const clampedSlashIndex =
    matchingSlashOptions.length > 0
      ? Math.min(activeSlashIndex, matchingSlashOptions.length - 1)
      : 0;
  const activeSlashOption = matchingSlashOptions[clampedSlashIndex];
  const activeSlashDomId = activeSlashOption
    ? `${slashMenuId}-${activeSlashOption.command.slice(1)}`
    : undefined;

  // 斜杠弹层挂载于页面前景，对称通知 Electron 原生浏览器避让遮挡。
  useNativeBrowserOcclusion(slashMenuOpen);

  useEffect(() => {
    if (!slashMenuOpen) return;
    const handlePointerDown = (event: PointerEvent) => {
      const container = wrapperRef.current;
      if (
        container &&
        event.target instanceof Node &&
        !container.contains(event.target)
      ) {
        setSlashDismissed(true);
      }
    };
    document.addEventListener('pointerdown', handlePointerDown);
    return () => {
      document.removeEventListener('pointerdown', handlePointerDown);
    };
  }, [slashMenuOpen]);

  const placeholderText = cleanBotName
    ? pick(SESSION_WORKSPACE_COPY.composerPlaceholder).replace(
        '{bot}',
        cleanBotName,
      )
    : pick(SESSION_WORKSPACE_COPY.composerPlaceholderGeneric);

  const idleSendHint =
    sendKeyMode === 'cmd-enter'
      ? pick(
          mac
            ? SESSION_WORKSPACE_COPY.sendHintCmdEnter
            : SESSION_WORKSPACE_COPY.sendHintCtrlEnter,
        )
      : pick(SESSION_WORKSPACE_COPY.sendHintEnter);

  const reverseDeliveryHint = formatComposerReverseDeliveryHint({
    sendKeyMode,
    followUpMode: effectiveFollowUpMode,
    mac,
    locale,
  });

  const handleSelectSlash = (cmd: SlashCommand | '/btw') => {
    setSlashDismissed(true);
    setActiveSlashIndex(0);
    if (cmd === '/btw') {
      onDraftChange('');
      onToggleBtw();
      return;
    }
    onDraftChange(`${cmd} `);
    textareaRef.current?.focus();
  };

  const handleKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (isImeComposingKeyboardEvent(event)) return;

    // ⌥↑：从排队条末条撤回草稿到编辑器。
    if (event.altKey && event.key === 'ArrowUp' && queuedItems.length > 0) {
      const last = queuedItems[queuedItems.length - 1];
      if (last) {
        event.preventDefault();
        onRecallQueueItem(last.id);
      }
      return;
    }

    if (slashMenuOpen) {
      if (event.key === 'ArrowDown') {
        event.preventDefault();
        setActiveSlashIndex((prev) => (prev + 1) % matchingSlashOptions.length);
        return;
      }
      if (event.key === 'ArrowUp') {
        event.preventDefault();
        setActiveSlashIndex(
          (prev) =>
            (prev - 1 + matchingSlashOptions.length) %
            matchingSlashOptions.length,
        );
        return;
      }
      if (event.key === 'Escape') {
        event.preventDefault();
        setSlashDismissed(true);
        return;
      }
      if (
        event.key === 'Enter' &&
        !event.shiftKey &&
        !event.altKey &&
        !event.ctrlKey &&
        !event.metaKey
      ) {
        if (activeSlashOption) {
          event.preventDefault();
          handleSelectSlash(activeSlashOption.command);
          return;
        }
      }
    }

    if (event.key !== 'Enter') return;

    const delivery = resolveComposerEnterDelivery({
      sendKeyMode,
      running,
      supportsLiveSteer,
      followUpMode: effectiveFollowUpMode,
      mac,
      metaKey: event.metaKey,
      ctrlKey: event.ctrlKey,
      altKey: event.altKey,
      shiftKey: event.shiftKey,
    });
    if (delivery === 'none') return;

    event.preventDefault();
    if (!hasContent) return;
    if (delivery === 'send') {
      onSubmitDraft();
    } else {
      onSubmitDraft(delivery);
    }
  };

  const worktreeText =
    config.projectLabel && config.branchLabel
      ? `${config.projectLabel} / ${config.branchLabel}`
      : config.projectLabel ||
        config.branchLabel ||
        pick(SESSION_WORKSPACE_COPY.worktreeUnbound);

  return (
    <div
      ref={wrapperRef}
      data-testid="session-workspace-composer"
      aria-label={pick(SESSION_WORKSPACE_COPY.composerRegionLabel)}
      className={cn('ello-composer-shell @container w-full min-w-0', className)}
    >
      <div className="relative w-full min-w-0">
        {slashMenuOpen ? (
          <div
            id={slashMenuId}
            role="listbox"
            aria-label={pick(SESSION_WORKSPACE_COPY.slashCommandsHeader)}
            data-testid="composer-slash-menu"
            className="ello-enter-popover absolute right-0 bottom-full left-0 z-[var(--z-overlay)] mb-1.5 overflow-hidden rounded-lg border border-border bg-popover p-1 shadow-md"
            data-placement="top"
          >
            {matchingSlashOptions.map((item, idx) => {
              const isSelected = idx === clampedSlashIndex;
              return (
                <button
                  key={item.command}
                  id={`${slashMenuId}-${item.command.slice(1)}`}
                  type="button"
                  role="option"
                  aria-selected={isSelected}
                  data-testid={`composer-slash-opt-${item.command.slice(1)}`}
                  onMouseEnter={() => {
                    setActiveSlashIndex(idx);
                  }}
                  onClick={() => {
                    handleSelectSlash(item.command);
                  }}
                  className={cn(
                    'flex w-full cursor-pointer items-center gap-2 rounded-md px-2.5 py-1.5 text-left text-xs transition-colors duration-[120ms] hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring',
                    isSelected && 'bg-accent text-foreground',
                  )}
                >
                  <Terminal
                    aria-hidden="true"
                    className="size-3.5 shrink-0 text-muted-foreground"
                  />
                  <span className="shrink-0 font-mono font-medium text-foreground">
                    {item.command}
                  </span>
                  <span className="min-w-0 truncate text-muted-foreground">
                    {pick(SESSION_WORKSPACE_COPY[item.descKey])}
                  </span>
                </button>
              );
            })}
          </div>
        ) : null}

        <ComposerCard
          focusModality={focusModality}
          onPointerDownCapture={() => {
            setFocusModality('pointer');
          }}
          onKeyDownCapture={() => {
            setFocusModality('keyboard');
          }}
        >
          <ComposerQueueBar
            items={queuedItems}
            supportsLiveSteer={supportsLiveSteer}
            onPromoteHead={onPromoteQueueHead}
            onPromoteToFront={onPromoteQueueItemToFront}
            onRecallItem={onRecallQueueItem}
            onRemoveItem={onRemoveQueueItem}
          />

          <div className="flex flex-col gap-1.5 px-3 pt-2.5 pb-1.5">
            {chips.length > 0 ? (
              <div
                data-testid="composer-reference-chips"
                className="flex flex-wrap items-center gap-1.5"
              >
                {chips.map((chip) => (
                  <ReferenceChip
                    key={chip.id}
                    chip={chip}
                    onRemove={() => {
                      onRemoveChip(chip.id);
                    }}
                  />
                ))}
              </div>
            ) : null}

            <textarea
              ref={textareaRef}
              rows={1}
              value={draft}
              data-testid="session-composer-input"
              aria-label={placeholderText}
              aria-controls={slashMenuOpen ? slashMenuId : undefined}
              aria-activedescendant={
                slashMenuOpen ? activeSlashDomId : undefined
              }
              placeholder={placeholderText}
              onChange={(event) => {
                setSlashDismissed(false);
                setActiveSlashIndex(0);
                onDraftChange(event.target.value);
              }}
              onKeyDown={handleKeyDown}
              className="ello-composer-editor w-full min-w-0 resize-none bg-transparent text-base leading-6 text-foreground outline-none placeholder:text-muted-foreground"
            />
          </div>

          <ComposerToolbar>
            <AttachMenu
              filePaths={config.filePaths ?? []}
              onAddFile={onAddFileChip}
              onUploadImage={() => {
                onAddFileChip('assets/screenshot-preview.png');
              }}
              onCommand={(cmd) => {
                handleSelectSlash(cmd);
              }}
            />

            <ModelPickerPopover
              engine={modelSelection.engine ?? config.engine}
              model={modelSelection.model}
              effort={modelSelection.effort}
              fast={modelSelection.fast}
              catalog={config.catalog}
              onChange={onModelChange}
            />

            <div className="ello-composer-toolbar-right ml-auto flex shrink-0 items-center gap-1">
              <ContextPopover
                ctxTokens={config.ctxTokens}
                ctxPrevTokens={config.ctxPrevTokens ?? config.ctxTokens}
                ctxWindow={config.ctxWindow}
                running={running}
                breakdown={config.ctxBreakdown}
                onCompact={onCompactContext}
                onOpenInspector={onOpenContextInspector}
              />

              <PermissionPopover
                value={permissionMode}
                supportsSmartAuto={supportsSmartAuto}
                onChange={onPermissionChange}
              />

              <Tooltip>
                <TooltipTrigger asChild>
                  <button
                    type="button"
                    data-testid="composer-btw-trigger"
                    aria-label={pick(SESSION_WORKSPACE_COPY.sideQuestionAria)}
                    aria-pressed={btwOpen}
                    onClick={onToggleBtw}
                    className={cn(
                      'ello-press flex size-7 shrink-0 cursor-pointer items-center justify-center rounded-md transition-colors duration-[120ms] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-ring',
                      btwOpen
                        ? 'bg-accent text-foreground'
                        : 'text-muted-foreground hover:bg-accent hover:text-foreground',
                    )}
                  >
                    <MessageCircleQuestion
                      aria-hidden="true"
                      className="size-[15px]"
                    />
                  </button>
                </TooltipTrigger>
                <TooltipContent side="top">
                  {pick(SESSION_WORKSPACE_COPY.sideQuestionTooltip)}
                </TooltipContent>
              </Tooltip>

              <ComposerActionButton
                running={running}
                hasContent={hasContent}
                canSend={hasContent}
                followUpMode={effectiveFollowUpMode}
                supportsLiveSteer={supportsLiveSteer}
                sendKeyMode={sendKeyMode}
                onSend={() => {
                  onSubmitDraft();
                }}
                onStop={onStop}
              />
            </div>
          </ComposerToolbar>
        </ComposerCard>
      </div>

      {/* 卡片外紧凑底栏：窄容器（<=400px）整组隐藏工作目录图标与文案，杜绝孤立分支图标残留 */}
      <div
        data-testid="session-composer-footer"
        className="mt-1.5 flex min-h-6 items-center justify-between gap-2 px-1 text-2xs text-muted-foreground"
      >
        <span
          title={worktreeText}
          data-testid="composer-footer-worktree"
          className="ello-composer-footer-project inline-flex min-w-0 items-center gap-1.5 truncate"
        >
          <GitBranch aria-hidden="true" className="size-3 shrink-0" />
          <span className="truncate font-mono">{worktreeText}</span>
        </span>

        <div className="ml-auto flex shrink-0 items-center gap-2">
          {running ? (
            <>
              {supportsLiveSteer ? (
                <div
                  role="radiogroup"
                  aria-label={pick(SESSION_WORKSPACE_COPY.steerMode)}
                  data-testid="composer-followup-segmented"
                  className="inline-flex items-center rounded-md bg-paper-inset p-0.5"
                >
                  <button
                    type="button"
                    role="radio"
                    aria-checked={effectiveFollowUpMode === 'steer'}
                    data-testid="composer-mode-steer"
                    onClick={() => {
                      onFollowUpModeChange('steer');
                    }}
                    className={cn(
                      'cursor-pointer rounded-sm px-1.5 py-0.5 text-2xs font-medium transition-colors duration-[120ms] focus-visible:outline-2 focus-visible:outline-ring',
                      effectiveFollowUpMode === 'steer'
                        ? 'bg-paper text-foreground shadow-sm'
                        : 'text-muted-foreground hover:text-foreground',
                    )}
                  >
                    {pick(SESSION_WORKSPACE_COPY.steerMode)}
                  </button>
                  <button
                    type="button"
                    role="radio"
                    aria-checked={effectiveFollowUpMode === 'queue'}
                    data-testid="composer-mode-queue"
                    onClick={() => {
                      onFollowUpModeChange('queue');
                    }}
                    className={cn(
                      'cursor-pointer rounded-sm px-1.5 py-0.5 text-2xs font-medium transition-colors duration-[120ms] focus-visible:outline-2 focus-visible:outline-ring',
                      effectiveFollowUpMode === 'queue'
                        ? 'bg-paper text-foreground shadow-sm'
                        : 'text-muted-foreground hover:text-foreground',
                    )}
                  >
                    {pick(SESSION_WORKSPACE_COPY.queueMode)}
                  </button>
                </div>
              ) : (
                <span
                  data-testid="composer-queue-only-badge"
                  className="inline-flex items-center gap-1 text-2xs text-muted-foreground"
                >
                  <ListEnd aria-hidden="true" className="size-3 shrink-0" />
                  <span>{pick(SESSION_WORKSPACE_COPY.queueNextTurnOnly)}</span>
                </span>
              )}

              {supportsLiveSteer ? (
                <span
                  data-testid="composer-reverse-hint"
                  className="ello-composer-footer-hint font-mono text-2xs whitespace-nowrap"
                >
                  {reverseDeliveryHint}
                </span>
              ) : null}

              {hasContent ? (
                <button
                  type="button"
                  data-testid="composer-footer-stop-btn"
                  aria-label={pick(SESSION_WORKSPACE_COPY.stopAction)}
                  onClick={onStop}
                  className="ello-press inline-flex h-5 cursor-pointer items-center gap-1 rounded-sm px-1.5 text-2xs font-medium text-destructive transition-colors duration-[120ms] hover:bg-destructive/10 focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <Square
                    aria-hidden="true"
                    className="size-2.5 shrink-0 fill-current"
                  />
                  <span className="ello-composer-footer-stop-label">
                    {pick(SESSION_WORKSPACE_COPY.stopAction)}
                  </span>
                </button>
              ) : null}
            </>
          ) : (
            <span
              data-testid="composer-idle-send-hint"
              className="ello-composer-footer-hint whitespace-nowrap"
            >
              {idleSendHint}
            </span>
          )}
        </div>
      </div>
    </div>
  );
}
