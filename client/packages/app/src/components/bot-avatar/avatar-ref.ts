import acceptanceAvatar from './assets/acceptance.png';
import backendDevAvatar from './assets/backend-dev.png';
import backendReviewerAvatar from './assets/backend-reviewer.png';
import designerAvatar from './assets/designer.png';
import frontendDevAvatar from './assets/frontend-dev.png';
import frontendReviewerAvatar from './assets/frontend-reviewer.png';
import leadAvatar from './assets/lead.png';
import opsAvatar from './assets/ops.png';
import researcherAvatar from './assets/researcher.png';

declare const SAFE_AVATAR_URL_BRAND: unique symbol;

/**
 * 经 `sanitizeAvatarRef()` 白名单清洗校验的可安全绑定至 `<img src>` 的头像 URL 品牌类型。
 */
export type SafeAvatarUrl = string & {
  readonly [SAFE_AVATAR_URL_BRAND]: 'SafeAvatarUrl';
};

/** 本地头像上传最大字节数（2 MiB）。 */
export const MAX_AVATAR_BYTES = 2 * 1024 * 1024;

/** 头像上传允许的安全位图 MIME 白名单（严格拒绝 `image/svg+xml` 与空 MIME）。 */
export const ALLOWED_AVATAR_MIME_TYPES: ReadonlySet<string> = new Set([
  'image/png',
  'image/jpeg',
  'image/webp',
  'image/gif',
]);

/** `<input type="file" accept=...>` 安全位图白名单属性。 */
export const AVATAR_ACCEPT_ATTR = 'image/png,image/jpeg,image/webp,image/gif';

export const PRESET_AVATAR_ASSETS = {
  lead: leadAvatar as SafeAvatarUrl,
  researcher: researcherAvatar as SafeAvatarUrl,
  designer: designerAvatar as SafeAvatarUrl,
  acceptance: acceptanceAvatar as SafeAvatarUrl,
  ops: opsAvatar as SafeAvatarUrl,
  backend: backendDevAvatar as SafeAvatarUrl,
  frontend: frontendDevAvatar as SafeAvatarUrl,
  backendReviewer: backendReviewerAvatar as SafeAvatarUrl,
  frontendReviewer: frontendReviewerAvatar as SafeAvatarUrl,
} as const;

const PRESET_KEY_TO_ASSET = new Map<string, SafeAvatarUrl>([
  ['preset:turtle', PRESET_AVATAR_ASSETS.lead],
  ['preset:lead', PRESET_AVATAR_ASSETS.lead],
  ['preset:owl', PRESET_AVATAR_ASSETS.researcher],
  ['preset:researcher', PRESET_AVATAR_ASSETS.researcher],
  ['preset:fox', PRESET_AVATAR_ASSETS.designer],
  ['preset:designer', PRESET_AVATAR_ASSETS.designer],
  ['preset:shiba', PRESET_AVATAR_ASSETS.acceptance],
  ['preset:acceptance', PRESET_AVATAR_ASSETS.acceptance],
  ['preset:cat', PRESET_AVATAR_ASSETS.ops],
  ['preset:ops', PRESET_AVATAR_ASSETS.ops],
  ['preset:panda', PRESET_AVATAR_ASSETS.backend],
  ['preset:backend', PRESET_AVATAR_ASSETS.backend],
  ['preset:astronaut', PRESET_AVATAR_ASSETS.frontend],
  ['preset:frontend', PRESET_AVATAR_ASSETS.frontend],
  ['preset:robot', PRESET_AVATAR_ASSETS.backendReviewer],
  ['preset:backend-reviewer', PRESET_AVATAR_ASSETS.backendReviewer],
  ['preset:studio', PRESET_AVATAR_ASSETS.frontendReviewer],
  ['preset:frontend-reviewer', PRESET_AVATAR_ASSETS.frontendReviewer],
]);

const MAX_AVATAR_DATA_URL_CHARS = Math.ceil((MAX_AVATAR_BYTES * 4) / 3) + 64;
const PRESET_STORAGE_KEY_RE = /^preset:[a-z0-9][a-z0-9_-]{0,63}$/i;
const SAFE_RASTER_DATA_URL_RE =
  /^data:image\/(?:png|jpeg|webp|gif);base64,([A-Za-z0-9+/]+={0,2})$/i;
const SAFE_RELATIVE_RASTER_PATH_RE =
  /^(?:\/(?!\/)|\.\/)[A-Za-z0-9._/-]+\.(?:png|jpe?g|webp|gif)$/i;
const STRICT_HTTP_URL_RE = /^https?:\/\/[^/?#\\@]/i;
const UNSAFE_NETWORK_URL_CHARS_RE = /[\s"'<>()\\]/;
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

/** 判断上传文件 MIME 类型是否属于安全位图白名单（显式拒绝空类型与 SVG）。 */
export function isAllowedAvatarMime(mime: string | null | undefined): boolean {
  if (!mime) return false;
  return ALLOWED_AVATAR_MIME_TYPES.has(mime.trim().toLowerCase());
}

function sanitizeNonPresetAvatarUrl(trimmed: string): SafeAvatarUrl | null {
  if (trimmed.length <= MAX_AVATAR_DATA_URL_CHARS) {
    const dataMatch = SAFE_RASTER_DATA_URL_RE.exec(trimmed);
    if (dataMatch?.[1] && isWithinMaxBase64Bytes(dataMatch[1])) {
      return trimmed as SafeAvatarUrl;
    }
  }

  if (
    SAFE_RELATIVE_RASTER_PATH_RE.test(trimmed) &&
    !trimmed.includes('..') &&
    !/%2e/i.test(trimmed) &&
    !trimmed.includes('\\') &&
    !trimmed.includes(':')
  ) {
    return trimmed as SafeAvatarUrl;
  }

  // 网络地址强制校验严格 `http(s)://` 后紧接合法主机首字符，并拒绝空白/引号/尖括号/未编码括号/反斜杠，
  // 封堵 `https:///@host`、`http:///localhost`、`https:/@host` 与 CSS/HTML 上下文逃逸载荷。
  if (
    !STRICT_HTTP_URL_RE.test(trimmed) ||
    UNSAFE_NETWORK_URL_CHARS_RE.test(trimmed)
  ) {
    return null;
  }

  if (hasAuthorityUserinfo(trimmed)) {
    return null;
  }

  try {
    const parsed = new URL(trimmed);
    if (!parsed.hostname || parsed.username || parsed.password) return null;
    if (parsed.protocol === 'https:') {
      return parsed.href as SafeAvatarUrl;
    }
    if (
      parsed.protocol === 'http:' &&
      LOOPBACK_HOSTS.has(parsed.hostname.toLowerCase())
    ) {
      return parsed.href as SafeAvatarUrl;
    }
  } catch {
    return null;
  }

  return null;
}

/**
 * 全应用唯一头像 URL 清洗与解析入口：
 * 将原始 `avatar_ref` / `avatarRef` 严格校验并解析为可安全渲染的品牌类型 `SafeAvatarUrl`。
 *
 * 白名单放行规则：
 * 1. 受信任内置预设标识（`preset:*` 主键与语义别名，大小写不敏感归一化）→ 解析为打包态静态 PNG 资源地址；
 * 2. 2 MiB 以内的安全栅格图片 Base64 DataURL（`png` / `jpeg` / `webp` / `gif`）；
 * 3. 无凭据、无空白/引号/尖括号/未编码括号的 `https://` 或本机回环 `http://`（`localhost` / `127.0.0.1` / `[::1]`），返回规范化 `parsed.href`；
 * 4. 无 `..` / `%2e` / 反斜杠 / 冒号与控制字符的受控站内相对栅格资产路径（`/` 或 `./` 开头）。
 *
 * 严格拒绝 `javascript:`、`vbscript:`、`data:image/svg+xml`、`data:text/html`、`blob:`、`file:`、
 * 三斜杠畸形地址、非回环明文 `http:`、含凭据 URL、协议相对 `//` 及非字符串异常载荷，违规一律返回 `null`。
 */
export function sanitizeAvatarRef(
  avatar?: string | null,
): SafeAvatarUrl | null {
  if (typeof avatar !== 'string' || !avatar || hasAsciiControlChar(avatar)) {
    return null;
  }
  const trimmed = avatar.trim();
  if (!trimmed) return null;

  const presetSrc = PRESET_KEY_TO_ASSET.get(trimmed.toLowerCase());
  if (presetSrc) return presetSrc;

  return sanitizeNonPresetAvatarUrl(trimmed);
}

/**
 * 清洗用于配置存储与 API 提交的 `avatar_ref` 引用值：
 * 合法 `preset:<slug>` 统一小写归一化保留其预设标识字符串，其余自定义地址复用 `sanitizeAvatarRef` 同一套白名单校验。
 */
export function sanitizeAvatarStorageRef(
  avatar?: string | null,
): string | null {
  if (typeof avatar !== 'string' || !avatar || hasAsciiControlChar(avatar)) {
    return null;
  }
  const trimmed = avatar.trim();
  if (!trimmed) return null;

  if (PRESET_STORAGE_KEY_RE.test(trimmed)) {
    return trimmed.toLowerCase();
  }

  return sanitizeNonPresetAvatarUrl(trimmed);
}
