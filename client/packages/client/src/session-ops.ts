import type { ModelList, Params, SessionModelSettings } from '@ello/protocol';
import type { ElloClient } from './client.js';
import { imageCount } from './state/chat.js';
import type { ContentPart } from './state/chat.js';
import type { InputEntry, SessionState, UserInput } from './state/types.js';

export const EFFORT_LEVELS = ['default', 'off', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'] as const;
export type EffortLevel = (typeof EFFORT_LEVELS)[number];
export type ExportFormat = 'markdown' | 'jsonl';
type ModelSettingsUpdate = NonNullable<Params<'session.update'>['model_settings']>;
type ReasoningEffort = NonNullable<SessionModelSettings['reasoning_effort']>;

const REWIND_RECORD_LIMIT = 5000;

/** 大小写不敏感；default → {}（使用档案的推理强度）；其余档位原样交给模型；未知档位为 null。 */
export function parseEffort(text: string): ModelSettingsUpdate | null {
  const level = text.trim().toLowerCase();
  if (level === 'default') return {};
  return (EFFORT_LEVELS as readonly string[]).includes(level) ? { reasoning_effort: level as ReasoningEffort } : null;
}

/** 当前设置对应的档位；没有会话覆盖时为 default，`none` 与 `off` 同为不推理。 */
export function effortLevel(settings: SessionModelSettings): EffortLevel {
  const effort = settings.reasoning_effort;
  return effort === null ? 'default' : effort === 'none' ? 'off' : effort;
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

/** 已加载记录中可作为回退边界的用户输入（每条 user 消息一个），seq 升序；shell 输出与任务通知不算。 */
export function rewindTargets(state: SessionState): readonly RewindTarget[] {
  return state.entries
    .filter((entry): entry is InputEntry => entry.kind === 'input' && entry.source === 'user')
    .map((entry) => ({
      seq: entry.seq,
      content: entry.content,
      preview: firstLine(entry.content),
      images: imageCount(entry.content),
      at: entry.at,
    }));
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

function firstLine(content: UserInput): string {
  const items: readonly (string | ContentPart)[] = typeof content === 'string' ? [content] : content;
  for (const item of items) {
    const text = typeof item === 'string' ? item : item.type === 'text' ? item.text : null;
    if (text !== null && text.trim()) return text.trim().split('\n')[0]!;
  }
  return '';
}
