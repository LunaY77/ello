import type {
  CapabilityEffortLevel,
  HarnessCapabilitySchema,
  ModelCapabilitySchema,
} from './types';

import {
  HARNESS_ORDER,
  isReasoningEffort,
  type HarnessId,
  type HarnessInfo,
  type ReasoningEffort,
} from '@/lib/api';
import type { LocalizedText } from '@/lib/i18n';

const FAVORITES_STORAGE_KEY = 'ello.composer.favoriteModels.v1';

/** 能力强度短标签（对齐 OpenAPI v2 `ReasoningEffortLevel` + Claude Ultracode）。 */
export const CAPABILITY_EFFORT_LABELS: Record<CapabilityEffortLevel, string> = {
  none: 'None',
  minimal: 'Min',
  low: 'Low',
  medium: 'Med',
  high: 'High',
  xhigh: 'XHigh',
  max: 'Max',
  ultra: 'Ultra',
  ultracode: 'Ultracode',
};

/** 4 大规范 Harness 的纯 UI 显示元信息（不含任何硬编码模型名或版本号）。 */
export const HARNESS_UI_META: Record<
  HarnessId,
  { label: LocalizedText; short: string }
> = {
  claude: {
    label: { zh: 'Claude Code', en: 'Claude Code' },
    short: 'Claude',
  },
  agy: {
    label: { zh: 'Antigravity', en: 'Antigravity' },
    short: 'Antigravity',
  },
  codex: {
    label: { zh: 'Codex', en: 'Codex' },
    short: 'Codex',
  },
  native: {
    label: { zh: 'Ello 内置', en: 'Ello built-in' },
    short: 'Ello',
  },
};

/** 未加载 `/v1/harnesses` 前的空壳占位目录（零虚构模型常量）。 */
export function emptyHarnessCapabilities(): Record<
  HarnessId,
  HarnessCapabilitySchema
> {
  return {
    claude: {
      id: 'claude',
      ...HARNESS_UI_META.claude,
      version: '',
      installed: false,
      healthy: false,
      supportsSmartAuto: true,
      models: [],
    },
    agy: {
      id: 'agy',
      ...HARNESS_UI_META.agy,
      version: '',
      installed: false,
      healthy: false,
      supportsSmartAuto: true,
      models: [],
    },
    codex: {
      id: 'codex',
      ...HARNESS_UI_META.codex,
      version: '',
      installed: false,
      healthy: false,
      supportsSmartAuto: true,
      models: [],
    },
    native: {
      id: 'native',
      ...HARNESS_UI_META.native,
      version: '',
      installed: true,
      healthy: true,
      supportsSmartAuto: false,
      models: [],
    },
  };
}

function parseEffortLevels(
  raw: readonly string[] | undefined,
  ultracode: boolean,
): CapabilityEffortLevel[] {
  const levels: CapabilityEffortLevel[] = [];
  for (const item of raw ?? []) {
    if (isReasoningEffort(item)) {
      levels.push(item);
    } else if (item === 'ultracode') {
      levels.push('ultracode');
    }
  }
  if (ultracode && !levels.includes('ultracode')) {
    levels.push('ultracode');
  }
  if (levels.length === 0) {
    levels.push('low', 'medium', 'high');
  }
  return levels;
}

/** 将后端 `GET /v1/harnesses` 动态探测结果转换为前端模型选择器能力目录。 */
export function buildHarnessCapabilityCatalog(
  harnesses: readonly HarnessInfo[],
): Record<HarnessId, HarnessCapabilitySchema> {
  const catalog = emptyHarnessCapabilities();
  for (const info of harnesses) {
    const meta = HARNESS_UI_META[info.harness_id];
    const rawModels = info.models;
    const models: ModelCapabilitySchema[] = rawModels.map((m) => {
      const available = m.available;
      const fallbackCandidate = !available
        ? (rawModels.find(
            (cand) =>
              cand.available &&
              m.routing_group &&
              cand.routing_group === m.routing_group,
          ) ?? rawModels.find((cand) => cand.available))
        : undefined;
      return {
        id: m.model_id,
        name: m.display_name || m.model_id,
        harness: info.harness_id,
        routingGroup: m.routing_group ?? undefined,
        contextWindow: m.context_window,
        effort_levels: parseEffortLevels(m.effort_levels, m.ultracode),
        fast: m.fast,
        ultracode: m.ultracode,
        available,
        unavailableReason: !available
          ? (m.upgrade_hint ?? undefined)
          : undefined,
        fallback_model: fallbackCandidate?.model_id,
      };
    });

    catalog[info.harness_id] = {
      id: info.harness_id,
      label: meta.label,
      short: meta.short,
      version: info.cli_version ?? '',
      installed: info.installed,
      healthy: info.healthy,
      supportsSmartAuto: info.capabilities.supports_smart_auto,
      cli_upgrade_hint:
        info.upgrade_available && info.latest_version
          ? {
              latestVersion: info.latest_version,
              command: info.upgrade_hint ?? `${info.harness_id} update`,
            }
          : undefined,
      models,
    };
  }
  return catalog;
}

/** 构造模型收藏唯一键。 */
export function favoriteModelKey(harness: HarnessId, modelId: string): string {
  return `${harness}::${modelId}`;
}

/** 按目录与 Harness 顺序返回全部模型能力条目。 */
export function listAllModelCapabilities(
  catalog: Record<HarnessId, HarnessCapabilitySchema>,
): ModelCapabilitySchema[] {
  return HARNESS_ORDER.flatMap((id) => catalog[id].models);
}

/** 按 Harness 和模型 ID/展示名解析模型能力声明。 */
export function resolveModelCapability(
  catalog: Record<HarnessId, HarnessCapabilitySchema>,
  harness: HarnessId,
  modelNameOrId: string,
): ModelCapabilitySchema | null {
  const target = catalog[harness].models.find(
    (item) => item.id === modelNameOrId || item.name === modelNameOrId,
  );
  if (target) return target;
  for (const id of HARNESS_ORDER) {
    const cross = catalog[id].models.find(
      (item) => item.id === modelNameOrId || item.name === modelNameOrId,
    );
    if (cross) return cross;
  }
  return catalog[harness].models[0] ?? null;
}

const EFFORT_RANK: readonly ReasoningEffort[] = [
  'none',
  'minimal',
  'low',
  'medium',
  'high',
  'xhigh',
  'max',
  'ultra',
];

/** 返回单个模型独立的默认思考强度（优先取目录声明，否则回退 `medium` → 首个支持档位）。 */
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
    if (!raw) return [];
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
  return [];
}

/** 持久化收藏模型集合。 */
export function saveFavoriteModels(keys: readonly string[]): void {
  try {
    window.localStorage.setItem(FAVORITES_STORAGE_KEY, JSON.stringify(keys));
  } catch {
    // 忽略受限存储环境错误
  }
}
