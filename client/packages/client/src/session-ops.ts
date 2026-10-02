import type { ModelList, Params, SessionModelSettings } from '@ello/protocol';
import type { ElloClient } from './client.js';
import type { InputEntry, SessionState, UserInput } from './state/types.js';

export const EFFORT_LEVELS = ['default', 'off', 'minimal', 'low', 'medium', 'high', 'xhigh'] as const;
export type EffortLevel = (typeof EFFORT_LEVELS)[number];
export type ExportFormat = 'markdown' | 'jsonl';
type ModelSettingsUpdate = NonNullable<Params<'session.update'>['model_settings']>;

const REWIND_RECORD_LIMIT = 5000;

/** 大小写不敏感；default → {}；off → {thinking: false}；max 是 xhigh 的别名；其余为 null。 */
export function parseEffort(text: string): ModelSettingsUpdate | null {
  const level = text.trim().toLowerCase();
  if (level === 'default') return {};
  if (level === 'off') return { thinking: false };
  if (level === 'max') return { thinking: 'xhigh' };
  return (EFFORT_LEVELS as readonly string[]).includes(level) ? { thinking: level as EffortLevel & SessionModelSettings['thinking'] } : null;
}

/** 当前设置对应的档位；thinking 为 true（档案缺省档位）时为 null。 */
export function effortLevel(settings: SessionModelSettings): EffortLevel | null {
  const thinking = settings.thinking;
  if (thinking === null) return 'default';
  if (thinking === false) return 'off';
  return thinking === true ? null : thinking;
}

/** ref 是 roles 的键时取 roles[ref]，再在 models 中按名称查找；找不到为 true。 */
export function modelAcceptsImages(models: ModelList, ref: string): boolean {
  const name = ref in models.roles ? models.roles[ref] : ref;
  return models.models.find((model) => model.name === name)?.image_input ?? true;
}

export function skillReference(name: string): string {
  return `$${name}`;
}

export function exportFileName(state: SessionState, format: ExportFormat): string {
  const cleaned = (state.params.title ?? '')
    .replace(/[/\\:*?"<>|\u0000-\u001f\u007f]/g, '')
    .trim()
    .replace(/\s+/g, '-');
  const base = Array.from(cleaned || 'ello').slice(0, 60).join('');
  return `${base}-${state.sessionId.slice(0, 8)}.${format === 'markdown' ? 'md' : 'jsonl'}`;
}

export interface RewindTarget {
  seq: number;
  content: UserInput;
  preview: string;
  images: number;
  at: string;
}

type ContentItem = Exclude<InputEntry['content'], string>[number];

/** 已加载记录中可作为回退边界的用户输入，seq 升序。 */
export function rewindTargets(state: SessionState): readonly RewindTarget[] {
  const bySeq = new Map<number, SessionState['entries'][number][]>();
  for (const entry of state.entries) {
    if (entry.kind !== 'input' && entry.kind !== 'shell') continue;
    const list = bySeq.get(entry.seq);
    if (list) list.push(entry);
    else bySeq.set(entry.seq, [entry]);
  }
  const targets: RewindTarget[] = [];
  for (const record of state.records) {
    if (record.kind !== 'message' || record.data.kind !== 'request') continue;
    const parts = record.data.parts;
    if (!parts.length || parts.some((part) => part.part_kind !== 'user-prompt')) continue;
    const entries = bySeq.get(record.seq) ?? [];
    if (entries.some((entry) => entry.kind === 'shell')) continue;
    const user = entries.filter((entry): entry is InputEntry => entry.kind === 'input' && entry.source === 'user');
    if (!user.length) continue;
    const items = user.flatMap((entry): (string | ContentItem)[] =>
      typeof entry.content === 'string' ? [entry.content] : entry.content,
    );
    targets.push({
      seq: record.seq,
      content: user.length === 1 ? user[0]!.content : items,
      preview: firstLine(items),
      images: items.filter(isImage).length,
      at: user[0]!.at,
    });
  }
  return targets;
}

/** 向前补齐记录（直到 history.complete 或已加载 5000 条）后返回 rewindTargets。 */
export async function loadRewindTargets(
  client: ElloClient,
  sessionId: string,
  signal: AbortSignal,
): Promise<readonly RewindTarget[]> {
  for (;;) {
    signal.throwIfAborted();
    const state = client.getSnapshot().sessions[sessionId];
    if (!state) return [];
    if (state.history.complete || state.records.length >= REWIND_RECORD_LIMIT) return rewindTargets(state);
    await client.loadHistory(sessionId, { signal });
    const after = client.getSnapshot().sessions[sessionId];
    if (!after || after.history.earliestSeq === state.history.earliestSeq) return after ? rewindTargets(after) : [];
  }
}

function firstLine(items: readonly (string | ContentItem)[]): string {
  for (const item of items) {
    const text = typeof item === 'string' ? item : 'kind' in item && item.kind === 'text-content' ? item.content : null;
    if (text !== null && text.trim()) return text.trim().split('\n')[0]!;
  }
  return '';
}

function isImage(item: string | ContentItem): boolean {
  if (typeof item === 'string' || !('kind' in item)) return false;
  if (item.kind === 'image-url') return true;
  return item.kind === 'binary' && typeof item.media_type === 'string' && item.media_type.startsWith('image/');
}
