import { useQueryClient } from '@tanstack/react-query';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
} from 'react';

import {
  extractChoiceQuestionTitle,
  extractLinkedWorkItemId,
  formatChoiceAnswerLabel,
  isChoiceMultiSelect,
  parseChoiceOptions,
  resolveChoiceSemanticState,
} from '../../model/choice';
import { approvalStatusOf } from '../../model/status';

import {
  formatSelectedOptionLabels,
  type DecisionAttachment,
  type DecisionConflictResolution,
  type DecisionNoteEntry,
  type DecisionOption,
  type DecisionResolutionState,
  type DecisionSubmitPayload,
  type DecisionSubmitPhase,
} from './decision-types';
import { InSessionDecisionCard } from './InSessionDecisionCard';
import { openWorkItemInDeck } from './work-item-open';

import {
  invalidateWorkItemQueries,
  queryKeys,
  useShell,
  workItemQueryKeys,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { useNow } from '@/hooks/use-now';
import {
  ApiError,
  createIdempotencyKey,
  type InboxItem,
  type InboxResolveRequest,
} from '@/lib/api';
import { describeError, isConflict } from '@/lib/errors';
import { translate, type Locale } from '@/lib/i18n';
import { validateAttachmentFiles } from '@/utils/clipboard-files';
import { channelName, elapsed, timeOfDay } from '@/utils/format';

export interface LiveDecisionCardProps {
  /** 真实收件箱中的 `choice` 决策项。 */
  approval: InboxItem;
  /** 无法从 payload 提取问题时的兜底标题。 */
  fallbackTitle: string;
  /** 是否允许单选 `1–9` 数字快捷键（存在待审批命令授权时由调用方置为 `false`）。 */
  shortcutsEnabled?: boolean;
  /** 可选关联工作项标题（来自当前会话工作项缓存，用于顶栏微签展示）。 */
  workItemTitle?: string | null;
  /** 由顶部任务条或滚离胶囊跳回定位时的短暂高亮状态。 */
  highlighted?: boolean;
}

interface UploadedDecisionAttachment extends DecisionAttachment {
  uri: string;
}

interface WorkItemAttachmentUploadResponse {
  uri: string;
  filename: string;
  content_type: string;
  size_bytes: number;
}

function readFileAsBase64(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => {
      const res = typeof reader.result === 'string' ? reader.result : '';
      const commaIdx = res.indexOf(',');
      resolve(commaIdx >= 0 ? res.slice(commaIdx + 1) : res);
    };
    reader.onerror = () => {
      reject(reader.error ?? new Error('Failed to read file'));
    };
    reader.readAsDataURL(file);
  });
}

function extractContextAttachments(
  payload: Record<string, unknown>,
): DecisionAttachment[] {
  const rawList: unknown[] = Array.isArray(payload.context_attachments)
    ? payload.context_attachments
    : Array.isArray(payload.attachments)
      ? payload.attachments
      : [];
  const out: DecisionAttachment[] = [];
  for (let idx = 0; idx < rawList.length; idx += 1) {
    const entry: unknown = rawList[idx];
    if (typeof entry === 'string') {
      const trimmed = entry.trim();
      if (!trimmed) continue;
      const name = trimmed.split('/').pop() || trimmed;
      out.push({ id: `ctx-${idx}-${name}`, name, kind: 'file' });
      continue;
    }
    if (entry && typeof entry === 'object') {
      const obj = entry as Record<string, unknown>;
      const rawName =
        (typeof obj.name === 'string' && obj.name.trim()) ||
        (typeof obj.filename === 'string' && obj.filename.trim()) ||
        (typeof obj.uri === 'string' && obj.uri.trim().split('/').pop()) ||
        '';
      if (!rawName) continue;
      const rawKind = obj.kind;
      const kind: DecisionAttachment['kind'] =
        rawKind === 'pr' || rawKind === 'link' ? rawKind : 'file';
      const meta =
        typeof obj.meta === 'string' && obj.meta.trim()
          ? obj.meta.trim()
          : undefined;
      out.push({
        id:
          (typeof obj.id === 'string' && obj.id.trim()) ||
          `ctx-${idx}-${rawName}`,
        name: rawName,
        kind,
        meta,
      });
    }
  }
  return out;
}

function extractConflictDetails(
  item: InboxItem | null | undefined,
  locale: Locale,
): DecisionConflictResolution | null {
  if (!item) return null;
  const status = approvalStatusOf(item);
  const answer = formatChoiceAnswerLabel(item, status, locale);
  const res =
    item.resolution && typeof item.resolution === 'object'
      ? (item.resolution as Record<string, unknown>)
      : null;
  const rawVia =
    typeof res?.decided_via === 'string' && res.decided_via.trim()
      ? res.decided_via.trim()
      : null;
  const decidedBy = rawVia ? channelName(rawVia, locale) : undefined;
  const decidedAtLabel = item.resolved_at
    ? timeOfDay(item.resolved_at, locale)
    : undefined;
  if (!answer && !decidedBy && !decidedAtLabel) return null;
  return {
    answer:
      answer ??
      (locale === 'en' ? 'Answered elsewhere' : '已在其他设备完成处理'),
    decidedBy,
    decidedAtLabel,
  };
}

function isIdempotencyConflictError(reason: unknown): boolean {
  return (
    reason instanceof ApiError && reason.code === 'common.idempotency_conflict'
  );
}

function isChoiceConflictError(reason: unknown): boolean {
  if (isIdempotencyConflictError(reason)) return false;
  if (isConflict(reason)) return true;
  if (reason instanceof ApiError) {
    return (
      reason.status === 409 ||
      reason.code === 'collab.already_resolved' ||
      reason.code === 'common.revision_conflict'
    );
  }
  return false;
}

/**
 * 真实 API 接线的会话内方案 A 决策卡（供 `ApprovalCallCard` 渲染 `kind === 'choice'`）：
 * - 单选 / 多选 / 自由文本经 `shell.resolveInboxItem` 原子提交（直接携带 `attachments[]` 一次落盘，不再拆双请求），并复用同载荷 `Idempotency-Key`；
 * - 「只补充」模式调用 `createWorkItemComment(..., { plain: true })`，保持 `needs_you` 不唤醒 Bot；
 * - 附件上传失败写入独立 `uploadError` 通道，绝不污染 `submitPhase: 'error'`；
 * - HTTP 409 他端已答自动无缝收敛为安静回执，零红错告警；
 * - 右上角「展开一叠」与已答复回执点击统一路由至全局唯一 `LiveDeckOverlay`（绝不把 `inb_*` 误作工作项 ID）。
 */
export function LiveDecisionCard({
  approval,
  fallbackTitle,
  shortcutsEnabled = true,
  workItemTitle = null,
  highlighted = false,
}: LiveDecisionCardProps) {
  const shell = useShell();
  const queryClient = useQueryClient();
  const { locale, pick } = useI18n();
  const mountedRef = useRef(true);
  const activeApprovalIdRef = useRef(approval.id);
  const fileInputRef = useRef<HTMLInputElement>(null);
  const idempotencyRef = useRef<{ fingerprint: string; key: string } | null>(
    null,
  );

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    activeApprovalIdRef.current = approval.id;
    idempotencyRef.current = null;
  }, [approval.id]);

  const payload = approval.payload;
  const status = approvalStatusOf(approval);
  const semanticState = resolveChoiceSemanticState(approval, status);
  const question = extractChoiceQuestionTitle(approval, fallbackTitle);
  const linkedItemId = extractLinkedWorkItemId(payload);
  const resolvedAnswerFromServer = formatChoiceAnswerLabel(
    approval,
    status,
    locale,
  );

  const options = useMemo<DecisionOption[]>(
    () =>
      parseChoiceOptions(payload).map((opt) => ({
        id: opt.id,
        label: opt.label,
        recommended: opt.recommended,
      })),
    [payload],
  );
  const multiSelect = isChoiceMultiSelect(payload);
  const contextAttachments = useMemo(
    () => extractContextAttachments(payload),
    [payload],
  );

  const payloadWorkItemTitle =
    (typeof payload.work_item_title === 'string' &&
      payload.work_item_title.trim()) ||
    (typeof payload.item_title === 'string' && payload.item_title.trim()) ||
    null;
  const effectiveTaskTitle = workItemTitle?.trim() || payloadWorkItemTitle;

  const [trackedApprovalId, setTrackedApprovalId] = useState(approval.id);
  const [submitPhase, setSubmitPhase] = useState<DecisionSubmitPhase>('idle');
  const [errorMessage, setErrorMessage] = useState<string | null>(null);
  const [uploadError, setUploadError] = useState<string | null>(null);
  const [conflictResolution, setConflictResolution] =
    useState<DecisionConflictResolution | null>(null);
  const [optimisticAnswer, setOptimisticAnswer] = useState<string | null>(null);
  const [localNotes, setLocalNotes] = useState<DecisionNoteEntry[]>([]);
  const [draftText, setDraftText] = useState('');
  const [selectedOptionIds, setSelectedOptionIds] = useState<string[]>([]);
  const [uploadedAttachments, setUploadedAttachments] = useState<
    UploadedDecisionAttachment[]
  >([]);
  const [uploadingAttachments, setUploadingAttachments] = useState(false);

  // 兜底隔离：即便宿主未传 `key={approval.id}` 直接复用实例，切换 `approval.id` 时同步清空所有本地态
  if (trackedApprovalId !== approval.id) {
    setTrackedApprovalId(approval.id);
    setSubmitPhase('idle');
    setErrorMessage(null);
    setUploadError(null);
    setConflictResolution(null);
    setOptimisticAnswer(null);
    setLocalNotes([]);
    setDraftText('');
    setSelectedOptionIds([]);
    setUploadedAttachments([]);
    setUploadingAttachments(false);
  }

  const isEffectivelyPending =
    semanticState === 'pending' &&
    optimisticAnswer === null &&
    submitPhase !== 'conflict';
  const clockNow = useNow(isEffectivelyPending, 60_000);
  const waitLabel =
    isEffectivelyPending && approval.created_at
      ? elapsed(approval.created_at, clockNow, locale) || null
      : null;

  const effectiveState: DecisionResolutionState =
    semanticState !== 'pending'
      ? semanticState
      : optimisticAnswer !== null
        ? 'answered'
        : 'pending';
  const effectiveResolvedAnswer = resolvedAnswerFromServer ?? optimisticAnswer;

  const persistPlainComment = useCallback(
    async (params: {
      itemId: string;
      body: string;
      attachmentUris: readonly string[];
      fallbackAttachmentNames: string;
      idempotencyKey: string;
    }) => {
      if (!shell) return;
      try {
        await shell.api.createWorkItemComment(
          params.itemId,
          {
            body: params.body,
            author_kind: 'user',
            attachments: [...params.attachmentUris],
            plain: true,
          },
          { idempotencyKey: params.idempotencyKey },
        );
      } catch (firstErr) {
        // 纯附件提交遇到后端非空 body 校验拒绝（common.validation_error）时，自动回退文件名列表
        if (
          firstErr instanceof ApiError &&
          firstErr.status === 422 &&
          firstErr.code === 'common.validation_error' &&
          params.body === '' &&
          params.fallbackAttachmentNames
        ) {
          await shell.api.createWorkItemComment(
            params.itemId,
            {
              body: params.fallbackAttachmentNames,
              author_kind: 'user',
              attachments: [...params.attachmentUris],
              plain: true,
            },
            { idempotencyKey: `${params.idempotencyKey}-nonempty` },
          );
        } else {
          throw firstErr;
        }
      }
    },
    [shell],
  );

  const handleOpenDeck = useCallback(() => {
    openWorkItemInDeck(linkedItemId, { inboxId: approval.id });
  }, [approval.id, linkedItemId]);

  const handleRemoveDraftAttachment = useCallback((attachmentId: string) => {
    setUploadedAttachments((prev) =>
      prev.filter((item) => item.id !== attachmentId),
    );
  }, []);

  const uploadAttachmentFiles = useCallback(
    async (files: readonly File[]) => {
      if (files.length === 0 || !shell || !linkedItemId) return;

      const { valid, rejected } = validateAttachmentFiles(files);
      const firstRejected = rejected[0];
      const validationError = firstRejected
        ? translate(
            locale,
            firstRejected.reason === 'empty'
              ? 'approvals.attachmentEmpty'
              : 'approvals.attachmentTooLarge',
            { name: firstRejected.file.name || 'attachment.bin' },
          )
        : null;

      if (valid.length === 0) {
        if (validationError) {
          setUploadError(validationError);
        }
        return;
      }

      const targetApprovalId = approval.id;
      setUploadingAttachments(true);
      setUploadError(null);
      const added: UploadedDecisionAttachment[] = [];
      let errorText: string | null = validationError;
      try {
        for (const file of valid) {
          const dataBase64 = await readFileAsBase64(file);
          const contentType = file.type || 'application/octet-stream';
          const filename = file.name || 'attachment.bin';
          const res =
            await shell.api.requestJson<WorkItemAttachmentUploadResponse>(
              'POST',
              `/v1/items/${encodeURIComponent(linkedItemId)}/attachments`,
              {
                body: {
                  filename,
                  content_type: contentType,
                  data_base64: dataBase64,
                },
                headers: { 'Idempotency-Key': createIdempotencyKey() },
              },
            );
          added.push({
            id: res.uri,
            uri: res.uri,
            name: res.filename || filename,
            kind: 'file',
            removable: true,
          });
        }
      } catch (err) {
        // 附件上传失败仅写入独立 uploadError，绝不复用 submitPhase: 'error' 导致点表单「重试」误提交决策
        errorText = describeError(err, locale).text;
      } finally {
        if (
          mountedRef.current &&
          activeApprovalIdRef.current === targetApprovalId
        ) {
          // 多文件上传若后续文件失败，始终保留已成功上传的附件不丢弃
          if (added.length > 0) {
            setUploadedAttachments((prev) => [...prev, ...added]);
          }
          if (errorText) {
            setUploadError(errorText);
          }
          setUploadingAttachments(false);
        }
      }
    },
    [approval.id, linkedItemId, locale, shell],
  );

  const handleFileInputChange = useCallback(
    async (event: ChangeEvent<HTMLInputElement>) => {
      const files = event.target.files ? Array.from(event.target.files) : [];
      event.target.value = '';
      await uploadAttachmentFiles(files);
    },
    [uploadAttachmentFiles],
  );

  const handleAddFiles = useCallback(
    (files: readonly File[]) => {
      void uploadAttachmentFiles(files);
    },
    [uploadAttachmentFiles],
  );

  const handleTriggerAddAttachment = useCallback(() => {
    setUploadError(null);
    fileInputRef.current?.click();
  }, []);

  const handleDismissUploadError = useCallback(() => {
    setUploadError(null);
  }, []);

  const handleSubmit = useCallback(
    async (submitPayload: DecisionSubmitPayload) => {
      if (!shell || submitPhase === 'submitting' || uploadingAttachments) {
        return;
      }

      const targetApprovalId = approval.id;
      const trimmedText = submitPayload.text.trim();
      const attachmentUris = uploadedAttachments.map((att) => att.uri);
      const attachmentNames = uploadedAttachments
        .map((att) => att.name)
        .join(', ');

      // 1. 「只补充」模式：安静追加 plain: true 评论，不改变 needs_you 状态、不唤醒 Bot
      if (submitPayload.mode === 'note') {
        if (!linkedItemId) {
          setSubmitPhase('error');
          setErrorMessage(
            pick({
              zh: '当前提问未关联工作项，无法仅添加补充',
              en: 'Cannot add a note without a linked work item.',
            }),
          );
          return;
        }
        const fingerprint = JSON.stringify([
          'note',
          targetApprovalId,
          linkedItemId,
          trimmedText,
          attachmentUris,
        ]);
        if (
          !idempotencyRef.current ||
          idempotencyRef.current.fingerprint !== fingerprint
        ) {
          idempotencyRef.current = {
            fingerprint,
            key: createIdempotencyKey(),
          };
        }
        setSubmitPhase('submitting');
        setErrorMessage(null);
        try {
          await persistPlainComment({
            itemId: linkedItemId,
            body: trimmedText,
            attachmentUris,
            fallbackAttachmentNames: attachmentNames,
            idempotencyKey: idempotencyRef.current.key,
          });
          if (
            !mountedRef.current ||
            activeApprovalIdRef.current !== targetApprovalId
          ) {
            return;
          }
          idempotencyRef.current = null;
          setLocalNotes((prev) => [
            ...prev,
            {
              id: `note-${Date.now()}-${prev.length + 1}`,
              author: pick({ zh: '我', en: 'You' }),
              text: trimmedText || attachmentNames,
              timestampLabel: pick({ zh: '刚刚', en: 'Just now' }),
            },
          ]);
          setDraftText('');
          setUploadedAttachments([]);
          setSubmitPhase('idle');
          void queryClient.invalidateQueries({
            queryKey: workItemQueryKeys.comments(linkedItemId),
          });
          void queryClient.invalidateQueries({
            queryKey: workItemQueryKeys.detail(linkedItemId),
          });
        } catch (err) {
          if (
            !mountedRef.current ||
            activeApprovalIdRef.current !== targetApprovalId
          ) {
            return;
          }
          if (isIdempotencyConflictError(err)) {
            idempotencyRef.current = null;
          }
          setSubmitPhase('error');
          setErrorMessage(describeError(err, locale).text);
        }
        return;
      }

      // 2. 「决定」模式：经真实 resolveInboxItem 原子提交单选 / 多选 / 自由文本 / attachments[]
      const fingerprint = JSON.stringify([
        'decide',
        targetApprovalId,
        approval.revision,
        submitPayload.selectedOptionIds,
        trimmedText,
        attachmentUris,
      ]);
      if (
        !idempotencyRef.current ||
        idempotencyRef.current.fingerprint !== fingerprint
      ) {
        idempotencyRef.current = {
          fingerprint,
          key: createIdempotencyKey(),
        };
      }
      const idempotencyKey = idempotencyRef.current.key;

      setSubmitPhase('submitting');
      setErrorMessage(null);

      try {
        const effectiveNote =
          trimmedText ||
          (submitPayload.selectedOptionIds.length === 0 && attachmentNames
            ? attachmentNames
            : '');

        const resolveBody: InboxResolveRequest = {
          kind: 'choice',
          decision: 'selected',
          decided_via: 'app',
          expected_revision: approval.revision,
          ...(submitPayload.selectedOptionIds.length > 0
            ? { selected_option_ids: submitPayload.selectedOptionIds }
            : {}),
          ...(effectiveNote ? { note: effectiveNote } : {}),
          ...(attachmentUris.length > 0 ? { attachments: attachmentUris } : {}),
        };

        const result = await shell.resolveInboxItem(
          targetApprovalId,
          resolveBody,
          idempotencyKey,
        );
        if (
          !mountedRef.current ||
          activeApprovalIdRef.current !== targetApprovalId
        ) {
          return;
        }
        idempotencyRef.current = null;

        if (
          'already_resolved' in result &&
          (result as { already_resolved?: boolean }).already_resolved === true
        ) {
          setConflictResolution(extractConflictDetails(result.item, locale));
          setSubmitPhase('conflict');
          if (linkedItemId) {
            invalidateWorkItemQueries(queryClient, linkedItemId);
          }
          return;
        }

        const resolvedFromResult = formatChoiceAnswerLabel(
          result.item,
          approvalStatusOf(result.item),
          locale,
        );
        const selectedLabels = formatSelectedOptionLabels(
          submitPayload.selectedOptionIds,
          options,
          locale,
        );
        const fallbackSummary =
          selectedLabels && effectiveNote
            ? `${selectedLabels} · ${effectiveNote}`
            : selectedLabels || effectiveNote;

        setOptimisticAnswer(resolvedFromResult ?? fallbackSummary);
        setUploadedAttachments([]);
        setSubmitPhase('idle');
        if (linkedItemId) {
          invalidateWorkItemQueries(queryClient, linkedItemId);
        }
      } catch (err) {
        if (
          !mountedRef.current ||
          activeApprovalIdRef.current !== targetApprovalId
        ) {
          return;
        }
        if (isIdempotencyConflictError(err)) {
          // 幂等键冲突保留用户草稿并清掉旧键，点击重试自动签发新键
          idempotencyRef.current = null;
          setSubmitPhase('error');
          setErrorMessage(describeError(err, locale).text);
          return;
        }
        if (isChoiceConflictError(err)) {
          idempotencyRef.current = null;
          setSubmitPhase('conflict');
          setErrorMessage(null);
          void queryClient.invalidateQueries({ queryKey: queryKeys.inbox() });
          if (linkedItemId) {
            invalidateWorkItemQueries(queryClient, linkedItemId);
          }
          void shell.api
            .getInboxItem(targetApprovalId)
            .then((latest) => {
              if (
                !mountedRef.current ||
                activeApprovalIdRef.current !== targetApprovalId
              ) {
                return;
              }
              setConflictResolution(extractConflictDetails(latest, locale));
            })
            .catch(() => undefined);
          return;
        }
        setSubmitPhase('error');
        setErrorMessage(describeError(err, locale).text);
      }
    },
    [
      approval.id,
      approval.revision,
      linkedItemId,
      locale,
      options,
      persistPlainComment,
      pick,
      queryClient,
      shell,
      submitPhase,
      uploadedAttachments,
      uploadingAttachments,
    ],
  );

  return (
    <>
      {linkedItemId && shell && (
        <input
          ref={fileInputRef}
          type="file"
          multiple
          tabIndex={-1}
          aria-hidden="true"
          data-testid="decision-attachment-file-input"
          className="hidden"
          onChange={(event) => {
            void handleFileInputChange(event);
          }}
        />
      )}
      <InSessionDecisionCard
        decisionId={approval.id}
        workItemId={linkedItemId}
        inboxId={approval.id}
        question={question}
        state={effectiveState}
        resolvedAnswer={effectiveResolvedAnswer}
        taskTitle={effectiveTaskTitle}
        waitLabel={waitLabel}
        options={options}
        multiSelect={multiSelect}
        shortcutsEnabled={shortcutsEnabled}
        draftText={draftText}
        onDraftTextChange={setDraftText}
        selectedOptionIds={selectedOptionIds}
        onSelectedOptionIdsChange={setSelectedOptionIds}
        contextAttachments={contextAttachments}
        draftAttachments={uploadedAttachments}
        onRemoveDraftAttachment={handleRemoveDraftAttachment}
        onAddDraftAttachment={
          linkedItemId && shell ? handleTriggerAddAttachment : undefined
        }
        onAddFiles={linkedItemId && shell ? handleAddFiles : undefined}
        attachmentsUploading={uploadingAttachments}
        attachmentError={uploadError}
        onDismissAttachmentError={handleDismissUploadError}
        notes={localNotes}
        submitPhase={submitPhase}
        errorMessage={errorMessage}
        conflictResolution={conflictResolution}
        openDeckVariant="deck"
        highlighted={highlighted}
        onOpenDeck={linkedItemId ? handleOpenDeck : undefined}
        onOpenTask={linkedItemId ? handleOpenDeck : undefined}
        onSubmit={handleSubmit}
        onRetry={handleSubmit}
      />
    </>
  );
}
