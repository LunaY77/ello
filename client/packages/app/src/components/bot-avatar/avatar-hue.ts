import {
  getBotAvatarPreset,
  resolveBotAvatarPresetKeyWithFallback,
  resolveBotAvatarSrc,
} from './avatar-presets';

/** Bot 底板色相与色度乘数（对应 `--bot-hue` 与 `--bot-chroma`）。 */
export interface AvatarHue {
  /** OKLCH 色相角（0–360°）。 */
  hue: number;
  /** 底板色度乘数（`0` 表示无色相中性灰；常规有效范围 `0.35–1.3`）。 */
  chroma: number;
}

/** 自定义头像像素采样器签名（默认使用离屏 Canvas，单测可注入纯内存缓冲）。 */
export type AvatarPixelSampler = (
  src: string,
  sampleSize: number,
) => Promise<Uint8ClampedArray | Uint8Array>;

export interface ResolveAvatarHueOptions {
  /** 覆盖默认离屏 Canvas 采样实现（主要用于 Node 单测或自定义解码管线）。 */
  sampleImagePixels?: AvatarPixelSampler;
}

/** 无法解码、无 CORS 权限、纯灰度图或空头像时的中性回退值。 */
export const NEUTRAL_AVATAR_HUE: Readonly<AvatarHue> = Object.freeze({
  hue: 260,
  chroma: 0,
});

/** 有界 LRU 缓存上限，避免长生命周期会话中大量自定义头像持续占用内存。 */
export const MAX_AVATAR_HUE_CACHE_SIZE = 128;

/** 离屏 Canvas 降采样边长（32×32 = 1024 像素，单次采样 < 1ms）。 */
const SAMPLE_CANVAS_SIZE = 32;

/** 像素过滤阈值（OKLCH 空间）：剔除透明、过暗、过亮及极低饱和度像素。 */
const MIN_ALPHA = 128;
const MIN_OKLCH_LIGHTNESS = 0.16;
const MAX_OKLCH_LIGHTNESS = 0.92;
const MIN_OKLCH_CHROMA = 0.045;
/** 有效彩色像素占不透明像素比例低于此阈值时判定为中性灰度图。 */
const MIN_CHROMATIC_RATIO = 0.02;
const FULL_COVERAGE_RATIO = 0.15;

/** 色相直方图分桶数（每桶 10°）及峰值精修窗口半径（±25°）。 */
const HUE_BIN_COUNT = 36;
const HUE_BIN_WIDTH = 360 / HUE_BIN_COUNT;
const PEAK_WINDOW_DEG = 25;

/** 底板色度乘数映射区间（对齐人工校准预设头像范围 `0.35..1.3`）。 */
const MIN_FLOOR_CHROMA = 0.35;
const MAX_FLOOR_CHROMA = 1.3;
const OKLCH_CHROMA_SPAN = 0.12;

/** 按 `avatar_ref` 哈希索引的有界 LRU 缓存与并发去重表（不保留原始 base64 字符串）。 */
const hueCache = new Map<string, Readonly<AvatarHue>>();
const inFlightExtractions = new Map<string, Promise<AvatarHue>>();
/** 缓存代际计数：防止 `clearAvatarHueCache()` 后旧的在途提取回写陈旧值或误删新句柄。 */
let cacheGeneration = 0;

function cloneHue(value: Readonly<AvatarHue>): AvatarHue {
  return { hue: value.hue, chroma: value.chroma };
}

/**
 * 计算 `avatar_ref` 的确定性紧凑哈希（双 32-bit FNV-1a + 长度前缀）。
 * 用于作为缓存键，避免把动辄数百 KB 的 `data:image/*` 字符串滞留在 `Map` 键中。
 */
export function hashAvatarRef(avatarRef: string): string {
  let h1 = 0x811c9dc5;
  let h2 = 0x9e3779b1;
  for (let i = 0; i < avatarRef.length; i += 1) {
    const code = avatarRef.charCodeAt(i);
    h1 ^= code;
    h1 = Math.imul(h1, 0x01000193) >>> 0;
    h2 ^= code + ((i & 0xff) << 8);
    h2 = Math.imul(h2, 0x85ebca6b) >>> 0;
  }
  return `${avatarRef.length}:${h1.toString(36)}:${h2.toString(36)}`;
}

function readCache(key: string): AvatarHue | null {
  const cached = hueCache.get(key);
  if (!cached) return null;
  // 刷新 LRU 位置至最新
  hueCache.delete(key);
  hueCache.set(key, cached);
  return cloneHue(cached);
}

function writeCache(key: string, value: AvatarHue): AvatarHue {
  const frozen = Object.freeze({ hue: value.hue, chroma: value.chroma });
  if (hueCache.has(key)) {
    hueCache.delete(key);
  } else if (hueCache.size >= MAX_AVATAR_HUE_CACHE_SIZE) {
    const oldestKey = hueCache.keys().next().value;
    if (oldestKey !== undefined) {
      hueCache.delete(oldestKey);
    }
  }
  hueCache.set(key, frozen);
  return cloneHue(frozen);
}

/** 清空自定义头像主色提取缓存并递增代际计数（供单测隔离状态或手动释放使用）。 */
export function clearAvatarHueCache(): void {
  cacheGeneration += 1;
  hueCache.clear();
  inFlightExtractions.clear();
}

/** 返回当前缓存条目数（供有界淘汰验证使用）。 */
export function getAvatarHueCacheSize(): number {
  return hueCache.size;
}

/** 返回当前在途并发去重表条目数（供单测验证同步/异步异常后零泄漏）。 */
export function getAvatarHueInFlightSize(): number {
  return inFlightExtractions.size;
}

function srgbByteToLinear(byte: number): number {
  const normalized = byte / 255;
  return normalized <= 0.04045
    ? normalized / 12.92
    : ((normalized + 0.055) / 1.055) ** 2.4;
}

/**
 * 将 sRGB 8-bit 像素转换为 OKLCH `(L, C, H)`（Björn Ottosson / CSS Color 4 标准矩阵）。
 * 直接在 OKLCH 空间计算主色相，确保提取角度与 `--floor: oklch(...)` 视觉一一对齐。
 */
function srgbToOklch(
  rByte: number,
  gByte: number,
  bByte: number,
): { l: number; c: number; h: number } {
  const r = srgbByteToLinear(rByte);
  const g = srgbByteToLinear(gByte);
  const b = srgbByteToLinear(bByte);

  const l = 0.4122214708 * r + 0.5363325363 * g + 0.0514459929 * b;
  const m = 0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b;
  const s = 0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b;

  const lCbrt = Math.cbrt(l);
  const mCbrt = Math.cbrt(m);
  const sCbrt = Math.cbrt(s);

  const oklabL =
    0.2104542553 * lCbrt + 0.793617785 * mCbrt - 0.0040720468 * sCbrt;
  const oklabA =
    1.9779984951 * lCbrt - 2.428592205 * mCbrt + 0.4505937099 * sCbrt;
  const oklabB =
    0.0259040371 * lCbrt + 0.7827717662 * mCbrt - 0.808675766 * sCbrt;

  const c = Math.hypot(oklabA, oklabB);
  const h = ((Math.atan2(oklabB, oklabA) * 180) / Math.PI + 360) % 360;
  return { l: oklabL, c, h };
}

function circularAngleDiffDeg(a: number, b: number): number {
  return Math.abs(((a - b + 540) % 360) - 180);
}

/**
 * 从 RGBA 像素数组中提取感知主色相（OKLCH）与受控底板色度乘数：
 * 1. 过滤透明像素（`alpha < 128`）、过暗像素（`L < 0.16`）、过亮像素（`L > 0.92`）与极低饱和度像素（`C < 0.045`）；
 * 2. 若有效彩色像素占比不足 `2%`（如黑白/纯灰/纯白头像），回退中性 `{ hue: 260, chroma: 0 }`；
 * 3. 在 36 桶环形直方图上按 `C²` 加权并做相邻桶平滑，再在峰值 `±25°` 窗口内做环形向量均值精修，正确处理 `0°/360°` 跨界。
 */
export function extractDominantHueFromRgba(
  rgba: Uint8ClampedArray | Uint8Array,
): AvatarHue {
  const pixelCount = Math.floor(rgba.length / 4);
  if (pixelCount === 0) {
    return cloneHue(NEUTRAL_AVATAR_HUE);
  }

  const bins = new Float64Array(HUE_BIN_COUNT);
  const chromaticHues: number[] = [];
  const chromaticChromas: number[] = [];
  let opaqueCount = 0;

  for (let offset = 0; offset + 3 < rgba.length; offset += 4) {
    const a = rgba[offset + 3] ?? 0;
    if (a < MIN_ALPHA) continue;
    opaqueCount += 1;

    const r = rgba[offset] ?? 0;
    const g = rgba[offset + 1] ?? 0;
    const b = rgba[offset + 2] ?? 0;
    const { l, c, h } = srgbToOklch(r, g, b);

    if (
      l < MIN_OKLCH_LIGHTNESS ||
      l > MAX_OKLCH_LIGHTNESS ||
      c < MIN_OKLCH_CHROMA
    ) {
      continue;
    }

    const binIndex = Math.floor(h / HUE_BIN_WIDTH) % HUE_BIN_COUNT;
    const prev = bins[binIndex] ?? 0;
    bins[binIndex] = prev + c * c;
    chromaticHues.push(h);
    chromaticChromas.push(c);
  }

  if (
    opaqueCount === 0 ||
    chromaticHues.length === 0 ||
    chromaticHues.length / opaqueCount < MIN_CHROMATIC_RATIO
  ) {
    return cloneHue(NEUTRAL_AVATAR_HUE);
  }

  // 三点环形平滑（0.25 / 0.5 / 0.25）避免主色刚好落在 10° 桶边界时抖动
  let peakBin = 0;
  let peakScore = -1;
  for (let i = 0; i < HUE_BIN_COUNT; i += 1) {
    const prev = bins[(i + HUE_BIN_COUNT - 1) % HUE_BIN_COUNT] ?? 0;
    const curr = bins[i] ?? 0;
    const next = bins[(i + 1) % HUE_BIN_COUNT] ?? 0;
    const smoothed = 0.25 * prev + 0.5 * curr + 0.25 * next;
    if (smoothed > peakScore) {
      peakScore = smoothed;
      peakBin = i;
    }
  }

  const peakCenter = peakBin * HUE_BIN_WIDTH + HUE_BIN_WIDTH / 2;
  let sumCos = 0;
  let sumSin = 0;
  let sumChroma = 0;
  let sumWeight = 0;

  for (let i = 0; i < chromaticHues.length; i += 1) {
    const h = chromaticHues[i] ?? 0;
    const c = chromaticChromas[i] ?? 0;
    if (circularAngleDiffDeg(h, peakCenter) <= PEAK_WINDOW_DEG) {
      const weight = c * c;
      const rad = (h * Math.PI) / 180;
      sumCos += Math.cos(rad) * weight;
      sumSin += Math.sin(rad) * weight;
      sumChroma += c * weight;
      sumWeight += weight;
    }
  }

  if (sumWeight <= 0) {
    return cloneHue(NEUTRAL_AVATAR_HUE);
  }

  const rawHue = ((Math.atan2(sumSin, sumCos) * 180) / Math.PI + 360) % 360;
  const hue = Math.round(rawHue) % 360;
  const meanChroma = sumChroma / sumWeight;

  const validRatio = chromaticHues.length / opaqueCount;
  const coverageFactor = Math.min(1, validRatio / FULL_COVERAGE_RATIO);
  const chromaProgress = Math.max(
    0,
    Math.min(1, (meanChroma - MIN_OKLCH_CHROMA) / OKLCH_CHROMA_SPAN),
  );
  const scaledChroma =
    MIN_FLOOR_CHROMA +
    chromaProgress * coverageFactor * (MAX_FLOOR_CHROMA - MIN_FLOOR_CHROMA);
  const chroma = Math.round(scaledChroma * 100) / 100;

  return { hue, chroma };
}

function isRemoteHttpUrl(src: string): boolean {
  return src.startsWith('http://') || src.startsWith('https://');
}

/**
 * 在浏览器 / Electron 渲染进程中通过离屏 Canvas 降采样读取像素。
 * 远端 `http://`/`https://` 统一声明 `crossOrigin = 'anonymous'`，若无 CORS 响应头或
 * 触发 `SecurityError` / 图片解码错误，调用方在 `try/catch` 中静默回退中性色。
 */
async function sampleImagePixelsWithCanvas(
  src: string,
  sampleSize: number,
): Promise<Uint8ClampedArray> {
  if (typeof Image === 'undefined') {
    throw new Error('Image constructor unavailable in current runtime');
  }

  const image = await new Promise<HTMLImageElement>((resolve, reject) => {
    const img = new Image();
    if (isRemoteHttpUrl(src)) {
      img.crossOrigin = 'anonymous';
    }
    const cleanup = () => {
      img.onload = null;
      img.onerror = null;
    };
    img.onload = () => {
      cleanup();
      resolve(img);
    };
    img.onerror = () => {
      cleanup();
      reject(new Error('Failed to decode avatar image'));
    };
    img.src = src;
  });

  if (typeof OffscreenCanvas !== 'undefined') {
    const canvas = new OffscreenCanvas(sampleSize, sampleSize);
    try {
      const ctx = canvas.getContext('2d', { willReadFrequently: true });
      if (!ctx) {
        throw new Error('Failed to acquire OffscreenCanvas 2D context');
      }
      ctx.drawImage(image, 0, 0, sampleSize, sampleSize);
      return ctx.getImageData(0, 0, sampleSize, sampleSize).data;
    } finally {
      // 确定性释放离屏画布底层纹理/像素缓冲（含 getImageData 抛 SecurityError 路径）
      canvas.width = 0;
      canvas.height = 0;
    }
  }

  if (typeof document !== 'undefined') {
    const canvas = document.createElement('canvas');
    canvas.width = sampleSize;
    canvas.height = sampleSize;
    try {
      const ctx = canvas.getContext('2d', { willReadFrequently: true });
      if (!ctx) {
        throw new Error('Failed to acquire HTMLCanvasElement 2D context');
      }
      ctx.drawImage(image, 0, 0, sampleSize, sampleSize);
      return ctx.getImageData(0, 0, sampleSize, sampleSize).data;
    } finally {
      // 确定性释放离屏画布底层纹理/像素缓冲
      canvas.width = 0;
      canvas.height = 0;
    }
  }

  throw new Error('Canvas API unavailable in current runtime');
}

/**
 * 同步读取已知的 Bot 头像底板色相：
 * - 命中 9 枚预设头像（主键或语义别名）直接 O(1) 返回校准常量，零解码开销；
 * - 未指定头像但提供 `seed` 时，按确定性哈希解析回退预设并返回其校准色相；
 * - 自定义图片 URL 若已命中 LRU 缓存则立即可用，尚未采样时返回 `null`（交由 `resolveAvatarHue` 异步提取）；
 * - 空值或无法识别的头像标识直接返回中性色 `{ hue: 260, chroma: 0 }`。
 */
export function getAvatarHueSync(
  avatar?: string | null,
  seed?: string | null,
): AvatarHue | null {
  const preset = getBotAvatarPreset(avatar);
  if (preset) {
    return { hue: preset.hue, chroma: preset.chroma };
  }

  const resolvedSrc = resolveBotAvatarSrc(avatar);
  if (resolvedSrc) {
    return readCache(hashAvatarRef(resolvedSrc));
  }

  if (seed?.trim()) {
    const fallbackKey = resolveBotAvatarPresetKeyWithFallback(null, seed);
    const fallbackPreset = getBotAvatarPreset(fallbackKey);
    if (fallbackPreset) {
      return { hue: fallbackPreset.hue, chroma: fallbackPreset.chroma };
    }
  }

  return cloneHue(NEUTRAL_AVATAR_HUE);
}

/**
 * 解析任意 Bot 头像（预设 key、语义别名、安全位图 `data:image/*`、相对路径或受控 `https://` / 回环 `http://` URL）
 * 对应的底板 OKLCH `{ hue, chroma }`：
 * - 预设头像直接查表返回，绝不触发图片解码；
 * - 自定义图片通过离屏 Canvas 采样主色，并按 `avatar_ref` 哈希写入有界 LRU 缓存避免重复解码；
 * - 远端图片缺失 CORS 头抛出 `SecurityError` 或任何解码异常时，静默 `try/catch` 回退中性色 `{ hue: 260, chroma: 0 }`。
 */
export async function resolveAvatarHue(
  avatar?: string | null,
  seed?: string | null,
  options?: ResolveAvatarHueOptions,
): Promise<AvatarHue> {
  const syncResult = getAvatarHueSync(avatar, seed);
  if (syncResult) {
    return syncResult;
  }

  const resolvedSrc = resolveBotAvatarSrc(avatar);
  if (!resolvedSrc) {
    return cloneHue(NEUTRAL_AVATAR_HUE);
  }

  const cacheKey = hashAvatarRef(resolvedSrc);
  const existingPromise = inFlightExtractions.get(cacheKey);
  if (existingPromise) {
    return cloneHue(await existingPromise);
  }

  const generation = cacheGeneration;
  const sampler = options?.sampleImagePixels ?? sampleImagePixelsWithCanvas;
  // 通过微任务启动 sampler，确保 `inFlightExtractions.set(...)` 始终先于同步抛错的 catch/finally 执行，杜绝条目泄漏
  const extractionPromise: Promise<AvatarHue> = Promise.resolve()
    .then(() => sampler(resolvedSrc, SAMPLE_CANVAS_SIZE))
    .then((rgba) => extractDominantHueFromRgba(rgba))
    .catch(() => cloneHue(NEUTRAL_AVATAR_HUE))
    .then((result) =>
      // 若期间触发过 clearAvatarHueCache()，仅返回本次结果而不回写陈旧值污染新缓存
      generation === cacheGeneration
        ? writeCache(cacheKey, result)
        : cloneHue(result),
    )
    .finally(() => {
      if (
        generation === cacheGeneration &&
        inFlightExtractions.get(cacheKey) === extractionPromise
      ) {
        inFlightExtractions.delete(cacheKey);
      }
    });

  inFlightExtractions.set(cacheKey, extractionPromise);
  return cloneHue(await extractionPromise);
}
