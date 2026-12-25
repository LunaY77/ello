import {
  isHarnessId,
  isReasoningEffort,
  type Bot,
  type ContextBreakdown,
  type HarnessId,
  type HarnessInfo,
  type Project,
  type ReasoningEffort,
  type Session,
  type SessionPermissionMode,
  type Worktree,
} from '@/lib/api';
import { DEFAULT_CONTEXT_MAX_TOKENS } from '@/lib/composer';

export interface DefaultSessionWorkspace {
  projectId: string | null;
  worktreeId: string | null;
}

/**
 * 解析新建 `project` 会话的默认工作区绑定（`project_id` + 主 `worktree_id`）：
 * 1. 若显式传入有效的 `preferredWorktreeId`，直接继承其 `project_id` 与 `worktree_id`；
 * 2. 若显式传入 `preferredProjectId`，匹配该项目的默认主 worktree（缺省取首个）；
 * 3. 若 Bot 自身已授权绑定项目（`bot.project_ids[0]`），绑定该项目及其主 worktree；
 * 4. 其余情况诚实返回 `{ projectId: null, worktreeId: null }`，绝不静默兜底伪造 `projects[0]`。
 */
export function resolveDefaultSessionWorkspace(params: {
  bot?: Pick<Bot, 'project_ids'> | null;
  worktrees: readonly Pick<Worktree, 'id' | 'project_id' | 'is_primary'>[];
  preferredProjectId?: string | null;
  preferredWorktreeId?: string | null;
}): DefaultSessionWorkspace {
  const { bot, worktrees, preferredProjectId, preferredWorktreeId } = params;

  const findPrimaryWorktreeId = (projectId: string): string | null => {
    const projectWts = worktrees.filter((wt) => wt.project_id === projectId);
    const primary = projectWts.find((wt) => wt.is_primary) ?? projectWts[0];
    return primary?.id ?? null;
  };

  if (preferredWorktreeId) {
    const matched = worktrees.find((wt) => wt.id === preferredWorktreeId);
    if (matched) {
      return { projectId: matched.project_id, worktreeId: matched.id };
    }
  }

  if (preferredProjectId) {
    return {
      projectId: preferredProjectId,
      worktreeId: findPrimaryWorktreeId(preferredProjectId),
    };
  }

  const botProjectId = bot?.project_ids[0] ?? null;
  if (botProjectId) {
    return {
      projectId: botProjectId,
      worktreeId: findPrimaryWorktreeId(botProjectId),
    };
  }

  return { projectId: null, worktreeId: null };
}

export interface ResolvedSessionContext {
  session: Session | null;
  bot: Bot | null;
  project: Project | null;
  worktreeId: string | null;
  isHome: boolean;
  engine: HarnessId;
  model: string;
  effort: ReasoningEffort;
  fast: boolean;
  perm: SessionPermissionMode;
  ctxTokens: number;
  ctxPrevTokens: number;
  ctxWindow: number;
  ctxBreakdown: ContextBreakdown | null;
}

const DEFAULT_ENGINE: HarnessId = 'claude';

function positiveFiniteInt(value: number | undefined | null): number | null {
  if (value === undefined || value === null || !Number.isFinite(value)) {
    return null;
  }
  const rounded = Math.round(value);
  return rounded > 0 ? rounded : null;
}

export interface ResolveSessionContextInput {
  session: Session | null | undefined;
  bots: readonly Bot[];
  projects: readonly Project[];
  harnesses: readonly HarnessInfo[];
  sessionId?: string | null;
  /** 尚未物化的草稿会话所属 Bot ID（优先于全局 `bots[0]` 回退）。 */
  botId?: string | null;
}

/** 从统一 Session + Bot + Project + Harness 能力解析会话上下文与有效模型配置。 */
export function resolveSessionContext({
  session,
  bots,
  projects,
  harnesses,
  sessionId,
  botId: explicitBotId,
}: ResolveSessionContextInput): ResolvedSessionContext {
  const effectiveSession = session ?? null;
  const homeBotId = sessionId?.startsWith('home-')
    ? sessionId.slice('home-'.length)
    : null;
  const botId =
    effectiveSession?.bot_id ??
    homeBotId ??
    explicitBotId ??
    bots[0]?.id ??
    null;
  const bot =
    (botId ? bots.find((item) => item.id === botId) : null) ?? bots[0] ?? null;
  const project = effectiveSession?.project_id
    ? (projects.find((item) => item.id === effectiveSession.project_id) ?? null)
    : null;
  const isHome =
    effectiveSession?.session_kind === 'home' || homeBotId !== null;

  const rawEngine =
    effectiveSession?.harness_id ?? bot?.default_harness_id ?? DEFAULT_ENGINE;
  const engine: HarnessId = isHarnessId(rawEngine) ? rawEngine : DEFAULT_ENGINE;

  const harnessInfo = harnesses.find((item) => item.harness_id === engine);
  const harnessModelIds = harnessInfo?.models.map((m) => m.model_id) ?? [];

  const effModel = effectiveSession?.effective_config.model ?? null;
  const botModel = bot?.default_model ?? null;
  const model =
    (effModel &&
    (harnessModelIds.length === 0 || harnessModelIds.includes(effModel))
      ? effModel
      : null) ??
    botModel ??
    harnessModelIds[0] ??
    '';

  const rawEffort =
    effectiveSession?.effective_config.effort ??
    bot?.default_effort ??
    'medium';
  const effort: ReasoningEffort = isReasoningEffort(rawEffort)
    ? rawEffort
    : 'medium';

  const fast =
    effectiveSession?.effective_config.fast ?? bot?.default_fast ?? false;

  const perm: SessionPermissionMode =
    effectiveSession?.effective_config.permission_mode ??
    (bot && bot.default_permission_mode !== 'inherit'
      ? bot.default_permission_mode
      : 'ask');

  const botModelForHarness =
    !bot?.default_harness_id || bot.default_harness_id === engine
      ? botModel
      : null;
  const modelSpec =
    (model
      ? harnessInfo?.models.find((m) => m.model_id === model)
      : undefined) ??
    (botModelForHarness
      ? harnessInfo?.models.find((m) => m.model_id === botModelForHarness)
      : undefined) ??
    harnessInfo?.models[0];
  // 与 PromptContextTab 共享同一口径：优先采用模型目录真实 context_window，其次采用会话正数上限，最后兜底默认上限
  const ctxWindow =
    positiveFiniteInt(modelSpec?.context_window) ??
    positiveFiniteInt(effectiveSession?.context.window) ??
    DEFAULT_CONTEXT_MAX_TOKENS;

  return {
    session: effectiveSession,
    bot,
    project,
    worktreeId: effectiveSession?.worktree_id ?? null,
    isHome,
    engine,
    model,
    effort,
    fast,
    perm,
    ctxTokens: effectiveSession?.context.tokens ?? 0,
    ctxPrevTokens: effectiveSession?.context.prev_tokens ?? 0,
    ctxWindow,
    ctxBreakdown: effectiveSession?.context.breakdown ?? null,
  };
}

/** 取文件路径的基名。 */
export function baseName(path: string): string {
  const parts = path.split('/');
  return parts[parts.length - 1] || path;
}
