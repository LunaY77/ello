import { useQueryClient } from '@tanstack/react-query';
import { MessageCircleQuestion } from 'lucide-react';
import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { toast } from 'sonner';

import { checkAttachment, readAttachment } from '../../model/images';
import { resolveSessionContext } from '../../model/session-meta';
import { getSideChatState } from '../transcript/side-chat-store';

import { Attachments } from './Attachments';
import { BrowserCommentsBar } from './BrowserCommentsBar';
import { CommentChipPopover } from './CommentChipPopover';
import { ComposerActionButton } from './ComposerActionButton';
import { ComposerEditor, type ComposerEditorHandle } from './ComposerEditor';
import { ComposerFooterBar } from './ComposerFooterBar';
import {
  AttachMenu,
  PermissionPopover,
  ReferenceChip,
  type SlashCommand,
} from './ComposerMenus';
import { ComposerQueueBar } from './ComposerQueueBar';
import { ComposerQuoteChipsBar } from './ComposerQuoteChip';
import { ComposerCard, ComposerFrame, ComposerToolbar } from './ComposerShell';
import { ComposerSuggestPopover } from './ComposerSuggestPopover';
import { ContextPopover } from './ContextPopover';
import { mergeExternalChipsIntoApiSegments } from './file-quote-segments';
import { suggestOptionDomId } from './flyout-position';
import { ModelPickerPopover, type ModelSelection } from './ModelPickerPopover';
import { isHumanComposerQueueItem } from './queue-filter';

import { usePaneActive } from '@/components/layouts';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import {
  queryKeys,
  useBootstrapWorktrees,
  useBots,
  useCodeComments,
  useHarnesses,
  usePrimaryWorktreeId,
  useProjects,
  useSession,
  useSessionQueue,
  useSessions,
  useShell,
  useSkills,
  useWorktreeTree,
} from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type {
  Bot,
  CodeComment,
  ContextBreakdown,
  HarnessId,
  MessageSegment,
  QueueItem,
  ReasoningEffort,
  Session,
  TreeNode,
} from '@/lib/api';
import {
  apiSegmentsToComposerSegments,
  buildHarnessCapabilityCatalog,
  buildTriSuggestItems,
  composerSegmentsToApiSegments,
  fileBaseName,
  formatCompactTokens,
  normalizePermissionMode,
  resolveImageRefSegments,
  resolveModelCapability,
  segmentsToPlainText,
  skillDescriptorToComposerSkill,
  stripTokenTriggerPrefix,
  type ComposerChatRef,
  type ComposerPermissionMode,
  type ComposerSegment,
  type ComposerSkill,
  type ComposerSubmitMeta,
  type ComposerSuggestItem,
  type ComposerTriggerMatch,
  type FollowUpDeliveryMode,
  type HarnessCapabilitySchema,
  type QueuedComposerItem,
  type SerializedComposerMessage,
} from '@/lib/composer';
import { composeSubmissionWithBrowserComments } from '@/lib/desktop';
import { describeError } from '@/lib/errors';
import { navigate, navigateBot, useRoute } from '@/lib/navigation';
import {
  type Attachment,
  type ComposerChip,
  type ComposerDraft as Draft,
  type DraftCodeComment,
  composeTextWithQuotes,
  draftKey,
  EMPTY_COMPOSER_DRAFT as EMPTY_DRAFT,
  getComposerDraftsState,
  isDraftCodeCommentId,
  useComposerChips,
  useComposerDraft,
  useComposerDraftsActions,
  useDraftCodeComments,
} from '@/store/composer-drafts';
import { useSendKeyMode } from '@/store/prefs';
import { getWorkbenchActions } from '@/store/workbench';

const DELETED_ATTACHMENT_CACHE_MAX = 30;

function extractImageRefIds(segments: readonly ComposerSegment[]): Set<string> {
  const ids = new Set<string>();
  for (const seg of segments) {
    if (seg.type === 'image_ref' && seg.attachment_id) {
      ids.add(seg.attachment_id);
    }
  }
  return ids;
}

function revokeBlobUrlIfNeeded(url: string): void {
  if (
    url.startsWith('blob:') &&
    typeof URL !== 'undefined' &&
    typeof URL.revokeObjectURL === 'function'
  ) {
    URL.revokeObjectURL(url);
  }
}

function flattenTreeFiles(nodes: readonly TreeNode[] | undefined): string[] {
  if (!nodes || nodes.length === 0) return [];
  const out: string[] = [];
  const walk = (list: readonly TreeNode[]) => {
    for (const node of list) {
      if (node.kind === 'file') out.push(node.path);
      if (node.children.length) walk(node.children);
    }
  };
  walk(nodes);
  return out;
}

const EMPTY_IMAGE_DATA_URL =
  'data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7';

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function readStringField(
  obj: Record<string, unknown>,
  key: string,
): string | undefined {
  const val = obj[key];
  return typeof val === 'string' && val.length > 0 ? val : undefined;
}

function readNumberField(
  obj: Record<string, unknown>,
  key: string,
): number | undefined {
  const val = obj[key];
  return typeof val === 'number' && Number.isFinite(val) ? val : undefined;
}

function parseMediaTypeFromDataUrl(url: string): string | undefined {
  const match = /^data:([^;,]+)[;,]/.exec(url);
  return match?.[1];
}

function estimateBase64Bytes(urlOrData: string): number {
  const comma = urlOrData.indexOf(',');
  const b64 = comma >= 0 ? urlOrData.slice(comma + 1) : urlOrData;
  return Math.max(1, Math.floor((b64.length * 3) / 4));
}

function parseServerQueueSegments(
  rawSegments: QueueItem['segments'],
): ComposerSegment[] {
  if (!Array.isArray(rawSegments) || rawSegments.length === 0) return [];
  const apiSegments: MessageSegment[] = [];
  for (const raw of rawSegments) {
    if (!isRecord(raw)) continue;
    const type = readStringField(raw, 'type');
    if (type === 'text') {
      const text = typeof raw.text === 'string' ? raw.text : '';
      apiSegments.push({ type: 'text', text });
    } else if (type === 'bot') {
      apiSegments.push({
        type: 'bot',
        bot_id: readStringField(raw, 'bot_id') ?? null,
        name:
          readStringField(raw, 'name') ??
          readStringField(raw, 'handle') ??
          null,
      });
    } else if (type === 'file') {
      const path = readStringField(raw, 'path');
      if (path) apiSegments.push({ type: 'file', path });
    } else if (type === 'chat') {
      const sid = readStringField(raw, 'session_id');
      if (sid) {
        apiSegments.push({
          type: 'chat',
          session_id: sid,
          title: readStringField(raw, 'title') ?? null,
        });
      }
    } else if (type === 'cmd') {
      const name = readStringField(raw, 'name');
      if (name) {
        apiSegments.push({
          type: 'cmd',
          name,
          args: typeof raw.args === 'string' ? raw.args : '',
        });
      }
    } else if (type === 'skill') {
      const name = readStringField(raw, 'name');
      if (name) {
        const rawSource = readStringField(raw, 'source');
        const source =
          rawSource === 'project' ||
          rawSource === 'personal' ||
          rawSource === 'bot' ||
          rawSource === 'plugin'
            ? rawSource
            : null;
        apiSegments.push({ type: 'skill', name, source });
      }
    } else if (type === 'image_ref') {
      const attachmentId = readStringField(raw, 'attachment_id');
      if (attachmentId) {
        apiSegments.push({
          type: 'image_ref',
          index: readNumberField(raw, 'index') ?? 0,
          attachment_id: attachmentId,
        });
      }
    }
  }
  return apiSegmentsToComposerSegments(apiSegments);
}

function extractAttachmentsFromQueueItem(
  item: QueueItem,
  segments: readonly ComposerSegment[],
  cachedAttachments: ReadonlyMap<string, Attachment>,
): Attachment[] {
  const imageRefIds: string[] = [];
  const seenRefIds = new Set<string>();
  for (const seg of segments) {
    if (
      seg.type === 'image_ref' &&
      seg.attachment_id &&
      !seenRefIds.has(seg.attachment_id)
    ) {
      seenRefIds.add(seg.attachment_id);
      imageRefIds.push(seg.attachment_id);
    }
  }

  const out: Attachment[] = [];
  const seenAttIds = new Set<string>();
  let imagePartIndex = 0;
  let filePartIndex = 0;

  for (const rawPart of item.parts) {
    if (!isRecord(rawPart)) continue;
    const partType = readStringField(rawPart, 'type');
    const partKind = readStringField(rawPart, 'kind');
    if (partType === 'input_image' || partKind === 'image') {
      const explicitId =
        readStringField(rawPart, 'attachment_id') ??
        readStringField(rawPart, 'id');
      const matchedId =
        explicitId ??
        imageRefIds[imagePartIndex] ??
        `${item.id}-img-${imagePartIndex + 1}`;
      imagePartIndex += 1;
      if (seenAttIds.has(matchedId)) continue;
      seenAttIds.add(matchedId);

      const cached = cachedAttachments.get(matchedId);
      if (cached) {
        out.push(cached);
        continue;
      }

      const rawData = readStringField(rawPart, 'data');
      const rawUrl =
        readStringField(rawPart, 'image_url') ??
        readStringField(rawPart, 'preview_url') ??
        readStringField(rawPart, 'url');
      const mediaType =
        readStringField(rawPart, 'media_type') ??
        (rawUrl ? parseMediaTypeFromDataUrl(rawUrl) : undefined) ??
        'image/png';
      const url =
        rawUrl ??
        (rawData
          ? `data:${mediaType};base64,${rawData}`
          : EMPTY_IMAGE_DATA_URL);
      const name =
        readStringField(rawPart, 'filename') ??
        readStringField(rawPart, 'name') ??
        `Image #${imagePartIndex}`;
      const bytes =
        readNumberField(rawPart, 'bytes') ??
        (rawData
          ? estimateBase64Bytes(rawData)
          : url.startsWith('data:')
            ? estimateBase64Bytes(url)
            : 0);

      out.push({
        id: matchedId,
        kind: 'image',
        name,
        mediaType,
        url,
        bytes,
        ...(rawData ? { data: rawData } : {}),
      });
    } else if (partType === 'input_file' || partKind === 'file') {
      filePartIndex += 1;
      const matchedId =
        readStringField(rawPart, 'attachment_id') ??
        readStringField(rawPart, 'id') ??
        `${item.id}-file-${filePartIndex}`;
      if (seenAttIds.has(matchedId)) continue;
      seenAttIds.add(matchedId);

      const cached = cachedAttachments.get(matchedId);
      if (cached) {
        out.push(cached);
        continue;
      }

      const rawData = readStringField(rawPart, 'data');
      const mediaType =
        readStringField(rawPart, 'media_type') ?? 'application/octet-stream';
      const url =
        readStringField(rawPart, 'url') ??
        (rawData ? `data:${mediaType};base64,${rawData}` : '');
      const name =
        readStringField(rawPart, 'filename') ??
        readStringField(rawPart, 'name') ??
        `File #${filePartIndex}`;
      const bytes =
        readNumberField(rawPart, 'bytes') ??
        (rawData ? estimateBase64Bytes(rawData) : 0);

      out.push({
        id: matchedId,
        kind: 'file',
        name,
        mediaType,
        url,
        bytes,
        ...(rawData ? { data: rawData } : {}),
      });
    }
  }

  // 兜底：若服务端仅返回了 image_ref（未内联 parts），优先从本地缓存恢复，否则按元数据保留活图标识
  for (let i = 0; i < imageRefIds.length; i += 1) {
    const refId = imageRefIds[i];
    if (!refId || seenAttIds.has(refId)) continue;
    seenAttIds.add(refId);
    const cached = cachedAttachments.get(refId);
    if (cached) {
      out.push(cached);
    } else {
      out.push({
        id: refId,
        kind: 'image',
        name: `Image #${i + 1}`,
        mediaType: 'image/png',
        url: EMPTY_IMAGE_DATA_URL,
        bytes: 0,
      });
    }
  }

  return out;
}

function mergeAttachmentsById(
  existing: readonly Attachment[],
  incoming: readonly Attachment[],
): Attachment[] {
  if (incoming.length === 0) return [...existing];
  const merged: Attachment[] = [...existing];
  const seen = new Set(existing.map((att) => att.id));
  for (const att of incoming) {
    if (!seen.has(att.id)) {
      seen.add(att.id);
      merged.push(att);
    }
  }
  return merged;
}

function mapQueueItemToComposer(
  item: QueueItem,
  cachedAttachments: ReadonlyMap<string, Attachment>,
): QueuedComposerItem {
  const parsedSegments = parseServerQueueSegments(item.segments);
  const segments: ComposerSegment[] =
    parsedSegments.length > 0
      ? parsedSegments
      : item.text
        ? [{ type: 'text', text: item.text }]
        : [];
  const attachments = extractAttachmentsFromQueueItem(
    item,
    segments,
    cachedAttachments,
  );
  return {
    id: item.id,
    segments,
    plainText: item.text,
    attachments,
    deliveryMode: item.delivery_mode === 'steer' ? 'steer' : 'queue',
    createdAt: Date.parse(item.created_at) || Date.now(),
  };
}

export interface SessionComposerSubmitMeta extends ComposerSubmitMeta {
  /** 随本条消息原子提交的已落库代码行批注 ID 列表（`code_comment_batch`）。 */
  codeCommentIds?: string[];
  /** 未物化草稿态（`sessionId === null`）暂存的本地代码行批注，由上层建会话后先落库再关联发送。 */
  draftCodeComments?: readonly DraftCodeComment[];
}
export interface SessionComposerProps {
  /** 新会话为 null。 */
  sessionId: string | null;
  /** 未物化草稿会话所属 Bot ID（确保非首 Bot 新建子会话时解析正确的引擎与模型列表）。 */
  botId?: string | null;
  /** 未物化草稿会话的默认绑定项目 ID（仅当 `sessionId === null` 时生效，已落库会话严格以数据库为准）。 */
  defaultProjectId?: string | null;
  /** 未物化草稿会话的默认绑定工作树 ID（仅当 `sessionId === null` 时生效，已落库会话严格以数据库为准）。 */
  defaultWorktreeId?: string | null;
  /** 可选草稿存储键覆盖（例如 `/bots/:botId` 独立草稿键）。 */
  draftKeyOverride?: string;
  /** 可选 `@` 提及候选 Bot 列表覆盖。 */
  mentionBots?: readonly Bot[];
  /** 这个会话里用户说过的话，旧的在前；空输入框里按 ↑ 浏览。 */
  history?: readonly string[];
  /** 任务执行中：空输入显示停止，输入即平滑变形为插队/排队按钮。 */
  running?: boolean;
  /** 禁用整个输入框与提交（例如 0 Bot 冷启动态）。 */
  disabled?: boolean;
  /** 紧凑容器模式：去掉外层 horizontal padding，由调用方容器控制。 */
  flush?: boolean;
  placeholder?: string;
  /** 上一条还没有结果、这时不能再发（新会话的第一句）：发送按钮不可用，输入框照常可用。 */
  busy?: boolean;
  /** 分屏副面板中使用：不绑定全局 `#composer` ID，避免重复 ID。 */
  isSplitPane?: boolean;
  /** 可选自定义 Skills 列表（缺省自动消费 `GET /v1/skills`）。 */
  skills?: readonly ComposerSkill[];
  /** 可选自定义按 Bot 分组的可引用会话列表（用于 `@bot > Chats` 钻取）。 */
  chatsByBotOverride?: ReadonlyMap<string, readonly ComposerChatRef[]>;
  /** 可选自定义模型能力目录（缺省自动消费 `GET /v1/harnesses`）。 */
  harnessCatalog?: Record<HarnessId, HarnessCapabilitySchema>;
  /** 可选精确整型上下文明细覆盖（用于 Storybook/测试）。 */
  contextBreakdown?: ContextBreakdown;
  /** 可选默认运行中追问策略（默认 `steer`）。 */
  defaultFollowUpMode?: FollowUpDeliveryMode;
  /** 仅用于 Storybook/测试覆盖当前引擎的实时热注入能力（缺省取 `harnessCatalog[activeEngine].supportsLiveSteer`）。 */
  supportsLiveSteerOverride?: boolean;
  /** 仅用于 Storybook/测试预置结构化片段。 */
  initialSegments?: readonly ComposerSegment[];
  /** 仅用于 Storybook/测试预置排队项。 */
  initialQueuedItems?: readonly QueuedComposerItem[];
  /** 仅用于 Storybook/测试预置错误提示。 */
  initialError?: string | null;
  /** 仅用于 Storybook/测试覆盖 0 项目冷启动态。 */
  emptyProjectsOverride?: boolean;
  /** 停止当前运行的可选回调（缺省调用 `shell.cancelSession(sessionId)`）。 */
  onStop?: () => void;
  /** Rewind / Edit & Fork 回填编辑态顶部细条（按 Esc 或点击取消恢复原草稿）。 */
  editingBanner?: {
    turnNumber: number;
    mode: 'rewind' | 'edit_fork';
    onCancel: () => void;
  } | null;
  /** 权限变更回调（返回完整四级权限值）。 */
  onPermissionChange?: (next: ComposerPermissionMode) => void;
  /** 主会话当前末轮节点锚点（供 `/btw` 旁问原位锚定与 `Started from` 溯源使用）。 */
  btwAnchor?: {
    nodeId?: string;
    seq?: number;
    snippet?: string;
  } | null;
  /** 嵌入输入框外框顶部的 Docked Rim 停靠槽（如待批准命令安全卡、委派监工条）。 */
  dockedTopSlot?: ReactNode;
  /** 交出一条消息，附带保序结构化 `segments[]`、投递策略与代码批注 ID。 */
  onSubmit: (
    text: string,
    attachments: readonly Attachment[],
    meta?: SessionComposerSubmitMeta,
  ) => void;
}

/**
 * 单聊专属输入器变体：极简 Tiptap 内核、内联 `@bot` 保序混排、`/` 与 `$` 原子块单键整删、
 * 附件上传、模型选择、四级权限分段条、精确整型 Context 进度环、工作目录切换与运行中 `Stop ↔ Steer/Queue` 平滑变形。
 */
export function SessionComposer({
  sessionId,
  botId = null,
  defaultProjectId = null,
  defaultWorktreeId = null,
  draftKeyOverride,
  mentionBots,
  history = [],
  running = false,
  disabled = false,
  flush = false,
  placeholder,
  busy = false,
  isSplitPane = false,
  skills: skillsProp,
  chatsByBotOverride,
  harnessCatalog: harnessCatalogProp,
  contextBreakdown,
  defaultFollowUpMode = 'steer',
  supportsLiveSteerOverride,
  initialSegments,
  initialQueuedItems,
  initialError = null,
  emptyProjectsOverride = false,
  editingBanner = null,
  dockedTopSlot,
  onStop,
  onPermissionChange,
  btwAnchor = null,
  onSubmit,
}: SessionComposerProps) {
  const key = draftKeyOverride ?? draftKey(sessionId);
  const shell = useShell();
  const materializingBtwRef = useRef(false);
  const queryClient = useQueryClient();
  const { locale, t, pick } = useI18n();
  const route = useRoute();
  const paneActive = usePaneActive();
  const sendKeyMode = useSendKeyMode();
  const suggestOptionPrefix = useId();

  const { data: session } = useSession(sessionId);
  const { bots } = useBots({ include_paused: true });
  const effectiveMentionBots = useMemo(
    () => mentionBots ?? bots,
    [bots, mentionBots],
  );
  const projectsQuery = useProjects();
  const projects = useMemo(
    () => (emptyProjectsOverride ? [] : projectsQuery.projects),
    [emptyProjectsOverride, projectsQuery.projects],
  );
  const { harnesses } = useHarnesses();
  const { sessions: allSessions } = useSessions({
    include_archived: false,
    limit: 100,
  });
  const { items: serverQueueItems } = useSessionQueue(sessionId);

  const ctx = useMemo(
    () =>
      resolveSessionContext({
        session,
        bots,
        projects,
        harnesses,
        sessionId,
        botId,
      }),
    [session, bots, projects, harnesses, sessionId, botId],
  );

  const bootstrapWorktrees = useBootstrapWorktrees();
  const [localWorktreeOverride, setLocalWorktreeOverride] = useState<{
    projectId: string;
    worktreeId: string | null;
  } | null>(null);

  const selectedFooterProjectId =
    localWorktreeOverride?.projectId ??
    (sessionId ? (ctx.project?.id ?? null) : defaultProjectId);
  const primaryWorktreeId = usePrimaryWorktreeId(selectedFooterProjectId);
  const selectedFooterWorktreeId =
    localWorktreeOverride !== null
      ? localWorktreeOverride.worktreeId
      : sessionId
        ? (ctx.worktreeId ?? null)
        : (defaultWorktreeId ?? (defaultProjectId ? primaryWorktreeId : null));
  const effectiveWorktreeId =
    selectedFooterWorktreeId ??
    (selectedFooterProjectId
      ? primaryWorktreeId
      : !ctx.session
        ? (bootstrapWorktrees[0]?.id ?? null)
        : null);
  const { comments: rawCodeComments } = useCodeComments(
    sessionId ? { session_id: sessionId, status: 'open' } : {},
    Boolean(sessionId),
  );
  const draftCodeComments = useDraftCodeComments(key);
  const sessionComments = useMemo<readonly CodeComment[]>(() => {
    if (sessionId) {
      return rawCodeComments;
    }
    return draftCodeComments.map((item): CodeComment => ({
      id: item.id,
      session_id: '',
      worktree_id: item.worktree_id,
      project_id: item.project_id ?? '',
      file_path: item.file_path,
      side: item.side,
      start_line: item.start_line,
      end_line: item.end_line,
      body: item.body,
      status: 'open',
      commit_sha: null,
      revision: 1,
      anchor: {
        kind: 'code_line',
        uri: `file://${item.file_path}#L${item.start_line}${item.end_line !== item.start_line ? `-L${item.end_line}` : ''}`,
      },
      created_at: item.created_at,
      updated_at: item.created_at,
    }));
  }, [draftCodeComments, rawCodeComments, sessionId]);
  const treeQuery = useWorktreeTree(
    effectiveWorktreeId,
    '',
    Boolean(effectiveWorktreeId),
  );
  const filePaths = useMemo(
    () => flattenTreeFiles(treeQuery.data?.entries),
    [treeQuery.data?.entries],
  );

  const harnessCatalog = useMemo(
    () => harnessCatalogProp ?? buildHarnessCapabilityCatalog(harnesses),
    [harnessCatalogProp, harnesses],
  );

  const draft = useComposerDraft(key);
  const setDraft = useComposerDraftsActions().setDraft;
  const clearDraft = useComposerDraftsActions().clearDraft;
  const removeBrowserComment = useComposerDraftsActions().removeBrowserComment;
  const clearBrowserComments = useComposerDraftsActions().clearBrowserComments;
  const removeQuote = useComposerDraftsActions().removeQuote;
  const popLastQuote = useComposerDraftsActions().popLastQuote;
  const addDraftCodeComment = useComposerDraftsActions().addDraftCodeComment;
  const removeDraftCodeComment =
    useComposerDraftsActions().removeDraftCodeComment;
  const browserComments = draft.browserComments ?? [];
  const quotes = draft.quotes ?? [];
  const rawChips = useComposerChips(key);
  const removeComposerChip = useComposerDraftsActions().removeComposerChip;
  const clearComposerChips = useComposerDraftsActions().clearComposerChips;

  const commentNoteKeys = useMemo(() => {
    const keys = new Set<string>();
    for (const comment of sessionComments) {
      const range =
        comment.start_line === comment.end_line
          ? String(comment.start_line)
          : `${String(comment.start_line)}-${String(comment.end_line)}`;
      keys.add(`note:${comment.file_path}#L${range}`);
    }
    return keys;
  }, [sessionComments]);

  const externalNonBotChips = useMemo(
    () =>
      rawChips.filter(
        (chip): chip is Exclude<ComposerChip, { type: 'bot' }> =>
          chip.type !== 'bot' &&
          !(chip.type === 'note' && commentNoteKeys.has(chip.id)),
      ),
    [commentNoteKeys, rawChips],
  );

  const composerCardRef = useRef<HTMLDivElement>(null);
  const editorRef = useRef<ComposerEditorHandle>(null);
  const fileInput = useRef<HTMLInputElement>(null);
  const browsing = useRef<{ index: number; saved: string } | null>(null);
  const mountedRef = useRef(true);
  const dragDepthRef = useRef(0);
  const compactingRef = useRef(false);
  const prevKeyRef = useRef(key);
  const lastEditorPlainTextRef = useRef(draft.text);
  const lastEditorSegmentsRef = useRef<readonly ComposerSegment[] | undefined>(
    initialSegments ?? draft.segments,
  );
  const prevImageRefIdsRef = useRef<Set<string>>(
    extractImageRefIds(initialSegments ?? draft.segments ?? []),
  );
  const deletedAttachmentsRef = useRef<Map<string, Attachment>>(new Map());
  const queuedAttachmentCacheRef = useRef<Map<string, Attachment>>(new Map());
  const reattachTargetIdRef = useRef<string | null>(null);

  const [serialized, setSerialized] = useState<SerializedComposerMessage>(
    () => ({
      segments: initialSegments ?? draft.segments ?? [],
      plainText: draft.text,
      mentionedBotIds: [],
      hasContent:
        (initialSegments?.length ?? draft.segments?.length ?? 0) > 0 ||
        draft.text.trim().length > 0,
    }),
  );
  const [error, setError] = useState<string | null>(initialError);
  const [hasMissingImageError, setHasMissingImageError] = useState(false);
  const [dragging, setDragging] = useState(false);
  const [focusModality, setFocusModality] = useState<'pointer' | 'keyboard'>(
    'pointer',
  );
  const [compacting, setCompacting] = useState(false);
  const [followUpMode, setFollowUpMode] =
    useState<FollowUpDeliveryMode>(defaultFollowUpMode);
  const [localQueue, setLocalQueue] = useState<QueuedComposerItem[]>(() =>
    initialQueuedItems ? [...initialQueuedItems] : [],
  );

  const queue = useMemo<QueuedComposerItem[]>(() => {
    if (shell && sessionId && !initialQueuedItems) {
      return serverQueueItems
        .filter(
          (item) =>
            (item.status === 'queued' || item.status === 'steering') &&
            isHumanComposerQueueItem(item),
        )
        .map((item) =>
          mapQueueItemToComposer(item, queuedAttachmentCacheRef.current),
        );
    }
    return localQueue.filter((item) => isHumanComposerQueueItem(item));
  }, [initialQueuedItems, localQueue, serverQueueItems, sessionId, shell]);

  const queueRef = useRef<QueuedComposerItem[]>(queue);
  queueRef.current = queue;

  const [localModelOverride, setLocalModelOverride] =
    useState<ModelSelection | null>(null);
  const [effortByModel, setEffortByModel] = useState<
    Record<string, ReasoningEffort>
  >({});
  const [localPermOverride, setLocalPermOverride] =
    useState<ComposerPermissionMode | null>(null);
  const [trigger, setTrigger] = useState<ComposerTriggerMatch | null>(null);
  const triggerRef = useRef<ComposerTriggerMatch | null>(trigger);
  triggerRef.current = trigger;
  const [drillBot, setDrillBot] = useState<Bot | null>(null);
  const [suggestIndex, setSuggestIndex] = useState(0);

  const activeEngine = localModelOverride?.engine ?? ctx.engine;
  const activeHarnessSpec = harnessCatalog[activeEngine];
  const supportsLiveSteer =
    supportsLiveSteerOverride ?? activeHarnessSpec.supportsLiveSteer;
  const activeModel = localModelOverride?.model ?? ctx.model;
  const activeEffort = localModelOverride?.effort ?? ctx.effort;
  const activeFast = localModelOverride?.fast ?? ctx.fast;
  const activePerm: ComposerPermissionMode =
    localPermOverride ?? normalizePermissionMode(ctx.perm);

  const { skills: fetchedSkills } = useSkills(
    {
      harness_id: activeEngine,
      bot_id: ctx.bot?.id,
      project_id: ctx.project?.id,
    },
    skillsProp === undefined,
  );
  const skills = useMemo<readonly ComposerSkill[]>(
    () => skillsProp ?? fetchedSkills.map(skillDescriptorToComposerSkill),
    [fetchedSkills, skillsProp],
  );
  const providerCommands = useMemo(() => {
    const info = harnesses.find((item) => item.harness_id === activeEngine);
    return info?.provider_commands ?? [];
  }, [activeEngine, harnesses]);

  const cacheDeletedAttachment = useCallback((att: Attachment) => {
    const cache = deletedAttachmentsRef.current;
    if (cache.has(att.id)) {
      cache.delete(att.id);
    }
    cache.set(att.id, att);
    while (cache.size > DELETED_ATTACHMENT_CACHE_MAX) {
      const oldestKey = cache.keys().next().value;
      if (oldestKey === undefined) break;
      const oldest = cache.get(oldestKey);
      cache.delete(oldestKey);
      if (oldest) {
        revokeBlobUrlIfNeeded(oldest.url);
      }
    }
  }, []);

  const collectProtectedAttachmentUrls = useCallback(
    (excludeQueueItemId?: string): Set<string> => {
      const protectedUrls = new Set<string>();
      const currentDraft = getComposerDraftsState().drafts[key];
      if (currentDraft) {
        for (const att of currentDraft.attachments) {
          protectedUrls.add(att.url);
        }
      }
      for (const item of queueRef.current) {
        if (excludeQueueItemId && item.id === excludeQueueItemId) continue;
        for (const att of item.attachments) {
          protectedUrls.add(att.url);
        }
      }
      return protectedUrls;
    },
    [key],
  );

  const releaseQueuedItemAttachments = useCallback(
    (item: QueuedComposerItem | undefined) => {
      if (!item || item.attachments.length === 0) return;
      const protectedUrls = collectProtectedAttachmentUrls(item.id);
      for (const att of item.attachments) {
        queuedAttachmentCacheRef.current.delete(att.id);
        if (!protectedUrls.has(att.url)) {
          revokeBlobUrlIfNeeded(att.url);
        }
      }
    },
    [collectProtectedAttachmentUrls],
  );

  const flushDeletedAttachmentCache = useCallback(() => {
    const cache = deletedAttachmentsRef.current;
    const protectedUrls = collectProtectedAttachmentUrls();
    for (const att of cache.values()) {
      if (!protectedUrls.has(att.url)) {
        revokeBlobUrlIfNeeded(att.url);
      }
    }
    cache.clear();
  }, [collectProtectedAttachmentUrls]);

  useEffect(() => {
    mountedRef.current = true;
    const queuedCache = queuedAttachmentCacheRef.current;
    return () => {
      mountedRef.current = false;
      flushDeletedAttachmentCache();
      const draftUrls = new Set(
        (getComposerDraftsState().drafts[key]?.attachments ?? []).map(
          (att) => att.url,
        ),
      );
      for (const att of queuedCache.values()) {
        if (!draftUrls.has(att.url)) {
          revokeBlobUrlIfNeeded(att.url);
        }
      }
      queuedCache.clear();
    };
  }, [flushDeletedAttachmentCache, key]);

  // 切页失活时自动收起已展开的补全选框（Batch 2 w-0 inert 保活契约）
  useEffect(() => {
    if (!paneActive) {
      triggerRef.current = null;
      setTrigger(null);
      setDrillBot(null);
    }
  }, [paneActive]);

  useEffect(() => {
    setLocalModelOverride(null);
    setLocalPermOverride(null);
    setLocalWorktreeOverride(null);
    setDrillBot(null);
    triggerRef.current = null;
    setTrigger(null);
  }, [sessionId]);

  // 切换会话时同步对应结构化草稿（禁用 setPlainText 降级）并聚焦主输入框。
  useEffect(() => {
    if (prevKeyRef.current !== key) {
      prevKeyRef.current = key;
      const nextDraft = getComposerDraftsState().drafts[key] ?? EMPTY_DRAFT;
      lastEditorPlainTextRef.current = nextDraft.text;
      lastEditorSegmentsRef.current = nextDraft.segments;
      prevImageRefIdsRef.current = extractImageRefIds(nextDraft.segments ?? []);
      if (nextDraft.segments && nextDraft.segments.length > 0) {
        editorRef.current?.setSegments(nextDraft.segments);
      } else {
        editorRef.current?.setPlainText(nextDraft.text);
      }
    }
    if (!isSplitPane) editorRef.current?.focus();
    browsing.current = null;
  }, [key, isSplitPane]);

  // 响应同会话内来自外部（如 Rewind 预填 `prefill_segments` + `prefill_attachments`）的草稿写入。
  useEffect(() => {
    if (draft.segments && draft.segments.length > 0) {
      if (draft.segments !== lastEditorSegmentsRef.current) {
        lastEditorSegmentsRef.current = draft.segments;
        lastEditorPlainTextRef.current = draft.text;
        prevImageRefIdsRef.current = extractImageRefIds(draft.segments);
        editorRef.current?.setSegments(draft.segments);
      } else {
        lastEditorPlainTextRef.current = draft.text;
      }
      return;
    }
    if (draft.text !== lastEditorPlainTextRef.current) {
      // 外部仅更新 attachments / 未携带 segments 时，严禁用 setPlainText 洗掉已有结构化原子节点
      const hasStructuredTokens = Boolean(
        lastEditorSegmentsRef.current?.some((seg) => seg.type !== 'text'),
      );
      if (
        hasStructuredTokens &&
        draft.segments === undefined &&
        draft.text !== ''
      ) {
        return;
      }
      lastEditorPlainTextRef.current = draft.text;
      lastEditorSegmentsRef.current = draft.segments;
      prevImageRefIdsRef.current = extractImageRefIds(draft.segments ?? []);
      editorRef.current?.setPlainText(draft.text);
    }
  }, [draft.segments, draft.text]);

  // 为 `@bot > Chats` 钻取构建按 Bot 分组的其他会话列表。
  const chatsByBot = useMemo(() => {
    if (chatsByBotOverride) return chatsByBotOverride;
    const map = new Map<string, ComposerChatRef[]>();
    for (const item of allSessions) {
      if (item.id === sessionId || item.archived_at) continue;
      const list = map.get(item.bot_id) ?? [];
      list.push({
        sessionId: item.id,
        botId: item.bot_id,
        title:
          item.session_kind === 'home'
            ? t('composer.homeChatTitle', { bot: item.bot_name })
            : item.title || item.branch || item.id,
        branch: item.branch ?? undefined,
      });
      map.set(item.bot_id, list);
    }
    return map;
  }, [allSessions, chatsByBotOverride, sessionId, t]);

  const hasDraftPayload =
    serialized.hasContent ||
    draft.attachments.length > 0 ||
    browserComments.length > 0 ||
    quotes.length > 0 ||
    externalNonBotChips.length > 0;
  const hasContent = hasDraftPayload || sessionComments.length > 0;
  // 运行中空输入须保持 Stop 态，避免服务端既有 open 代码批注劫持停止按钮变形为插队；空闲态允许仅凭批注/选区引用点亮发送。
  const actionHasContent = running ? hasDraftPayload : hasContent;
  const canSend = actionHasContent && !busy;

  const updateDraft = useCallback(
    (updater: (current: Draft) => Draft) => {
      const current = getComposerDraftsState().drafts[key] ?? EMPTY_DRAFT;
      setDraft(key, updater(current));
    },
    [key, setDraft],
  );

  const handleEditorChange = useCallback(
    (next: SerializedComposerMessage, source: 'user' | 'programmatic') => {
      if (source === 'user') browsing.current = null;
      lastEditorPlainTextRef.current = next.plainText;
      lastEditorSegmentsRef.current = next.segments;
      setSerialized(next);

      const nextImageIds = extractImageRefIds(next.segments);
      const prevImageIds = prevImageRefIdsRef.current;
      prevImageRefIdsRef.current = nextImageIds;

      updateDraft((current) => {
        let nextAttachments = current.attachments;
        if (source === 'user') {
          // 退格/剪切/点芯片 × 删除行内芯片：若文档已无同 attachmentId 引用，移出附件并入对称缓存
          for (const prevId of prevImageIds) {
            if (!nextImageIds.has(prevId)) {
              const found = nextAttachments.find((a) => a.id === prevId);
              if (found) {
                cacheDeletedAttachment(found);
                nextAttachments = nextAttachments.filter(
                  (a) => a.id !== prevId,
                );
              }
            }
          }
          // ⌘Z 撤销 / ⇧⌘Z 重做 / ⌘X→⌘V 剪切粘贴：文档重新出现 attachmentId 时从缓存无损复活
          for (const nextId of nextImageIds) {
            if (!nextAttachments.some((a) => a.id === nextId)) {
              const cached = deletedAttachmentsRef.current.get(nextId);
              if (cached) {
                deletedAttachmentsRef.current.delete(nextId);
                nextAttachments = [...nextAttachments, cached];
              }
            }
          }
        }
        return {
          ...current,
          text: next.plainText,
          segments: next.segments,
          attachments: nextAttachments,
        };
      });
    },
    [cacheDeletedAttachment, updateDraft],
  );

  const handleTriggerChange = useCallback(
    (match: ComposerTriggerMatch | null) => {
      const prev = triggerRef.current;
      triggerRef.current = match;
      setTrigger(match);
      if (!match) {
        setDrillBot(null);
        return;
      }
      if (prev?.kind !== match.kind || prev.query !== match.query) {
        setSuggestIndex(0);
      }
      if (match.kind !== 'mention') {
        setDrillBot(null);
      }
    },
    [],
  );

  const suggestItems = useMemo(
    () =>
      trigger
        ? buildTriSuggestItems({
            kind: trigger.kind,
            query: trigger.query,
            engine: activeEngine,
            bots: effectiveMentionBots,
            filePaths,
            skills,
            providerCommands,
            chatsByBot,
            drillBotId: drillBot?.id ?? null,
            isDocumentStart: trigger.isDocumentStart,
          })
        : [],
    [
      activeEngine,
      chatsByBot,
      drillBot?.id,
      effectiveMentionBots,
      filePaths,
      providerCommands,
      skills,
      trigger,
    ],
  );
  const suggestVisible = Boolean(
    trigger && (trigger.kind !== 'slash' || suggestItems.length > 0),
  );
  const safeSuggestIndex =
    suggestItems.length > 0 ? suggestIndex % suggestItems.length : 0;
  const activeSuggestOptionId =
    suggestVisible && suggestItems.length > 0
      ? suggestOptionDomId(suggestOptionPrefix, safeSuggestIndex)
      : undefined;

  const handleCompact = useCallback(async () => {
    if (!shell || !sessionId || running || compactingRef.current) return;
    compactingRef.current = true;
    setCompacting(true);
    try {
      const result = await shell.api.compactSession(sessionId);
      const freed = Math.max(0, result.saved_tokens);
      const fresh = await shell.api.records(sessionId, { limit: 200 });
      queryClient.setQueryData(queryKeys.transcript(sessionId), fresh);
      void queryClient.invalidateQueries({
        queryKey: queryKeys.session(sessionId),
      });
      toast.success(
        t('ctx.compacted', {
          amount: formatCompactTokens(freed),
        }),
      );
    } catch (err: unknown) {
      toast.error(describeError(err, locale).text);
    } finally {
      compactingRef.current = false;
      if (mountedRef.current) setCompacting(false);
    }
  }, [locale, queryClient, running, sessionId, shell, t]);

  const clearEditorAndDraftSync = useCallback(() => {
    // 严格先同步清空 ProseMirror 编辑器、Zustand 草稿与芯片状态，再触发任何布局或分屏切换，
    // 避免 Portal 节点迁移与 draft 重读竞态导致主输入框残留 `>_ btw` 芯片或原文。
    editorRef.current?.clear();
    clearDraft(key);
    clearComposerChips(key, true);
    lastEditorPlainTextRef.current = '';
    lastEditorSegmentsRef.current = undefined;
    prevImageRefIdsRef.current = new Set();
    flushDeletedAttachmentCache();
    setError(null);
    setHasMissingImageError(false);
    browsing.current = null;
    triggerRef.current = null;
    setTrigger(null);
    setDrillBot(null);
  }, [clearComposerChips, clearDraft, flushDeletedAttachmentCache, key]);

  const openBtwSideQuestion = useCallback(
    (initialQuestion?: string) => {
      const cleanQuestion = initialQuestion?.trim() ?? '';
      const targetBotId = ctx.bot?.id ?? botId;
      const resolvedTitle = cleanQuestion
        ? cleanQuestion.slice(0, 60)
        : t('panel.tabFork');

      const launchForSession = (resolvedSessionId: string | null) => {
        const effectiveSourceSessionId = resolvedSessionId ?? 's-local';
        const forkId = `fork:${resolvedSessionId ?? 'new'}:${Date.now().toString(36)}`;
        const anchorNodeId = resolvedSessionId ? btwAnchor?.nodeId : undefined;
        const anchorSeq = resolvedSessionId ? btwAnchor?.seq : undefined;
        const anchorSnippet = resolvedSessionId
          ? btwAnchor?.snippet?.trim() || undefined
          : undefined;

        getSideChatState().ensureThread({
          id: forkId,
          sourceSessionId: effectiveSourceSessionId,
          sourceSeq: anchorSeq,
          sourceNodeId: anchorNodeId,
          originSnippet: anchorSnippet,
          botId: targetBotId ?? null,
          title: resolvedTitle,
          excerpt: anchorSnippet,
          ...(cleanQuestion ? { pendingPrompt: cleanQuestion } : {}),
        });

        if (targetBotId) {
          getWorkbenchActions().openToolTab(
            targetBotId,
            {
              kind: 'fork',
              id: forkId,
              title: resolvedTitle,
              sessionId: resolvedSessionId ?? undefined,
              worktreeId: effectiveWorktreeId ?? undefined,
              forkTab: {
                id: forkId,
                kind: 'fork',
                sourceSessionId: resolvedSessionId ?? undefined,
                sourceSeq: anchorSeq,
                sourceNodeId: anchorNodeId,
                botId: targetBotId,
                title: resolvedTitle,
                excerpt: anchorSnippet,
              },
            },
            'secondary',
          );
        } else {
          getWorkbenchActions().openPanelTab({
            id: forkId,
            kind: 'fork',
            sourceSessionId: resolvedSessionId ?? undefined,
            sourceSeq: anchorSeq,
            sourceNodeId: anchorNodeId,
            botId: ctx.bot?.id,
            title: resolvedTitle,
            excerpt: anchorSnippet,
          });
        }
      };

      // 若主会话尚未物化（sessionId === null）且已连线真实后端，先物化主会话再发起 `/btw` fork，
      // 通过在途防重锁避免连按触发重复创建会话，绝不静默落入 mock `s-local`。
      if (!sessionId && shell && targetBotId) {
        if (materializingBtwRef.current) return;
        materializingBtwRef.current = true;
        void shell.api
          .createSession({
            bot_id: targetBotId,
            session_kind: 'project',
            project_id: selectedFooterProjectId ?? null,
            worktree_id: selectedFooterWorktreeId ?? null,
            ...(localModelOverride
              ? {
                  model_override: localModelOverride.model,
                  effort_override: localModelOverride.effort,
                  fast_override: localModelOverride.fast,
                }
              : {}),
          })
          .then((created) => {
            queryClient.setQueryData(queryKeys.session(created.id), created);
            void queryClient.invalidateQueries({
              queryKey: queryKeys.sessionsRoot(),
            });
            void queryClient.invalidateQueries({
              queryKey: queryKeys.bootstrap(),
            });
            navigate(created.id);
            launchForSession(created.id);
          })
          .catch((err: unknown) => {
            toast.error(describeError(err, locale).text);
          })
          .finally(() => {
            materializingBtwRef.current = false;
          });
        return;
      }

      launchForSession(sessionId);
    },
    [
      botId,
      btwAnchor?.nodeId,
      btwAnchor?.seq,
      btwAnchor?.snippet,
      ctx.bot?.id,
      effectiveWorktreeId,
      localModelOverride,
      locale,
      queryClient,
      selectedFooterProjectId,
      selectedFooterWorktreeId,
      sessionId,
      shell,
      t,
    ],
  );

  const openBtwConsumingPlainDraft = useCallback(() => {
    const currentDoc = editorRef.current?.getSerialized() ?? serialized;
    const draftsState = getComposerDraftsState();
    const latestDraft = draftsState.drafts[key] ?? EMPTY_DRAFT;
    const hasNonTextPayload =
      latestDraft.attachments.length > 0 ||
      (latestDraft.browserComments?.length ?? 0) > 0 ||
      (latestDraft.quotes?.length ?? 0) > 0 ||
      (draftsState.composerChips[key] ?? []).some(
        (chip) =>
          chip.type !== 'bot' &&
          !(chip.type === 'note' && commentNoteKeys.has(chip.id)),
      );
    if (!hasNonTextPayload && currentDoc.hasContent) {
      const firstSeg = currentDoc.segments[0];
      let extracted: string;
      if (firstSeg?.type === 'slash_command' && firstSeg.command === '/btw') {
        extracted = segmentsToPlainText(currentDoc.segments.slice(1)).trim();
      } else {
        const trimmed = currentDoc.plainText.trim();
        const btwMatch = /^\/btw(?:\s+([\s\S]*))?$/i.exec(trimmed);
        extracted = btwMatch ? (btwMatch[1] ?? '').trim() : trimmed;
      }
      clearEditorAndDraftSync();
      openBtwSideQuestion(extracted || undefined);
      return;
    }
    openBtwSideQuestion();
  }, [
    clearEditorAndDraftSync,
    commentNoteKeys,
    key,
    openBtwSideQuestion,
    serialized,
  ]);

  const runStandaloneWorkbenchCommand = useCallback(
    (command: string): boolean => {
      if (command === '/compact' && sessionId && shell && !running) {
        void handleCompact();
        return true;
      }
      if (command === '/terminal') {
        const targetBotId = ctx.bot?.id ?? botId;
        if (targetBotId) {
          getWorkbenchActions().openToolTab(
            targetBotId,
            {
              kind: 'terminal',
              title: t('panel.tabTerminal'),
              sessionId: sessionId ?? undefined,
              worktreeId: effectiveWorktreeId ?? undefined,
            },
            'secondary',
          );
        } else {
          getWorkbenchActions().openPanelTab({
            id: 'terminal',
            kind: 'terminal',
          });
        }
        return true;
      }
      if (command === '/soul') {
        const targetBotId = ctx.bot?.id ?? botId;
        if (targetBotId) {
          navigateBot(targetBotId, { tab: 'about', viewTransition: true });
        }
        return true;
      }
      if (command === '/btw') {
        openBtwSideQuestion();
        return true;
      }
      return false;
    },
    [
      botId,
      ctx.bot,
      effectiveWorktreeId,
      handleCompact,
      openBtwSideQuestion,
      running,
      sessionId,
      shell,
      t,
    ],
  );

  const submitCurrent = useCallback(
    (invertDelivery = false) => {
      const currentDoc = editorRef.current?.getSerialized() ?? serialized;
      const draftsState = getComposerDraftsState();
      const latestDraft = draftsState.drafts[key] ?? EMPTY_DRAFT;
      const latestBrowserComments = latestDraft.browserComments ?? [];
      const latestQuotes = latestDraft.quotes ?? [];
      const latestExternalChips = (draftsState.composerChips[key] ?? []).filter(
        (chip): chip is Exclude<ComposerChip, { type: 'bot' }> =>
          chip.type !== 'bot' &&
          !(chip.type === 'note' && commentNoteKeys.has(chip.id)),
      );
      const serverCodeCommentIds = sessionComments
        .filter((comment) => !isDraftCodeCommentId(comment.id))
        .map((comment) => comment.id);
      const pendingDraftCodeComments = !sessionId
        ? (latestDraft.draftCodeComments ?? [])
        : [];
      const hasCodeComments =
        serverCodeCommentIds.length > 0 || pendingDraftCodeComments.length > 0;
      const draftReady =
        currentDoc.hasContent ||
        latestDraft.attachments.length > 0 ||
        latestBrowserComments.length > 0 ||
        latestQuotes.length > 0 ||
        latestExternalChips.length > 0;
      const contentReady = running ? draftReady : draftReady || hasCodeComments;
      if (!contentReady || busy) return;

      // C14 发送前门禁：若存在未重绑的失效 `image_ref`，阻断发送并聚焦首个失效芯片
      const liveImageIds = new Set(
        latestDraft.attachments
          .filter((att) => att.kind === 'image')
          .map((att) => att.id),
      );
      const hasMissingImageRef = currentDoc.segments.some(
        (seg) =>
          seg.type === 'image_ref' && !liveImageIds.has(seg.attachment_id),
      );
      if (hasMissingImageRef) {
        editorRef.current?.focusFirstMissingImageRef(liveImageIds);
        setError(t('composer.missingImageBlockError'));
        setHasMissingImageError(true);
        return;
      }

      // 旁问 `/btw` 与 `/btw <问题>`：不受主会话 `running` 状态与单段限制，运行中随时可开旁问不打断主会话
      if (
        latestDraft.attachments.length === 0 &&
        latestBrowserComments.length === 0 &&
        latestQuotes.length === 0 &&
        latestExternalChips.length === 0
      ) {
        const firstSeg = currentDoc.segments[0];
        let matchedBtw = false;
        let btwQuestion = '';
        if (firstSeg?.type === 'slash_command' && firstSeg.command === '/btw') {
          matchedBtw = true;
          btwQuestion = segmentsToPlainText(
            currentDoc.segments.slice(1),
          ).trim();
        } else {
          const trimmedPlain = currentDoc.plainText.trim();
          const btwMatch = /^\/btw(?:\s+([\s\S]*))?$/i.exec(trimmedPlain);
          if (btwMatch) {
            matchedBtw = true;
            btwQuestion = (btwMatch[1] ?? '').trim();
          }
        }
        if (matchedBtw) {
          clearEditorAndDraftSync();
          openBtwSideQuestion(btwQuestion || undefined);
          return;
        }
      }

      // 若整条消息仅包含单个工作台直达指令（无额外文本或批注引用），直接执行工作台动作。
      if (
        !running &&
        latestDraft.attachments.length === 0 &&
        latestBrowserComments.length === 0 &&
        latestQuotes.length === 0 &&
        !hasCodeComments &&
        latestExternalChips.length === 0 &&
        currentDoc.segments.length === 1 &&
        currentDoc.segments[0]?.type === 'slash_command'
      ) {
        if (runStandaloneWorkbenchCommand(currentDoc.segments[0].command)) {
          editorRef.current?.clear();
          clearDraft(key);
          clearComposerChips(key, true);
          flushDeletedAttachmentCache();
          setError(null);
          setHasMissingImageError(false);
          browsing.current = null;
          return;
        }
      }

      const basePlainText = segmentsToPlainText(
        currentDoc.segments.filter((seg) => seg.type !== 'image_ref'),
      );
      const resolvedEditorSegments = resolveImageRefSegments(
        currentDoc.segments,
        latestDraft.attachments,
      );
      const editorApiSegments = composerSegmentsToApiSegments(
        resolvedEditorSegments,
        latestDraft.attachments,
      );
      const { chipTextRefs, apiSegments } = mergeExternalChipsIntoApiSegments(
        latestExternalChips,
        basePlainText,
        editorApiSegments,
      );

      const chipPrefix = chipTextRefs.join(' ');
      const submissionPlainText = chipPrefix
        ? basePlainText.trim()
          ? `${chipPrefix}\n\n${basePlainText}`
          : chipPrefix
        : basePlainText;
      const textWithQuotes = composeTextWithQuotes(
        submissionPlainText,
        latestQuotes,
      );
      const composed = composeSubmissionWithBrowserComments(
        textWithQuotes,
        latestDraft.attachments,
        latestBrowserComments,
      );
      const resolvedSegments = resolveImageRefSegments(
        currentDoc.segments,
        composed.attachments,
      );

      const effectiveDelivery: FollowUpDeliveryMode | undefined = running
        ? !supportsLiveSteer
          ? 'queue'
          : invertDelivery
            ? followUpMode === 'steer'
              ? 'queue'
              : 'steer'
            : followUpMode
        : undefined;

      const resolvedProjectId = selectedFooterProjectId;
      const resolvedWorktreeId = selectedFooterWorktreeId;

      if (running && effectiveDelivery === 'queue') {
        for (const att of composed.attachments) {
          queuedAttachmentCacheRef.current.set(att.id, att);
        }
        if (shell && sessionId && !initialQueuedItems) {
          void shell
            .send(sessionId, composed.text, composed.attachments, {
              deliveryMode: 'queue',
              segments: apiSegments,
              ...(serverCodeCommentIds.length > 0
                ? { codeCommentIds: serverCodeCommentIds }
                : {}),
            })
            .then(() =>
              Promise.all([
                queryClient.invalidateQueries({
                  queryKey: queryKeys.sessionQueue(sessionId),
                }),
                ...(serverCodeCommentIds.length > 0
                  ? [
                      queryClient.invalidateQueries({
                        queryKey: queryKeys.codeCommentsRoot(),
                      }),
                    ]
                  : []),
              ]),
            )
            .catch((err: unknown) => {
              toast.error(describeError(err, locale).text);
            });
        } else {
          const queued: QueuedComposerItem = {
            id: `q-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`,
            segments: resolvedSegments,
            plainText: composed.text,
            attachments: composed.attachments,
            deliveryMode: 'queue',
            createdAt: Date.now(),
          };
          const nextQueue = [...queueRef.current, queued];
          queueRef.current = nextQueue;
          setLocalQueue(nextQueue);
        }
        editorRef.current?.clear();
        clearDraft(key, { preserveObjectUrls: true });
        clearComposerChips(key, true);
        flushDeletedAttachmentCache();
        setError(null);
        setHasMissingImageError(false);
        browsing.current = null;
        return;
      }

      onSubmit(composed.text, composed.attachments, {
        segments: resolvedSegments,
        apiSegments,
        mentionedBotIds: currentDoc.mentionedBotIds,
        deliveryMode: effectiveDelivery,
        permissionMode: activePerm,
        modelOverride: localModelOverride ?? undefined,
        projectId: resolvedProjectId,
        worktreeId: resolvedWorktreeId,
        ...(serverCodeCommentIds.length > 0
          ? { codeCommentIds: serverCodeCommentIds }
          : {}),
        ...(pendingDraftCodeComments.length > 0
          ? { draftCodeComments: pendingDraftCodeComments }
          : {}),
      });
      editorRef.current?.clear();
      clearDraft(key);
      clearComposerChips(key, true);
      flushDeletedAttachmentCache();
      setError(null);
      setHasMissingImageError(false);
      browsing.current = null;
    },
    [
      activePerm,
      busy,
      clearComposerChips,
      clearDraft,
      clearEditorAndDraftSync,
      commentNoteKeys,
      flushDeletedAttachmentCache,
      followUpMode,
      initialQueuedItems,
      key,
      locale,
      localModelOverride,
      onSubmit,
      openBtwSideQuestion,
      queryClient,
      runStandaloneWorkbenchCommand,
      running,
      selectedFooterProjectId,
      selectedFooterWorktreeId,
      serialized,
      sessionComments,
      sessionId,
      shell,
      supportsLiveSteer,
      t,
    ],
  );

  const promoteQueueHead = useCallback(() => {
    const [head, ...rest] = queueRef.current;
    if (!head) return;
    const interrupt = !supportsLiveSteer;
    if (shell && sessionId && !initialQueuedItems) {
      void shell.api
        .promoteQueueItem(sessionId, head.id, { interrupt })
        .then(() => {
          releaseQueuedItemAttachments(head);
          return Promise.all([
            queryClient.invalidateQueries({
              queryKey: queryKeys.sessionQueue(sessionId),
            }),
            ...(interrupt
              ? [
                  queryClient.invalidateQueries({
                    queryKey: queryKeys.session(sessionId),
                  }),
                  queryClient.invalidateQueries({
                    queryKey: queryKeys.transcript(sessionId),
                  }),
                ]
              : []),
          ]);
        })
        .catch((err: unknown) => {
          toast.error(describeError(err, locale).text);
        });
      return;
    }
    queueRef.current = rest;
    setLocalQueue(rest);
    onSubmit(head.plainText, head.attachments, {
      segments: head.segments,
      apiSegments: composerSegmentsToApiSegments(
        head.segments,
        head.attachments,
      ),
      mentionedBotIds: head.segments
        .filter(
          (seg): seg is Extract<ComposerSegment, { type: 'bot_mention' }> =>
            seg.type === 'bot_mention',
        )
        .map((seg) => seg.bot_id),
      deliveryMode: interrupt ? 'queue' : 'steer',
      permissionMode: activePerm,
    });
    for (const att of head.attachments) {
      queuedAttachmentCacheRef.current.delete(att.id);
    }
  }, [
    activePerm,
    initialQueuedItems,
    locale,
    onSubmit,
    queryClient,
    releaseQueuedItemAttachments,
    sessionId,
    shell,
    supportsLiveSteer,
  ]);

  const promoteQueueItemToFront = useCallback(
    (id: string) => {
      if (shell && sessionId && !initialQueuedItems) {
        void shell.api
          .promoteQueueItem(sessionId, id)
          .then(() =>
            queryClient.invalidateQueries({
              queryKey: queryKeys.sessionQueue(sessionId),
            }),
          )
          .catch((err: unknown) => {
            toast.error(describeError(err, locale).text);
          });
        return;
      }
      const list = queueRef.current;
      const target = list.find((item) => item.id === id);
      if (!target) return;
      const reordered = [target, ...list.filter((item) => item.id !== id)];
      queueRef.current = reordered;
      setLocalQueue(reordered);
    },
    [initialQueuedItems, locale, queryClient, sessionId, shell],
  );

  const recallQueuedItem = useCallback(
    (id?: string) => {
      const list = queueRef.current;
      if (list.length === 0) return;
      const targetIndex = id
        ? list.findIndex((item) => item.id === id)
        : list.length - 1;
      if (targetIndex < 0) return;
      const target = list[targetIndex];
      if (!target) return;
      if (shell && sessionId && !initialQueuedItems) {
        void shell.api
          .deleteQueueItem(sessionId, target.id)
          .then(() =>
            queryClient.invalidateQueries({
              queryKey: queryKeys.sessionQueue(sessionId),
            }),
          )
          .catch((err: unknown) => {
            toast.error(describeError(err, locale).text);
          });
      } else {
        const nextQueue = list.filter((_, idx) => idx !== targetIndex);
        queueRef.current = nextQueue;
        setLocalQueue(nextQueue);
      }

      // 所有权交回 draft.attachments，不 revoke ObjectURL
      for (const att of target.attachments) {
        queuedAttachmentCacheRef.current.delete(att.id);
      }
      lastEditorSegmentsRef.current = target.segments;
      lastEditorPlainTextRef.current = target.plainText;
      prevImageRefIdsRef.current = extractImageRefIds(target.segments);
      updateDraft((current) => ({
        ...current,
        text: target.plainText,
        segments: target.segments,
        attachments: mergeAttachmentsById(
          current.attachments,
          target.attachments,
        ),
      }));
      editorRef.current?.setSegments(target.segments);
      setError(null);
      setHasMissingImageError(false);
      editorRef.current?.focus();
    },
    [initialQueuedItems, locale, queryClient, sessionId, shell, updateDraft],
  );

  const removeQueuedItem = useCallback(
    (id: string) => {
      const target = queueRef.current.find((item) => item.id === id);
      if (shell && sessionId && !initialQueuedItems) {
        void shell.api
          .deleteQueueItem(sessionId, id)
          .then(() => {
            releaseQueuedItemAttachments(target);
            return queryClient.invalidateQueries({
              queryKey: queryKeys.sessionQueue(sessionId),
            });
          })
          .catch((err: unknown) => {
            toast.error(describeError(err, locale).text);
          });
        return;
      }
      const nextQueue = queueRef.current.filter((item) => item.id !== id);
      queueRef.current = nextQueue;
      setLocalQueue(nextQueue);
      releaseQueuedItemAttachments(target);
    },
    [
      initialQueuedItems,
      locale,
      queryClient,
      releaseQueuedItemAttachments,
      sessionId,
      shell,
    ],
  );

  const addFiles = useCallback(
    async (files: readonly File[]) => {
      if (!files.length) return;
      const isMounted = () => mountedRef.current;
      const pendingReattachId = reattachTargetIdRef.current;
      reattachTargetIdRef.current = null;

      for (let i = 0; i < files.length; i += 1) {
        const file = files[i];
        if (!file || !isMounted()) return;
        const current = getComposerDraftsState().drafts[key] ?? EMPTY_DRAFT;
        const problem = checkAttachment(file, current.attachments, locale);
        if (problem) {
          setError(problem);
          setHasMissingImageError(false);
          continue;
        }
        try {
          const rawAdded = await readAttachment(file, locale);
          if (!isMounted()) return;
          const isReattach =
            i === 0 && pendingReattachId !== null && rawAdded.kind === 'image';
          const added: Attachment = isReattach
            ? { ...rawAdded, id: pendingReattachId }
            : rawAdded;
          updateDraft((latest) => ({
            ...latest,
            attachments: [...latest.attachments, added],
          }));
          if (added.kind === 'image' && !isReattach) {
            editorRef.current?.insertImageRefToken(added.id);
          }
          setError(null);
          setHasMissingImageError(false);
        } catch {
          if (!isMounted()) return;
          setError(t('composer.readFailed', { name: file.name }));
          setHasMissingImageError(false);
        }
      }
    },
    [key, locale, t, updateDraft],
  );

  const handleRemoveAttachment = useCallback(
    (id: string) => {
      const current = getComposerDraftsState().drafts[key] ?? EMPTY_DRAFT;
      const target = current.attachments.find((item) => item.id === id);
      if (target) {
        cacheDeletedAttachment(target);
      }
      updateDraft((latest) => ({
        ...latest,
        attachments: latest.attachments.filter((item) => item.id !== id),
      }));
      if (target?.kind === 'image') {
        editorRef.current?.removeImageRefTokens(id);
      }
    },
    [cacheDeletedAttachment, key, updateDraft],
  );

  const handleReattachImage = useCallback((attachmentId: string) => {
    reattachTargetIdRef.current = attachmentId;
    fileInput.current?.click();
  }, []);

  const handleRemoveAllMissingImages = useCallback(() => {
    const current = getComposerDraftsState().drafts[key] ?? EMPTY_DRAFT;
    const liveImageIds = new Set(
      current.attachments
        .filter((att) => att.kind === 'image')
        .map((att) => att.id),
    );
    editorRef.current?.removeMissingImageRefTokens(liveImageIds);
    setError(null);
    setHasMissingImageError(false);
  }, [key]);

  const handleSelectFooterWorktree = useCallback(
    (projectId: string, worktreeId: string | null) => {
      setLocalWorktreeOverride({ projectId, worktreeId });
      if (!shell || !sessionId) return;
      queryClient.setQueryData<Session>(queryKeys.session(sessionId), (prev) =>
        prev
          ? {
              ...prev,
              project_id: projectId,
              worktree_id: worktreeId,
            }
          : prev,
      );
      void shell
        .patchSession(sessionId, {
          project_id: projectId,
          worktree_id: worktreeId,
        })
        .then((updated) => {
          queryClient.setQueryData(queryKeys.session(sessionId), updated);
          setLocalWorktreeOverride(null);
          void queryClient.invalidateQueries({ queryKey: ['sessions'] });
        })
        .catch((err: unknown) => {
          setLocalWorktreeOverride(null);
          void queryClient.invalidateQueries({
            queryKey: queryKeys.session(sessionId),
          });
          toast.error(describeError(err, locale).text);
        });
    },
    [locale, queryClient, sessionId, shell],
  );

  const handleModelChange = (next: ModelSelection) => {
    const prevCap = resolveModelCapability(
      harnessCatalog,
      activeEngine,
      activeModel,
    );
    const targetEngine = next.engine ?? activeEngine;
    const nextCap = resolveModelCapability(
      harnessCatalog,
      targetEngine,
      next.model,
    );
    setEffortByModel((prev) => {
      const updated: Record<string, ReasoningEffort> = { ...prev };
      if (prevCap && prevCap.id !== nextCap?.id) {
        updated[prevCap.id] = activeEffort;
        updated[activeModel] = activeEffort;
      }
      if (nextCap) {
        updated[nextCap.id] = next.effort;
      }
      updated[next.model] = next.effort;
      return updated;
    });
    setLocalModelOverride(next);
    if (!shell || !sessionId) return;
    void shell
      .patchSession(sessionId, {
        model_override: next.model,
        effort_override: next.effort,
        fast_override: next.fast,
      })
      .catch((err: unknown) => {
        toast.error(describeError(err, locale).text);
      });
  };

  const handlePermChange = (next: ComposerPermissionMode) => {
    setLocalPermOverride(next);
    onPermissionChange?.(next);
    if (!shell || !sessionId) return;
    void shell
      .patchSession(sessionId, {
        permission_mode_override: next,
      })
      .catch((err: unknown) => {
        toast.error(describeError(err, locale).text);
      });
  };

  const handleDeleteComment = (comment: CodeComment) => {
    if (isDraftCodeCommentId(comment.id)) {
      removeDraftCodeComment(key, comment.id);
      toast.success(t('cmt.remove'), {
        action: {
          label: t('common.undo'),
          onClick: () => {
            addDraftCodeComment(key, {
              id: comment.id,
              worktree_id: comment.worktree_id,
              project_id: comment.project_id || null,
              file_path: comment.file_path,
              side: comment.side,
              start_line: comment.start_line,
              end_line: comment.end_line,
              body: comment.body,
              created_at: comment.created_at,
            });
          },
        },
      });
      return;
    }
    if (!shell) return;
    void shell.api
      .deleteCodeComment(comment.id)
      .then(async () => {
        await queryClient.invalidateQueries({ queryKey: ['code-comments'] });
        toast.success(t('cmt.remove'), {
          action: {
            label: t('common.undo'),
            onClick: () => {
              void shell.api
                .createCodeComment({
                  session_id: comment.session_id,
                  worktree_id: comment.worktree_id,
                  file_path: comment.file_path,
                  start_line: comment.start_line,
                  end_line: comment.end_line,
                  side: comment.side,
                  body: comment.body,
                })
                .then(() =>
                  queryClient.invalidateQueries({
                    queryKey: ['code-comments'],
                  }),
                )
                .catch((err: unknown) => {
                  toast.error(describeError(err, locale).text);
                });
            },
          },
        });
      })
      .catch((err: unknown) => {
        toast.error(describeError(err, locale).text);
      });
  };

  const handleSelectSuggest = useCallback(
    (item: ComposerSuggestItem) => {
      const activeTrigger = triggerRef.current;
      triggerRef.current = null;
      setTrigger(null);
      setDrillBot(null);
      setSuggestIndex(0);

      const insertOrReplace = (
        attrs: Parameters<ComposerEditorHandle['insertToken']>[0],
      ) => {
        if (activeTrigger) {
          editorRef.current?.replaceRangeWithToken(
            activeTrigger.from,
            activeTrigger.to,
            attrs,
          );
        } else {
          editorRef.current?.insertToken(attrs);
        }
      };

      if (item.kind === 'bot') {
        insertOrReplace({
          kind: 'bot_mention',
          id: item.bot.id,
          label: item.bot.name,
          botId: item.bot.id,
          name: item.bot.name,
        });
        return;
      }

      if (item.kind === 'file') {
        insertOrReplace({
          kind: 'file_mention',
          id: item.path,
          label: fileBaseName(item.path),
          path: item.path,
        });
        return;
      }

      if (item.kind === 'chat') {
        const targetBot = bots.find((b) => b.id === item.chat.botId);
        const name = targetBot?.name ?? item.chat.botId;
        insertOrReplace({
          kind: 'bot_mention',
          id: `${item.chat.botId}:${item.chat.sessionId}`,
          label: name,
          botId: item.chat.botId,
          name,
          sessionId: item.chat.sessionId,
          title: item.chat.title,
        });
        return;
      }

      if (item.kind === 'skill') {
        insertOrReplace({
          kind: 'skill_ref',
          id: item.skill.id,
          label: item.skill.name,
          skillId: item.skill.id,
          skillName: item.skill.name,
          skillSource: item.skill.source,
        });
        return;
      }

      if (item.command.source === 'skill_mirror' && item.command.skill) {
        insertOrReplace({
          kind: 'skill_ref',
          id: item.command.skill.id,
          label: item.command.skill.name,
          skillId: item.command.skill.id,
          skillName: item.command.skill.name,
          skillSource: item.command.skill.source,
        });
        return;
      }

      insertOrReplace({
        kind: 'slash_command',
        id: item.command.command,
        label: stripTokenTriggerPrefix(item.command.command),
        command: item.command.command,
        commandSource:
          item.command.source === 'provider' ? 'provider' : 'builtin',
      });
    },
    [bots],
  );

  const handleAttachCommand = (cmd: SlashCommand) => {
    triggerRef.current = null;
    setTrigger(null);
    if (cmd === '/compact' && sessionId && shell && !running) {
      void handleCompact();
      return;
    }
    editorRef.current?.insertToken({
      kind: 'slash_command',
      id: cmd,
      label: stripTokenTriggerPrefix(cmd),
      command: cmd,
      commandSource: 'builtin',
    });
  };

  const handleStop = () => {
    if (onStop) {
      onStop();
      return;
    }
    if (!shell || !sessionId) return;
    void shell.cancelSession(sessionId).catch((err: unknown) => {
      toast.error(describeError(err, locale).text);
    });
  };

  const handleEditorKeyDown = useCallback(
    (event: KeyboardEvent): boolean => {
      const mod = event.metaKey || event.ctrlKey;

      if (suggestVisible && trigger) {
        if (event.key === 'ArrowDown') {
          event.preventDefault();
          if (suggestItems.length > 0) {
            setSuggestIndex((prev) => (prev + 1) % suggestItems.length);
          }
          return true;
        }
        if (event.key === 'ArrowUp') {
          event.preventDefault();
          if (suggestItems.length > 0) {
            setSuggestIndex(
              (prev) => (prev - 1 + suggestItems.length) % suggestItems.length,
            );
          }
          return true;
        }
        if (
          event.key === 'ArrowRight' &&
          trigger.kind === 'mention' &&
          !drillBot
        ) {
          const highlighted = suggestItems[safeSuggestIndex];
          if (highlighted?.kind === 'bot') {
            event.preventDefault();
            setDrillBot(highlighted.bot);
            setSuggestIndex(0);
            return true;
          }
        }
        if (event.key === 'ArrowLeft' && drillBot) {
          event.preventDefault();
          setDrillBot(null);
          setSuggestIndex(0);
          return true;
        }
        // 补全选框展开期按 ⌘Enter / Ctrl+Enter：收起选框而不误发消息
        if (event.key === 'Enter' && mod && !event.shiftKey) {
          event.preventDefault();
          triggerRef.current = null;
          setTrigger(null);
          setDrillBot(null);
          return true;
        }
        if (
          (event.key === 'Enter' && !event.shiftKey && !mod) ||
          event.key === 'Tab'
        ) {
          const picked = suggestItems[safeSuggestIndex];
          if (picked) {
            event.preventDefault();
            handleSelectSuggest(picked);
            return true;
          }
        }
        if (event.key === 'Escape') {
          event.preventDefault();
          if (drillBot) {
            setDrillBot(null);
            setSuggestIndex(0);
          } else {
            triggerRef.current = null;
            setTrigger(null);
          }
          return true;
        }
      }

      // ⇧⌘Enter：立即发射队列首条消息
      if (event.key === 'Enter' && mod && event.shiftKey && queue.length > 0) {
        event.preventDefault();
        promoteQueueHead();
        return true;
      }

      // ⌥Up：撤回队列最后一条到编辑器继续修改
      if (event.key === 'ArrowUp' && event.altKey && !mod && queue.length > 0) {
        event.preventDefault();
        recallQueuedItem();
        return true;
      }

      if (sendKeyMode === 'cmd-enter') {
        // ⌥⌘Enter / Ctrl+Alt+Enter：运行中单次反转 Steer ↔ Queue；空闲态直接发送
        if (event.key === 'Enter' && mod && event.altKey && !event.shiftKey) {
          event.preventDefault();
          submitCurrent(true);
          return true;
        }
        // ⌘Enter / Ctrl+Enter：发送（运行中按默认 Steer/Queue）
        if (event.key === 'Enter' && mod && !event.altKey && !event.shiftKey) {
          event.preventDefault();
          submitCurrent(false);
          return true;
        }
        // Enter / Shift+Enter（无 Mod）：插入换行，永不误发
        if (event.key === 'Enter' && !mod) {
          event.preventDefault();
          editorRef.current?.insertNewline();
          return true;
        }
      } else {
        // ⌘Enter：运行中单次反转 Steer ↔ Queue；空闲态直接发送
        if (event.key === 'Enter' && mod && !event.shiftKey) {
          event.preventDefault();
          submitCurrent(true);
          return true;
        }

        // Shift+Enter：换行
        if (event.key === 'Enter' && event.shiftKey) {
          event.preventDefault();
          editorRef.current?.insertNewline();
          return true;
        }

        // Enter：提交
        if (event.key === 'Enter' && !event.shiftKey) {
          event.preventDefault();
          submitCurrent(false);
          return true;
        }
      }

      // 编辑器首位空文本按 Backspace：移除最后一个划词引用胶囊
      if (
        event.key === 'Backspace' &&
        !event.shiftKey &&
        !event.altKey &&
        !mod
      ) {
        const currentDoc = editorRef.current?.getSerialized();
        const latestQuotes = getComposerDraftsState().drafts[key]?.quotes ?? [];
        if (currentDoc && !currentDoc.hasContent && latestQuotes.length > 0) {
          event.preventDefault();
          popLastQuote(key);
          return true;
        }
      }

      // 空输入态按 ↑/↓ 浏览历史消息
      if (
        (event.key === 'ArrowUp' || event.key === 'ArrowDown') &&
        !event.shiftKey &&
        !event.altKey &&
        !mod &&
        history.length > 0
      ) {
        const state = browsing.current;
        const currentText = editorRef.current?.getSerialized().plainText ?? '';
        if (!state && (currentText !== '' || event.key === 'ArrowDown')) {
          return false;
        }
        event.preventDefault();
        const index = state
          ? state.index + (event.key === 'ArrowUp' ? -1 : 1)
          : history.length - 1;
        if (index >= history.length) {
          editorRef.current?.setPlainText(state?.saved ?? '');
          browsing.current = null;
          return true;
        }
        const clamped = Math.max(0, index);
        const entry = history[clamped];
        if (entry === undefined) return false;
        browsing.current = {
          index: clamped,
          saved: state?.saved ?? currentText,
        };
        editorRef.current?.setPlainText(entry);
        return true;
      }

      return false;
    },
    [
      drillBot,
      handleSelectSuggest,
      history,
      key,
      popLastQuote,
      promoteQueueHead,
      queue.length,
      recallQueuedItem,
      safeSuggestIndex,
      sendKeyMode,
      submitCurrent,
      suggestItems,
      suggestVisible,
      trigger,
    ],
  );

  const showContextStrip =
    sessionComments.length > 0 || externalNonBotChips.length > 0;

  return (
    <ComposerFrame flush={flush} disabled={disabled}>
      <ComposerCard
        cardRef={composerCardRef}
        focusModality={focusModality}
        dragging={dragging}
        disabled={disabled}
        dockedTopSlot={dockedTopSlot}
        onPointerDownCapture={() => {
          setFocusModality('pointer');
        }}
        onKeyDownCapture={(event) => {
          if (event.key === 'Tab') {
            setFocusModality('keyboard');
          }
          if (
            event.key === 'Escape' &&
            editingBanner &&
            !suggestVisible &&
            !event.defaultPrevented
          ) {
            event.preventDefault();
            editingBanner.onCancel();
          }
        }}
        onDragEnter={(event) => {
          if (event.dataTransfer.types.includes('Files')) {
            dragDepthRef.current += 1;
            setDragging(true);
          }
        }}
        onDragOver={(event) => {
          if (event.dataTransfer.types.includes('Files')) {
            event.preventDefault();
            setDragging(true);
          }
        }}
        onDragLeave={() => {
          dragDepthRef.current = Math.max(0, dragDepthRef.current - 1);
          if (dragDepthRef.current === 0) setDragging(false);
        }}
        onDrop={(event) => {
          event.preventDefault();
          dragDepthRef.current = 0;
          setDragging(false);
          void addFiles([...event.dataTransfer.files]);
        }}
      >
        {editingBanner && (
          <div
            data-testid="composer-editing-banner"
            className="flex h-7 items-center justify-between rounded-t-xl border-b border-border/70 bg-muted/40 px-3 text-[11px] text-muted-foreground"
          >
            <span className="min-w-0 truncate">
              {t('msg.editingTurn', { n: editingBanner.turnNumber })}
              {editingBanner.mode === 'edit_fork' && (
                <span className="ml-1.5 text-muted-foreground/80">
                  · {t('msg.editingTurnForkNote')}
                </span>
              )}
            </span>
            <button
              type="button"
              data-testid="composer-editing-cancel"
              onClick={editingBanner.onCancel}
              className="ml-2 shrink-0 rounded-sm px-1.5 py-0.5 text-[11px] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              {t('common.cancel')}
            </button>
          </div>
        )}
        {suggestVisible && trigger && (
          <ComposerSuggestPopover
            kind={trigger.kind}
            engine={activeEngine}
            items={suggestItems}
            activeIndex={safeSuggestIndex}
            drillBot={drillBot}
            anchorRef={composerCardRef}
            optionIdPrefix={suggestOptionPrefix}
            onHover={setSuggestIndex}
            onSelect={handleSelectSuggest}
            onDrillBot={(bot) => {
              setDrillBot(bot);
              setSuggestIndex(0);
            }}
            onExitDrill={() => {
              setDrillBot(null);
              setSuggestIndex(0);
            }}
          />
        )}

        <BrowserCommentsBar
          comments={browserComments}
          onRemove={(id) => {
            removeBrowserComment(key, id);
          }}
          onClearAll={() => {
            clearBrowserComments(key);
          }}
        />

        <ComposerQueueBar
          items={queue}
          bots={bots}
          supportsLiveSteer={supportsLiveSteer}
          onPromoteHead={promoteQueueHead}
          onPromoteToFront={promoteQueueItemToFront}
          onRecallItem={recallQueuedItem}
          onRemoveItem={removeQueuedItem}
        />

        {showContextStrip && (
          <div className="flex flex-wrap items-center gap-1.5 px-3 pt-2.5">
            {sessionComments.length > 0 && (
              <CommentChipPopover
                comments={sessionComments}
                onDelete={shell || !sessionId ? handleDeleteComment : undefined}
              />
            )}
            {externalNonBotChips.map((chip) => (
              <ReferenceChip
                key={chip.id}
                chip={chip}
                onRemove={() => {
                  removeComposerChip(key, chip.id);
                }}
              />
            ))}
          </div>
        )}

        <Attachments
          items={draft.attachments}
          error={error}
          onRemove={handleRemoveAttachment}
          onRemoveAllMissingImages={
            hasMissingImageError ? handleRemoveAllMissingImages : undefined
          }
        />

        <ComposerQuoteChipsBar
          quotes={quotes}
          onRemove={(quoteId) => {
            removeQuote(key, quoteId);
          }}
        />

        <div className="px-3 pt-2.5 pb-1.5">
          <ComposerEditor
            ref={editorRef}
            isSplitPane={isSplitPane}
            disabled={disabled}
            ariaLabel={t('composer.inputLabel')}
            placeholder={placeholder ?? t('composer.replyPh')}
            initialText={draft.text}
            initialSegments={initialSegments ?? draft.segments}
            bots={effectiveMentionBots}
            attachments={draft.attachments}
            onReattachImage={handleReattachImage}
            activeDescendantId={activeSuggestOptionId}
            suggestOpen={suggestVisible}
            filePaths={filePaths}
            skills={skills}
            providerCommands={providerCommands}
            chatsByBot={chatsByBot}
            engine={activeEngine}
            onChange={handleEditorChange}
            onTriggerChange={handleTriggerChange}
            onKeyDown={handleEditorKeyDown}
            onFocusChange={() => {
              /* 焦点环由 CSS :has(:focus-visible) 控制，鼠标点击不闪烁边框 */
            }}
            onPasteFiles={(files) => {
              void addFiles(files);
            }}
          />
        </div>

        <ComposerToolbar>
          <AttachMenu
            filePaths={filePaths}
            onAddFile={(path) => {
              editorRef.current?.insertToken({
                kind: 'file_mention',
                id: path,
                label: fileBaseName(path),
                path,
              });
            }}
            onUploadImage={() => {
              reattachTargetIdRef.current = null;
              fileInput.current?.click();
            }}
            onCommand={handleAttachCommand}
          />
          <input
            ref={fileInput}
            type="file"
            multiple
            hidden
            data-testid="composer-file"
            onChange={(event) => {
              void addFiles([...(event.target.files ?? [])]);
              event.target.value = '';
            }}
          />

          <ModelPickerPopover
            engine={activeEngine}
            model={activeModel}
            effort={activeEffort}
            fast={activeFast}
            catalog={harnessCatalog}
            effortByModel={effortByModel}
            onChange={handleModelChange}
          />

          <div className="ello-composer-toolbar-right ml-auto flex shrink-0 items-center gap-1">
            {sessionId ? (
              <Tooltip>
                <TooltipTrigger asChild>
                  <button
                    type="button"
                    disabled={disabled}
                    data-testid="composer-btw-btn"
                    aria-label={pick({
                      zh: '旁问一句 (/btw)',
                      en: 'Ask a side question (/btw)',
                    })}
                    onClick={() => {
                      openBtwConsumingPlainDraft();
                    }}
                    className="ello-press inline-flex size-7 shrink-0 cursor-pointer items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring disabled:pointer-events-none disabled:opacity-45"
                  >
                    <MessageCircleQuestion
                      aria-hidden="true"
                      className="size-3.5"
                    />
                  </button>
                </TooltipTrigger>
                <TooltipContent side="top">
                  {pick({ zh: '旁问一句 (/btw)', en: 'Side question (/btw)' })}
                </TooltipContent>
              </Tooltip>
            ) : null}

            <ContextPopover
              ctxTokens={ctx.ctxTokens}
              ctxPrevTokens={ctx.ctxPrevTokens}
              ctxWindow={ctx.ctxWindow}
              running={running}
              breakdown={contextBreakdown ?? ctx.ctxBreakdown}
              compacting={compacting}
              onOpenInspector={
                (ctx.bot?.id ?? botId)
                  ? () => {
                      const targetBotId = ctx.bot?.id ?? botId;
                      if (!targetBotId) return;
                      const resolvedBot =
                        ctx.bot ?? bots.find((b) => b.id === targetBotId);
                      const resolvedSessionId =
                        sessionId ?? resolvedBot?.home_session_id ?? null;
                      getWorkbenchActions().openContextTab(targetBotId, {
                        sessionId: resolvedSessionId,
                        title: t('ctx.tabTitle'),
                      });
                      const inTargetBotSpace =
                        (route?.kind === 'bot' &&
                          route.botId === targetBotId) ||
                        route?.kind === 'session';
                      if (!inTargetBotSpace) {
                        navigateBot(targetBotId);
                      }
                    }
                  : undefined
              }
              onCompact={
                sessionId && shell
                  ? () => {
                      void handleCompact();
                    }
                  : undefined
              }
            />

            <PermissionPopover
              value={activePerm}
              supportsSmartAuto={activeHarnessSpec.supportsSmartAuto}
              onChange={handlePermChange}
            />

            <ComposerActionButton
              running={running}
              hasContent={actionHasContent}
              canSend={canSend && !disabled}
              followUpMode={followUpMode}
              supportsLiveSteer={supportsLiveSteer}
              sendKeyMode={sendKeyMode}
              onSend={() => {
                submitCurrent(false);
              }}
              onStop={handleStop}
            />
          </div>
        </ComposerToolbar>
      </ComposerCard>

      <ComposerFooterBar
        projects={projects}
        projectsPending={projectsQuery.isPending}
        hasProjectsData={
          emptyProjectsOverride || projectsQuery.data !== undefined
        }
        worktrees={bootstrapWorktrees}
        bots={bots}
        selectedProjectId={selectedFooterProjectId}
        selectedWorktreeId={selectedFooterWorktreeId}
        sendKeyMode={sendKeyMode}
        running={running}
        hasContent={actionHasContent}
        followUpMode={followUpMode}
        supportsLiveSteer={supportsLiveSteer}
        queuedCount={queue.length}
        onSelectWorktree={handleSelectFooterWorktree}
        onToggleFollowUpMode={() => {
          setFollowUpMode((prev) => (prev === 'steer' ? 'queue' : 'steer'));
        }}
        onSelectFollowUpMode={setFollowUpMode}
        onStop={handleStop}
      />
    </ComposerFrame>
  );
}
