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
} from '@/lib/api';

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
const DEFAULT_CTX_WINDOW = 200_000;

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

  const modelSpec = harnessInfo?.models.find((m) => m.model_id === model);
  const ctxWindow =
    effectiveSession?.context.window && effectiveSession.context.window > 0
      ? effectiveSession.context.window
      : (modelSpec?.context_window ?? DEFAULT_CTX_WINDOW);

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
