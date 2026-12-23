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
  /** 人工校准的 OKLCH 底板色相（0–360°），零运行时解码开销。 */
  hue: number;
  /** 人工校准的底板色度系数（乘以 `--floor` 基准色度，范围约 0.35–1.3）。 */
  chroma: number;
}

/**
 * 9 枚默认 Bot 头像（复用既有 Orca 团队头像，192×192 PNG 静态打包）：
 * - 100% 兼容旧 8 个 `preset:<id>` 主键；
 * - 新增第 9 枚 `preset:studio`；
 * - 同步支持语义别名（`preset:lead` / `preset:designer` 等）；
 * - 每枚头像内置经像素实测与视觉复核的人工校准 OKLCH `hue` / `chroma`，供底板零开销直查。
 */
export const BOT_AVATAR_PRESETS: readonly BotAvatarPreset[] = [
  {
    id: 'turtle',
    key: 'preset:turtle',
    alias: 'preset:lead',
    label: { zh: '领航员', en: 'Lead' },
    src: leadAvatar,
    hue: 268,
    chroma: 1,
  },
  {
    id: 'owl',
    key: 'preset:owl',
    alias: 'preset:researcher',
    label: { zh: '调研员', en: 'Researcher' },
    src: researcherAvatar,
    hue: 188,
    chroma: 1,
  },
  {
    id: 'fox',
    key: 'preset:fox',
    alias: 'preset:designer',
    label: { zh: '设计师', en: 'Designer' },
    src: designerAvatar,
    hue: 12,
    chroma: 1.2,
  },
  {
    id: 'shiba',
    key: 'preset:shiba',
    alias: 'preset:acceptance',
    label: { zh: '验收官', en: 'Acceptance' },
    src: acceptanceAvatar,
    hue: 78,
    chroma: 1.1,
  },
  {
    id: 'cat',
    key: 'preset:cat',
    alias: 'preset:ops',
    label: { zh: '运维官', en: 'Ops' },
    src: opsAvatar,
    hue: 250,
    chroma: 0.35,
  },
  {
    id: 'panda',
    key: 'preset:panda',
    alias: 'preset:backend',
    label: { zh: '后端工程', en: 'Backend' },
    src: backendDevAvatar,
    hue: 295,
    chroma: 1.2,
  },
  {
    id: 'astronaut',
    key: 'preset:astronaut',
    alias: 'preset:frontend',
    label: { zh: '前端工程', en: 'Frontend' },
    src: frontendDevAvatar,
    hue: 232,
    chroma: 1.2,
  },
  {
    id: 'robot',
    key: 'preset:robot',
    alias: 'preset:backend-reviewer',
    label: { zh: '后端守门', en: 'Backend Reviewer' },
    src: backendReviewerAvatar,
    hue: 22,
    chroma: 1.3,
  },
  {
    id: 'studio',
    key: 'preset:studio',
    alias: 'preset:frontend-reviewer',
    label: { zh: '前端守门', en: 'Frontend Reviewer' },
    src: frontendReviewerAvatar,
    hue: 48,
    chroma: 1.2,
  },
];

const PRESET_MAP = new Map<string, BotAvatarPreset>();
const PRESET_SRC_MAP = new Map<string, string>();
const PRESET_CANONICAL_KEY_MAP = new Map<string, string>();

for (const preset of BOT_AVATAR_PRESETS) {
  PRESET_MAP.set(preset.key, preset);
  PRESET_MAP.set(preset.alias, preset);
  PRESET_SRC_MAP.set(preset.key, preset.src);
  PRESET_SRC_MAP.set(preset.alias, preset.src);
  PRESET_CANONICAL_KEY_MAP.set(preset.key, preset.key);
  PRESET_CANONICAL_KEY_MAP.set(preset.alias, preset.key);
}

/** 按主键（`preset:turtle`）或语义别名（`preset:lead`）O(1) 查找预设头像元数据；未命中返回 `null`。 */
export function getBotAvatarPreset(
  avatar?: string | null,
): BotAvatarPreset | null {
  if (typeof avatar !== 'string' || !avatar) return null;
  return PRESET_MAP.get(avatar) ?? null;
}

/** 将语义别名或主键统一归一化为标准主键（用于 Picker 选中态对齐）。 */
export function normalizeBotAvatarPresetKey(
  avatar?: string | null,
): string | null {
  if (typeof avatar !== 'string' || !avatar) return null;
  return PRESET_CANONICAL_KEY_MAP.get(avatar) ?? null;
}

const MAX_AVATAR_BYTES = 2 * 1024 * 1024;
const MAX_AVATAR_DATA_URL_CHARS = Math.ceil((MAX_AVATAR_BYTES * 4) / 3) + 64;
const SAFE_RASTER_DATA_URL_RE =
  /^data:image\/(?:png|jpeg|webp|gif);base64,([A-Za-z0-9+/]+={0,2})$/i;
const SAFE_RELATIVE_RASTER_PATH_RE =
  /^(?:\/(?!\/)|\.\/)[A-Za-z0-9._/-]+\.(?:png|jpe?g|webp|gif)$/i;
const LOOPBACK_HOSTS = new Set(['localhost', '127.0.0.1', '[::1]', '::1']);

function hasAsciiControlChar(value: string): boolean {
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i);
    if (code <= 0x1f || code === 0x7f) {
      return true;
    }
  }
  return false;
}

function hasAuthorityUserinfo(urlString: string): boolean {
  const schemeIdx = urlString.indexOf('://');
  if (schemeIdx < 0) return false;
  const afterScheme = urlString.slice(schemeIdx + 3);
  const authorityEnd = afterScheme.search(/[/?#\\]/);
  const authority =
    authorityEnd < 0 ? afterScheme : afterScheme.slice(0, authorityEnd);
  return authority.includes('@');
}

function isWithinMaxBase64Bytes(base64Payload: string): boolean {
  if (base64Payload.length === 0) return false;
  const padding = base64Payload.endsWith('==')
    ? 2
    : base64Payload.endsWith('=')
      ? 1
      : 0;
  const decodedBytes = Math.floor((base64Payload.length * 3) / 4) - padding;
  return decodedBytes > 0 && decodedBytes <= MAX_AVATAR_BYTES;
}

/**
 * 将 `preset:<id>`、语义别名或受控自定义头像地址解析为安全可渲染的图片地址；
 * 严格白名单放行：
 * 1. 内置 `preset:*` 主键与语义别名；
 * 2. 2 MiB 内的 `png` / `jpeg` / `webp` / `gif` Base64 DataURL；
 * 3. 无凭据的 `https://` 或本机回环 `http://`（`localhost` / `127.0.0.1` / `[::1]`）；
 * 4. 无 `..`、无反斜杠、无控制字符的安全站内位图相对路径（`/` 或 `./` 开头）。
 *
 * 彻底拦截 `data:image/svg+xml`、`javascript:`、`blob:`、`file:`、公网明文 `http://`、
 * 含凭据 URL、协议相对路径 `//` 与路径穿越，不合法载荷统一返回 `null`。
 */
export function resolveBotAvatarSrc(avatar?: string | null): string | null {
  if (typeof avatar !== 'string' || !avatar || hasAsciiControlChar(avatar)) {
    return null;
  }
  const trimmed = avatar.trim();
  if (!trimmed) return null;

  const preset = PRESET_SRC_MAP.get(trimmed);
  if (preset) return preset;

  if (trimmed.length <= MAX_AVATAR_DATA_URL_CHARS) {
    const dataMatch = SAFE_RASTER_DATA_URL_RE.exec(trimmed);
    if (dataMatch?.[1] && isWithinMaxBase64Bytes(dataMatch[1])) {
      return trimmed;
    }
  }

  if (
    SAFE_RELATIVE_RASTER_PATH_RE.test(trimmed) &&
    !trimmed.includes('..') &&
    !/%2e/i.test(trimmed) &&
    !trimmed.includes('\\') &&
    !trimmed.includes(':')
  ) {
    return trimmed;
  }

  // 网络地址强制校验严格 `http(s)://` 前缀并拒绝反斜杠，封堵 `https:/@host` / `https:\@host` / `https:host` 绕过
  if (!/^https?:\/\//i.test(trimmed) || trimmed.includes('\\')) {
    return null;
  }

  if (hasAuthorityUserinfo(trimmed)) {
    return null;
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
    return null;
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
  const resolved = resolveBotAvatarSrc(avatar);
  if (resolved) return resolved;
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
