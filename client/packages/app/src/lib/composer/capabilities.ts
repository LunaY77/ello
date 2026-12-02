import type {
  CapabilityEffortLevel,
  HarnessCapabilitySchema,
  ModelCapabilitySchema,
} from './types';

import { HARNESS_ORDER, type HarnessId, type ReasoningEffort } from '@/lib/api';

const FAVORITES_STORAGE_KEY = 'ello.composer.favoriteModels.v1';

/** 能力强度短标签。 */
export const CAPABILITY_EFFORT_LABELS: Record<CapabilityEffortLevel, string> = {
  default: 'Default',
  low: 'Low',
  medium: 'Med',
  high: 'High',
  xhigh: 'XHigh',
  max: 'Max',
  ultracode: 'Ultracode',
};

/** 面向四类 Harness 的默认模型能力目录（动态消费 Schema 字段）。 */
export const DEFAULT_HARNESS_CAPABILITIES: Record<
  HarnessId,
  HarnessCapabilitySchema
> = {
  claude: {
    id: 'claude',
    label: { zh: 'Claude Code', en: 'Claude Code' },
    short: 'Claude',
    version: '2.1.312',
    supportsSmartAuto: true,
    cli_upgrade_hint: {
      latestVersion: '2.2.0',
      command: 'claude update',
    },
    models: [
      {
        id: 'claude-opus-5-5',
        name: 'Claude Opus 5.5',
        harness: 'claude',
        routingGroup: 'Opus 5.5 · 1M',
        contextWindow: 1_000_000,
        effort_levels: ['low', 'medium', 'high', 'xhigh', 'max'],
        fast: true,
        ultracode: true,
        available: true,
        fallback_model: 'Claude Haiku 5.5',
      },
      {
        id: 'claude-sonnet-5-5',
        name: 'Claude Sonnet 5.5',
        harness: 'claude',
        routingGroup: 'Sonnet 5.5 · 1M',
        contextWindow: 1_000_000,
        effort_levels: ['low', 'medium', 'high', 'xhigh', 'max'],
        fast: true,
        ultracode: true,
        available: true,
        fallback_model: 'Claude Haiku 5.5',
      },
      {
        id: 'claude-haiku-5-5',
        name: 'Claude Haiku 5.5',
        harness: 'claude',
        routingGroup: 'Haiku 5.5 · 200k',
        contextWindow: 200_000,
        effort_levels: ['low', 'medium', 'high'],
        fast: true,
        ultracode: false,
        available: true,
      },
      {
        id: 'claude-fable-5-1',
        name: 'Claude Fable 5.1',
        harness: 'claude',
        routingGroup: 'Preview route',
        contextWindow: 200_000,
        effort_levels: ['low', 'medium', 'high'],
        fast: false,
        ultracode: false,
        available: false,
        unavailableReason: {
          zh: '当前订阅路由暂不可用，可一键切换至备选模型',
          en: 'Route unavailable on current plan; switch to fallback model',
        },
        fallback_model: 'Claude Sonnet 5.5',
      },
    ],
  },
  agy: {
    id: 'agy',
    label: { zh: 'Antigravity', en: 'Antigravity' },
    short: 'Antigravity',
    version: 'agy 1.5.20',
    supportsSmartAuto: true,
    models: [
      {
        id: 'gemini-4-hydrogen',
        name: 'Gemini 4 Hydrogen',
        harness: 'agy',
        routingGroup: 'Hydrogen · 1M',
        contextWindow: 1_000_000,
        effort_levels: ['low', 'medium', 'high', 'xhigh'],
        fast: true,
        ultracode: false,
        available: true,
        fallback_model: 'Gemini 4 Neon Max',
      },
      {
        id: 'gemini-4-neon-max',
        name: 'Gemini 4 Neon Max',
        harness: 'agy',
        routingGroup: 'Neon · 1M',
        contextWindow: 1_000_000,
        effort_levels: ['low', 'medium', 'high', 'xhigh'],
        fast: true,
        ultracode: false,
        available: true,
        fallback_model: 'Gemini 4 Flash',
      },
      {
        id: 'gemini-4-flash',
        name: 'Gemini 4 Flash',
        harness: 'agy',
        routingGroup: 'Flash · 1M',
        contextWindow: 1_000_000,
        effort_levels: ['low', 'medium', 'high'],
        fast: true,
        ultracode: false,
        available: true,
      },
    ],
  },
  codex: {
    id: 'codex',
    label: { zh: 'Codex', en: 'Codex' },
    short: 'Codex',
    version: 'codex 0.172.0',
    supportsSmartAuto: true,
    cli_upgrade_hint: {
      latestVersion: '0.175.0',
      command: 'npm i -g @openai/codex@latest',
    },
    models: [
      {
        id: 'gpt-5-5-codex',
        name: 'GPT-5.5 Codex',
        harness: 'codex',
        routingGroup: 'Codex · 400k',
        contextWindow: 400_000,
        effort_levels: ['low', 'medium', 'high', 'xhigh'],
        fast: false,
        ultracode: false,
        available: true,
        fallback_model: 'GPT-5.5 Codex Mini',
      },
      {
        id: 'gpt-5-5-codex-mini',
        name: 'GPT-5.5 Codex Mini',
        harness: 'codex',
        routingGroup: 'Codex Mini · 400k',
        contextWindow: 400_000,
        effort_levels: ['low', 'medium', 'high'],
        fast: true,
        ultracode: false,
        available: true,
      },
      {
        id: 'o5-pro',
        name: 'o5 Pro',
        harness: 'codex',
        routingGroup: 'Deep reasoning · 200k',
        contextWindow: 200_000,
        effort_levels: ['medium', 'high', 'xhigh'],
        fast: false,
        ultracode: false,
        available: false,
        unavailableReason: {
          zh: '当前额度窗口已满，建议使用备选模型',
          en: 'Quota window reached; switch to fallback model',
        },
        fallback_model: 'GPT-5.5 Codex',
      },
    ],
  },
  native: {
    id: 'native',
    label: { zh: 'Ello 内置', en: 'Ello built-in' },
    short: 'Ello',
    version: 'ello-core 0.9.0',
    supportsSmartAuto: false,
    models: [
      {
        id: 'ello-lite',
        name: 'Ello Lite',
        harness: 'native',
        routingGroup: 'Direct API · 256k',
        contextWindow: 256_000,
        effort_levels: ['default', 'low', 'medium', 'high'],
        fast: false,
        ultracode: false,
        available: true,
      },
      {
        id: 'deepseek-v4',
        name: 'DeepSeek V4',
        harness: 'native',
        routingGroup: 'Direct API · 256k',
        contextWindow: 256_000,
        effort_levels: ['default', 'medium', 'high'],
        fast: false,
        ultracode: false,
        available: true,
      },
    ],
  },
};

/** 构造模型收藏唯一键。 */
export function favoriteModelKey(
  harness: HarnessId,
  modelName: string,
): string {
  return `${harness}::${modelName}`;
}

/** 按目录与 Harness 顺序返回全部模型能力条目。 */
export function listAllModelCapabilities(
  catalog: Record<HarnessId, HarnessCapabilitySchema>,
): ModelCapabilitySchema[] {
  return HARNESS_ORDER.flatMap((id) => catalog[id].models);
}

/** 按 Harness 和名称解析模型能力声明。 */
export function resolveModelCapability(
  catalog: Record<HarnessId, HarnessCapabilitySchema>,
  harness: HarnessId,
  modelName: string,
): ModelCapabilitySchema | null {
  const target = catalog[harness].models.find(
    (item) => item.name === modelName || item.id === modelName,
  );
  if (target) return target;
  for (const id of HARNESS_ORDER) {
    const cross = catalog[id].models.find(
      (item) => item.name === modelName || item.id === modelName,
    );
    if (cross) return cross;
  }
  return catalog[harness].models[0] ?? null;
}

const EFFORT_RANK: readonly ReasoningEffort[] = [
  'default',
  'low',
  'medium',
  'high',
  'xhigh',
  'max',
];

/** 返回单个模型独立的默认思考强度（优先取目录声明，否则回退 `medium` → `default` → 首个支持档位）。 */
export function defaultEffortForModel(
  capability: ModelCapabilitySchema | null,
): ReasoningEffort {
  if (!capability) return 'medium';
  if (
    capability.defaultEffort &&
    capability.effort_levels.includes(capability.defaultEffort)
  ) {
    return capability.defaultEffort;
  }
  if (capability.effort_levels.includes('medium')) return 'medium';
  if (capability.effort_levels.includes('default')) return 'default';
  const first = capability.effort_levels.find(
    (level): level is ReasoningEffort => level !== 'ultracode',
  );
  return first ?? 'medium';
}

/** 若当前思考强度不在目标模型支持列表中，自动回退到最接近的支持档位。 */
export function normalizeEffortForCapability(
  effort: ReasoningEffort,
  capability: ModelCapabilitySchema | null,
): ReasoningEffort {
  if (!capability || capability.effort_levels.length === 0) return effort;
  if (capability.effort_levels.includes(effort)) return effort;
  const supported = capability.effort_levels.filter(
    (level): level is ReasoningEffort => level !== 'ultracode',
  );
  if (supported.length === 0) return 'medium';
  const targetRank = EFFORT_RANK.indexOf(effort);
  let best = supported[0] ?? 'medium';
  let bestDist = Number.POSITIVE_INFINITY;
  for (const candidate of supported) {
    const dist = Math.abs(EFFORT_RANK.indexOf(candidate) - targetRank);
    if (dist < bestDist) {
      bestDist = dist;
      best = candidate;
    }
  }
  return best;
}

/** 格式化上下文窗口大小（例如 `1M`、`256k`）。 */
export function formatContextWindow(tokens: number): string {
  if (tokens >= 1_000_000) {
    const m = tokens / 1_000_000;
    return `${Number.isInteger(m) ? m : m.toFixed(1)}M`;
  }
  return `${Math.round(tokens / 1000)}k`;
}

/** 读取本地收藏模型集合。 */
export function loadFavoriteModels(): string[] {
  try {
    const raw = window.localStorage.getItem(FAVORITES_STORAGE_KEY);
    if (!raw) return [favoriteModelKey('claude', 'Claude Opus 5.5')];
    const parsed: unknown = JSON.parse(raw);
    if (
      Array.isArray(parsed) &&
      parsed.every((item): item is string => typeof item === 'string')
    ) {
      return parsed;
    }
  } catch {
    // 忽略受限存储环境错误
  }
  return [favoriteModelKey('claude', 'Claude Opus 5.5')];
}

/** 持久化收藏模型集合。 */
export function saveFavoriteModels(keys: readonly string[]): void {
  try {
    window.localStorage.setItem(FAVORITES_STORAGE_KEY, JSON.stringify(keys));
  } catch {
    // 忽略受限存储环境错误
  }
}
