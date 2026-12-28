import {
  PRESET_AVATAR_ASSETS,
  sanitizeAvatarRef,
  type SafeAvatarUrl,
} from './avatar-ref';

export interface BotAvatarPreset {
  id: string;
  key: string;
  alias: string;
  label: { zh: string; en: string };
  src: SafeAvatarUrl;
  /** 人工校准的 OKLCH 底板色相（0–360°），零运行时解码开销。 */
  hue: number;
  /** 人工校准的底板色度系数（乘以 `--floor` 基准色度，范围约 0.35–1.3）。 */
  chroma: number;
}

/**
 * 9 枚默认 Bot 头像（192×192 PNG 静态打包）：
 * - 同时支持 `preset:<id>` 主键与语义别名（`preset:lead` / `preset:designer` 等）；
 * - 每枚头像内置经像素实测与视觉复核的人工校准 OKLCH `hue` / `chroma`，供底板零开销直查。
 */
export const BOT_AVATAR_PRESETS: readonly BotAvatarPreset[] = [
  {
    id: 'turtle',
    key: 'preset:turtle',
    alias: 'preset:lead',
    label: { zh: '领航员', en: 'Lead' },
    src: PRESET_AVATAR_ASSETS.lead,
    hue: 268,
    chroma: 1,
  },
  {
    id: 'owl',
    key: 'preset:owl',
    alias: 'preset:researcher',
    label: { zh: '调研员', en: 'Researcher' },
    src: PRESET_AVATAR_ASSETS.researcher,
    hue: 188,
    chroma: 1,
  },
  {
    id: 'fox',
    key: 'preset:fox',
    alias: 'preset:designer',
    label: { zh: '设计师', en: 'Designer' },
    src: PRESET_AVATAR_ASSETS.designer,
    hue: 12,
    chroma: 1.2,
  },
  {
    id: 'shiba',
    key: 'preset:shiba',
    alias: 'preset:acceptance',
    label: { zh: '验收官', en: 'Acceptance' },
    src: PRESET_AVATAR_ASSETS.acceptance,
    hue: 78,
    chroma: 1.1,
  },
  {
    id: 'cat',
    key: 'preset:cat',
    alias: 'preset:ops',
    label: { zh: '运维官', en: 'Ops' },
    src: PRESET_AVATAR_ASSETS.ops,
    hue: 250,
    chroma: 0.35,
  },
  {
    id: 'panda',
    key: 'preset:panda',
    alias: 'preset:backend',
    label: { zh: '后端工程', en: 'Backend' },
    src: PRESET_AVATAR_ASSETS.backend,
    hue: 295,
    chroma: 1.2,
  },
  {
    id: 'astronaut',
    key: 'preset:astronaut',
    alias: 'preset:frontend',
    label: { zh: '前端工程', en: 'Frontend' },
    src: PRESET_AVATAR_ASSETS.frontend,
    hue: 232,
    chroma: 1.2,
  },
  {
    id: 'robot',
    key: 'preset:robot',
    alias: 'preset:backend-reviewer',
    label: { zh: '后端守门', en: 'Backend Reviewer' },
    src: PRESET_AVATAR_ASSETS.backendReviewer,
    hue: 22,
    chroma: 1.3,
  },
  {
    id: 'studio',
    key: 'preset:studio',
    alias: 'preset:frontend-reviewer',
    label: { zh: '前端守门', en: 'Frontend Reviewer' },
    src: PRESET_AVATAR_ASSETS.frontendReviewer,
    hue: 48,
    chroma: 1.2,
  },
];

const PRESET_MAP = new Map<string, BotAvatarPreset>();
const PRESET_CANONICAL_KEY_MAP = new Map<string, string>();

for (const preset of BOT_AVATAR_PRESETS) {
  PRESET_MAP.set(preset.key, preset);
  PRESET_MAP.set(preset.alias, preset);
  PRESET_CANONICAL_KEY_MAP.set(preset.key, preset.key);
  PRESET_CANONICAL_KEY_MAP.set(preset.alias, preset.key);
}

function normalizePresetLookupKey(avatar?: string | null): string | null {
  if (typeof avatar !== 'string' || !avatar) return null;
  for (let i = 0; i < avatar.length; i += 1) {
    const code = avatar.charCodeAt(i);
    if (code <= 0x1f || code === 0x7f) return null;
  }
  const normalized = avatar.trim().toLowerCase();
  return normalized || null;
}

/** 按主键（`preset:turtle`）或语义别名（`preset:lead`，大小写不敏感）O(1) 查找预设头像元数据；未命中返回 `null`。 */
export function getBotAvatarPreset(
  avatar?: string | null,
): BotAvatarPreset | null {
  const key = normalizePresetLookupKey(avatar);
  if (!key) return null;
  return PRESET_MAP.get(key) ?? null;
}

/** 将语义别名或主键统一归一化为标准小写主键（用于 Picker 选中态对齐）。 */
export function normalizeBotAvatarPresetKey(
  avatar?: string | null,
): string | null {
  const key = normalizePresetLookupKey(avatar);
  if (!key) return null;
  return PRESET_CANONICAL_KEY_MAP.get(key) ?? null;
}

/**
 * 将 `preset:<id>`、语义别名或受控自定义头像地址经唯一入口 `sanitizeAvatarRef()` 解析为安全图片地址。
 */
export function resolveBotAvatarSrc(
  avatar?: string | null,
): SafeAvatarUrl | null {
  return sanitizeAvatarRef(avatar);
}

function hashSeedUint32(seed: string): number {
  let hash = 0x811c9dc5;
  for (let i = 0; i < seed.length; i += 1) {
    hash ^= seed.charCodeAt(i);
    hash = Math.imul(hash, 0x01000193) >>> 0;
  }
  return hash >>> 0;
}

/**
 * 解析并锁定 Bot 头像值（预设 key 或有效图片 URL）：
 * 当 `avatar` 为空或不可解析时，按 `seed` 做确定性 32-bit 哈希，返回对应预设主键（`preset:<id>`），
 * 用于新建/编辑弹窗初始化锁死头像，避免用户在输入框改名时头像随名称哈希突变。
 */
export function resolveBotAvatarPresetKeyWithFallback(
  avatar?: string | null,
  seed?: string | null,
): string {
  const canonical = normalizeBotAvatarPresetKey(avatar);
  if (canonical) return canonical;
  const resolved = sanitizeAvatarRef(avatar);
  if (resolved) return resolved;
  const normalizedSeed = seed?.trim() || 'ello-bot';
  const idx = hashSeedUint32(normalizedSeed) % BOT_AVATAR_PRESETS.length;
  return BOT_AVATAR_PRESETS[idx]?.key ?? 'preset:turtle';
}

/**
 * 经 `sanitizeAvatarRef()` 解析 Bot 头像图片地址；当 `avatar` 为空或未通过白名单清洗时，
 * 按 `seed`（`bot.id || bot.name || 'ello-bot'`）做无符号 32-bit 确定性哈希回退到 9 枚预设插画之一。
 */
export function resolveBotAvatarWithFallback(
  avatar?: string | null,
  seed?: string | null,
): SafeAvatarUrl {
  const explicit = sanitizeAvatarRef(avatar);
  if (explicit) return explicit;
  const normalizedSeed = seed?.trim() || 'ello-bot';
  const idx = hashSeedUint32(normalizedSeed) % BOT_AVATAR_PRESETS.length;
  return BOT_AVATAR_PRESETS[idx]?.src ?? PRESET_AVATAR_ASSETS.lead;
}
