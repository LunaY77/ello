import {
  formatAttentionKindLabel,
  type AttentionInboxKind,
  type AttentionItem,
} from '@/features/approvals';
import type {
  Bot,
  ListeningPort,
  Session,
  SessionDelegationView,
  WorkItemView,
} from '@/lib/api';
import type { Locale } from '@/lib/i18n';
import { elapsed } from '@/utils/format';

/** 全局指挥舞台任务状态筛选 Tab（严格区分 `done` 与 `cancelled`）。 */
export type CommandStageFilter = 'all' | 'active' | 'done' | 'cancelled';

/** 编队与子委派的诚实运行状态语义。 */
export type CommandStageFormationState =
  'running' | 'in_progress' | 'needs_you' | 'waiting' | 'done' | 'cancelled';

/** 第一段「拍板聚光灯」单行结构化分诊条目。 */
export interface CommandStageTriageEntry {
  readonly id: string;
  readonly deckTargetId: string;
  readonly inboxKind: AttentionInboxKind;
  readonly kindLabel: string;
  readonly title: string;
  readonly botId: string;
  readonly botName: string;
  readonly botAvatar: string | null;
  readonly lineage: string;
  readonly waitingSince: string;
  readonly timeLabel: string;
}

/** 第二段「活跃协同编队」下的 `depth=1 -> depth=2` 子委派轨道条目。 */
export interface CommandStageChildTrack {
  readonly id: string;
  readonly sessionId: string | null;
  readonly botId: string;
  readonly botName: string;
  readonly botAvatar: string | null;
  readonly engineLabel: string | null;
  readonly description: string;
  readonly state: CommandStageFormationState;
  readonly stateLabel: string;
  readonly depth: 1 | 2;
  readonly pendingChildAsksCount: number;
  readonly pendingDeckTargetId: string | null;
}

/** 第二段「活跃协同编队」单张编队脉络卡模型。 */
export interface CommandStageFormation {
  readonly id: string;
  readonly title: string;
  readonly workItem: WorkItemView;
  readonly ownerBotId: string;
  readonly ownerBotName: string;
  readonly ownerBotAvatar: string | null;
  readonly state: CommandStageFormationState;
  readonly stateLabel: string;
  readonly branch: string | null;
  readonly updatedAt: string;
  readonly pendingChildAsksCount: number;
  readonly previewPort: number | null;
  readonly previewUrl: string | null;
  readonly diffLabel: string | null;
  readonly sessionId: string | null;
  readonly children: readonly CommandStageChildTrack[];
}

/** 第三段「待命专家席位」单枚空闲专家模型。 */
export interface CommandStageStandbyBot {
  readonly id: string;
  readonly name: string;
  readonly avatar: string | null;
  readonly modelLabel: string;
  readonly targetSessionId: string | null;
}

/** 剥离具体 Bot 名称前导 `@`，确保全站零 `@` 前缀。 */
export function cleanBotName(raw: string | null | undefined): string {
  return (raw ?? '').trim().replace(/^@+/, '');
}

function readStringField(
  obj: Record<string, unknown> | null | undefined,
  key: string,
): string | null {
  if (!obj || !Object.hasOwn(obj, key)) return null;
  const val = obj[key];
  return typeof val === 'string' && val.trim().length > 0 ? val.trim() : null;
}

function formatHarnessShortLabel(harnessId: string | null | undefined): string {
  switch (harnessId) {
    case 'claude':
      return 'Claude';
    case 'codex':
      return 'Codex';
    case 'agy':
      return 'AGY';
    case 'native':
      return 'Native';
    default:
      return harnessId?.trim() || 'Native';
  }
}

/** 将 Bot 的引擎与默认模型格式化为简洁人类可读标签。 */
export function formatBotEngineModelLabel(
  bot: Pick<Bot, 'default_harness_id' | 'default_model'>,
): string {
  const engine = formatHarnessShortLabel(bot.default_harness_id);
  const model = bot.default_model?.trim();
  return model ? `${model} · ${engine}` : engine;
}

/**
 * 为 6 类阻塞待拍板卡构造自然人话协作脉络（严禁泄露 `stask_*` / `inb_*` / `wi_*` 裸数据库主键）。
 */
export function buildAttentionLineage(params: {
  readonly entry: AttentionItem;
  readonly botsById: ReadonlyMap<string, Pick<Bot, 'id' | 'name'>>;
  readonly sessionsById: ReadonlyMap<string, Session>;
  readonly locale: Locale;
}): string {
  const { entry, botsById, sessionsById, locale } = params;
  const botName =
    cleanBotName(botsById.get(entry.botId)?.name) ||
    cleanBotName(entry.botName) ||
    cleanBotName(entry.botId);
  const payload =
    entry.inboxItem && typeof entry.inboxItem.payload === 'object'
      ? (entry.inboxItem.payload as Record<string, unknown>)
      : null;

  const session = entry.sessionId ? sessionsById.get(entry.sessionId) : null;
  const parentSession = session?.parent_session_id
    ? sessionsById.get(session.parent_session_id)
    : null;
  const grandParentSession = parentSession?.parent_session_id
    ? sessionsById.get(parentSession.parent_session_id)
    : null;
  const parentBotName =
    cleanBotName(
      parentSession?.bot_id
        ? (botsById.get(parentSession.bot_id)?.name ?? parentSession.bot_name)
        : (session?.origin_bot_name ?? entry.workItem?.origin_bot_name),
    ) || null;
  const depth = grandParentSession ? 2 : parentSession ? 1 : 0;

  switch (entry.inboxKind) {
    case 'choice': {
      if (parentBotName && parentBotName !== botName) {
        if (depth >= 2) {
          return locale === 'en'
            ? `from ${botName} · delegated by ${parentBotName} (L${depth})`
            : `来自 ${botName} · 委派自 ${parentBotName}（第 ${depth} 层）`;
        }
        return locale === 'en'
          ? `from ${botName} · delegated by ${parentBotName}`
          : `来自 ${botName} · 委派自 ${parentBotName}`;
      }
      return locale === 'en' ? `from ${botName}` : `来自 ${botName}`;
    }
    case 'cmd': {
      const toolName = readStringField(payload, 'tool');
      return locale === 'en'
        ? `from ${botName} · ${toolName ? `${toolName} approval` : 'manual approval required'}`
        : `来自 ${botName} · 权限策略：执行前人工确认`;
    }
    case 'bot_offer': {
      const proposedName = readStringField(payload, 'name');
      return locale === 'en'
        ? `from ${botName}${proposedName ? ` · proposed ${proposedName}` : ' · new Bot proposal'}`
        : `来自 ${botName}${proposedName ? ` · 提议新建 ${proposedName}` : ' · 新建 Bot 提议'}`;
    }
    case 'soul_edit': {
      const reason = readStringField(payload, 'reason');
      return locale === 'en'
        ? `from ${botName}${reason ? ` · ${reason}` : ' · SOUL.md update'}`
        : `来自 ${botName}${reason ? ` · ${reason}` : ' · 人设更新提案'}`;
    }
    case 'memory_candidate': {
      const rawScope = readStringField(payload, 'scope');
      const scopeText =
        rawScope === 'project'
          ? locale === 'en'
            ? 'project memory'
            : '项目记忆'
          : locale === 'en'
            ? 'Bot memory'
            : 'Bot 记忆';
      return locale === 'en'
        ? `from ${botName} · scope: ${scopeText}`
        : `来自 ${botName} · 作用域：${scopeText}`;
    }
    case 'fail': {
      const ruleName =
        readStringField(payload, 'automation_name') ??
        readStringField(payload, 'rule_name');
      return locale === 'en'
        ? `from ${botName}${ruleName ? ` · rule: ${ruleName}` : ' · execution error'}`
        : `来自 ${botName}${ruleName ? ` · 关联规则：${ruleName}` : ' · 执行异常确认'}`;
    }
  }
}

/** 将统一 `AttentionItem[]` 投影为第一段拍板聚光灯的 6 类分诊行。 */
export function buildCommandStageTriageEntries(params: {
  readonly items: readonly AttentionItem[];
  readonly botsById: ReadonlyMap<
    string,
    Pick<Bot, 'id' | 'name' | 'avatar_ref'>
  >;
  readonly sessionsById: ReadonlyMap<string, Session>;
  readonly nowMs: number;
  readonly locale: Locale;
}): CommandStageTriageEntry[] {
  const { items, botsById, sessionsById, nowMs, locale } = params;
  return items.map((entry) => {
    const bot = botsById.get(entry.botId);
    const botName =
      cleanBotName(bot?.name) ||
      cleanBotName(entry.botName) ||
      cleanBotName(entry.botId);
    const kindLabel = formatAttentionKindLabel(entry.inboxKind, locale);
    const timeLabel =
      elapsed(entry.waitingSince, nowMs, locale) ||
      (locale === 'en' ? 'just now' : '刚刚');
    return {
      id: entry.id,
      deckTargetId: entry.deckTargetId,
      inboxKind: entry.inboxKind,
      kindLabel,
      title: entry.title.trim() || entry.summary.trim() || kindLabel,
      botId: entry.botId,
      botName,
      botAvatar: bot?.avatar_ref ?? null,
      lineage: buildAttentionLineage({
        entry,
        botsById,
        sessionsById,
        locale,
      }),
      waitingSince: entry.waitingSince,
      timeLabel,
    };
  });
}

function mapDelegationStatus(status: string): {
  state: CommandStageFormationState;
  isRunning: boolean;
} {
  switch (status) {
    case 'running':
    case 'queued':
      return { state: 'running', isRunning: true };
    case 'needs_you':
    case 'waiting_for_user':
      return { state: 'needs_you', isRunning: false };
    case 'done':
    case 'completed':
      return { state: 'done', isRunning: false };
    case 'cancelled':
      return { state: 'cancelled', isRunning: false };
    case 'waiting':
      return { state: 'waiting', isRunning: false };
    default:
      return { state: 'in_progress', isRunning: false };
  }
}

function formatStateLabel(
  state: CommandStageFormationState,
  locale: Locale,
  elapsedText?: string | null,
): string {
  switch (state) {
    case 'running':
      return locale === 'en'
        ? elapsedText
          ? `Running ${elapsedText}`
          : 'Running'
        : elapsedText
          ? `运行中 ${elapsedText}`
          : '运行中';
    case 'in_progress':
      return locale === 'en' ? 'In progress' : '进行中';
    case 'needs_you':
      return locale === 'en' ? 'Needs you' : '等你拍板';
    case 'waiting':
      return locale === 'en' ? 'Waiting' : '等待中';
    case 'done':
      return locale === 'en' ? 'Done' : '已完成';
    case 'cancelled':
      return locale === 'en' ? 'Cancelled' : '已取消';
  }
}

function formatSecondsDuration(
  seconds: number | null | undefined,
): string | null {
  if (
    typeof seconds !== 'number' ||
    !Number.isFinite(seconds) ||
    seconds <= 0
  ) {
    return null;
  }
  const total = Math.floor(seconds);
  const mins = Math.floor(total / 60);
  const secs = total % 60;
  return `${String(mins).padStart(2, '0')}:${String(secs).padStart(2, '0')}`;
}

/**
 * 构建某条编队工作项下的 `depth=1 -> depth=2` `↳` 父子委派轨道：
 * 合并实时 `GET /v1/sessions/:sid/delegations` 与本地已知会话树的 `parent_session_id` 子孙会话。
 */
export function buildFormationChildTracks(params: {
  readonly parentSessionId: string | null | undefined;
  readonly delegationsBySessionId: ReadonlyMap<
    string,
    readonly SessionDelegationView[]
  >;
  readonly sessions: readonly Session[];
  readonly botsById: ReadonlyMap<string, Bot>;
  readonly attentionBySessionId: ReadonlyMap<string, AttentionItem>;
  readonly locale: Locale;
}): CommandStageChildTrack[] {
  const {
    parentSessionId,
    delegationsBySessionId,
    sessions,
    botsById,
    attentionBySessionId,
    locale,
  } = params;
  if (!parentSessionId) return [];

  const tracks: CommandStageChildTrack[] = [];
  const seenSessionIds = new Set<string>();

  const pushChildAndGrandchildren = (
    childSessionId: string | null,
    base: Omit<CommandStageChildTrack, 'depth'>,
    depth: 1 | 2,
  ) => {
    tracks.push({ ...base, depth });
    if (!childSessionId || depth >= 2) return;

    // 展开 depth=2 二级委派（先读显式 delegations，再读子会话 tree）
    const nestedDelegations = delegationsBySessionId.get(childSessionId) ?? [];
    for (const nested of nestedDelegations) {
      if (nested.session_id && seenSessionIds.has(nested.session_id)) continue;
      if (nested.session_id) seenSessionIds.add(nested.session_id);
      const bot = botsById.get(nested.bot_id);
      const attn = nested.session_id
        ? attentionBySessionId.get(nested.session_id)
        : undefined;
      const mapped = mapDelegationStatus(nested.status);
      const finalState: CommandStageFormationState =
        nested.pending_decision || attn ? 'needs_you' : mapped.state;
      const pendingTarget = nested.pending_decision?.inbox_item_id
        ? `inbox:${nested.pending_decision.inbox_item_id}`
        : (attn?.deckTargetId ?? null);
      tracks.push({
        id: nested.id,
        sessionId: nested.session_id || null,
        botId: nested.bot_id,
        botName: cleanBotName(bot?.name || nested.bot_name || nested.bot_id),
        botAvatar: bot?.avatar_ref ?? nested.bot_avatar_ref ?? null,
        engineLabel: bot ? formatBotEngineModelLabel(bot) : null,
        description:
          nested.current_activity?.trim() ||
          nested.title.trim() ||
          nested.brief?.trim() ||
          '',
        state: finalState,
        stateLabel: formatStateLabel(
          finalState,
          locale,
          finalState === 'running'
            ? formatSecondsDuration(nested.elapsed_seconds)
            : null,
        ),
        depth: 2,
        pendingChildAsksCount: Math.max(
          0,
          nested.pending_child_asks_count ?? 0,
        ),
        pendingDeckTargetId: pendingTarget,
      });
    }

    for (const candidate of sessions) {
      if (
        candidate.parent_session_id !== childSessionId ||
        candidate.archived_at ||
        candidate.session_kind === 'btw' ||
        seenSessionIds.has(candidate.id)
      ) {
        continue;
      }
      seenSessionIds.add(candidate.id);
      const bot = botsById.get(candidate.bot_id);
      const attn = attentionBySessionId.get(candidate.id);
      const activeRunStatus = candidate.active_run?.status;
      const state: CommandStageFormationState = attn
        ? 'needs_you'
        : activeRunStatus === 'running' || activeRunStatus === 'queued'
          ? 'running'
          : activeRunStatus === 'waiting_for_user'
            ? 'needs_you'
            : 'in_progress';
      tracks.push({
        id: `sess-child:${candidate.id}`,
        sessionId: candidate.id,
        botId: candidate.bot_id,
        botName: cleanBotName(
          bot?.name || candidate.bot_name || candidate.bot_id,
        ),
        botAvatar: bot?.avatar_ref ?? null,
        engineLabel: bot ? formatBotEngineModelLabel(bot) : null,
        description:
          candidate.title.trim() || candidate.last_message_preview || '',
        state,
        stateLabel: formatStateLabel(state, locale),
        depth: 2,
        pendingChildAsksCount: 0,
        pendingDeckTargetId: attn?.deckTargetId ?? null,
      });
    }
  };

  // Depth=1 显式委派摘要
  const directDelegations = delegationsBySessionId.get(parentSessionId) ?? [];
  for (const dlg of directDelegations) {
    if (dlg.session_id) seenSessionIds.add(dlg.session_id);
    const bot = botsById.get(dlg.bot_id);
    const attn = dlg.session_id
      ? attentionBySessionId.get(dlg.session_id)
      : undefined;
    const mapped = mapDelegationStatus(dlg.status);
    const pendingChildAsksCount = Math.max(
      0,
      dlg.pending_child_asks_count ?? 0,
    );
    // 已终态子任务保留 `done`，仅对非终态或挂起决策置为 `needs_you`
    const finalState: CommandStageFormationState =
      mapped.state === 'done' || mapped.state === 'cancelled'
        ? mapped.state
        : dlg.pending_decision || attn
          ? 'needs_you'
          : mapped.state;
    const pendingTarget = dlg.pending_decision?.inbox_item_id
      ? `inbox:${dlg.pending_decision.inbox_item_id}`
      : (attn?.deckTargetId ?? null);

    pushChildAndGrandchildren(
      dlg.session_id || null,
      {
        id: dlg.id,
        sessionId: dlg.session_id || null,
        botId: dlg.bot_id,
        botName: cleanBotName(bot?.name || dlg.bot_name || dlg.bot_id),
        botAvatar: bot?.avatar_ref ?? dlg.bot_avatar_ref ?? null,
        engineLabel: bot ? formatBotEngineModelLabel(bot) : null,
        description:
          dlg.current_activity?.trim() ||
          dlg.title.trim() ||
          dlg.brief?.trim() ||
          '',
        state: finalState,
        stateLabel: formatStateLabel(
          finalState,
          locale,
          finalState === 'running'
            ? formatSecondsDuration(dlg.elapsed_seconds)
            : null,
        ),
        pendingChildAsksCount,
        pendingDeckTargetId: pendingTarget,
      },
      1,
    );
  }

  // Depth=1 派生子会话补全（兜底未拉回 delegations 的父子会话）
  for (const candidate of sessions) {
    if (
      candidate.parent_session_id !== parentSessionId ||
      candidate.archived_at ||
      candidate.session_kind === 'btw' ||
      seenSessionIds.has(candidate.id)
    ) {
      continue;
    }
    seenSessionIds.add(candidate.id);
    const bot = botsById.get(candidate.bot_id);
    const attn = attentionBySessionId.get(candidate.id);
    const activeRunStatus = candidate.active_run?.status;
    const state: CommandStageFormationState = attn
      ? 'needs_you'
      : activeRunStatus === 'running' || activeRunStatus === 'queued'
        ? 'running'
        : activeRunStatus === 'waiting_for_user'
          ? 'needs_you'
          : 'in_progress';

    pushChildAndGrandchildren(
      candidate.id,
      {
        id: `sess-child:${candidate.id}`,
        sessionId: candidate.id,
        botId: candidate.bot_id,
        botName: cleanBotName(
          bot?.name || candidate.bot_name || candidate.bot_id,
        ),
        botAvatar: bot?.avatar_ref ?? null,
        engineLabel: bot ? formatBotEngineModelLabel(bot) : null,
        description:
          candidate.title.trim() || candidate.last_message_preview || '',
        state,
        stateLabel: formatStateLabel(state, locale),
        pendingChildAsksCount: 0,
        pendingDeckTargetId: attn?.deckTargetId ?? null,
      },
      1,
    );
  }

  return tracks;
}

/**
 * 推导编队工作项的诚实主状态：
 * - `cancelled` 严格为 `'cancelled'`（绝不误标为 `'done'`）；
 * - `done` 严格锁死为 `'done'`（即使 `pending_child_asks_count > 0` 也保持已完成并另挂琥珀微丸）；
 * - 仅凭真实 `bot.runtime_summary.active_run_count > 0` 或活跃运行子委派标为呼吸蓝点 `'running'`，
 *   无活跃进程时标为静态中性 `'in_progress'`。
 */
export function deriveFormationState(params: {
  readonly item: WorkItemView;
  readonly ownerBot: Pick<Bot, 'runtime_summary'> | undefined;
  readonly linkedSession: Session | undefined;
  readonly children: readonly CommandStageChildTrack[];
}): CommandStageFormationState {
  const { item, ownerBot, linkedSession, children } = params;
  if (item.status === 'cancelled') return 'cancelled';
  if (item.status === 'done') return 'done';
  if (item.status === 'needs_you') return 'needs_you';
  if (item.status === 'waiting') return 'waiting';

  const hasActiveOwnerRun =
    (ownerBot?.runtime_summary.active_run_count ?? 0) > 0;
  const hasActiveSessionRun =
    linkedSession?.active_run?.status === 'running' ||
    linkedSession?.active_run?.status === 'queued';
  const hasActiveChildRun = children.some((child) => child.state === 'running');

  if (linkedSession) {
    return hasActiveSessionRun || hasActiveChildRun ? 'running' : 'in_progress';
  }
  return hasActiveOwnerRun || hasActiveChildRun ? 'running' : 'in_progress';
}

/** 将扁平工作项、Bot、会话、委派与活跃端口装配为第二段编队流视图列表。 */
export function buildCommandStageFormations(params: {
  readonly workItems: readonly WorkItemView[];
  readonly botsById: ReadonlyMap<string, Bot>;
  readonly sessions: readonly Session[];
  readonly delegationsBySessionId: ReadonlyMap<
    string,
    readonly SessionDelegationView[]
  >;
  readonly portsByWorktreeId: ReadonlyMap<string, readonly ListeningPort[]>;
  readonly attentionItems: readonly AttentionItem[];
  readonly locale: Locale;
}): CommandStageFormation[] {
  const {
    workItems,
    botsById,
    sessions,
    delegationsBySessionId,
    portsByWorktreeId,
    attentionItems,
    locale,
  } = params;

  const sessionsById = new Map(sessions.map((s) => [s.id, s]));
  const attentionBySessionId = new Map<string, AttentionItem>();
  for (const attn of attentionItems) {
    if (attn.sessionId && !attentionBySessionId.has(attn.sessionId)) {
      attentionBySessionId.set(attn.sessionId, attn);
    }
  }

  const deduped: WorkItemView[] = [];
  const seen = new Set<string>();
  for (const item of workItems) {
    if (seen.has(item.id)) continue;
    seen.add(item.id);
    deduped.push(item);
  }

  const formations = deduped.map((item) => {
    const ownerBot = botsById.get(item.owner_bot_id);
    const linkedSession = item.session_id
      ? sessionsById.get(item.session_id)
      : undefined;
    const children = buildFormationChildTracks({
      parentSessionId: item.session_id,
      delegationsBySessionId,
      sessions,
      botsById,
      attentionBySessionId,
      locale,
    });
    const state = deriveFormationState({
      item,
      ownerBot,
      linkedSession,
      children,
    });
    const stateLabel = formatStateLabel(state, locale);
    const pendingChildAsksCount = Math.max(
      0,
      item.pending_child_asks_count ?? 0,
    );

    const worktreeId = item.worktree_id ?? linkedSession?.worktree_id ?? null;
    const activePorts = worktreeId
      ? (portsByWorktreeId.get(worktreeId) ?? [])
      : [];
    const primaryPort = activePorts[0] ?? null;

    const branch = item.worktree_branch ?? linkedSession?.branch ?? null;
    const prSnap = item.github_pr_snapshot ?? null;
    const diffLabel = prSnap
      ? `PR #${prSnap.number} · Branch Diff`
      : branch
        ? 'Branch Diff'
        : null;

    return {
      id: item.id,
      title: item.title.trim() || item.id,
      workItem: item,
      ownerBotId: item.owner_bot_id,
      ownerBotName: cleanBotName(
        ownerBot?.name || item.owner_bot_name || item.owner_bot_id,
      ),
      ownerBotAvatar: ownerBot?.avatar_ref ?? null,
      state,
      stateLabel,
      branch,
      updatedAt: item.updated_at,
      pendingChildAsksCount,
      previewPort: primaryPort?.port ?? null,
      previewUrl: primaryPort ? `http://127.0.0.1:${primaryPort.port}` : null,
      diffLabel,
      sessionId: item.session_id ?? null,
      children,
    };
  });

  const orderRank = (st: CommandStageFormationState): number => {
    switch (st) {
      case 'running':
        return 0;
      case 'needs_you':
        return 1;
      case 'in_progress':
        return 2;
      case 'waiting':
        return 3;
      case 'done':
        return 4;
      case 'cancelled':
        return 5;
    }
  };

  formations.sort((a, b) => {
    const rankDiff = orderRank(a.state) - orderRank(b.state);
    if (rankDiff !== 0) return rankDiff;
    return b.updatedAt.localeCompare(a.updatedAt);
  });

  return formations;
}

/** 按全局舞台分段 Tab 精确过滤编队列表（`done` 与 `cancelled` 严格分离）。 */
export function filterCommandStageFormations(
  formations: readonly CommandStageFormation[],
  filter: CommandStageFilter,
): CommandStageFormation[] {
  if (filter === 'all') return [...formations];
  if (filter === 'active') {
    return formations.filter(
      (f) => f.state !== 'done' && f.state !== 'cancelled',
    );
  }
  return formations.filter((f) => f.state === filter);
}

/** 统计 4 个分段 Tab 各自精确条数。 */
export function countCommandStageFilters(
  formations: readonly CommandStageFormation[],
): Record<CommandStageFilter, number> {
  let active = 0;
  let done = 0;
  let cancelled = 0;
  for (const f of formations) {
    if (f.state === 'done') done += 1;
    else if (f.state === 'cancelled') cancelled += 1;
    else active += 1;
  }
  return {
    all: formations.length,
    active,
    done,
    cancelled,
  };
}

/**
 * 构建第三段「待命专家席位」：
 * - 筛选当前无活跃推进任务且无实时运行进程的空闲非归档 Bot；
 * - 仅绑定真实有消息记录的最近活跃会话，彻底杜绝 0 消息「主对话 · 暂无消息」空占位卡；
 *   若无非空会话则 `targetSessionId = null`，点击直入干净新对话输入态。
 */
export function buildStandbySpecialistRoster(params: {
  readonly bots: readonly Bot[];
  readonly sessions: readonly Session[];
  readonly formations: readonly CommandStageFormation[];
}): CommandStageStandbyBot[] {
  const { bots, sessions, formations } = params;
  const activeBotIds = new Set<string>();
  for (const f of formations) {
    if (f.state === 'done' || f.state === 'cancelled') continue;
    activeBotIds.add(f.ownerBotId);
    for (const ch of f.children) {
      if (ch.state !== 'done' && ch.state !== 'cancelled') {
        activeBotIds.add(ch.botId);
      }
    }
  }

  const latestNonEmptySessionByBotId = new Map<string, Session>();
  for (const s of sessions) {
    if (!s.bot_id || s.archived_at || s.ephemeral || s.session_kind === 'btw') {
      continue;
    }
    const hasMessages =
      s.latest_seq > 0 || s.last_message_preview.trim().length > 0;
    if (!hasMessages) continue;
    const prev = latestNonEmptySessionByBotId.get(s.bot_id);
    if (!prev || s.updated_at > prev.updated_at) {
      latestNonEmptySessionByBotId.set(s.bot_id, s);
    }
  }

  const roster: CommandStageStandbyBot[] = [];
  for (const bot of bots) {
    if (bot.archived_at || bot.paused) continue;
    if (bot.runtime_summary.active_run_count > 0) continue;
    if (activeBotIds.has(bot.id)) continue;
    const recentSession = latestNonEmptySessionByBotId.get(bot.id) ?? null;
    roster.push({
      id: bot.id,
      name: cleanBotName(bot.name) || bot.id,
      avatar: bot.avatar_ref ?? null,
      modelLabel: formatBotEngineModelLabel(bot),
      targetSessionId: recentSession?.id ?? null,
    });
  }

  return roster;
}
