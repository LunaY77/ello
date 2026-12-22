import acceptanceAvatar from './assets/acceptance.png';
import backendDevAvatar from './assets/backend-dev.png';
import backendReviewerAvatar from './assets/backend-reviewer.png';
import designerAvatar from './assets/designer.png';
import frontendDevAvatar from './assets/frontend-dev.png';
import frontendReviewerAvatar from './assets/frontend-reviewer.png';
import leadAvatar from './assets/lead.png';
import opsAvatar from './assets/ops.png';
import researcherAvatar from './assets/researcher.png';

export interface BotAvatarPreset {
  id: string;
  key: string;
  alias: string;
  label: { zh: string; en: string };
  src: string;
}

/**
 * 9 枚默认 Bot 头像（复用既有 Orca 团队头像，192×192 PNG 静态打包）：
 * - 100% 兼容旧 8 个 `preset:<id>` 主键；
 * - 新增第 9 枚 `preset:studio`；
 * - 同步支持语义别名（`preset:lead` / `preset:designer` 等）。
 */
export const BOT_AVATAR_PRESETS: readonly BotAvatarPreset[] = [
  {
    id: 'turtle',
    key: 'preset:turtle',
    alias: 'preset:lead',
    label: { zh: '领航员', en: 'Lead' },
    src: leadAvatar,
  },
  {
    id: 'owl',
    key: 'preset:owl',
    alias: 'preset:researcher',
    label: { zh: '调研员', en: 'Researcher' },
    src: researcherAvatar,
  },
  {
    id: 'fox',
    key: 'preset:fox',
    alias: 'preset:designer',
    label: { zh: '设计师', en: 'Designer' },
    src: designerAvatar,
  },
  {
    id: 'shiba',
    key: 'preset:shiba',
    alias: 'preset:acceptance',
    label: { zh: '验收官', en: 'Acceptance' },
    src: acceptanceAvatar,
  },
  {
    id: 'cat',
    key: 'preset:cat',
    alias: 'preset:ops',
    label: { zh: '运维官', en: 'Ops' },
    src: opsAvatar,
  },
  {
    id: 'panda',
    key: 'preset:panda',
    alias: 'preset:backend',
    label: { zh: '后端工程', en: 'Backend' },
    src: backendDevAvatar,
  },
  {
    id: 'astronaut',
    key: 'preset:astronaut',
    alias: 'preset:frontend',
    label: { zh: '前端工程', en: 'Frontend' },
    src: frontendDevAvatar,
  },
  {
    id: 'robot',
    key: 'preset:robot',
    alias: 'preset:backend-reviewer',
    label: { zh: '后端守门', en: 'Backend Reviewer' },
    src: backendReviewerAvatar,
  },
  {
    id: 'studio',
    key: 'preset:studio',
    alias: 'preset:frontend-reviewer',
    label: { zh: '前端守门', en: 'Frontend Reviewer' },
    src: frontendReviewerAvatar,
  },
];

const PRESET_SRC_MAP = new Map<string, string>();
const PRESET_CANONICAL_KEY_MAP = new Map<string, string>();

for (const preset of BOT_AVATAR_PRESETS) {
  PRESET_SRC_MAP.set(preset.key, preset.src);
  PRESET_SRC_MAP.set(preset.alias, preset.src);
  PRESET_CANONICAL_KEY_MAP.set(preset.key, preset.key);
  PRESET_CANONICAL_KEY_MAP.set(preset.alias, preset.key);
}

/** 将语义别名或主键统一归一化为标准主键（用于 Picker 选中态对齐）。 */
export function normalizeBotAvatarPresetKey(
  avatar?: string | null,
): string | null {
  if (!avatar) return null;
  return PRESET_CANONICAL_KEY_MAP.get(avatar) ?? null;
}

/** 将 `preset:<id>`、语义别名或上传的 data/http/blob URL 解析为可渲染的图片地址；未知 key 返回 `null`。 */
export function resolveBotAvatarSrc(avatar?: string | null): string | null {
  if (!avatar) return null;
  const preset = PRESET_SRC_MAP.get(avatar);
  if (preset) return preset;
  if (
    avatar.startsWith('data:image/') ||
    avatar.startsWith('http://') ||
    avatar.startsWith('https://') ||
    avatar.startsWith('blob:')
  ) {
    return avatar;
  }
  return null;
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
  if (avatar && resolveBotAvatarSrc(avatar)) return avatar;
  const normalizedSeed = seed?.trim() || 'ello-bot';
  const idx = hashSeedUint32(normalizedSeed) % BOT_AVATAR_PRESETS.length;
  return BOT_AVATAR_PRESETS[idx]?.key ?? 'preset:turtle';
}

/**
 * 解析 Bot 头像图片地址；当 `avatar` 为空或未命中预设时，按 `seed`（`bot.id || bot.name || 'ello-bot'`）
 * 做无符号 32-bit 确定性哈希，映射到 9 枚 C04 插画之一，杜绝灰底单字母回退。
 */
export function resolveBotAvatarWithFallback(
  avatar?: string | null,
  seed?: string | null,
): string {
  const explicit = resolveBotAvatarSrc(avatar);
  if (explicit) return explicit;
  const normalizedSeed = seed?.trim() || 'ello-bot';
  const idx = hashSeedUint32(normalizedSeed) % BOT_AVATAR_PRESETS.length;
  return BOT_AVATAR_PRESETS[idx]?.src ?? leadAvatar;
}
