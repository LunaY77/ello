import { create } from 'zustand';

import type { Locale } from '@/lib/i18n';

export type SideChatStatus =
  | 'active'
  | 'streaming'
  | 'awaiting_approval'
  | 'merged'
  | 'promoted'
  | 'error';

export type SideChatMergeMode = 'summary' | 'verbatim_tail';

export interface SideChatApproval {
  id: string;
  tool: string;
  command: string;
  summary: string;
  status: 'pending' | 'allowed' | 'denied';
  argsHash?: string | null;
  revision?: number;
}

export interface SideChatTurn {
  id: string;
  role: 'user' | 'assistant';
  text: string;
  createdAt: string;
  streaming?: boolean;
  approval?: SideChatApproval;
  error?: string;
}

export interface SideChatThread {
  id: string;
  sourceSessionId: string;
  sourceSeq?: number;
  sourceNodeId?: string;
  sideSessionId?: string;
  botId: string | null;
  title: string;
  excerpt?: string;
  status: SideChatStatus;
  turns: SideChatTurn[];
  updatedAt: string;
  mergedAt?: string;
  mergeMode?: SideChatMergeMode;
  promotedSessionId?: string;
  errorMessage?: string;
  /** 仅内存中暂存的初始旁问问题（由主会话 `/btw <问题>` 传入，面板挂载消费后即清空）。 */
  pendingPrompt?: string;
}

export interface MergedSideChatReceipt {
  id: string;
  sideChatId: string;
  sourceSessionId: string;
  title: string;
  mode: SideChatMergeMode;
  summary: string;
  turnCount: number;
  mergedAt: string;
  kvCachePreserved: true;
}

export interface EnsureSideChatInput {
  id: string;
  sourceSessionId: string;
  sourceSeq?: number;
  sourceNodeId?: string;
  sideSessionId?: string;
  botId: string | null;
  title: string;
  excerpt?: string;
  pendingPrompt?: string;
}

interface SideChatStoreState {
  threads: Record<string, SideChatThread>;
  mergedBySession: Record<string, MergedSideChatReceipt[]>;
  promotedTurnsBySession: Record<string, SideChatTurn[]>;
  ensureThread: (input: EnsureSideChatInput) => SideChatThread;
  upsertThread: (thread: SideChatThread) => void;
  appendTurn: (sideChatId: string, turn: SideChatTurn) => void;
  updateTurn: (
    sideChatId: string,
    turnId: string,
    updater: (turn: SideChatTurn) => SideChatTurn,
  ) => void;
  setStatus: (
    sideChatId: string,
    status: SideChatStatus,
    patch?: Partial<
      Pick<
        SideChatThread,
        | 'errorMessage'
        | 'mergedAt'
        | 'mergeMode'
        | 'promotedSessionId'
        | 'sideSessionId'
      >
    >,
  ) => void;
  mergeToMain: (
    sideChatId: string,
    mode?: SideChatMergeMode,
  ) => MergedSideChatReceipt | null;
  markPromoted: (sideChatId: string, promotedSessionId: string) => void;
  consumePendingPrompt: (sideChatId: string) => string | null;
  removeThread: (sideChatId: string) => void;
  reset: () => void;
}

/** 构造合并回主线程的结构化旁路结论摘要（保留主会话前缀 KV Cache）。 */
export function buildSideChatMergeSummary(
  thread: SideChatThread,
  mode: SideChatMergeMode,
): string {
  const completedTurns = thread.turns.filter(
    (turn) => !turn.streaming && turn.text.trim().length > 0,
  );
  if (completedTurns.length === 0) {
    return thread.excerpt?.trim() || thread.title;
  }
  if (mode === 'verbatim_tail') {
    return completedTurns
      .slice(-4)
      .map((turn) => `${turn.role === 'user' ? 'Q' : 'A'}: ${turn.text.trim()}`)
      .join('\n\n');
  }
  const lastAssistant = [...completedTurns]
    .reverse()
    .find((turn) => turn.role === 'assistant');
  const firstUser = completedTurns.find((turn) => turn.role === 'user');
  if (firstUser && lastAssistant) {
    const question = firstUser.text.replace(/\s+/g, ' ').trim();
    const answer = lastAssistant.text.trim();
    const snippet =
      answer.length > 360 ? `${answer.slice(0, 357).trimEnd()}…` : answer;
    return `> ${question}\n\n${snippet}`;
  }
  return (
    (lastAssistant ?? completedTurns[completedTurns.length - 1])?.text ?? ''
  );
}

/** 检测旁路追问是否涉及需要显式权限确认的命令或写操作。 */
export function detectSideChatApprovalCommand(prompt: string): string | null {
  const lower = prompt.toLowerCase();
  if (
    /\b(pytest|npm|pnpm|git\s+(commit|reset|checkout|push)|rm\s|bash|run\s+test|edit\s+file|write\s+file)\b/.test(
      lower,
    ) ||
    /(运行测试|跑一下测试|执行命令|修改文件|写入文件|删除文件)/.test(prompt)
  ) {
    if (/pytest|测试/i.test(prompt)) {
      return 'pytest tests/test_agents.py -q';
    }
    if (lower.includes('git')) {
      return 'git status --short';
    }
    return 'bash -lc "git diff --stat"';
  }
  return null;
}

/** 生成旁路流式回复内容（mock-backed 协议实现，切真后直接替换为 Session SSE）。 */
export function buildSideChatReply(
  prompt: string,
  title: string,
  locale: Locale,
  approvalOutcome?: 'allowed' | 'denied',
): string {
  const topic = title
    ? locale === 'en'
      ? ` (**${title}**)`
      : `（**${title}**）`
    : '';
  if (approvalOutcome === 'allowed') {
    return locale === 'en'
      ? `Approved command finished cleanly on the branched context${topic}.\n\n- Exit code: \`0\` (all targeted checks passed)\n- Conclusion for **"${prompt}"**: safe to apply without altering the main thread prefix.\n- Use **Add to chat** above to append this conclusion to the main thread tail, or **Promote** to continue in a standalone session.`
      : `已执行你批准的检查命令${topic}：\n\n- 退出码：\`0\`（目标校验全部通过）\n- 关于「${prompt}」的结论：当前方案可行，且主对话前缀未被改写。\n- 点击右上角「回并主对话」可将结论追加至主对话尾部（保留 KV Cache），或点「转正会话」无损转为独立会话。`;
  }
  if (approvalOutcome === 'denied') {
    return locale === 'en'
      ? `Skipped running the command as requested. Based purely on the read-only context${topic} for **"${prompt}"**:\n\n- No files or workspace state were modified.\n- You can still merge this read-only note back via **Add to chat** or promote this branch.`
      : `已按你的决定跳过命令执行。仅基于只读上下文${topic}回答「${prompt}」：\n\n- 未改动任何工作区文件或进程状态。\n- 你仍可点击右上角「回并主对话」把这条只读结论追加到主对话尾部。`;
  }
  return locale === 'en'
    ? `Focused side-chat analysis for **"${prompt}"**${topic}:\n\n- Main thread history and prompt cache prefix remain untouched.\n- Key finding: isolate state updates behind a dedicated adapter so rollback stays non-destructive.\n- Ready when you are: **Add to chat** appends a structured summary to the tail, or **Promote** keeps all side turns in a standalone session.`
    : `基于当前旁路上下文${topic}，关于「${prompt}」的结论如下：\n\n- 主对话历史与前缀 KV Cache 保持纯净，未受本次旁路探索干扰。\n- 建议要点：将变更状态收敛到独立适配层，确保回退与恢复均无损可逆。\n- 探索完成后可点右上角「回并主对话」将结论追加到主对话尾部，或点「转正会话」无损保留全部轮次。`;
}

export const useSideChatStore = create<SideChatStoreState>((set, get) => ({
  threads: {},
  mergedBySession: {},
  promotedTurnsBySession: {},

  ensureThread: (input) => {
    const existing = get().threads[input.id];
    if (existing) return existing;
    const created: SideChatThread = {
      id: input.id,
      sourceSessionId: input.sourceSessionId,
      sourceSeq: input.sourceSeq,
      sourceNodeId:
        input.sourceNodeId ??
        (input.sourceSeq !== undefined
          ? `nd_seq_${input.sourceSeq}`
          : undefined),
      sideSessionId: input.sideSessionId,
      botId: input.botId,
      title: input.title,
      excerpt: input.excerpt,
      ...(input.pendingPrompt ? { pendingPrompt: input.pendingPrompt } : {}),
      status: 'active',
      turns: [],
      updatedAt: new Date().toISOString(),
    };
    set((state) => ({
      threads: { ...state.threads, [input.id]: created },
    }));
    return created;
  },

  upsertThread: (thread) => {
    set((state) => ({
      threads: { ...state.threads, [thread.id]: thread },
    }));
  },

  appendTurn: (sideChatId, turn) => {
    set((state) => {
      const current = state.threads[sideChatId];
      if (!current) return state;
      return {
        threads: {
          ...state.threads,
          [sideChatId]: {
            ...current,
            turns: [...current.turns, turn],
            updatedAt: new Date().toISOString(),
          },
        },
      };
    });
  },

  updateTurn: (sideChatId, turnId, updater) => {
    set((state) => {
      const current = state.threads[sideChatId];
      if (!current) return state;
      return {
        threads: {
          ...state.threads,
          [sideChatId]: {
            ...current,
            turns: current.turns.map((turn) =>
              turn.id === turnId ? updater(turn) : turn,
            ),
            updatedAt: new Date().toISOString(),
          },
        },
      };
    });
  },

  setStatus: (sideChatId, status, patch) => {
    set((state) => {
      const current = state.threads[sideChatId];
      if (!current) return state;
      return {
        threads: {
          ...state.threads,
          [sideChatId]: {
            ...current,
            status,
            ...patch,
            updatedAt: new Date().toISOString(),
          },
        },
      };
    });
  },

  mergeToMain: (sideChatId, mode = 'summary') => {
    const thread = get().threads[sideChatId];
    if (!thread || !thread.sourceSessionId) return null;
    const now = new Date().toISOString();
    const receipt: MergedSideChatReceipt = {
      id: `merge_${sideChatId}_${Date.now().toString(36)}`,
      sideChatId: thread.sideSessionId ?? sideChatId,
      sourceSessionId: thread.sourceSessionId,
      title: thread.title,
      mode,
      summary: buildSideChatMergeSummary(thread, mode),
      turnCount: Math.max(1, Math.ceil(thread.turns.length / 2)),
      mergedAt: now,
      kvCachePreserved: true,
    };
    set((state) => {
      const prev = state.mergedBySession[thread.sourceSessionId] ?? [];
      return {
        threads: {
          ...state.threads,
          [sideChatId]: {
            ...thread,
            status: 'merged',
            mergedAt: now,
            mergeMode: mode,
            updatedAt: now,
          },
        },
        mergedBySession: {
          ...state.mergedBySession,
          [thread.sourceSessionId]: [...prev, receipt],
        },
      };
    });
    return receipt;
  },

  markPromoted: (sideChatId, promotedSessionId) => {
    const thread = get().threads[sideChatId];
    if (!thread) return;
    const now = new Date().toISOString();
    const preserved = thread.turns.map((turn) => ({
      ...turn,
      streaming: false,
    }));
    set((state) => ({
      threads: {
        ...state.threads,
        [sideChatId]: {
          ...thread,
          status: 'promoted',
          promotedSessionId,
          updatedAt: now,
        },
      },
      promotedTurnsBySession: {
        ...state.promotedTurnsBySession,
        [promotedSessionId]: preserved,
      },
    }));
  },

  consumePendingPrompt: (sideChatId) => {
    const current = get().threads[sideChatId];
    const prompt = current?.pendingPrompt?.trim() || null;
    if (!current || !prompt) return null;
    set((state) => {
      const target = state.threads[sideChatId];
      if (!target) return state;
      const { pendingPrompt: _consumed, ...rest } = target;
      return {
        threads: {
          ...state.threads,
          [sideChatId]: rest,
        },
      };
    });
    return prompt;
  },

  removeThread: (sideChatId) => {
    set((state) => {
      const next: Record<string, SideChatThread> = {};
      for (const [id, thread] of Object.entries(state.threads)) {
        if (id !== sideChatId) next[id] = thread;
      }
      return { threads: next };
    });
  },

  reset: () => {
    set({
      threads: {},
      mergedBySession: {},
      promotedTurnsBySession: {},
    });
  },
}));

export function getSideChatState(): SideChatStoreState {
  return useSideChatStore.getState();
}

/** 以取消安全的方式分片流式推送文本到旁路回复节点。 */
export async function streamTextIntoSideChat(options: {
  sideChatId: string;
  turnId: string;
  fullText: string;
  signal: AbortSignal;
  chunkDelayMs?: number;
}): Promise<boolean> {
  const { sideChatId, turnId, fullText, signal, chunkDelayMs = 18 } = options;
  const chars = Array.from(fullText);
  const stepSize = Math.max(8, Math.ceil(chars.length / 10));
  let built = '';
  for (let i = 0; i < chars.length; i += stepSize) {
    if (signal.aborted) {
      getSideChatState().updateTurn(sideChatId, turnId, (turn) => ({
        ...turn,
        streaming: false,
      }));
      return false;
    }
    built += chars.slice(i, i + stepSize).join('');
    getSideChatState().updateTurn(sideChatId, turnId, (turn) => ({
      ...turn,
      text: built,
      streaming: true,
    }));
    if (chunkDelayMs > 0) {
      await new Promise<void>((resolve) => {
        const timer = setTimeout(resolve, chunkDelayMs);
        signal.addEventListener(
          'abort',
          () => {
            clearTimeout(timer);
            resolve();
          },
          { once: true },
        );
      });
    }
  }
  if (signal.aborted) {
    getSideChatState().updateTurn(sideChatId, turnId, (turn) => ({
      ...turn,
      streaming: false,
    }));
    return false;
  }
  getSideChatState().updateTurn(sideChatId, turnId, (turn) => ({
    ...turn,
    text: fullText,
    streaming: false,
  }));
  return true;
}
