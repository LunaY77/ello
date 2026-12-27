import {
  countDocumentLines,
  formatPureBotName,
  normalizeEffortToStop,
} from '../components/bot-config-helpers';
import type {
  BotConfigBrandIconKind,
  BotConfigConnectionState,
  BotConfigConnectorItem,
  BotConfigEffortLevel,
  BotConfigEffortStop,
  BotConfigFolderOption,
  BotConfigHarnessOption,
  BotConfigMemoryFact,
  BotConfigModelOption,
  BotConfigProfile,
  BotConfigProfilePatch,
  BotConfigProjectAccessRole,
  BotConfigProjectItem,
  BotConfigProjectMemory,
  BotConfigSkillItem,
  BotConfigSkillSource,
  BotConfigTopicNote,
  BotConfigTransferOption,
} from '../components/bot-config-types';

import {
  ApiError,
  isReasoningEffort,
  type Bot,
  type BotDetail,
  type BotFolderView,
  type Connector,
  type GitHubConnectorPolicy,
  type GitHubConnectorStatusView,
  type HarnessInfo,
  type MemoryTopicDetail,
  type MemoryTopicItem,
  type ModelCapability,
  type Project,
  type SkillDescriptor,
  type UpdateBotInput,
} from '@/lib/api';
import type { LocalizedText } from '@/lib/i18n';

/**
 * GitHub 策略托管虚拟连接器标识：当数据库尚未落盘 `kind === "github"` 连接器行、
 * 但控制面默认策略 `GET /v1/connectors/github/policy` 已处于 `mode: "all"` 时使用。
 */
export const GITHUB_POLICY_VIRTUAL_CONNECTOR_ID = '__github_policy__';

/** 删除 Bot 时「不移交未完成任务、保留历史会话只读（`allow_orphan_archive=true`）」选项值。 */
export const KEEP_READONLY_TRANSFER_ID = '__orphan__';

/** 主题笔记合法 slug 校验正则（1–64 位，与后端 Go `ValidateTopicName` 保持 1:1 一致）。 */
export const TOPIC_SLUG_RE = /^[a-z0-9][a-z0-9_-]{0,63}$/;

/** 后端 Go `ValidateTopicName` 与 Windows 设备名禁止的主题保留字集合（全小写匹配）。 */
export const RESERVED_TOPIC_NAMES: ReadonlySet<string> = new Set([
  'memory',
  'soul',
  'index',
  'inferred',
  'snapshots',
  'con',
  'prn',
  'aux',
  'nul',
  'com1',
  'com2',
  'com3',
  'com4',
  'com5',
  'com6',
  'com7',
  'com8',
  'com9',
  'lpt1',
  'lpt2',
  'lpt3',
  'lpt4',
  'lpt5',
  'lpt6',
  'lpt7',
  'lpt8',
  'lpt9',
]);

/** 主题文件名校验结果。 */
export type TopicSlugValidationResult =
  | { readonly ok: true; readonly slug: string }
  | { readonly ok: false; readonly reason: 'pattern' | 'reserved' };

/**
 * 校验并规范化主题笔记 slug（1:1 对齐后端 Go `ValidateTopicName`）：
 * 剥离可选 `.md` 后缀并转小写，校验 1–64 位 `[a-z0-9][a-z0-9_-]{0,63}` 且排除保留字及 Windows 设备名。
 */
export function validateMemoryTopicSlug(
  rawSlug: string,
): TopicSlugValidationResult {
  const slug = stripMdSuffix(rawSlug).toLowerCase();
  if (!TOPIC_SLUG_RE.test(slug)) {
    return { ok: false, reason: 'pattern' };
  }
  if (RESERVED_TOPIC_NAMES.has(slug)) {
    return { ok: false, reason: 'reserved' };
  }
  return { ok: true, slug };
}

/** 本地头像上传最大字节数（2 MiB）。 */
export const MAX_AVATAR_BYTES = 2 * 1024 * 1024;

/** 头像上传允许的安全位图 MIME 白名单（显式拒绝 `image/svg+xml` 与空 MIME）。 */
export const ALLOWED_AVATAR_MIME_TYPES: ReadonlySet<string> = new Set([
  'image/png',
  'image/jpeg',
  'image/webp',
  'image/gif',
]);

/** `<input type="file" accept=...>` 严格收窄的安全位图白名单属性。 */
export const AVATAR_ACCEPT_ATTR = 'image/png,image/jpeg,image/webp,image/gif';

const MAX_AVATAR_DATA_URL_CHARS = Math.ceil((MAX_AVATAR_BYTES * 4) / 3) + 64;
const PRESET_AVATAR_RE = /^preset:[a-z0-9][a-z0-9_-]{0,63}$/i;
const SAFE_RASTER_DATA_URL_RE =
  /^data:image\/(?:png|jpeg|webp|gif);base64,[A-Za-z0-9+/]+={0,2}$/i;
const SAFE_RELATIVE_RASTER_PATH_RE =
  /^\/(?!\/)[A-Za-z0-9._/-]+\.(?:png|jpe?g|webp|gif)$/i;
const LOOPBACK_HOSTS = new Set(['localhost', '127.0.0.1', '[::1]']);

function hasControlChar(value: string): boolean {
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i);
    if (code <= 0x1f || code === 0x7f) {
      return true;
    }
  }
  return false;
}

/** 判断上传文件 MIME 类型是否属于安全位图白名单（显式拒绝空类型与 SVG）。 */
export function isAllowedAvatarMime(mime: string | null | undefined): boolean {
  if (!mime) return false;
  return ALLOWED_AVATAR_MIME_TYPES.has(mime.trim().toLowerCase());
}

/**
 * 清洗并验证 Bot `avatar_ref` 载荷，防御 SVG XSS / `javascript:` / 公网明文 HTTP 注入：
 * 仅放行受控预设键（`preset:*`）、安全位图 Base64 DataURL（png/jpeg/webp/gif）、
 * 无凭据的 `https://` 或本机回环 `http://` URL、以及安全站内位图相对路径。
 */
export function sanitizeBotAvatarRef(
  avatarRef: string | null | undefined,
): string | null {
  if (!avatarRef) return null;
  const trimmed = avatarRef.trim();
  if (!trimmed || hasControlChar(trimmed)) return null;

  if (PRESET_AVATAR_RE.test(trimmed)) {
    return trimmed;
  }

  if (
    trimmed.length <= MAX_AVATAR_DATA_URL_CHARS &&
    SAFE_RASTER_DATA_URL_RE.test(trimmed)
  ) {
    return trimmed;
  }

  if (
    SAFE_RELATIVE_RASTER_PATH_RE.test(trimmed) &&
    !trimmed.includes('..') &&
    !trimmed.includes('\\') &&
    !trimmed.includes(':')
  ) {
    return trimmed;
  }

  try {
    const parsed = new URL(trimmed);
    if (parsed.username || parsed.password) return null;
    if (parsed.protocol === 'https:') {
      return trimmed;
    }
    if (
      parsed.protocol === 'http:' &&
      LOOPBACK_HOSTS.has(parsed.hostname.toLowerCase())
    ) {
      return trimmed;
    }
  } catch {
    // 非法 URL 统一降级为 null，由渲染层回退至确定性内置预设头像
  }

  return null;
}

const RETRYABLE_BOT_REVISION_CONFLICT_CODES = new Set([
  'common.revision_conflict',
]);

/**
 * 精准判断 `PATCH /v1/bots/{id}` 返回的 409 是否属于可单次自愈重试的乐观锁版本冲突：
 * - 放行 `common.revision_conflict` 或无细分码且 `retryable: true` 的 409；
 * - 严格排除 `common.conflict` / `common.idempotency_conflict` 等非版本业务冲突 409，杜绝盲目重放。
 */
export function isRetryableBotRevisionConflict(err: unknown): boolean {
  if (!(err instanceof ApiError) || err.status !== 409) {
    return false;
  }
  if (RETRYABLE_BOT_REVISION_CONFLICT_CODES.has(err.code)) {
    return true;
  }
  if (err.code) {
    return false;
  }
  return err.retryable;
}

const KNOWN_SKILL_PREFIXES = new Set([
  'builtin',
  'bundled',
  'project',
  'personal',
  'bot',
  'plugin',
]);

const DEFAULT_MODEL_EFFORT_STOPS: readonly BotConfigEffortStop[] = [
  'low',
  'medium',
  'high',
];

const HARNESS_DISPLAY_NAMES: Readonly<Record<string, string>> = {
  claude: 'Claude Code',
  agy: 'Antigravity',
  codex: 'Codex',
  opencode: 'OpenCode',
  native: 'Ello Native',
  'gemini-cli': 'Gemini CLI',
  'cursor-cli': 'Cursor CLI',
  cline: 'Cline',
  aider: 'Aider',
};

const HARNESS_BRAND_ICONS: Readonly<Record<string, BotConfigBrandIconKind>> = {
  claude: 'claude',
  agy: 'agy',
  codex: 'codex',
  opencode: 'opencode',
  native: 'native',
  'gemini-cli': 'gemini-cli',
  'cursor-cli': 'cursor-cli',
  cline: 'cline',
  aider: 'aider',
};

/** `MEMORY.md` 单条事实解析结果（附带原始行内容与行号，供无损遗忘与 6s 撤销回写）。 */
export interface ParsedMemoryFactEntry {
  readonly fact: BotConfigMemoryFact;
  readonly rawLine: string;
  readonly lineIndex: number;
}

/** 将 Go 后端 `BotView` / `BotDetailView` 映射为 `BotConfigView` 展示档案。 */
export function mapBotToConfigProfile(
  bot: Bot | BotDetail,
  counts?: { readonly chatsCount?: number; readonly itemsCount?: number },
): BotConfigProfile {
  const defaultEffort: BotConfigEffortLevel = isReasoningEffort(
    bot.default_effort,
  )
    ? bot.default_effort
    : 'medium';

  return {
    id: bot.id,
    name: formatPureBotName(bot.name, bot.id),
    role: bot.role,
    avatarRef: sanitizeBotAvatarRef(bot.avatar_ref),
    folderId: bot.folder_id ?? null,
    paused: bot.paused || !bot.enabled,
    muted: bot.muted,
    notifyPrefs: {
      ask: bot.notify_prefs.ask,
      done: bot.notify_prefs.done,
      fail: bot.notify_prefs.fail,
    },
    defaultHarnessId: bot.default_harness_id,
    defaultModel: bot.default_model ?? '',
    defaultEffort,
    defaultFast: bot.default_fast,
    fallbackModel: bot.fallback_model ?? null,
    defaultPermissionMode: bot.default_permission_mode,
    computerTarget: bot.computer_target,
    whoCanAsk: bot.who_can_ask,
    chatsCount: counts?.chatsCount ?? bot.runtime_summary.session_count,
    itemsCount: counts?.itemsCount,
  };
}

/** 合并同批次局部更新补丁（保证嵌套 `notifyPrefs` 与显式 `null` 字段无损保留）。 */
export function mergeProfilePatch(
  base: BotConfigProfilePatch,
  next: BotConfigProfilePatch,
): BotConfigProfilePatch {
  return {
    ...base,
    ...next,
    ...(base.notifyPrefs || next.notifyPrefs
      ? {
          notifyPrefs: {
            ask: next.notifyPrefs?.ask ?? base.notifyPrefs?.ask ?? true,
            done: next.notifyPrefs?.done ?? base.notifyPrefs?.done ?? true,
            fail: next.notifyPrefs?.fail ?? base.notifyPrefs?.fail ?? true,
          },
        }
      : {}),
  };
}

/** 将前端局部更新补丁转换为 `PATCH /v1/bots/{id}` 强类型载荷（不含 `expected_revision`）。 */
export function mapProfilePatchToUpdateBotInput(
  patch: BotConfigProfilePatch,
): Omit<UpdateBotInput, 'expected_revision'> {
  const out: Omit<UpdateBotInput, 'expected_revision'> = {};

  if ('name' in patch && patch.name !== undefined) {
    out.name = formatPureBotName(patch.name, '');
  }
  if ('role' in patch && patch.role !== undefined) {
    out.role = patch.role;
  }
  if ('avatarRef' in patch) {
    out.avatar_ref = sanitizeBotAvatarRef(patch.avatarRef);
  }
  if ('folderId' in patch) {
    out.folder_id = patch.folderId ?? null;
  }
  if ('paused' in patch && patch.paused !== undefined) {
    out.paused = patch.paused;
    out.enabled = !patch.paused;
  }
  if ('muted' in patch && patch.muted !== undefined) {
    out.muted = patch.muted;
  }
  if ('notifyPrefs' in patch && patch.notifyPrefs !== undefined) {
    out.notify_prefs = {
      ask: patch.notifyPrefs.ask,
      done: patch.notifyPrefs.done,
      fail: patch.notifyPrefs.fail,
    };
  }
  if ('defaultHarnessId' in patch && patch.defaultHarnessId !== undefined) {
    out.default_harness_id = patch.defaultHarnessId;
  }
  if ('defaultModel' in patch && patch.defaultModel !== undefined) {
    out.default_model = patch.defaultModel || null;
  }
  if ('defaultEffort' in patch && patch.defaultEffort !== undefined) {
    out.default_effort = patch.defaultEffort;
  }
  if ('defaultFast' in patch && patch.defaultFast !== undefined) {
    out.default_fast = patch.defaultFast;
  }
  if ('fallbackModel' in patch) {
    out.fallback_model = patch.fallbackModel ?? null;
  }
  if (
    'defaultPermissionMode' in patch &&
    patch.defaultPermissionMode !== undefined
  ) {
    out.default_permission_mode = patch.defaultPermissionMode;
  }
  if ('computerTarget' in patch && patch.computerTarget !== undefined) {
    out.computer_target = patch.computerTarget;
  }
  if ('whoCanAsk' in patch && patch.whoCanAsk !== undefined) {
    out.who_can_ask = patch.whoCanAsk;
  }

  return out;
}

/** 将 `GET /v1/bot-folders` 结果映射为分组下拉选项（末尾固定附带「未分组」）。 */
export function mapBotFoldersToOptions(
  folders: readonly BotFolderView[],
): readonly BotConfigFolderOption[] {
  const sorted = [...folders].sort((a, b) => a.position - b.position);
  return [
    ...sorted.map((folder) => ({
      id: folder.id,
      name: folder.name,
    })),
    {
      id: '',
      name: { zh: '未分组', en: 'Ungrouped' },
    },
  ];
}

/** 生成删除 Bot 时的任务移交候选列表（其余活跃 Bot + 不移交只读归档项）。 */
export function buildTransferTargetOptions(
  allBots: readonly Bot[],
  currentBotId: string,
): readonly BotConfigTransferOption[] {
  const others = allBots
    .filter((item) => item.id !== currentBotId && !item.archived_at)
    .map((item) => {
      const pure = formatPureBotName(item.name, item.id);
      return {
        id: item.id,
        label: {
          zh: `移交进行中任务至：${pure}`,
          en: `Transfer open items to: ${pure}`,
        },
      };
    });

  return [
    ...others,
    {
      id: KEEP_READONLY_TRANSFER_ID,
      label: {
        zh: '不移交，保留历史会话只读',
        en: 'Do not transfer, keep sessions read-only',
      },
    },
  ];
}

function resolveHarnessDisplayName(harnessId: string): string {
  return HARNESS_DISPLAY_NAMES[harnessId] ?? harnessId;
}

function resolveHarnessIconKind(harnessId: string): BotConfigBrandIconKind {
  return HARNESS_BRAND_ICONS[harnessId] ?? 'native';
}

/** 将 `GET /v1/harnesses` 实时探测结果映射为执行引擎选择器选项。 */
export function mapHarnessesToConfigOptions(
  harnesses: readonly HarnessInfo[],
  currentHarnessId?: string,
): readonly BotConfigHarnessOption[] {
  const out: BotConfigHarnessOption[] = harnesses.map((h) => ({
    id: h.harness_id,
    name: resolveHarnessDisplayName(h.harness_id),
    installed: h.installed,
    healthy: h.healthy,
    cliVersion: h.cli_version ?? null,
    builtIn: h.harness_id === 'native',
    modelCount: h.models.length,
    iconKind: resolveHarnessIconKind(h.harness_id),
  }));

  if (currentHarnessId && !out.some((item) => item.id === currentHarnessId)) {
    out.unshift({
      id: currentHarnessId,
      name: resolveHarnessDisplayName(currentHarnessId),
      installed: true,
      healthy: true,
      cliVersion: null,
      builtIn: currentHarnessId === 'native',
      modelCount: 0,
      iconKind: resolveHarnessIconKind(currentHarnessId),
    });
  }

  return out;
}

/** 格式化模型上下文窗口长度（如 `1000000 -> "1M"`、`200000 -> "200K"`）。 */
export function formatContextWindowLabel(contextWindow: number): string {
  if (!Number.isFinite(contextWindow) || contextWindow <= 0) return '—';
  if (contextWindow >= 1_000_000) {
    const millions = contextWindow / 1_000_000;
    const rounded = Number.isInteger(millions)
      ? String(millions)
      : millions.toFixed(1).replace(/\.0$/, '');
    return `${rounded}M`;
  }
  if (contextWindow >= 1_000) {
    return `${Math.round(contextWindow / 1_000)}K`;
  }
  return String(contextWindow);
}

interface ProviderMeta {
  readonly provider: string;
  readonly providerShort: string;
  readonly iconKind: BotConfigBrandIconKind;
}

/** 根据模型 ID、路由分组与来源 Harness 推断标准供应商分组与官方品牌图标。 */
export function inferModelProviderMeta(
  modelId: string,
  routingGroup?: string | null,
  harnessId?: string,
): ProviderMeta {
  const lower = modelId.trim().toLowerCase();

  if (lower.includes('claude') || lower.startsWith('anthropic/')) {
    return {
      provider: 'Anthropic',
      providerShort: 'Anthropic',
      iconKind: 'claude',
    };
  }
  if (
    lower.startsWith('gpt-') ||
    lower.startsWith('openai/') ||
    lower.includes('codex') ||
    /^o[134](?:-|$)/.test(lower)
  ) {
    return {
      provider: 'OpenAI',
      providerShort: 'OpenAI',
      iconKind: 'codex',
    };
  }
  if (
    lower.includes('gemini') ||
    lower.startsWith('google/') ||
    lower.startsWith('agy/')
  ) {
    return {
      provider: 'Google',
      providerShort: 'Google',
      iconKind: 'agy',
    };
  }
  if (lower.includes('kimi') || lower.includes('moonshot')) {
    return {
      provider: 'Moonshot (Kimi)',
      providerShort: 'Kimi',
      iconKind: 'kimi',
    };
  }
  if (
    lower.startsWith('glm') ||
    lower.includes('/glm') ||
    lower.startsWith('zai/') ||
    lower.includes('zhipu')
  ) {
    return {
      provider: 'Zhipu (GLM)',
      providerShort: 'Zhipu',
      iconKind: 'zhipu',
    };
  }
  if (lower.includes('deepseek')) {
    return {
      provider: 'DeepSeek',
      providerShort: 'DeepSeek',
      iconKind: 'deepseek',
    };
  }
  if (lower.includes('qwen') || lower.startsWith('dashscope/')) {
    return {
      provider: 'Alibaba (Qwen)',
      providerShort: 'Qwen',
      iconKind: 'qwen',
    };
  }
  if (lower.includes('minimax')) {
    return {
      provider: 'MiniMax',
      providerShort: 'MiniMax',
      iconKind: 'minimax',
    };
  }

  const groupLabel = routingGroup?.trim();
  if (groupLabel) {
    return {
      provider: groupLabel,
      providerShort: groupLabel,
      iconKind: resolveHarnessIconKind(harnessId ?? 'native'),
    };
  }

  const fallbackName = harnessId
    ? resolveHarnessDisplayName(harnessId)
    : 'Ello Native';
  return {
    provider: fallbackName,
    providerShort: fallbackName,
    iconKind: resolveHarnessIconKind(harnessId ?? 'native'),
  };
}

function normalizeModelEffortStops(
  levels: readonly ModelCapability['effort_levels'][number][],
): readonly BotConfigEffortStop[] {
  const unique = new Set<BotConfigEffortStop>();
  for (const level of levels) {
    unique.add(normalizeEffortToStop(level));
  }
  return unique.size > 0 ? Array.from(unique) : DEFAULT_MODEL_EFFORT_STOPS;
}

/**
 * 将动态探测的 `GET /v1/harnesses` 模型目录去重聚合并映射为 `BotConfigModelOption[]`。
 * 同步保留多引擎 `harnessIds` 归属，并把 Bot 当前选用的主模型/备用模型置入「最近使用」。
 */
export function mapHarnessesToModelOptions(
  harnesses: readonly HarnessInfo[],
  bot?: Pick<
    Bot,
    'default_harness_id' | 'default_model' | 'fallback_model'
  > | null,
): readonly BotConfigModelOption[] {
  const activeIds = new Set<string>();
  if (bot?.default_model) activeIds.add(bot.default_model);
  if (bot?.fallback_model) activeIds.add(bot.fallback_model);

  const byId = new Map<
    string,
    {
      option: Omit<BotConfigModelOption, 'harnessIds'>;
      harnessIds: Set<string>;
    }
  >();

  for (const harness of harnesses) {
    for (const model of harness.models) {
      if (!model.available && !activeIds.has(model.model_id)) {
        continue;
      }
      const existing = byId.get(model.model_id);
      if (existing) {
        existing.harnessIds.add(harness.harness_id);
        continue;
      }
      const meta = inferModelProviderMeta(
        model.model_id,
        model.routing_group,
        harness.harness_id,
      );
      byId.set(model.model_id, {
        option: {
          id: model.model_id,
          displayName: model.display_name || model.model_id,
          provider: meta.provider,
          providerShort: meta.providerShort,
          iconKind: meta.iconKind,
          contextWindowLabel: formatContextWindowLabel(model.context_window),
          recent: activeIds.has(model.model_id),
          fast: model.fast,
          effortLevels: normalizeModelEffortStops(model.effort_levels),
        },
        harnessIds: new Set([harness.harness_id]),
      });
    }
  }

  // 若 Bot 已配置主模型或备用模型尚未出现在动态目录中，补充合成条目以免触发器空白
  const ensureModelPresent = (
    modelId: string | null | undefined,
    harnessId?: string,
  ) => {
    const clean = modelId?.trim();
    if (!clean || byId.has(clean)) return;
    const meta = inferModelProviderMeta(clean, null, harnessId);
    byId.set(clean, {
      option: {
        id: clean,
        displayName: clean,
        provider: meta.provider,
        providerShort: meta.providerShort,
        iconKind: meta.iconKind,
        contextWindowLabel: '—',
        recent: true,
        fast: false,
        effortLevels: DEFAULT_MODEL_EFFORT_STOPS,
      },
      harnessIds: new Set(harnessId ? [harnessId] : []),
    });
  };

  ensureModelPresent(bot?.default_model, bot?.default_harness_id);
  ensureModelPresent(bot?.fallback_model);

  return Array.from(byId.values()).map(({ option, harnessIds }) => ({
    ...option,
    ...(harnessIds.size > 0 ? { harnessIds: Array.from(harnessIds) } : {}),
  }));
}

/** 将全局项目列表与 Bot 项目授权列表融合为工作目录授权项。 */
export function mapProjectsToConfigItems(
  projects: readonly Project[],
  bot?: Pick<Bot, 'project_ids' | 'projects'> | null,
): readonly BotConfigProjectItem[] {
  const grantByProjectId = new Map<string, BotConfigProjectAccessRole>();
  if (bot) {
    for (const grant of bot.projects) {
      grantByProjectId.set(grant.project_id, grant.access_role);
    }
    for (const pid of bot.project_ids) {
      if (!grantByProjectId.has(pid)) {
        grantByProjectId.set(pid, 'member');
      }
    }
  }

  return projects.map((proj) => {
    const role = grantByProjectId.get(proj.id);
    return {
      id: proj.id,
      name: proj.name,
      rootPath: proj.root_path,
      linked: role !== undefined,
      accessRole: role ?? 'member',
    };
  });
}

function formatGitHubTransportSummary(
  ghConn: Connector | undefined,
  ghStatus: GitHubConnectorStatusView | null,
): string | LocalizedText {
  if (ghStatus && ghStatus.ok && !ghStatus.error) {
    const authLabel =
      ghStatus.auth_mode === 'gh_cli'
        ? 'gh CLI'
        : ghStatus.auth_mode === 'pat'
          ? 'PAT'
          : 'GitHub App';
    if (ghStatus.active_user) {
      return `${authLabel} · @${ghStatus.active_user} (${ghStatus.host})`;
    }
    return `${authLabel} · ${ghStatus.host}`;
  }
  if (ghConn) {
    return ghConn.transport_mode === 'reverse'
      ? {
          zh: 'Webhook + ETag 对账',
          en: 'Webhook + ETag reconcile',
        }
      : {
          zh: 'ETag 304 轮询',
          en: 'ETag 304 polling',
        };
  }
  return {
    zh: 'gh CLI 策略托管',
    en: 'gh CLI policy',
  };
}

function resolveGitHubConnectionState(
  ghConn: Connector | undefined,
  ghStatus: GitHubConnectorStatusView | null,
  ghPolicy: GitHubConnectorPolicy | null,
): BotConfigConnectionState {
  const statusAuthReady =
    Boolean(ghStatus?.ok) &&
    !ghStatus?.error &&
    (ghStatus?.auth_mode === 'gh_cli' || Boolean(ghStatus?.active_user));

  if (ghConn) {
    if (ghConn.connection_state === 'connected') return 'connected';
    if (ghConn.connection_state !== 'connecting' && statusAuthReady) {
      return 'connected';
    }
    // GitHub 策略为独立 CLI 代理通道：当控制面已有策略且状态未显式报错时允许切换策略开关
    if (ghStatus === null && ghPolicy !== null) {
      return 'connected';
    }
    return ghConn.connection_state;
  }

  return ghPolicy !== null ? 'connected' : 'disconnected';
}

/**
 * 组装本 Bot 可见的连接器授权列表（严格仅 `GitHub` 与 `飞书 (Feishu)` 2 类）：
 * - GitHub：融合 `GET /v1/connectors` + `GET /v1/connectors/{cid}/github/status` + `GET /v1/connectors/github/policy`；
 *   即使数据库尚未存在 `kind === "github"` 连接器行，只要策略接口可用即展示策略托管 GitHub 行（默认 `mode: "all"`）。
 * - 飞书：直接读取 `GET /v1/connectors` 中 `kind === "feishu"` 行及其 `allowed_bot_ids`。
 */
export function buildBotConfigConnectors(params: {
  readonly botId: string;
  readonly connectors: readonly Connector[];
  readonly githubPolicy: GitHubConnectorPolicy | null;
  readonly githubStatus: GitHubConnectorStatusView | null;
}): readonly BotConfigConnectorItem[] {
  const { botId, connectors, githubPolicy, githubStatus } = params;
  const out: BotConfigConnectorItem[] = [];

  const ghConn = connectors.find((c) => c.kind === 'github');
  if (ghConn || githubPolicy !== null) {
    const allowed =
      githubPolicy !== null
        ? githubPolicy.mode === 'all' ||
          githubPolicy.allowed_bot_ids.includes(botId)
        : Boolean(ghConn?.allowed_bot_ids.includes(botId));

    out.push({
      id: ghConn?.id ?? GITHUB_POLICY_VIRTUAL_CONNECTOR_ID,
      kind: 'github',
      name: ghConn?.name || 'GitHub',
      connectionState: resolveGitHubConnectionState(
        ghConn,
        githubStatus,
        githubPolicy,
      ),
      transportSummary: formatGitHubTransportSummary(ghConn, githubStatus),
      allowed,
    });
  }

  const feishuConnectors = connectors.filter((c) => c.kind === 'feishu');
  for (const conn of feishuConnectors) {
    out.push({
      id: conn.id,
      kind: 'feishu',
      name: conn.name || { zh: '飞书', en: 'Feishu' },
      connectionState: conn.connection_state,
      transportSummary: conn.app_id
        ? {
            zh: `长连接 · ${conn.app_id}`,
            en: `Long connection · ${conn.app_id}`,
          }
        : {
            zh: '长连接 · 事件订阅',
            en: 'Long connection · Events',
          },
      allowed: conn.allowed_bot_ids.includes(botId),
    });
  }

  return out;
}

/**
 * 计算单 Bot 切换 GitHub 授权后的目标 `GitHubConnectorPolicy`（严格对齐 Go 后端双模式契约）：
 * - 当当前为 `mode: "all"` 且用户关闭本 Bot 时：转换为 `mode: "allowlist"`，包含除当前 Bot 外的全部其余未归档 Bot；
 * - 当当前为 `mode: "allowlist"` 时：按开关方向精确增删当前 Bot ID；
 * - 绝不对 GitHub 路径盲调 `DELETE /v1/connectors/{cid}/bot-acl/{bot_id}`。
 */
export function computeNextGitHubPolicy(
  currentPolicy: GitHubConnectorPolicy | null,
  targetBotId: string,
  nextAllowed: boolean,
  allBots: readonly Bot[],
): GitHubConnectorPolicy {
  const mode = currentPolicy?.mode ?? 'all';
  const existingAllowed = currentPolicy?.allowed_bot_ids ?? [];

  if (!nextAllowed) {
    if (mode === 'all') {
      const otherActiveBotIds = Array.from(
        new Set(
          allBots
            .filter((b) => b.id !== targetBotId && !b.archived_at)
            .map((b) => b.id),
        ),
      );
      return {
        mode: 'allowlist',
        allowed_bot_ids: otherActiveBotIds,
      };
    }
    return {
      mode: 'allowlist',
      allowed_bot_ids: existingAllowed.filter((id) => id !== targetBotId),
    };
  }

  if (mode === 'all') {
    return {
      mode: 'all',
      allowed_bot_ids: [...existingAllowed],
    };
  }

  return {
    mode: 'allowlist',
    allowed_bot_ids: Array.from(new Set([...existingAllowed, targetBotId])),
  };
}

/** 归一化技能名称（剥离可选 `builtin:` / `project:` 等来源前缀）。 */
export function normalizeSkillName(raw: string): string {
  const trimmed = raw.trim();
  const colonIdx = trimmed.indexOf(':');
  if (colonIdx > 0) {
    const prefix = trimmed.slice(0, colonIdx).toLowerCase();
    const rest = trimmed.slice(colonIdx + 1).trim();
    if (KNOWN_SKILL_PREFIXES.has(prefix) && rest.length > 0) {
      return rest;
    }
  }
  return trimmed;
}

function normalizeSkillSource(source: string): BotConfigSkillSource {
  switch (source) {
    case 'project':
      return 'project';
    case 'personal':
      return 'personal';
    case 'bot':
      return 'bot';
    case 'plugin':
      return 'plugin';
    default:
      return 'builtin';
  }
}

/** 将 `GET /v1/skills?bot_id={id}` 列表映射为装配技能行并匹配 `bot.allowed_skills`。 */
export function mapSkillsToConfigItems(
  skills: readonly SkillDescriptor[],
  allowedSkills: readonly string[],
): readonly BotConfigSkillItem[] {
  const normalizedAllowed = new Set(
    allowedSkills.map(normalizeSkillName).filter(Boolean),
  );
  const rawAllowed = new Set(allowedSkills);

  return skills.map((skill) => ({
    id: skill.id,
    name: skill.name,
    slashCommand: skill.slash_command || `/${skill.name}`,
    source: normalizeSkillSource(skill.source),
    enabled:
      normalizedAllowed.has(skill.name) ||
      rawAllowed.has(skill.id) ||
      rawAllowed.has(skill.name),
  }));
}

/** 计算切换单条技能开关后的规范 `allowed_skills` 数组。 */
export function computeNextAllowedSkills(
  skills: readonly SkillDescriptor[],
  currentAllowed: readonly string[],
  skillId: string,
  enabled: boolean,
): string[] {
  const target = skills.find((s) => s.id === skillId || s.name === skillId);
  const targetName = target?.name ?? normalizeSkillName(skillId);
  const normalized = Array.from(
    new Set(currentAllowed.map(normalizeSkillName).filter(Boolean)),
  );

  if (enabled) {
    return Array.from(new Set([...normalized, targetName]));
  }
  return normalized.filter((name) => name !== targetName && name !== skillId);
}

const DATED_FACT_RE = /^(\d{4}-\d{2}-\d{2})\s+(.+)$/;
const SOURCE_SUFFIX_RE = /^(.*?)\s*·\s*from:\s*(.+)$/i;
const TOPIC_LINK_RE = /^\[([^\]]+)\]\(([^)]+)\)(?:\s*[—–-]\s*(.*))?$/;

function hashFactLine(raw: string): string {
  let hash = 2166136261;
  for (let i = 0; i < raw.length; i += 1) {
    hash ^= raw.charCodeAt(i);
    hash = Math.imul(hash, 16777619);
  }
  return (hash >>> 0).toString(36);
}

/**
 * 解析 `MEMORY.md` 权威文本中的单行事实条目，兼容 3 种真实落盘格式：
 * 1. `- 2026-12-17 事实正文 · from: 来源`
 * 2. `- [topic-slug](topic-slug.md) — 主题摘要`（Go `renderMemoryIndex` 标准输出）
 * 3. `- 任意纯文本事实行`
 */
export function parseMemoryIndexFacts(
  content: string,
): readonly ParsedMemoryFactEntry[] {
  if (!content.trim()) return [];
  const lines = content.split('\n');
  const entries: ParsedMemoryFactEntry[] = [];
  const occurrenceByRawLine = new Map<string, number>();

  for (let lineIndex = 0; lineIndex < lines.length; lineIndex += 1) {
    const rawLine = lines[lineIndex] ?? '';
    const bulletMatch = rawLine.match(/^\s*[-*]\s+(.+)$/);
    if (!bulletMatch || !bulletMatch[1]) continue;

    let body = bulletMatch[1].trim();
    if (!body) continue;

    let date = '—';
    let source: string | LocalizedText = 'MEMORY.md';

    const dated = body.match(DATED_FACT_RE);
    if (dated && dated[1] && dated[2]) {
      date = dated[1];
      body = dated[2].trim();
    }

    let topicSlug: string | undefined;
    const withSource = body.match(SOURCE_SUFFIX_RE);
    if (withSource && withSource[1] && withSource[2]) {
      body = withSource[1].trim();
      source = withSource[2].trim();
    } else {
      const topicLink = body.match(TOPIC_LINK_RE);
      if (topicLink && topicLink[1]) {
        const slugName = topicLink[1].trim();
        const desc = (topicLink[3] ?? '').trim();
        body = desc ? `${slugName} — ${desc}` : slugName;
        source = { zh: '主题索引', en: 'Topic index' };
        topicSlug = stripMdSuffix(slugName);
      }
    }

    // 使用内容哈希 + 相同行出现次序生成稳定 ID，确保操作后其余行 ID 不漂移。
    const occurrence = occurrenceByRawLine.get(rawLine) ?? 0;
    occurrenceByRawLine.set(rawLine, occurrence + 1);

    entries.push({
      fact: {
        id: `mem-${hashFactLine(rawLine)}-${occurrence}`,
        date,
        text: body,
        source,
        ...(topicSlug ? { topicSlug } : {}),
      },
      rawLine,
      lineIndex,
    });
  }

  return entries;
}

/** 从 `MEMORY.md` 原文中无损移除单条事实行，保留标题、空行与其他条目原样不动。 */
export function removeMemoryFactLine(
  content: string,
  rawLine: string,
  preferredLineIndex?: number,
): string {
  const lines = content.split('\n');
  const removeIdx =
    preferredLineIndex !== undefined &&
    preferredLineIndex >= 0 &&
    preferredLineIndex < lines.length &&
    lines[preferredLineIndex] === rawLine
      ? preferredLineIndex
      : lines.indexOf(rawLine);

  if (removeIdx < 0) return content;
  return [...lines.slice(0, removeIdx), ...lines.slice(removeIdx + 1)].join(
    '\n',
  );
}

/** 将已遗忘的事实行按原行号无损插回 `MEMORY.md`（幂等防护重复插入）。 */
export function restoreMemoryFactLine(
  content: string,
  rawLine: string,
  insertAtLineIndex: number,
): string {
  const lines = content.length === 0 ? [] : content.split('\n');
  const safeIdx = Math.max(0, Math.min(insertAtLineIndex, lines.length));
  if (lines[safeIdx] === rawLine) {
    return content;
  }
  return [...lines.slice(0, safeIdx), rawLine, ...lines.slice(safeIdx)].join(
    '\n',
  );
}

/** 剥离 `.md` 后缀得到后端路由所需的规范 Topic 名。 */
export function stripMdSuffix(slug: string): string {
  return slug.trim().replace(/\.md$/i, '');
}

/** 从 Markdown 正文推导合法的 1–120 字 Topic 摘要（保证 `PUT /v1/bots/{id}/memory/{topic}` 校验通过）。 */
export function deriveTopicDescription(
  content: string,
  fallback: string,
): string {
  const cleanFallback = fallback.trim().slice(0, 120);
  if (cleanFallback.length > 0) return cleanFallback;
  const firstNonEmpty = content
    .split('\n')
    .map((line) => line.trim().replace(/^#+\s*/, ''))
    .find((line) => line.length > 0);
  return (firstNonEmpty ?? 'Memory note').slice(0, 120);
}

function formatShortTimestamp(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return '—';
  const isoDate = trimmed.match(/^(\d{4}-\d{2}-\d{2})/);
  if (isoDate && isoDate[1]) return isoDate[1];
  return trimmed.slice(0, 10);
}

function mapMemoryTypeCategory(type: MemoryTopicItem['type']): LocalizedText {
  switch (type) {
    case 'project':
      return { zh: '项目', en: 'Project' };
    case 'feedback':
      return { zh: '反馈', en: 'Feedback' };
    case 'reference':
      return { zh: '参考', en: 'Reference' };
    default:
      return { zh: '用户', en: 'User' };
  }
}

function normalizeTopicStatus(
  raw?: string | null,
): 'active' | 'archived' | 'superseded' {
  switch ((raw ?? '').trim().toLowerCase()) {
    case 'archived':
      return 'archived';
    case 'superseded':
      return 'superseded';
    default:
      return 'active';
  }
}

/** 将 `GET /v1/bots/{id}/memory` 摘要与按需拉取的详情合并为 `BotConfigTopicNote[]`。 */
export function mapTopicNotesToConfigItems(
  items: readonly MemoryTopicItem[],
  detailsByName: ReadonlyMap<string, MemoryTopicDetail>,
): readonly BotConfigTopicNote[] {
  return items.map((item) => {
    const detail = detailsByName.get(item.name);
    const body = detail?.body ?? item.description;
    return {
      slug: `${item.name}.md`,
      category: mapMemoryTypeCategory(item.type),
      lines: countDocumentLines(body),
      updatedAt: formatShortTimestamp(detail?.updated_at ?? item.updated_at),
      locked: (detail?.maintenance ?? item.maintenance) === 'manual',
      status: normalizeTopicStatus(detail?.status ?? item.status),
      supersededBy: detail?.superseded_by ?? item.superseded_by ?? null,
      source: detail?.source ?? item.source,
      codeRefs: detail?.code_refs ?? item.code_refs,
      content: body,
    };
  });
}

/** 将授权项目共享记忆列表与详情合并为 `BotConfigProjectMemory[]`（含 `member` 可写标识）。 */
export function mapProjectMemoryToConfigItems(
  entries: readonly {
    readonly projectId?: string;
    readonly projectName: string;
    readonly writable?: boolean;
    readonly item: MemoryTopicItem;
    readonly detail?: MemoryTopicDetail;
  }[],
): readonly BotConfigProjectMemory[] {
  return entries.map(({ projectId, projectName, writable, item, detail }) => {
    const body = detail?.body ?? item.description;
    return {
      ...(projectId ? { projectId } : {}),
      project: projectName,
      slug: `${item.name}.md`,
      updatedAt: formatShortTimestamp(detail?.updated_at ?? item.updated_at),
      lines: countDocumentLines(body),
      writable: writable ?? false,
      status: normalizeTopicStatus(detail?.status ?? item.status),
      source: detail?.source ?? item.source,
      content: body,
    };
  });
}
