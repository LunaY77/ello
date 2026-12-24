import {
  AlertCircle,
  ArrowUp,
  Check,
  FileText,
  GitPullRequest,
  Link2,
  Loader2,
  MessageSquareText,
  Paperclip,
  RotateCcw,
  Star,
  X,
} from 'lucide-react';
import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type ClipboardEvent,
  type DragEvent,
  type KeyboardEvent,
} from 'react';

import {
  canDecisionRootHandleShortcuts,
  canSubmitDecisionForm,
  isEditableKeyboardTarget,
  type DecisionAttachment,
  type DecisionConflictResolution,
  type DecisionNoteEntry,
  type DecisionOption,
  type DecisionReplyMode,
  type DecisionSubmitPayload,
  type DecisionSubmitPhase,
} from './decision-types';

import { useI18n } from '@/hooks/use-i18n';
import {
  extractClipboardFiles,
  hasTransferFiles,
} from '@/utils/clipboard-files';
import { cn } from '@/utils/cn';

export interface DecisionInputBlockProps {
  /** 可选决策题干唯一标识；在「一叠」切题时用于自动隔离并清空上一题遗留的失败重试兜底载荷。 */
  decisionId?: string;
  /** 候选项列表；为空时自动进入纯自由输入模式（不渲染空选项区）。 */
  options?: readonly DecisionOption[];
  /** 是否多选模式；多选模式展示 16px 复选框与「确认选择 (N)」主钮，不绑定 1–9 快捷键。 */
  multiSelect?: boolean;
  /**
   * 是否允许 `1–9` 数字键帽显示与快捷键直发。
   * 安全互斥不变量：同会话存在任一条 `pending` 命令授权审批（`.security-surface`）时必须传 `false`，
   * 自动隐藏数字键帽并禁用 `1–9` 监听以防误触。
   */
  shortcutsEnabled?: boolean;
  /** 受控回复模式（`decide` / `note`）；省略时由组件内部托管。 */
  mode?: DecisionReplyMode;
  defaultMode?: DecisionReplyMode;
  onModeChange?: (mode: DecisionReplyMode) => void;
  /** 受控自由输入文本；省略时由组件内部托管（提交失败时保留不清空）。 */
  draftText?: string;
  defaultDraftText?: string;
  onDraftTextChange?: (text: string) => void;
  /** 受控已选项 ID 列表；省略时由组件内部托管。 */
  selectedOptionIds?: readonly string[];
  defaultSelectedOptionIds?: readonly string[];
  onSelectedOptionIdsChange?: (ids: string[]) => void;
  /** 提问附带的只读文件/PR 芯片（紧随题干展示，点击触发 `onOpenAttachment`）。 */
  contextAttachments?: readonly DecisionAttachment[];
  /** 用户待随决策/补充发送的附件条（支持预览与逐个移除）。 */
  draftAttachments?: readonly DecisionAttachment[];
  onOpenAttachment?: (attachment: DecisionAttachment) => void;
  onRemoveDraftAttachment?: (attachmentId: string) => void;
  /** 可选追加附件触发器；提供时在回复区渲染轻量回形针按钮。 */
  onAddDraftAttachment?: () => void;
  /** 直接接收粘贴或拖拽上传的文件列表（如 Cmd+V 截图贴图与拖拽文件）。 */
  onAddFiles?: (files: readonly File[]) => void;
  /** 附件正在上传中（独立于 `submitPhase`，仅禁用重复上传与提交按钮）。 */
  attachmentsUploading?: boolean;
  /** 独立的附件上传错误提示（严禁复用 `submitPhase: 'error'`，避免点表单重试误提交无附件答案）。 */
  attachmentError?: string | null;
  /** 关闭附件上传错误提示回调。 */
  onDismissAttachmentError?: () => void;
  /** 已在「只补充」模式下追加的安静评论行（保持问题打开、不唤醒 Bot）。 */
  notes?: readonly DecisionNoteEntry[];
  /** 外部受控提交阶段；省略时由组件在异步 `onSubmit` 期间自动托管。 */
  submitPhase?: DecisionSubmitPhase;
  /** 失败态错误提示（单行展示于底部回复区上方，配合「重试」按钮）。 */
  errorMessage?: string | null;
  /** 409 冲突态对端已答信息；无缝切换为安静已答摘要，不报错。 */
  conflictResolution?: DecisionConflictResolution | null;
  /** 提交回调（覆盖单选直发、多选确认、自由输入决策与「只补充」）。 */
  onSubmit?: (payload: DecisionSubmitPayload) => void | Promise<void>;
  /** 点击「重试」按钮时的自定义回调；未提供时自动以当前草稿重发 `onSubmit`。 */
  onRetry?: (payload: DecisionSubmitPayload) => void | Promise<void>;
  /** 无选项自由输入态是否自动聚焦输入框（默认 `false`，避免在 Storybook 抢焦点）。 */
  autoFocusInput?: boolean;
  /** 紧凑选项行高（供高密度共存或窄栏视图按需启用）。 */
  compactOptions?: boolean;
  /** 复用宿主形态：`inline`（对话流卡片内，默认）或 `deck`（一叠左栏）。 */
  surfaceVariant?: 'inline' | 'deck';
  className?: string;
}

function buildDecisionSnapshotKey(
  mode: DecisionReplyMode,
  draftText: string,
  selectedOptionIds: readonly string[],
  draftAttachments: readonly DecisionAttachment[],
): string {
  return [
    mode,
    draftText,
    selectedOptionIds.join('\u0000'),
    draftAttachments.map((att) => att.id).join('\u0000'),
  ].join('\u0001');
}

function AttachmentIcon({ kind }: { kind?: DecisionAttachment['kind'] }) {
  if (kind === 'pr') {
    return <GitPullRequest aria-hidden className="size-3 shrink-0" />;
  }
  if (kind === 'link') {
    return <Link2 aria-hidden className="size-3 shrink-0" />;
  }
  return <FileText aria-hidden className="size-3 shrink-0" />;
}

/**
 * 共享决策输入表单（会话内原位决策卡与「一叠 Deck」左栏 100% 复用同一套状态机与交互）：
 * - 单选模式：`1–9` 键帽直发，受 `shortcutsEnabled` 严格门控（存在 pending 命令审批时隐去键帽并禁键）；
 * - 多选模式：`16px` 复选框 + 「确认选择 (N)」主钮，不绑数字键；
 * - 无选项自由输入：不渲染空选项区，可选自动聚焦输入框；
 * - 「决定 / 只补充」分段切换：只补充不唤醒 Bot 且保留待决态；
 * - 完整承接附件预览与移除、提交中防重入、409 他端已答无缝收敛、失败重试不丢草稿。
 */
export function DecisionInputBlock({
  decisionId,
  options = [],
  multiSelect = false,
  shortcutsEnabled = true,
  mode: controlledMode,
  defaultMode = 'decide',
  onModeChange,
  draftText: controlledDraftText,
  defaultDraftText = '',
  onDraftTextChange,
  selectedOptionIds: controlledSelectedIds,
  defaultSelectedOptionIds = [],
  onSelectedOptionIdsChange,
  contextAttachments = [],
  draftAttachments = [],
  onOpenAttachment,
  onRemoveDraftAttachment,
  onAddDraftAttachment,
  onAddFiles,
  attachmentsUploading = false,
  attachmentError = null,
  onDismissAttachmentError,
  notes = [],
  submitPhase: controlledPhase,
  errorMessage: controlledErrorMessage = null,
  conflictResolution = null,
  onSubmit,
  onRetry,
  autoFocusInput = false,
  compactOptions = false,
  surfaceVariant = 'inline',
  className,
}: DecisionInputBlockProps) {
  const { pick } = useI18n();
  const rootRef = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLInputElement>(null);
  const dragDepthRef = useRef(0);
  const [isDragOver, setIsDragOver] = useState(false);

  const [trackedDecisionId, setTrackedDecisionId] = useState(decisionId);
  const [uncontrolledMode, setUncontrolledMode] =
    useState<DecisionReplyMode>(defaultMode);
  const [uncontrolledDraft, setUncontrolledDraft] =
    useState<string>(defaultDraftText);
  const [uncontrolledSelected, setUncontrolledSelected] = useState<string[]>([
    ...defaultSelectedOptionIds,
  ]);
  const [preselectedSingleId, setPreselectedSingleId] = useState<string | null>(
    () =>
      !multiSelect && defaultSelectedOptionIds.length === 1
        ? (defaultSelectedOptionIds[0] ?? null)
        : null,
  );
  const [internalPhase, setInternalPhase] =
    useState<DecisionSubmitPhase>('idle');
  const [internalError, setInternalError] = useState<string | null>(null);
  // 仅用于兜底“快捷单选直投失败且用户尚未修改任何表单字段”的场景，绑定完整表单指纹防止切题或编辑后串台。
  const [lastQuickSubmit, setLastQuickSubmit] = useState<{
    scopeKey: string;
    snapshotKey: string;
    payload: DecisionSubmitPayload;
  } | null>(null);
  const inFlightRef = useRef(false);

  // 「一叠」切题（`decisionId` 变化）时同步重置非受控草稿、错误与失败兜底，杜绝跨题串台。
  if (trackedDecisionId !== decisionId) {
    setTrackedDecisionId(decisionId);
    setUncontrolledMode(defaultMode);
    setUncontrolledDraft(defaultDraftText);
    setUncontrolledSelected([...defaultSelectedOptionIds]);
    setPreselectedSingleId(
      !multiSelect && defaultSelectedOptionIds.length === 1
        ? (defaultSelectedOptionIds[0] ?? null)
        : null,
    );
    setInternalPhase('idle');
    setInternalError(null);
    setLastQuickSubmit(null);
    dragDepthRef.current = 0;
    setIsDragOver(false);
  }

  const mode = controlledMode ?? uncontrolledMode;
  const draftText = controlledDraftText ?? uncontrolledDraft;
  const selectedIds = controlledSelectedIds ?? uncontrolledSelected;
  const phase = controlledPhase ?? internalPhase;
  const errorText = controlledErrorMessage ?? internalError;

  const isSubmitting = phase === 'submitting';
  const isBusy = isSubmitting || attachmentsUploading;
  const isConflict = phase === 'conflict';
  const hasOptions = options.length > 0;
  const showShortcutKeycaps =
    !multiSelect && hasOptions && shortcutsEnabled && !isConflict;
  const scopeKey = `${decisionId ?? ''}\u0000${multiSelect ? '1' : '0'}\u0000${options.map((opt) => opt.id).join('\u0000')}`;
  const snapshotKey = buildDecisionSnapshotKey(
    mode,
    draftText,
    selectedIds,
    draftAttachments,
  );
  const activeQuickSingleOptionId =
    !multiSelect &&
    (phase === 'submitting' || phase === 'error') &&
    lastQuickSubmit &&
    lastQuickSubmit.scopeKey === scopeKey &&
    lastQuickSubmit.snapshotKey === snapshotKey
      ? (lastQuickSubmit.payload.selectedOptionIds[0] ?? null)
      : null;

  const updateMode = useCallback(
    (nextMode: DecisionReplyMode) => {
      setLastQuickSubmit(null);
      if (controlledMode === undefined) {
        setUncontrolledMode(nextMode);
      }
      onModeChange?.(nextMode);
    },
    [controlledMode, onModeChange],
  );

  const handleInputPaste = useCallback(
    (event: ClipboardEvent<HTMLInputElement>) => {
      if (!onAddFiles || isBusy) return;
      const files = extractClipboardFiles(event.clipboardData);
      if (files.length === 0) return;
      event.preventDefault();
      onAddFiles(files);
    },
    [isBusy, onAddFiles],
  );

  const handleReplyDragEnter = useCallback(
    (event: DragEvent<HTMLDivElement>) => {
      if (!onAddFiles || isBusy || !hasTransferFiles(event.dataTransfer)) {
        return;
      }
      event.preventDefault();
      dragDepthRef.current += 1;
      setIsDragOver(true);
    },
    [isBusy, onAddFiles],
  );

  const handleReplyDragOver = useCallback(
    (event: DragEvent<HTMLDivElement>) => {
      if (!onAddFiles || isBusy || !hasTransferFiles(event.dataTransfer)) {
        return;
      }
      event.preventDefault();
      event.dataTransfer.dropEffect = 'copy';
      if (!isDragOver) setIsDragOver(true);
    },
    [isBusy, isDragOver, onAddFiles],
  );

  const handleReplyDragLeave = useCallback(() => {
    if (!onAddFiles) return;
    dragDepthRef.current = Math.max(0, dragDepthRef.current - 1);
    if (dragDepthRef.current === 0) {
      setIsDragOver(false);
    }
  }, [onAddFiles]);

  const handleReplyDrop = useCallback(
    (event: DragEvent<HTMLDivElement>) => {
      dragDepthRef.current = 0;
      setIsDragOver(false);
      if (!onAddFiles || isBusy) return;
      const files = extractClipboardFiles(event.dataTransfer);
      if (files.length === 0) return;
      event.preventDefault();
      onAddFiles(files);
    },
    [isBusy, onAddFiles],
  );

  const updateDraft = useCallback(
    (nextText: string) => {
      setLastQuickSubmit(null);
      if (controlledDraftText === undefined) {
        setUncontrolledDraft(nextText);
      }
      onDraftTextChange?.(nextText);
    },
    [controlledDraftText, onDraftTextChange],
  );

  const updateSelected = useCallback(
    (nextIds: string[]) => {
      setLastQuickSubmit(null);
      if (controlledSelectedIds === undefined) {
        setUncontrolledSelected(nextIds);
      }
      onSelectedOptionIdsChange?.(nextIds);
    },
    [controlledSelectedIds, onSelectedOptionIdsChange],
  );

  useEffect(() => {
    if (autoFocusInput && !hasOptions && !isConflict) {
      inputRef.current?.focus();
    }
  }, [autoFocusInput, hasOptions, isConflict]);

  const dispatchSubmit = useCallback(
    async (
      payload: DecisionSubmitPayload,
      options?: {
        handler?: (p: DecisionSubmitPayload) => void | Promise<void>;
        isQuickSingleSelect?: boolean;
        quickSnapshotKey?: string;
      },
    ) => {
      if (inFlightRef.current || isBusy || isConflict) return;
      const targetHandler = options?.handler ?? onSubmit;
      setPreselectedSingleId(null);
      if (options?.isQuickSingleSelect) {
        setLastQuickSubmit({
          scopeKey,
          snapshotKey: options.quickSnapshotKey ?? snapshotKey,
          payload,
        });
      } else {
        setLastQuickSubmit(null);
      }
      if (!targetHandler) return;

      inFlightRef.current = true;
      if (controlledPhase === undefined) {
        setInternalPhase('submitting');
        setInternalError(null);
      }
      try {
        await targetHandler(payload);
        if (controlledPhase === undefined) {
          setInternalPhase('idle');
          // 仅「只补充」成功时清空输入框草稿并保持卡片打开；决策态交由宿主切为已答复态。
          if (payload.mode === 'note') {
            updateDraft('');
          }
        }
      } catch (err) {
        if (controlledPhase === undefined) {
          setInternalPhase('error');
          setInternalError(
            err instanceof Error && err.message
              ? err.message
              : pick({
                  zh: '提交失败，草稿已保留，请重试',
                  en: 'Submission failed. Your draft is preserved.',
                }),
          );
        }
      } finally {
        inFlightRef.current = false;
      }
    },
    [
      controlledPhase,
      isBusy,
      isConflict,
      onSubmit,
      pick,
      scopeKey,
      snapshotKey,
      updateDraft,
    ],
  );

  const handleOptionClick = useCallback(
    (option: DecisionOption) => {
      if (option.disabled || isBusy || isConflict) return;

      if (multiSelect) {
        const exists = selectedIds.includes(option.id);
        const nextIds = exists
          ? selectedIds.filter((id) => id !== option.id)
          : [...selectedIds, option.id];
        updateSelected(nextIds);
        return;
      }

      // 「只补充」模式下点选候选项：先切回「决定」并预选高亮，防止静默误拍板。
      if (mode === 'note') {
        updateMode('decide');
        updateSelected([option.id]);
        setPreselectedSingleId(option.id);
        return;
      }

      // 单选预选态再次点击同一选项时取消预选，不静默提交。
      if (
        preselectedSingleId === option.id &&
        selectedIds.includes(option.id)
      ) {
        setPreselectedSingleId(null);
        updateSelected([]);
        return;
      }

      // 单选直投不把选项永久粘滞在 `selectedOptionIds` 中：若请求失败，重试走 `lastQuickSubmit`，
      // 而用户改写自由文本后按 Enter / 点发送绝不会静默夹带上次失败的旧选项。
      if (selectedIds.length > 0) {
        updateSelected([]);
      }
      const quickSnapshotKey = buildDecisionSnapshotKey(
        mode,
        draftText,
        [],
        draftAttachments,
      );
      void dispatchSubmit(
        {
          mode: 'decide',
          selectedOptionIds: [option.id],
          text: draftText.trim(),
          attachments: [...draftAttachments],
        },
        { isQuickSingleSelect: true, quickSnapshotKey },
      );
    },
    [
      dispatchSubmit,
      draftAttachments,
      draftText,
      isBusy,
      isConflict,
      mode,
      multiSelect,
      preselectedSingleId,
      selectedIds,
      updateMode,
      updateSelected,
    ],
  );

  const canSubmit = canSubmitDecisionForm({
    mode,
    multiSelect,
    hasOptions,
    selectedOptionIds: selectedIds,
    draftText,
    draftAttachments,
  });

  const handleFormSubmit = useCallback(() => {
    if (!canSubmit || isBusy || isConflict) return;
    void dispatchSubmit({
      mode,
      selectedOptionIds: mode === 'note' ? [] : [...selectedIds],
      text: draftText.trim(),
      attachments: [...draftAttachments],
    });
  }, [
    canSubmit,
    dispatchSubmit,
    draftAttachments,
    draftText,
    isBusy,
    isConflict,
    mode,
    selectedIds,
  ]);

  const handleRetryClick = useCallback(() => {
    if (isBusy || isConflict) return;
    const livePayload: DecisionSubmitPayload = {
      mode,
      selectedOptionIds: mode === 'note' ? [] : [...selectedIds],
      text: draftText.trim(),
      attachments: [...draftAttachments],
    };
    const matchedQuickFallback =
      lastQuickSubmit &&
      lastQuickSubmit.scopeKey === scopeKey &&
      lastQuickSubmit.snapshotKey === snapshotKey
        ? lastQuickSubmit.payload
        : null;
    const retryPayload = matchedQuickFallback ?? livePayload;
    void dispatchSubmit(retryPayload, {
      handler: onRetry ?? onSubmit,
      isQuickSingleSelect: Boolean(matchedQuickFallback),
      quickSnapshotKey: snapshotKey,
    });
  }, [
    dispatchSubmit,
    draftAttachments,
    draftText,
    isBusy,
    isConflict,
    lastQuickSubmit,
    mode,
    onRetry,
    onSubmit,
    scopeKey,
    selectedIds,
    snapshotKey,
  ]);

  // 单选 `1–9` 键盘直发：受 `shortcutsEnabled`、输入焦点、repeat、inert 保活容器、前景浮层、视口裁剪、`.security-surface` 与多卡仲裁保护。
  useEffect(() => {
    if (!showShortcutKeycaps || mode !== 'decide' || isBusy) {
      return;
    }
    const handleKeyDown = (event: globalThis.KeyboardEvent) => {
      if (
        event.defaultPrevented ||
        event.isComposing ||
        event.repeat ||
        event.metaKey ||
        event.ctrlKey ||
        event.altKey
      ) {
        return;
      }
      if (isEditableKeyboardTarget(event.target)) return;
      if (!canDecisionRootHandleShortcuts(rootRef.current)) return;
      if (!/^[1-9]$/.test(event.key)) return;
      const optionIndex = Number.parseInt(event.key, 10) - 1;
      const option = options[optionIndex];
      if (!option || option.disabled) return;
      event.preventDefault();
      handleOptionClick(option);
    };
    window.addEventListener('keydown', handleKeyDown);
    return () => {
      window.removeEventListener('keydown', handleKeyDown);
    };
  }, [handleOptionClick, isBusy, mode, options, showShortcutKeycaps]);

  const handleInputKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.nativeEvent.isComposing || event.repeat) return;
    if (event.key !== 'Enter') return;
    event.preventDefault();
    handleFormSubmit();
  };

  // 409 他端已答：独立复用（如 Deck 左栏）时无缝呈现安静已答摘要，绝不报错。
  if (isConflict) {
    const conflictAnswer =
      conflictResolution?.answer ??
      pick({ zh: '已在其他设备完成处理', en: 'Answered on another device' });
    return (
      <div
        data-testid="decision-input-conflict"
        className={cn(
          'ello-enter-morph flex flex-wrap items-center gap-2 text-xs text-muted-foreground',
          surfaceVariant === 'inline' ? 'px-3.5 pb-3' : 'py-2',
          className,
        )}
      >
        <Check
          aria-hidden
          className="size-3.5 shrink-0 text-success"
          strokeWidth={2.4}
        />
        <span className="min-w-0 flex-1 [overflow-wrap:anywhere] break-words">
          {pick({ zh: '已由他端答复', en: 'Answered elsewhere' })}
          {conflictResolution?.decidedBy
            ? ` (${conflictResolution.decidedBy})`
            : ''}
          {' → '}
          <strong className="font-medium text-foreground">
            {conflictAnswer}
          </strong>
        </span>
        {conflictResolution?.decidedAtLabel && (
          <span className="shrink-0 font-mono text-2xs text-muted-foreground tabular-nums">
            {conflictResolution.decidedAtLabel}
          </span>
        )}
      </div>
    );
  }

  const inputPlaceholder =
    mode === 'note'
      ? pick({
          zh: '补充背景信息，暂不决定…',
          en: 'Add a note without deciding…',
        })
      : !hasOptions
        ? pick({
            zh: '输入你的决定…',
            en: 'Type your decision…',
          })
        : multiSelect
          ? pick({
              zh: '可选附言…',
              en: 'Optional note…',
            })
          : pick({
              zh: '或直接输入你的决定…',
              en: 'Or type your own answer…',
            });

  const bodyPaddingClass = surfaceVariant === 'inline' ? 'px-3.5 pb-2.5' : '';
  const hasBodySection =
    contextAttachments.length > 0 || hasOptions || notes.length > 0;

  return (
    <div
      ref={rootRef}
      data-testid="decision-input-block"
      data-shortcuts-enabled={showShortcutKeycaps ? 'true' : 'false'}
      data-reply-mode={mode}
      className={cn('flex min-w-0 flex-col', className)}
    >
      {hasBodySection && (
        <div className={cn('flex min-w-0 flex-col gap-2.5', bodyPaddingClass)}>
          {contextAttachments.length > 0 && (
            <div
              data-testid="decision-context-attachments"
              className="flex flex-wrap items-center gap-1.5"
            >
              {contextAttachments.map((att) => (
                <button
                  key={att.id}
                  type="button"
                  onClick={() => {
                    onOpenAttachment?.(att);
                  }}
                  title={att.meta ? `${att.name} · ${att.meta}` : att.name}
                  className="ello-press-subtle inline-flex h-[22px] max-w-full cursor-pointer items-center gap-1.5 rounded-[var(--radius-xs)] border border-border bg-paper px-2 text-2xs text-foreground transition-colors hover:bg-foreground/[0.045] focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <AttachmentIcon kind={att.kind} />
                  <span className="min-w-0 truncate">{att.name}</span>
                  {att.meta && (
                    <span className="shrink-0 text-muted-foreground">
                      {att.meta}
                    </span>
                  )}
                </button>
              ))}
            </div>
          )}

          {hasOptions && (
            <div
              data-testid="decision-options-list"
              role={multiSelect ? 'group' : undefined}
              aria-label={
                multiSelect
                  ? pick({ zh: '多选候选项', en: 'Multiple choice options' })
                  : undefined
              }
              className="flex min-w-0 flex-col gap-[5px]"
            >
              {options.map((option, index) => {
                const isSelected =
                  selectedIds.includes(option.id) ||
                  activeQuickSingleOptionId === option.id;
                const isDisabled = Boolean(option.disabled) || isBusy;
                const shortcutNumber = index < 9 ? String(index + 1) : null;

                return (
                  <button
                    key={option.id}
                    type="button"
                    role={multiSelect ? 'checkbox' : undefined}
                    aria-checked={multiSelect ? isSelected : undefined}
                    disabled={isDisabled}
                    data-testid={`decision-option-${option.id}`}
                    data-selected={isSelected ? 'true' : 'false'}
                    onClick={() => {
                      handleOptionClick(option);
                    }}
                    className={cn(
                      'ello-press-subtle flex w-full min-w-0 cursor-pointer items-center gap-2.5 rounded-[var(--radius-md)] border text-left text-sm text-foreground transition-[background-color,border-color] duration-[120ms] focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-not-allowed disabled:opacity-55',
                      compactOptions
                        ? 'min-h-[32px] px-2.5 py-1'
                        : 'min-h-[36px] px-2.5 py-1.5',
                      isSelected
                        ? 'border-[color-mix(in_srgb,var(--foreground)_42%,var(--border))] bg-[color-mix(in_srgb,var(--foreground)_3.5%,var(--paper))]'
                        : 'border-border bg-paper hover:border-ring hover:bg-foreground/[0.04]',
                    )}
                  >
                    {multiSelect ? (
                      <span
                        aria-hidden
                        data-testid={`decision-option-checkbox-${option.id}`}
                        className={cn(
                          'inline-flex size-4 shrink-0 items-center justify-center rounded-[var(--radius-xs)] border-[1.5px] transition-colors',
                          isSelected
                            ? 'border-primary bg-primary text-primary-foreground'
                            : 'border-input bg-paper',
                        )}
                      >
                        {isSelected && (
                          <Check className="size-[11px]" strokeWidth={3} />
                        )}
                      </span>
                    ) : showShortcutKeycaps && shortcutNumber ? (
                      <kbd
                        aria-hidden
                        data-testid={`decision-option-kbd-${shortcutNumber}`}
                        className="inline-flex h-5 min-w-5 shrink-0 items-center justify-center rounded-[var(--radius-xs)] border border-border bg-paper-inset px-1 font-mono text-2xs leading-none font-medium text-muted-foreground tabular-nums select-none"
                      >
                        {shortcutNumber}
                      </kbd>
                    ) : null}

                    <span className="min-w-0 flex-1 leading-[1.4] font-[450] [overflow-wrap:anywhere] break-words">
                      {option.label}
                    </span>

                    {option.recommended && (
                      <span
                        data-testid={`decision-option-recommended-${option.id}`}
                        className="inline-flex shrink-0 items-center gap-0.5 text-2xs font-medium whitespace-nowrap text-link"
                      >
                        <Star
                          aria-hidden
                          className="size-3 fill-current"
                          strokeWidth={1.8}
                        />
                        <span>{pick({ zh: '推荐', en: 'Recommended' })}</span>
                      </span>
                    )}
                  </button>
                );
              })}
            </div>
          )}

          {notes.length > 0 && (
            <div
              data-testid="decision-notes-list"
              className="flex min-w-0 flex-col gap-1 border-t border-border-subtle pt-2"
            >
              {notes.map((entry) => (
                <div
                  key={entry.id}
                  className="flex min-w-0 items-start gap-1.5 text-xs text-muted-foreground"
                >
                  <MessageSquareText
                    aria-hidden
                    className="mt-0.5 size-3 shrink-0"
                  />
                  <span className="min-w-0 flex-1 [overflow-wrap:anywhere] break-words">
                    {entry.author && (
                      <span className="mr-1 font-medium text-foreground">
                        {entry.author}:
                      </span>
                    )}
                    {entry.text}
                  </span>
                  {entry.timestampLabel && (
                    <span className="shrink-0 font-mono text-2xs tabular-nums">
                      {entry.timestampLabel}
                    </span>
                  )}
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {phase === 'error' && errorText && (
        <div
          role="alert"
          data-testid="decision-submit-error"
          className={cn(
            'flex min-w-0 items-center gap-2 border-t border-border-subtle bg-paper py-1.5 text-xs dark:bg-[color-mix(in_srgb,var(--background)_12%,var(--paper))]',
            surfaceVariant === 'inline' ? 'px-3' : 'px-0',
          )}
        >
          <AlertCircle
            aria-hidden
            className="size-3.5 shrink-0 text-destructive"
          />
          <span className="min-w-0 flex-1 [overflow-wrap:anywhere] break-words text-destructive">
            {errorText}
          </span>
          <button
            type="button"
            disabled={isBusy}
            data-testid="decision-retry-btn"
            onClick={handleRetryClick}
            className="ello-press inline-flex h-[24px] shrink-0 cursor-pointer items-center gap-1 rounded-[var(--radius-sm)] border border-border bg-paper px-2 text-2xs font-medium whitespace-nowrap text-foreground transition-colors hover:bg-foreground/[0.045] focus-visible:outline-2 focus-visible:outline-ring disabled:opacity-50"
          >
            <RotateCcw aria-hidden className="size-3 shrink-0" />
            <span>{pick({ zh: '重试', en: 'Retry' })}</span>
          </button>
        </div>
      )}

      {attachmentError && (
        <div
          role="alert"
          data-testid="decision-attachment-error"
          className={cn(
            'flex min-w-0 items-center gap-2 border-t border-border-subtle bg-paper py-1.5 text-xs dark:bg-[color-mix(in_srgb,var(--background)_12%,var(--paper))]',
            surfaceVariant === 'inline' ? 'px-3' : 'px-0',
          )}
        >
          <AlertCircle
            aria-hidden
            className="size-3.5 shrink-0 text-destructive"
          />
          <span className="min-w-0 flex-1 [overflow-wrap:anywhere] break-words text-destructive">
            {attachmentError}
          </span>
          {onAddDraftAttachment && (
            <button
              type="button"
              disabled={isBusy}
              data-testid="decision-attachment-retry-btn"
              onClick={onAddDraftAttachment}
              className="ello-press inline-flex h-[24px] shrink-0 cursor-pointer items-center gap-1 rounded-[var(--radius-sm)] border border-border bg-paper px-2 text-2xs font-medium whitespace-nowrap text-foreground transition-colors hover:bg-foreground/[0.045] focus-visible:outline-2 focus-visible:outline-ring disabled:opacity-50"
            >
              <Paperclip aria-hidden className="size-3 shrink-0" />
              <span>{pick({ zh: '重新选择', en: 'Choose again' })}</span>
            </button>
          )}
          {onDismissAttachmentError && (
            <button
              type="button"
              data-testid="decision-attachment-error-dismiss"
              aria-label={pick({ zh: '关闭提示', en: 'Dismiss' })}
              onClick={onDismissAttachmentError}
              className="inline-flex size-5 shrink-0 cursor-pointer items-center justify-center rounded-[var(--radius-xs)] text-muted-foreground hover:bg-foreground/[0.06] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              <X aria-hidden className="size-3" />
            </button>
          )}
        </div>
      )}

      <div
        data-testid="decision-reply-dropzone"
        data-drag-over={isDragOver ? 'true' : undefined}
        onDragEnter={handleReplyDragEnter}
        onDragOver={handleReplyDragOver}
        onDragLeave={handleReplyDragLeave}
        onDrop={handleReplyDrop}
        className={cn(
          'flex min-w-0 flex-col gap-1.5 border-t border-border-subtle bg-paper dark:bg-[color-mix(in_srgb,var(--background)_12%,var(--paper))]',
          surfaceVariant === 'inline'
            ? 'px-2.5 py-2'
            : 'mt-2 rounded-[var(--radius-lg)] border border-border px-2.5 py-2',
          isDragOver && 'ring-1 ring-ring',
        )}
      >
        {draftAttachments.length > 0 && (
          <div
            data-testid="decision-draft-attachments"
            className="flex flex-wrap items-center gap-1.5"
          >
            {draftAttachments.map((att) => (
              <span
                key={att.id}
                data-testid={`decision-draft-attachment-${att.id}`}
                className="ello-enter-chip inline-flex h-[22px] max-w-full items-center gap-1 rounded-[var(--radius-xs)] border border-border bg-paper-inset/75 pr-1 pl-1.5 text-2xs text-foreground"
              >
                <button
                  type="button"
                  onClick={() => {
                    onOpenAttachment?.(att);
                  }}
                  title={att.name}
                  className="inline-flex min-w-0 cursor-pointer items-center gap-1 hover:underline focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <AttachmentIcon kind={att.kind} />
                  <span className="max-w-[160px] truncate">{att.name}</span>
                </button>
                {att.removable !== false && onRemoveDraftAttachment && (
                  <button
                    type="button"
                    disabled={isSubmitting}
                    data-testid={`decision-remove-attachment-${att.id}`}
                    aria-label={pick({
                      zh: `移除附件 ${att.name}`,
                      en: `Remove attachment ${att.name}`,
                    })}
                    onClick={() => {
                      onRemoveDraftAttachment(att.id);
                    }}
                    className="inline-flex size-4 shrink-0 cursor-pointer items-center justify-center rounded-[var(--radius-xs)] text-muted-foreground hover:bg-foreground/[0.08] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring disabled:opacity-45"
                  >
                    <X aria-hidden className="size-2.5" />
                  </button>
                )}
              </span>
            ))}
          </div>
        )}

        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <div
            role="radiogroup"
            aria-label={pick({ zh: '回复模式', en: 'Reply mode' })}
            data-testid="decision-mode-switcher"
            className="inline-flex h-[26px] shrink-0 items-center rounded-[var(--radius-sm)] bg-paper-inset p-[2px] dark:bg-surface-expanded dark:ring-1 dark:ring-border dark:ring-inset"
          >
            <button
              type="button"
              role="radio"
              aria-checked={mode === 'decide'}
              disabled={isSubmitting}
              data-testid="decision-mode-decide"
              onClick={() => {
                updateMode('decide');
              }}
              className={cn(
                'inline-flex h-[22px] cursor-pointer items-center justify-center rounded-[var(--radius-xs)] px-2 text-2xs font-medium whitespace-nowrap transition-colors focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-not-allowed',
                mode === 'decide'
                  ? 'bg-paper text-foreground shadow-sm dark:bg-paper-inset'
                  : 'text-muted-foreground hover:text-foreground',
              )}
            >
              {pick({ zh: '决定', en: 'Decide' })}
            </button>
            <button
              type="button"
              role="radio"
              aria-checked={mode === 'note'}
              disabled={isSubmitting}
              data-testid="decision-mode-note"
              onClick={() => {
                updateMode('note');
              }}
              className={cn(
                'inline-flex h-[22px] cursor-pointer items-center justify-center rounded-[var(--radius-xs)] px-2 text-2xs font-medium whitespace-nowrap transition-colors focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-not-allowed',
                mode === 'note'
                  ? 'bg-paper text-foreground shadow-sm dark:bg-paper-inset'
                  : 'text-muted-foreground hover:text-foreground',
              )}
            >
              {pick({ zh: '只补充', en: 'Note only' })}
            </button>
          </div>

          <input
            ref={inputRef}
            type="text"
            value={draftText}
            disabled={isSubmitting}
            data-testid="decision-reply-input"
            aria-label={inputPlaceholder}
            placeholder={inputPlaceholder}
            onChange={(event) => {
              updateDraft(event.target.value);
            }}
            onKeyDown={handleInputKeyDown}
            onPaste={handleInputPaste}
            className="min-w-[100px] flex-1 bg-transparent text-xs text-foreground outline-none placeholder:text-muted-foreground focus-visible:ring-0 disabled:opacity-60"
          />

          <div className="ml-auto flex shrink-0 items-center gap-1.5">
            {onAddDraftAttachment && (
              <button
                type="button"
                disabled={isBusy}
                data-testid="decision-add-attachment-btn"
                aria-label={pick({ zh: '添加附件', en: 'Add attachment' })}
                onClick={onAddDraftAttachment}
                className="ello-press inline-flex size-[26px] shrink-0 cursor-pointer items-center justify-center rounded-[var(--radius-sm)] text-muted-foreground transition-colors hover:bg-foreground/[0.05] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring disabled:opacity-45"
              >
                {attachmentsUploading ? (
                  <Loader2 aria-hidden className="size-3.5 animate-spin" />
                ) : (
                  <Paperclip aria-hidden className="size-3.5" />
                )}
              </button>
            )}

            {mode === 'note' ? (
              <button
                type="button"
                disabled={!canSubmit || isBusy}
                data-testid="decision-submit-btn"
                onClick={handleFormSubmit}
                className="ello-press inline-flex h-[26px] shrink-0 cursor-pointer items-center justify-center gap-1.5 rounded-[var(--radius-sm)] border border-border bg-paper px-2.5 text-xs font-medium whitespace-nowrap text-foreground transition-colors hover:bg-foreground/[0.045] focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-not-allowed disabled:opacity-45"
              >
                {isSubmitting && (
                  <Loader2
                    aria-hidden
                    className="size-3 shrink-0 animate-spin"
                  />
                )}
                <span>{pick({ zh: '添加补充', en: 'Add note' })}</span>
              </button>
            ) : multiSelect ? (
              <button
                type="button"
                disabled={!canSubmit || isBusy}
                data-testid="decision-submit-btn"
                onClick={handleFormSubmit}
                className="ello-press inline-flex h-[26px] shrink-0 cursor-pointer items-center justify-center gap-1.5 rounded-[var(--radius-sm)] bg-primary px-2.5 text-xs font-medium whitespace-nowrap text-primary-foreground transition-opacity hover:opacity-90 focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-not-allowed disabled:opacity-45"
              >
                {isSubmitting && (
                  <Loader2
                    aria-hidden
                    className="size-3 shrink-0 animate-spin"
                  />
                )}
                <span>
                  {selectedIds.length > 0
                    ? pick({
                        zh: `确认选择 (${selectedIds.length})`,
                        en: `Confirm (${selectedIds.length})`,
                      })
                    : pick({
                        zh: '确认选择',
                        en: 'Confirm',
                      })}
                </span>
              </button>
            ) : (
              <button
                type="button"
                disabled={!canSubmit || isBusy}
                data-testid="decision-submit-btn"
                aria-label={pick({ zh: '提交决定', en: 'Submit decision' })}
                onClick={handleFormSubmit}
                className={cn(
                  'ello-press inline-flex size-[26px] shrink-0 cursor-pointer items-center justify-center rounded-[var(--radius-sm)] transition-colors focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-not-allowed',
                  canSubmit && !isBusy
                    ? 'bg-primary text-primary-foreground hover:opacity-90'
                    : 'bg-secondary text-muted-foreground opacity-70',
                )}
              >
                {isSubmitting ? (
                  <Loader2 aria-hidden className="size-3.5 animate-spin" />
                ) : (
                  <ArrowUp aria-hidden className="size-3.5" strokeWidth={2.2} />
                )}
              </button>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}
