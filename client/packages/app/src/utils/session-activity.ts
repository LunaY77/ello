import { translate, type Locale } from '@/lib/i18n';

/** 会话活动流归属域（与后端 `session.activity` 契约对齐）。 */
export type SessionActivityDomainKind =
  'work_item' | 'mail' | 'swarm' | 'watch' | 'handoff';

/** 会话活动流动作枚举（与后端 `session.activity` 契约对齐）。 */
export type SessionActivityVerbKind =
  | 'item_updated'
  | 'asked'
  | 'commented'
  | 'handed'
  | 'spawned'
  | 'watch_armed'
  | 'watch_over'
  | 'watch_cancelled';

export interface ActivitySummarySource {
  verb: string;
  state?: string | null;
  summary?: string | null;
}

type CanonicalWorkItemStatus =
  'planned' | 'in_progress' | 'waiting' | 'needs_you' | 'done' | 'cancelled';

function normalizeWorkItemStatus(
  raw: string | null | undefined,
): CanonicalWorkItemStatus | null {
  const cleaned = raw
    ?.trim()
    .toLowerCase()
    .replace(/[\s-]+/g, '_');
  switch (cleaned) {
    case 'planned':
      return 'planned';
    case 'in_progress':
      return 'in_progress';
    case 'waiting':
      return 'waiting';
    case 'needs_you':
      return 'needs_you';
    case 'done':
    case 'completed':
      return 'done';
    case 'cancelled':
    case 'canceled':
      return 'cancelled';
    default:
      return null;
  }
}

/** 将工作项状态枚举或英文展示词映射为当前语言标签。 */
export function formatWorkItemStateLabel(
  rawState: string | null | undefined,
  locale: Locale,
): string {
  switch (normalizeWorkItemStatus(rawState)) {
    case 'planned':
      return translate(locale, 'sessionActivity.statePlanned');
    case 'needs_you':
      return translate(locale, 'sessionActivity.stateNeedsYou');
    case 'waiting':
      return translate(locale, 'sessionActivity.stateWaiting');
    case 'done':
      return translate(locale, 'sessionActivity.stateDone');
    case 'cancelled':
      return translate(locale, 'sessionActivity.stateCancelled');
    default:
      return translate(locale, 'sessionActivity.stateInProgress');
  }
}

/** 将 `session.activity` 动作动词映射为中英双语行首前缀（`item_updated` 无前缀）。 */
export function formatSessionActivityVerb(
  verb: string,
  locale: Locale,
): string | null {
  switch (verb) {
    case 'asked':
      return translate(locale, 'sessionActivity.verbAsked');
    case 'commented':
      return translate(locale, 'sessionActivity.verbCommented');
    case 'handed':
      return translate(locale, 'sessionActivity.verbHanded');
    case 'spawned':
      return translate(locale, 'sessionActivity.verbSpawned');
    case 'watch_armed':
      return translate(locale, 'sessionActivity.verbWatchArmed');
    case 'watch_over':
      return translate(locale, 'sessionActivity.verbWatchOver');
    case 'watch_cancelled':
      return translate(locale, 'sessionActivity.verbWatchCancelled');
    default:
      return null;
  }
}

/** 格式化 GitHub Watch 实体标签（确保以 `PR <owner/repo#n>` 呈现，避免重复前缀）。 */
export function formatWatchSubject(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return 'PR';
  if (/^PR\s+/i.test(trimmed)) return trimmed;
  return `PR ${trimmed}`;
}

/** 归一化活动摘要文本，用于识别与 `verb + subject_label` 语义重复的冗余后缀。 */
function normalizeActivityToken(raw: string): string {
  return raw
    .toLowerCase()
    .replace(/[·•:|()[\]]+/g, ' ')
    .replace(/\s+/g, ' ')
    .trim();
}

/**
 * 过滤空摘要或与行首 `verb + subject_label` 语义重复的尾随摘要：
 * 例如 `监听中 · PR owner/repo#1` 不再重复拼接 `· Watching PR owner/repo#1`。
 */
export function resolveVisibleActivitySummary(
  source: ActivitySummarySource,
  verbPrefix: string | null,
  displaySubject: string,
): string | null {
  const trimmed = source.summary?.trim() ?? '';
  if (!trimmed) return null;

  const normSummary = normalizeActivityToken(trimmed);
  if (!normSummary) return null;

  const normSubject = normalizeActivityToken(displaySubject);
  const normVerb = verbPrefix ? normalizeActivityToken(verbPrefix) : '';
  const normCombined = normalizeActivityToken(
    `${verbPrefix ?? ''} ${displaySubject}`,
  );
  const normSubjectWithState = source.state
    ? normalizeActivityToken(`${displaySubject} ${source.state}`)
    : '';

  if (
    normSummary === normSubject ||
    normSummary === normCombined ||
    (normSubjectWithState && normSummary === normSubjectWithState)
  ) {
    return null;
  }

  if (source.verb === 'watch_armed') {
    const bareSubject = normSubject.replace(/^pr\s+/, '');
    if (
      normSummary === 'watching' ||
      normSummary === `watching ${bareSubject}` ||
      normSummary === `watching pr ${bareSubject}`
    ) {
      return null;
    }
  }

  if (source.verb === 'watch_cancelled') {
    const bareSubject = normSubject.replace(/^pr\s+/, '');
    if (
      normSummary === 'watch cancelled' ||
      normSummary === 'watch canceled' ||
      normSummary === 'cancelled' ||
      normSummary === 'canceled' ||
      normSummary === `cancelled ${bareSubject}` ||
      normSummary === `canceled ${bareSubject}` ||
      normSummary === `cancelled pr ${bareSubject}` ||
      normSummary === `canceled pr ${bareSubject}`
    ) {
      return null;
    }
  }

  if (normVerb && normSummary === normVerb) {
    return null;
  }
  return trimmed;
}

function readMetaString(
  meta: Record<string, unknown>,
  ...keys: string[]
): string | null {
  for (const key of keys) {
    const val = meta[key];
    if (typeof val === 'string' && val.trim().length > 0) {
      return val.trim();
    }
  }
  return null;
}

function formatWorkItemStatusPhrase(
  raw: string,
  locale: Locale,
): string | null {
  const trimmed = raw.trim();
  const waitingMatch = /^waiting:\s*(.+)$/i.exec(trimmed);
  if (waitingMatch?.[1]) {
    return translate(locale, 'sessionActivity.waitingWithNote', {
      note: waitingMatch[1].trim(),
    });
  }
  const canonical = normalizeWorkItemStatus(trimmed);
  if (!canonical) return null;
  return formatWorkItemStateLabel(canonical, locale);
}

/**
 * 将工作项状态流转或创建摘要（支持显式 `action`/`from_status`/`to_status` 与服务端
 * `Created (Planned)` / `Planned -> In progress` / `Waiting: ...` 格式）本地化为单行状态短语。
 */
function formatWorkItemStatusDetail(
  params: {
    action: string | null;
    fromStatus: string | null;
    toStatus: string | null;
    state: string | null;
    summary: string | null;
  },
  locale: Locale,
): string {
  const { action, fromStatus, toStatus, state, summary } = params;

  const normFrom = normalizeWorkItemStatus(fromStatus);
  const normTo = normalizeWorkItemStatus(toStatus);
  if (normFrom && normTo && normFrom !== normTo) {
    return `${formatWorkItemStateLabel(normFrom, locale)} → ${formatWorkItemStateLabel(normTo, locale)}`;
  }

  const effectiveState = toStatus ?? state;
  if (action?.toLowerCase() === 'created') {
    const stateLabel = formatWorkItemStateLabel(effectiveState, locale);
    return translate(locale, 'sessionActivity.createdWithState', {
      state: stateLabel,
    });
  }

  if (summary) {
    const createdMatch = /^created\s*\((.+)\)$/i.exec(summary);
    if (createdMatch?.[1]) {
      const innerLabel =
        formatWorkItemStatusPhrase(createdMatch[1], locale) ??
        formatWorkItemStateLabel(effectiveState, locale);
      return translate(locale, 'sessionActivity.createdWithState', {
        state: innerLabel,
      });
    }

    const transitionMatch = /^(.+?)\s*->\s*(.+)$/.exec(summary);
    if (transitionMatch?.[1] && transitionMatch[2]) {
      const left = formatWorkItemStatusPhrase(transitionMatch[1], locale);
      const right = formatWorkItemStatusPhrase(transitionMatch[2], locale);
      if (left && right) {
        return `${left} → ${right}`;
      }
    }

    const waitingOrStatus = formatWorkItemStatusPhrase(summary, locale);
    if (waitingOrStatus) {
      return waitingOrStatus;
    }
  }

  return formatWorkItemStateLabel(effectiveState, locale);
}

/**
 * 统一 `session.activity` 本地化单行摘要格式化器（同时服务主对话活动行聚合头与 Deck 右侧只读流）：
 * - 优先消费结构化 `metadata`（兼容 `domain`/`verb`/`state`/`subject_label`/`summary`
 *   以及 `kind`/`action`/`from_status`/`to_status` 字段），彻底消除裸英文 `Created (Planned)`；
 * - 对 Bot 主体域自动剥离误拼的 `@` 前缀；
 * - 缺少有效结构化元数据时安全回退至 `fallbackText`。
 */
export function formatSessionActivitySummary(
  metadata: unknown,
  fallbackText: string,
  locale: Locale,
): string {
  const fallback = fallbackText.trim();
  if (!metadata || typeof metadata !== 'object') {
    return fallback;
  }

  const meta = metadata as Record<string, unknown>;
  const domain = readMetaString(meta, 'domain', 'kind')?.toLowerCase() ?? null;
  const verb = readMetaString(meta, 'verb', 'action')?.toLowerCase() ?? null;
  const action = readMetaString(meta, 'action');
  const fromStatus = readMetaString(meta, 'from_status');
  const toStatus = readMetaString(meta, 'to_status', 'status');
  const state = readMetaString(meta, 'state');
  const summary = readMetaString(meta, 'summary');
  const rawSubject = readMetaString(meta, 'subject_label', 'entity_id');

  const isWorkItem =
    domain === 'work_item' ||
    verb === 'item_updated' ||
    verb === 'commented' ||
    Boolean(fromStatus || toStatus);

  if (verb === 'commented') {
    const verbLabel = formatSessionActivityVerb('commented', locale) ?? '';
    const subject = rawSubject ?? '';
    const visible = resolveVisibleActivitySummary(
      { verb: 'commented', state, summary },
      verbLabel,
      subject,
    );
    const head = subject ? `${verbLabel} ${subject}`.trim() : verbLabel;
    return visible ? `${head} · ${visible}` : head || fallback;
  }

  if (
    isWorkItem &&
    (!verb ||
      verb === 'item_updated' ||
      verb === 'created' ||
      verb === 'status_changed')
  ) {
    const detail = formatWorkItemStatusDetail(
      { action: action ?? verb, fromStatus, toStatus, state, summary },
      locale,
    );
    return rawSubject ? `${rawSubject} · ${detail}` : detail;
  }

  if (
    verb === 'watch_armed' ||
    verb === 'watch_over' ||
    verb === 'watch_cancelled' ||
    domain === 'watch'
  ) {
    const resolvedVerb =
      verb === 'watch_over' || verb === 'watch_cancelled'
        ? verb
        : 'watch_armed';
    const watchSubject = formatWatchSubject(rawSubject ?? '');
    const verbLabel = formatSessionActivityVerb(resolvedVerb, locale) ?? '';
    const visible = resolveVisibleActivitySummary(
      { verb: resolvedVerb, state, summary },
      verbLabel,
      watchSubject,
    );
    const head = `${verbLabel} ${watchSubject}`.trim();
    return visible ? `${head} · ${visible}` : head;
  }

  if (verb === 'asked' || verb === 'handed' || verb === 'spawned') {
    const cleanName = (rawSubject ?? '').replace(/^@+/, '').trim();
    const verbLabel = formatSessionActivityVerb(verb, locale) ?? '';
    const visible = resolveVisibleActivitySummary(
      { verb, state, summary },
      verbLabel,
      cleanName,
    );
    const head = cleanName ? `${verbLabel} ${cleanName}`.trim() : verbLabel;
    return visible ? `${head} · ${visible}` : head || fallback;
  }

  return fallback;
}
