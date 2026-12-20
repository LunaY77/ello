import { create } from 'zustand';

import type { ComposerSegment } from '@/lib/composer/types';
import { setLruRecord } from '@/utils/lru';

export const MAX_DRAFTS = 100;
export const NEW_DRAFT = 'new';
export const DRAFT_CODE_COMMENT_PREFIX = 'draft_cmt_';

/** 判断批注 ID 是否为未物化草稿会话的本地暂存批注（未落库，绝不调用服务端 DELETE）。 */
export function isDraftCodeCommentId(id: string): boolean {
  return id.startsWith(DRAFT_CODE_COMMENT_PREFIX);
}

/** 未物化会话（`sessionId === null`）期间本地暂存的代码行批注，待首条消息创建真实会话后再持久化关联。 */
export interface DraftCodeComment {
  id: string;
  worktree_id: string;
  project_id?: string | null;
  file_path: string;
  side: 'file' | 'old' | 'new';
  start_line: number;
  end_line: number;
  body: string;
  created_at: string;
}

/** 输入框或待发消息里的附件：预览可使用 ObjectURL（仅内存）或 data URL。 */
export interface Attachment {
  id: string;
  kind: 'image' | 'file';
  name: string;
  mediaType: string;
  /** 预览 URL（ObjectURL 或 data URL）。 */
  url: string;
  /** 原始 base64 或纯文本载荷（若由 FileReader 预读）；可选。 */
  data?: string;
  bytes: number;
}

/** 网页元素原地批注条目（由内嵌浏览器 Closed Shadow DOM 浮窗提交，附着在会话草稿顶部）。 */
export interface BrowserElementComment {
  id: string;
  url: string;
  pageTitle: string;
  faviconUrl?: string;
  tagName: string;
  cssSelector: string;
  textSnippet: string;
  rect?: { x: number; y: number; width: number; height: number };
  comment: string;
  screenshotDataUrl?: string;
  createdAt: string;
}

/** 对话流划词引用条目（展示在 Composer 顶部轻蓝引用胶囊，发送时按 Markdown 引用块拼入消息前缀）。 */
export interface ComposerQuoteItem {
  id: string;
  text: string;
  sourceStepKey?: string;
}

/** 用户输入框草稿（与 AI 流式响应 `StreamBuffer` 彻底区分，消除同名 `Draft` 冲突）。 */
export interface ComposerDraft {
  text: string;
  attachments: readonly Attachment[];
  browserComments?: readonly BrowserElementComment[];
  quotes?: readonly ComposerQuoteItem[];
  /** 未物化会话草稿态暂存的代码行批注列表（随首条消息建会话后落库关联）。 */
  draftCodeComments?: readonly DraftCodeComment[];
  /** 结构化片段草稿字段（切会话与 Rewind 保活，禁用纯文本降级）。 */
  segments?: readonly ComposerSegment[];
}

export interface ComposerChip {
  id: string;
  type: 'bot' | 'file' | 'image' | 'link' | 'note';
  label: string;
  botId?: string;
}

export interface ClearDraftOptions {
  /** 保留附件的 `blob:` ObjectURL（例如消息移入待发队列时，由队列继续持有所有权）。 */
  preserveObjectUrls?: boolean;
}

export const EMPTY_COMPOSER_DRAFT: ComposerDraft = {
  text: '',
  attachments: [],
  browserComments: [],
  quotes: [],
  draftCodeComments: [],
};

const EMPTY_CHIPS: ComposerChip[] = [];
const EMPTY_DRAFT_CODE_COMMENTS: readonly DraftCodeComment[] = [];

/** 草稿的 key：会话 ID，新会话为 `new`。 */
export function draftKey(sessionId: string | null): string {
  return sessionId ?? NEW_DRAFT;
}

/** 将多条划词引用转为标准 Markdown 前置引用块，发送后可被 UserMessage 顶部引用块优雅渲染。 */
export function composeTextWithQuotes(
  text: string,
  quotes: readonly ComposerQuoteItem[],
): string {
  if (quotes.length === 0) return text;
  const quotedBlocks = quotes
    .map((item) =>
      item.text
        .trim()
        .split('\n')
        .map((line) => (line.trim() ? `> ${line}` : '>'))
        .join('\n'),
    )
    .filter(Boolean)
    .join('\n>\n');
  if (!quotedBlocks) return text;
  const trimmedBody = text.trim();
  return trimmedBody ? `${quotedBlocks}\n\n${text}` : quotedBlocks;
}

function revokeUnusedUrls(
  previous: ComposerDraft | undefined,
  next: ComposerDraft | undefined,
): void {
  if (!previous || typeof URL.revokeObjectURL !== 'function') return;
  const keep = new Set(next?.attachments.map((item) => item.url) ?? []);
  for (const item of previous.attachments) {
    if (item.url.startsWith('blob:') && !keep.has(item.url)) {
      URL.revokeObjectURL(item.url);
    }
  }
}

export interface ComposerDraftsState {
  drafts: Record<string, ComposerDraft>;
  /** 每个输入区（`'__new__'` 或 `sessionId`）的引用芯片列表。 */
  composerChips: Record<string, ComposerChip[]>;
}

export interface ComposerDraftsActions {
  setDraft: (key: string, draft: ComposerDraft) => void;
  clearDraft: (key: string, options?: ClearDraftOptions) => void;
  addBrowserComment: (key: string, comment: BrowserElementComment) => void;
  updateBrowserComment: (
    key: string,
    commentId: string,
    comment: string,
  ) => void;
  removeBrowserComment: (key: string, commentId: string) => void;
  clearBrowserComments: (key: string) => void;
  addQuote: (key: string, quote: ComposerQuoteItem) => void;
  removeQuote: (key: string, quoteId: string) => void;
  popLastQuote: (key: string) => void;
  clearQuotes: (key: string) => void;
  addDraftCodeComment: (key: string, comment: DraftCodeComment) => void;
  removeDraftCodeComment: (key: string, commentId: string) => void;
  clearDraftCodeComments: (key: string) => void;
  addComposerChip: (key: string, chip: ComposerChip) => void;
  removeComposerChip: (key: string, chipId: string) => void;
  clearComposerChips: (key: string, keepBot?: boolean) => void;
}

type ComposerDraftsStore = ComposerDraftsState & {
  actions: ComposerDraftsActions;
};

function createInitialComposerDraftsState(): ComposerDraftsState {
  return {
    drafts: {},
    composerChips: {},
  };
}

/** 输入框草稿、网页批注与引用芯片 Store（有界 LRU + `blob:` ObjectURL 安全回收，私有不裸导出）。 */
const useComposerDraftsStore = create<ComposerDraftsStore>()((set) => ({
  ...createInitialComposerDraftsState(),
  actions: {
    setDraft: (key, draft) => {
      set((state) => {
        revokeUnusedUrls(state.drafts[key], draft);
        return {
          drafts: setLruRecord(
            state.drafts,
            key,
            draft,
            MAX_DRAFTS,
            (evicted) => {
              revokeUnusedUrls(evicted, undefined);
            },
          ),
        };
      });
    },
    clearDraft: (key, options) => {
      set((state) => {
        const { [key]: removed, ...drafts } = state.drafts;
        if (!options?.preserveObjectUrls) {
          revokeUnusedUrls(removed, undefined);
        }
        return { drafts };
      });
    },
    addBrowserComment: (key, comment) => {
      set((state) => {
        const current = state.drafts[key] ?? EMPTY_COMPOSER_DRAFT;
        const next: ComposerDraft = {
          ...current,
          browserComments: [...(current.browserComments ?? []), comment],
        };
        return {
          drafts: setLruRecord(
            state.drafts,
            key,
            next,
            MAX_DRAFTS,
            (evicted) => {
              revokeUnusedUrls(evicted, undefined);
            },
          ),
        };
      });
    },
    updateBrowserComment: (key, commentId, nextComment) => {
      set((state) => {
        const current = state.drafts[key];
        const trimmed = nextComment.trim();
        if (!current || !trimmed) return state;
        const next: ComposerDraft = {
          ...current,
          browserComments: (current.browserComments ?? []).map((item) =>
            item.id === commentId ? { ...item, comment: trimmed } : item,
          ),
        };
        return {
          drafts: setLruRecord(state.drafts, key, next, MAX_DRAFTS),
        };
      });
    },
    removeBrowserComment: (key, commentId) => {
      set((state) => {
        const current = state.drafts[key];
        if (!current) return state;
        const next: ComposerDraft = {
          ...current,
          browserComments: (current.browserComments ?? []).filter(
            (item) => item.id !== commentId,
          ),
        };
        return {
          drafts: setLruRecord(state.drafts, key, next, MAX_DRAFTS),
        };
      });
    },
    clearBrowserComments: (key) => {
      set((state) => {
        const current = state.drafts[key];
        if (!current) return state;
        const next: ComposerDraft = { ...current, browserComments: [] };
        return {
          drafts: setLruRecord(state.drafts, key, next, MAX_DRAFTS),
        };
      });
    },
    addQuote: (key, quote) => {
      const trimmed = quote.text.trim();
      if (!trimmed) return;
      set((state) => {
        const current = state.drafts[key] ?? EMPTY_COMPOSER_DRAFT;
        const existing = current.quotes ?? [];
        if (existing.some((item) => item.text.trim() === trimmed)) {
          return state;
        }
        const nextQuotes = [
          ...existing.slice(-11),
          { ...quote, text: trimmed },
        ];
        const next: ComposerDraft = {
          ...current,
          quotes: nextQuotes,
        };
        return {
          drafts: setLruRecord(
            state.drafts,
            key,
            next,
            MAX_DRAFTS,
            (evicted) => {
              revokeUnusedUrls(evicted, undefined);
            },
          ),
        };
      });
    },
    removeQuote: (key, quoteId) => {
      set((state) => {
        const current = state.drafts[key];
        if (!current?.quotes?.length) return state;
        const next: ComposerDraft = {
          ...current,
          quotes: current.quotes.filter((item) => item.id !== quoteId),
        };
        return {
          drafts: setLruRecord(state.drafts, key, next, MAX_DRAFTS),
        };
      });
    },
    popLastQuote: (key) => {
      set((state) => {
        const current = state.drafts[key];
        if (!current?.quotes?.length) return state;
        const next: ComposerDraft = {
          ...current,
          quotes: current.quotes.slice(0, -1),
        };
        return {
          drafts: setLruRecord(state.drafts, key, next, MAX_DRAFTS),
        };
      });
    },
    clearQuotes: (key) => {
      set((state) => {
        const current = state.drafts[key];
        if (!current?.quotes?.length) return state;
        const next: ComposerDraft = { ...current, quotes: [] };
        return {
          drafts: setLruRecord(state.drafts, key, next, MAX_DRAFTS),
        };
      });
    },
    addDraftCodeComment: (key, comment) => {
      const trimmedBody = comment.body.trim();
      if (!trimmedBody) return;
      set((state) => {
        const current = state.drafts[key] ?? EMPTY_COMPOSER_DRAFT;
        const next: ComposerDraft = {
          ...current,
          draftCodeComments: [
            ...(current.draftCodeComments ?? []),
            { ...comment, body: trimmedBody },
          ],
        };
        return {
          drafts: setLruRecord(
            state.drafts,
            key,
            next,
            MAX_DRAFTS,
            (evicted) => {
              revokeUnusedUrls(evicted, undefined);
            },
          ),
        };
      });
    },
    removeDraftCodeComment: (key, commentId) => {
      set((state) => {
        const current = state.drafts[key];
        if (!current?.draftCodeComments?.length) return state;
        const next: ComposerDraft = {
          ...current,
          draftCodeComments: current.draftCodeComments.filter(
            (item) => item.id !== commentId,
          ),
        };
        return {
          drafts: setLruRecord(state.drafts, key, next, MAX_DRAFTS),
        };
      });
    },
    clearDraftCodeComments: (key) => {
      set((state) => {
        const current = state.drafts[key];
        if (!current?.draftCodeComments?.length) return state;
        const next: ComposerDraft = { ...current, draftCodeComments: [] };
        return {
          drafts: setLruRecord(state.drafts, key, next, MAX_DRAFTS),
        };
      });
    },
    addComposerChip: (key, chip) => {
      set((state) => {
        const list = state.composerChips[key] ?? [];
        const filtered =
          chip.type === 'bot'
            ? list.filter((item) => item.type !== 'bot')
            : list;
        if (filtered.some((item) => item.id === chip.id)) {
          return {
            composerChips: { ...state.composerChips, [key]: filtered },
          };
        }
        const next =
          chip.type === 'bot' ? [chip, ...filtered] : [...filtered, chip];
        return { composerChips: { ...state.composerChips, [key]: next } };
      });
    },
    removeComposerChip: (key, chipId) => {
      set((state) => {
        const list = state.composerChips[key] ?? [];
        return {
          composerChips: {
            ...state.composerChips,
            [key]: list.filter((item) => item.id !== chipId),
          },
        };
      });
    },
    clearComposerChips: (key, keepBot = false) => {
      set((state) => {
        const list = state.composerChips[key] ?? [];
        return {
          composerChips: {
            ...state.composerChips,
            [key]: keepBot ? list.filter((item) => item.type === 'bot') : [],
          },
        };
      });
    },
  },
}));

// ---- 原子 Selector Hooks（TkDodo 范式） ----
export const useComposerDraft = (key: string) =>
  useComposerDraftsStore((s) => s.drafts[key] ?? EMPTY_COMPOSER_DRAFT);
export const useDraftCodeComments = (key: string) =>
  useComposerDraftsStore(
    (s) => s.drafts[key]?.draftCodeComments ?? EMPTY_DRAFT_CODE_COMMENTS,
  );
export const useComposerChips = (key: string) =>
  useComposerDraftsStore((s) => s.composerChips[key] ?? EMPTY_CHIPS);
export const useComposerDraftsActions = () =>
  useComposerDraftsStore((s) => s.actions);

export const getComposerDraftsState = (): ComposerDraftsStore =>
  useComposerDraftsStore.getState();
export const getComposerDraftsActions = (): ComposerDraftsActions =>
  useComposerDraftsStore.getState().actions;
export const resetComposerDraftsState = () => {
  const prev = useComposerDraftsStore.getState().drafts;
  for (const draft of Object.values(prev)) {
    revokeUnusedUrls(draft, undefined);
  }
  useComposerDraftsStore.setState(createInitialComposerDraftsState());
};
