import { deflateSync } from 'node:zlib';

import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  DOUBLE_RAF_READY_SCRIPT,
  FINISH_TO_STOP_GRACE_MS,
  FIRST_PAINT_RAF_TIMEOUT_MS,
  isLikelyUnpaintedSolidPng,
  parsePngDimensions,
  waitForWebContentsFirstPaint,
  waitForWebContentsLoadSettle,
} from './screenshot-readiness.js';
import { createMockWebContents } from './test-helpers.js';

function crc32(buf: Buffer): number {
  let crc = 0xffffffff;
  for (const byte of buf) {
    crc ^= byte;
    for (let bit = 0; bit < 8; bit += 1) {
      crc = (crc & 1) !== 0 ? (crc >>> 1) ^ 0xedb88320 : crc >>> 1;
    }
  }
  return (crc ^ 0xffffffff) >>> 0;
}

function pngChunk(type: string, data: Buffer): Buffer {
  const typeBuf = Buffer.from(type, 'ascii');
  const lenBuf = Buffer.alloc(4);
  lenBuf.writeUInt32BE(data.length, 0);
  const crcBuf = Buffer.alloc(4);
  crcBuf.writeUInt32BE(crc32(Buffer.concat([typeBuf, data])), 0);
  return Buffer.concat([lenBuf, typeBuf, data, crcBuf]);
}

function buildTestPng(options: {
  width: number;
  height: number;
  colorType?: 2 | 6;
  pixelAt: (x: number, y: number) => [number, number, number, number];
}): Buffer {
  const { width, height, colorType = 2, pixelAt } = options;
  const bpp = colorType === 6 ? 4 : 3;
  const stride = width * bpp + 1;
  const raw = Buffer.alloc(stride * height);
  for (let y = 0; y < height; y += 1) {
    const rowOffset = y * stride;
    raw[rowOffset] = 0; // Filter None
    for (let x = 0; x < width; x += 1) {
      const [r, g, b, a] = pixelAt(x, y);
      const px = rowOffset + 1 + x * bpp;
      raw[px] = r;
      raw[px + 1] = g;
      raw[px + 2] = b;
      if (bpp === 4) {
        raw[px + 3] = a;
      }
    }
  }
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(width, 0);
  ihdr.writeUInt32BE(height, 4);
  ihdr[8] = 8; // 8-bit depth
  ihdr[9] = colorType;
  ihdr[10] = 0;
  ihdr[11] = 0;
  ihdr[12] = 0;

  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    pngChunk('IHDR', ihdr),
    pngChunk('IDAT', deflateSync(raw)),
    pngChunk('IEND', Buffer.alloc(0)),
  ]);
}

describe('screenshot-readiness', () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  it('parses PNG IHDR dimensions and detects unpainted solid-color frames without false positives', () => {
    const solidDark = buildTestPng({
      width: 640,
      height: 400,
      colorType: 6,
      pixelAt: () => [10, 10, 11, 255],
    });
    expect(parsePngDimensions(solidDark)).toEqual({ width: 640, height: 400 });
    expect(isLikelyUnpaintedSolidPng(solidDark)).toBe(true);

    const colorfulCanvas = buildTestPng({
      width: 256,
      height: 160,
      colorType: 2,
      pixelAt: (x, y) => [(x * 3) & 0xff, (y * 5) & 0xff, (x + y) & 0xff, 255],
    });
    expect(parsePngDimensions(colorfulCanvas)).toEqual({
      width: 256,
      height: 160,
    });
    expect(isLikelyUnpaintedSolidPng(colorfulCanvas)).toBe(false);

    const tinySolidIcon = buildTestPng({
      width: 32,
      height: 32,
      colorType: 2,
      pixelAt: () => [0, 0, 0, 255],
    });
    expect(isLikelyUnpaintedSolidPng(tinySolidIcon)).toBe(false);

    const mockBytes = Buffer.from('mock-png-bytes');
    expect(parsePngDimensions(mockBytes)).toBeNull();
    expect(isLikelyUnpaintedSolidPng(mockBytes)).toBe(false);
  });

  it('waits for main-frame load settle, ignores sub-frame/ERR_ABORTED failures, and cleans up all listeners', async () => {
    vi.useFakeTimers();
    const wc = createMockWebContents();
    const cleanups = new Set<() => void>();

    // 1. Not loading -> resolves immediately without attaching listeners
    await waitForWebContentsLoadSettle(wc, {
      timeoutMs: 2_000,
      pendingWaitCleanups: cleanups,
    });
    expect(cleanups.size).toBe(0);
    expect(wc.listenerCount('did-stop-loading')).toBe(0);

    // 2. Loading -> ignores sub-frame fail & ERR_ABORTED, resolves on did-stop-loading
    wc.setLoadingState({ loading: true, mainFrame: true });
    let resolved = false;
    const waitPromise = waitForWebContentsLoadSettle(wc, {
      timeoutMs: 5_000,
      pendingWaitCleanups: cleanups,
    }).then(() => {
      resolved = true;
    });
    expect(cleanups.size).toBe(1);
    expect(wc.listenerCount('did-stop-loading')).toBe(1);

    wc.emit(
      'did-fail-load',
      {},
      -105,
      'ERR_NAME_NOT_RESOLVED',
      'https://sub',
      false,
    );
    wc.emit('did-fail-load', {}, -3, 'ERR_ABORTED', 'https://main', true);
    await vi.advanceTimersByTimeAsync(0);
    expect(resolved).toBe(false);

    wc.emit('did-stop-loading');
    await waitPromise;
    expect(resolved).toBe(true);
    expect(cleanups.size).toBe(0);
    expect(wc.listenerCount('did-finish-load')).toBe(0);
    expect(wc.listenerCount('did-stop-loading')).toBe(0);
    expect(wc.listenerCount('did-fail-load')).toBe(0);

    // 3. did-finish-load with lingering subresource settles after FINISH_TO_STOP_GRACE_MS
    wc.setLoadingState({ loading: true, mainFrame: true });
    let graceResolved = false;
    const gracePromise = waitForWebContentsLoadSettle(wc, {
      timeoutMs: 5_000,
      pendingWaitCleanups: cleanups,
    }).then(() => {
      graceResolved = true;
    });
    wc.emit('did-finish-load');
    await vi.advanceTimersByTimeAsync(FINISH_TO_STOP_GRACE_MS - 10);
    expect(graceResolved).toBe(false);
    await vi.advanceTimersByTimeAsync(10);
    await gracePromise;
    expect(graceResolved).toBe(true);
    expect(cleanups.size).toBe(0);

    // 4. External cancel hook (tab destroy) immediately unblocks and detaches listeners
    wc.setLoadingState({ loading: true, mainFrame: true });
    let cancelledResolved = false;
    const cancelPromise = waitForWebContentsLoadSettle(wc, {
      timeoutMs: 5_000,
      pendingWaitCleanups: cleanups,
    }).then(() => {
      cancelledResolved = true;
    });
    expect(cleanups.size).toBe(1);
    for (const fn of [...cleanups]) fn();
    await cancelPromise;
    expect(cancelledResolved).toBe(true);
    expect(cleanups.size).toBe(0);
    expect(wc.listenerCount('did-stop-loading')).toBe(0);
  });

  it('runs bounded double requestAnimationFrame first-paint wait and degrades safely on script error or timeout', async () => {
    vi.useFakeTimers();
    const wc = createMockWebContents();
    const cleanups = new Set<() => void>();

    // Normal double-rAF execution
    await waitForWebContentsFirstPaint(wc, {
      timeoutMs: 1_000,
      pendingWaitCleanups: cleanups,
    });
    expect(wc.executedScripts.at(-1)).toBe(DOUBLE_RAF_READY_SCRIPT);
    expect(cleanups.size).toBe(0);

    // Non-HTML / error page rejection never throws
    wc.executeJavaScript = () => Promise.reject(new Error('No script context'));
    await expect(
      waitForWebContentsFirstPaint(wc, {
        timeoutMs: 1_000,
        pendingWaitCleanups: cleanups,
      }),
    ).resolves.toBeUndefined();
    expect(cleanups.size).toBe(0);

    // Stalled rAF (throttled background view) settles at FIRST_PAINT_RAF_TIMEOUT_MS
    wc.executeJavaScript = () => new Promise(() => undefined);
    let timedOut = false;
    const p = waitForWebContentsFirstPaint(wc, {
      timeoutMs: 5_000,
      pendingWaitCleanups: cleanups,
    }).then(() => {
      timedOut = true;
    });
    await vi.advanceTimersByTimeAsync(FIRST_PAINT_RAF_TIMEOUT_MS - 10);
    expect(timedOut).toBe(false);
    await vi.advanceTimersByTimeAsync(10);
    await p;
    expect(timedOut).toBe(true);
    expect(cleanups.size).toBe(0);
  });
});
