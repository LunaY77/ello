import {
  HARNESSES,
  type HarnessId,
  type ReasoningEffort,
  type SessionPermissionMode,
  type SessionWorkbenchMeta,
  type WorkbenchBot,
  type WorkbenchProject,
  type WorkbenchSnapshot,
} from '@/lib/api';

export interface ResolvedSessionContext {
  meta: SessionWorkbenchMeta | null;
  bot: WorkbenchBot | null;
  project: WorkbenchProject | null;
  isHome: boolean;
  engine: HarnessId;
  model: string;
  effort: ReasoningEffort;
  fast: boolean;
  perm: SessionPermissionMode;
  ctxTokens: number;
  ctxPrevTokens: number;
}

const DEFAULT_ENGINE: HarnessId = 'claude';
const DEFAULT_CTX_TOKENS = 52.8;
const DEFAULT_CTX_PREV_TOKENS = 47.5;

/** 从工作台快照解析会话归属的 Bot、项目、Harness 作用域模型、权限与上下文统计。 */
export function resolveSessionContext(
  workbench: WorkbenchSnapshot | null,
  sessionId: string | null,
): ResolvedSessionContext {
  const meta =
    sessionId && workbench ? (workbench.sessionMeta[sessionId] ?? null) : null;
  const homeBotId = sessionId?.startsWith('home-')
    ? sessionId.slice('home-'.length)
    : null;
  const botId = meta?.botId ?? homeBotId ?? workbench?.bots[0]?.id ?? null;
  const bot =
    (botId ? workbench?.bots.find((item) => item.id === botId) : null) ??
    workbench?.bots[0] ??
    null;
  const project =
    meta?.projectId && workbench
      ? (workbench.projects.find((item) => item.id === meta.projectId) ?? null)
      : null;
  const isHome = meta?.isHome === true || homeBotId !== null;
  const engine: HarnessId = bot?.engine ?? DEFAULT_ENGINE;
  const harnessModels = HARNESSES[engine].models;
  const modelValid = Boolean(meta?.model && harnessModels.includes(meta.model));
  const model =
    modelValid && meta?.model
      ? meta.model
      : (bot?.model ?? harnessModels[0] ?? '');
  const effort: ReasoningEffort =
    modelValid && meta?.effort ? meta.effort : (bot?.effort ?? 'medium');
  const fast =
    modelValid && meta?.fast !== undefined ? meta.fast : (bot?.fast ?? false);
  const perm: SessionPermissionMode =
    meta?.perm ?? (bot && bot.perm !== 'inherit' ? bot.perm : 'default');
  return {
    meta,
    bot,
    project,
    isHome,
    engine,
    model,
    effort,
    fast,
    perm,
    ctxTokens: meta?.ctxTokens ?? DEFAULT_CTX_TOKENS,
    ctxPrevTokens: meta?.ctxPrevTokens ?? DEFAULT_CTX_PREV_TOKENS,
  };
}

/** 取文件路径的基名。 */
export function baseName(path: string): string {
  const parts = path.split('/');
  return parts[parts.length - 1] || path;
}
