import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  clearAvatarHueCache,
  extractDominantHueFromRgba,
  getAvatarHueCacheSize,
  getAvatarHueInFlightSize,
  getAvatarHueSync,
  hashAvatarRef,
  MAX_AVATAR_HUE_CACHE_SIZE,
  NEUTRAL_AVATAR_HUE,
  resolveAvatarHue,
} from './avatar-hue';
import { BOT_AVATAR_PRESETS } from './avatar-presets';

/** 生成指定像素数、固定 RGBA 颜色的测试缓冲区。 */
function solidRgba(
  r: number,
  g: number,
  b: number,
  a = 255,
  pixels = 64,
): Uint8ClampedArray {
  const buf = new Uint8ClampedArray(pixels * 4);
  for (let i = 0; i < pixels; i += 1) {
    buf[i * 4] = r;
    buf[i * 4 + 1] = g;
    buf[i * 4 + 2] = b;
    buf[i * 4 + 3] = a;
  }
  return buf;
}

/** 拼接多段 RGBA 缓冲区以构造带背景/高亮/主题色的复合测试图。 */
function concatRgba(...chunks: Uint8ClampedArray[]): Uint8ClampedArray {
  const total = chunks.reduce((sum, chunk) => sum + chunk.length, 0);
  const out = new Uint8ClampedArray(total);
  let offset = 0;
  for (const chunk of chunks) {
    out.set(chunk, offset);
    offset += chunk.length;
  }
  return out;
}

function circularDiff(a: number, b: number): number {
  return Math.abs(((a - b + 540) % 360) - 180);
}

describe('avatar-hue preset table & offscreen canvas extraction', () => {
  afterEach(() => {
    clearAvatarHueCache();
    vi.unstubAllGlobals();
  });

  it('returns calibrated hue/chroma for all 9 presets (keys & aliases) with zero decoding', async () => {
    expect(BOT_AVATAR_PRESETS).toHaveLength(9);
    const spySampler = vi.fn(() => Promise.resolve(solidRgba(255, 0, 0)));

    for (const preset of BOT_AVATAR_PRESETS) {
      expect(preset.hue).toBeGreaterThanOrEqual(0);
      expect(preset.hue).toBeLessThan(360);
      expect(preset.chroma).toBeGreaterThanOrEqual(0.35);
      expect(preset.chroma).toBeLessThanOrEqual(1.3);

      const syncByKey = getAvatarHueSync(preset.key);
      const syncByAlias = getAvatarHueSync(preset.alias);
      expect(syncByKey).toEqual({ hue: preset.hue, chroma: preset.chroma });
      expect(syncByAlias).toEqual({ hue: preset.hue, chroma: preset.chroma });

      const asyncByKey = await resolveAvatarHue(preset.key, undefined, {
        sampleImagePixels: spySampler,
      });
      const asyncByAlias = await resolveAvatarHue(preset.alias, undefined, {
        sampleImagePixels: spySampler,
      });
      expect(asyncByKey).toEqual({ hue: preset.hue, chroma: preset.chroma });
      expect(asyncByAlias).toEqual({ hue: preset.hue, chroma: preset.chroma });
    }

    expect(spySampler).not.toHaveBeenCalled();
  });

  it('resolves deterministic fallback preset hue when seed is given and neutral when empty', async () => {
    expect(getAvatarHueSync(null)).toEqual(NEUTRAL_AVATAR_HUE);
    expect(getAvatarHueSync('')).toEqual(NEUTRAL_AVATAR_HUE);
    expect(getAvatarHueSync('preset:unknown')).toEqual(NEUTRAL_AVATAR_HUE);
    expect(await resolveAvatarHue(undefined)).toEqual(NEUTRAL_AVATAR_HUE);

    const seededA = getAvatarHueSync(null, 'bot-alpha');
    const seededB = await resolveAvatarHue(undefined, '  bot-alpha  ');
    expect(seededA).toEqual(seededB);
    expect(seededA).not.toBeNull();
    expect(
      BOT_AVATAR_PRESETS.some(
        (preset) =>
          preset.hue === seededA?.hue && preset.chroma === seededA.chroma,
      ),
    ).toBe(true);
  });

  it('extracts dominant OKLCH hue while filtering dark, bright, transparent, and low-saturation pixels', () => {
    // 空缓冲、全透明、全黑、全白、中性灰均回退中性色
    expect(extractDominantHueFromRgba(new Uint8ClampedArray(0))).toEqual(
      NEUTRAL_AVATAR_HUE,
    );
    expect(extractDominantHueFromRgba(solidRgba(255, 0, 0, 0))).toEqual(
      NEUTRAL_AVATAR_HUE,
    );
    expect(extractDominantHueFromRgba(solidRgba(10, 10, 10, 255))).toEqual(
      NEUTRAL_AVATAR_HUE,
    );
    expect(extractDominantHueFromRgba(solidRgba(248, 248, 248, 255))).toEqual(
      NEUTRAL_AVATAR_HUE,
    );
    expect(extractDominantHueFromRgba(solidRgba(128, 128, 128, 255))).toEqual(
      NEUTRAL_AVATAR_HUE,
    );

    // 70% 黑底 + 白底 + 中性灰，叠加 30% 亮青蓝（sRGB #1698e0 ≈ OKLCH H ~ 238°）
    const mixedBlue = concatRgba(
      solidRgba(18, 18, 20, 255, 30),
      solidRgba(250, 250, 250, 255, 25),
      solidRgba(125, 128, 130, 255, 15),
      solidRgba(22, 152, 224, 255, 30),
    );
    const blueHue = extractDominantHueFromRgba(mixedBlue);
    expect(circularDiff(blueHue.hue, 238)).toBeLessThan(10);
    expect(blueHue.chroma).toBeGreaterThanOrEqual(0.35);
    expect(blueHue.chroma).toBeLessThanOrEqual(1.3);

    // 验证 0°/360° 跨界（洋红偏红 + 珊瑚粉混合）仍正确收敛到 0° 附近而非错误平均到 180°
    const redMagentaWrap = concatRgba(
      solidRgba(210, 42, 118, 255, 32), // OKLCH H ≈ 357°
      solidRgba(220, 56, 98, 255, 32), // OKLCH H ≈ 7°
    );
    const wrapHue = extractDominantHueFromRgba(redMagentaWrap);
    expect(circularDiff(wrapHue.hue, 2)).toBeLessThan(15);
    expect(wrapHue.chroma).toBeGreaterThanOrEqual(0.35);
  });

  it('samples custom data:image/* avatars, deduplicates concurrent calls, and bounds LRU cache by avatar_ref hash', async () => {
    const dataUrl = 'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAAB';
    expect(getAvatarHueSync(dataUrl)).toBeNull();

    let callCount = 0;
    const sampler = vi.fn(async () => {
      callCount += 1;
      await Promise.resolve();
      // 鲜艳翠绿（sRGB #1aa86a ≈ OKLCH H ~ 156°）
      return solidRgba(26, 168, 106, 255, 64);
    });

    // 并发请求同一头像只触发一次解码
    const [first, second] = await Promise.all([
      resolveAvatarHue(dataUrl, undefined, { sampleImagePixels: sampler }),
      resolveAvatarHue(dataUrl, undefined, { sampleImagePixels: sampler }),
    ]);
    expect(callCount).toBe(1);
    expect(first).toEqual(second);
    expect(circularDiff(first.hue, 156)).toBeLessThan(10);

    // 命中同步缓存，不再触发采样
    expect(getAvatarHueSync(dataUrl)).toEqual(first);
    const third = await resolveAvatarHue(dataUrl, undefined, {
      sampleImagePixels: sampler,
    });
    expect(third).toEqual(first);
    expect(callCount).toBe(1);

    // 验证不同输入哈希稳定且有界 LRU 淘汰生效
    expect(hashAvatarRef(dataUrl)).toBe(hashAvatarRef(dataUrl));
    expect(hashAvatarRef(dataUrl)).not.toBe(hashAvatarRef(`${dataUrl}=`));

    const totalInserts = MAX_AVATAR_HUE_CACHE_SIZE + 12;
    const makeSampleDataUrl = (tag: string) =>
      `data:image/png;base64,${Buffer.from(tag).toString('base64')}`;
    const firstKeyUrl = makeSampleDataUrl('evict-candidate-0');
    for (let i = 0; i < totalInserts; i += 1) {
      const url =
        i === 0 ? firstKeyUrl : makeSampleDataUrl(`evict-candidate-${i}`);
      await resolveAvatarHue(url, undefined, {
        sampleImagePixels: () => Promise.resolve(solidRgba(120, 70, 230)),
      });
    }
    expect(getAvatarHueCacheSize()).toBe(MAX_AVATAR_HUE_CACHE_SIZE);
    // 最早条目已被 LRU 淘汰，最新条目仍在缓存中
    expect(getAvatarHueSync(firstKeyUrl)).toBeNull();
    expect(
      getAvatarHueSync(
        makeSampleDataUrl(`evict-candidate-${totalInserts - 1}`),
      ),
    ).not.toBeNull();

    // 验证 LRU 访问刷新：填满缓存后触碰最旧项，再插入新项应淘汰次旧项而保留被刷新的项
    clearAvatarHueCache();
    for (let i = 0; i < MAX_AVATAR_HUE_CACHE_SIZE; i += 1) {
      await resolveAvatarHue(makeSampleDataUrl(`lru-item-${i}`), undefined, {
        sampleImagePixels: () => Promise.resolve(solidRgba(26, 168, 106)),
      });
    }
    expect(getAvatarHueCacheSize()).toBe(MAX_AVATAR_HUE_CACHE_SIZE);
    // 访问 lru-item-0 将其刷新为 MRU，此时 lru-item-1 成为最旧条目
    expect(getAvatarHueSync(makeSampleDataUrl('lru-item-0'))).not.toBeNull();
    await resolveAvatarHue(makeSampleDataUrl('lru-item-new'), undefined, {
      sampleImagePixels: () => Promise.resolve(solidRgba(22, 152, 224)),
    });
    expect(getAvatarHueCacheSize()).toBe(MAX_AVATAR_HUE_CACHE_SIZE);
    expect(getAvatarHueSync(makeSampleDataUrl('lru-item-0'))).not.toBeNull();
    expect(getAvatarHueSync(makeSampleDataUrl('lru-item-1'))).toBeNull();
    expect(getAvatarHueSync(makeSampleDataUrl('lru-item-new'))).not.toBeNull();
  });

  it('does not leak in-flight entries on synchronous sampler throws or clearAvatarHueCache() races', async () => {
    const syncThrowUrl = `data:image/png;base64,${Buffer.from('sync-throw-avatar').toString('base64')}`;
    const syncThrowSampler = vi.fn(() => {
      throw new Error('synchronous boom');
    });

    const fallback = await resolveAvatarHue(syncThrowUrl, undefined, {
      sampleImagePixels: syncThrowSampler,
    });
    expect(fallback).toEqual(NEUTRAL_AVATAR_HUE);
    expect(getAvatarHueInFlightSize()).toBe(0);

    // 清空缓存后再次用健康采样器解析同一 URL，验证没有残留死锁句柄
    clearAvatarHueCache();
    const healthy = await resolveAvatarHue(syncThrowUrl, undefined, {
      sampleImagePixels: () => Promise.resolve(solidRgba(22, 152, 224)),
    });
    expect(circularDiff(healthy.hue, 238)).toBeLessThan(10);
    expect(getAvatarHueInFlightSize()).toBe(0);

    // 验证 clearAvatarHueCache() 与在途提取并发：旧提取不得回写陈旧值或误删新提取句柄
    clearAvatarHueCache();
    const raceUrl = `data:image/png;base64,${Buffer.from('clear-race-avatar').toString('base64')}`;
    let resolveOld: ((pixels: Uint8ClampedArray) => void) | undefined;
    let resolveNew: ((pixels: Uint8ClampedArray) => void) | undefined;
    const oldPromise = resolveAvatarHue(raceUrl, undefined, {
      sampleImagePixels: () =>
        new Promise<Uint8ClampedArray>((resolve) => {
          resolveOld = resolve;
        }),
    });
    expect(getAvatarHueInFlightSize()).toBe(1);
    await Promise.resolve();
    expect(resolveOld).toBeTypeOf('function');

    // 清理缓存并立即发起新提取
    clearAvatarHueCache();
    expect(getAvatarHueInFlightSize()).toBe(0);
    const newPromise = resolveAvatarHue(raceUrl, undefined, {
      sampleImagePixels: () =>
        new Promise<Uint8ClampedArray>((resolve) => {
          resolveNew = resolve;
        }),
    });
    expect(getAvatarHueInFlightSize()).toBe(1);
    await Promise.resolve();
    expect(resolveNew).toBeTypeOf('function');

    // 先完成旧提取（红色）：不得污染缓存，也不得删除仍在途的新提取句柄
    resolveOld?.(solidRgba(220, 40, 40));
    const oldResult = await oldPromise;
    expect(oldResult.chroma).toBeGreaterThan(0);
    expect(getAvatarHueSync(raceUrl)).toBeNull();
    expect(getAvatarHueInFlightSize()).toBe(1);

    // 完成新提取（翠绿）：正常写入缓存并清零在途表
    resolveNew?.(solidRgba(26, 168, 106));
    const newResult = await newPromise;
    expect(circularDiff(newResult.hue, 156)).toBeLessThan(10);
    expect(getAvatarHueSync(raceUrl)).toEqual(newResult);
    expect(getAvatarHueInFlightSize()).toBe(0);
  });

  it('silently falls back to neutral hue on CORS SecurityError or image decode failure', async () => {
    const remoteUrl = 'https://cdn.example.com/no-cors-avatar.png';
    const securityErrorSampler = vi.fn(() =>
      Promise.reject(
        new DOMException(
          'The canvas has been tainted by cross-origin data.',
          'SecurityError',
        ),
      ),
    );

    const corsResult = await resolveAvatarHue(remoteUrl, undefined, {
      sampleImagePixels: securityErrorSampler,
    });
    expect(corsResult).toEqual(NEUTRAL_AVATAR_HUE);
    expect(securityErrorSampler).toHaveBeenCalledTimes(1);

    // 失败回退同样写入缓存，避免重复拉取无 CORS 远端图
    const cachedFallback = await resolveAvatarHue(remoteUrl, undefined, {
      sampleImagePixels: securityErrorSampler,
    });
    expect(cachedFallback).toEqual(NEUTRAL_AVATAR_HUE);
    expect(securityErrorSampler).toHaveBeenCalledTimes(1);

    // 模拟真实浏览器路径：Image 加载成功并设置 crossOrigin='anonymous'，但 OffscreenCanvas.getImageData 抛 SecurityError
    let observedCrossOrigin: string | null = null;
    const createdCanvases: { width: number; height: number }[] = [];
    class StubImage {
      crossOrigin: string | null = null;
      onload: (() => void) | null = null;
      onerror: (() => void) | null = null;
      set src(_value: string) {
        observedCrossOrigin = this.crossOrigin;
        queueMicrotask(() => {
          this.onload?.();
        });
      }
    }
    class TaintedOffscreenCanvas {
      width: number;
      height: number;
      constructor(width: number, height: number) {
        this.width = width;
        this.height = height;
        createdCanvases.push(this);
      }
      getContext() {
        return {
          drawImage: () => undefined,
          getImageData: () => {
            throw new DOMException(
              'Tainted canvases may not be exported.',
              'SecurityError',
            );
          },
        };
      }
    }

    vi.stubGlobal('Image', StubImage);
    vi.stubGlobal('OffscreenCanvas', TaintedOffscreenCanvas);

    const browserCorsResult = await resolveAvatarHue(
      'https://untrusted.example.com/avatar.jpg',
    );
    expect(observedCrossOrigin).toBe('anonymous');
    expect(browserCorsResult).toEqual(NEUTRAL_AVATAR_HUE);
    // 验证 SecurityError 异常路径同样确定性释放离屏 Canvas 缓冲
    expect(createdCanvases).toHaveLength(1);
    expect(createdCanvases[0]?.width).toBe(0);
    expect(createdCanvases[0]?.height).toBe(0);
    expect(getAvatarHueInFlightSize()).toBe(0);

    // 模拟 HTMLCanvasElement 回退路径（无 OffscreenCanvas 时）并验证成功采样后释放画布尺寸
    const htmlCanvases: { width: number; height: number }[] = [];
    vi.stubGlobal('OffscreenCanvas', undefined);
    vi.stubGlobal('document', {
      createElement: () => {
        const canvas = {
          width: 0,
          height: 0,
          getContext: () => ({
            drawImage: () => undefined,
            getImageData: () => ({ data: solidRgba(26, 168, 106, 255, 64) }),
          }),
        };
        htmlCanvases.push(canvas);
        return canvas;
      },
    });
    const htmlCanvasResult = await resolveAvatarHue(
      `data:image/png;base64,${Buffer.from('html-canvas-fallback').toString('base64')}`,
    );
    expect(circularDiff(htmlCanvasResult.hue, 156)).toBeLessThan(10);
    expect(htmlCanvases).toHaveLength(1);
    expect(htmlCanvases[0]?.width).toBe(0);
    expect(htmlCanvases[0]?.height).toBe(0);

    // 模拟损坏的 data:image/* 触发 onerror
    class FailingImage {
      crossOrigin: string | null = null;
      onload: (() => void) | null = null;
      onerror: (() => void) | null = null;
      set src(_value: string) {
        queueMicrotask(() => {
          this.onerror?.();
        });
      }
    }
    vi.stubGlobal('Image', FailingImage);

    const corruptResult = await resolveAvatarHue(
      `data:image/png;base64,${Buffer.from('not-valid-image').toString('base64')}`,
    );
    expect(corruptResult).toEqual(NEUTRAL_AVATAR_HUE);
  });
});
