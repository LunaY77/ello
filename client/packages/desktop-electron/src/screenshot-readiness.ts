/**
 * Electron `WebContentsView` 截图就绪守卫：
 * - 统一等待受管标签在途主文档导航完成（`did-finish-load` / `did-stop-loading` / 主框架 `did-fail-load`），
 *   受动作超时上限保护并在标签关闭或切换 Profile 时立即清理监听器防泄漏；
 * - 对已挂载可见视图通过超时保护的双 `requestAnimationFrame` 确保渲染进程完成首帧光栅化合成；
 * - 提供轻量纯 Node PNG 尺寸解析与极小纯色未绘制帧识别，供截图路径在刚完成初始加载时触发单次短间隔重采兜底。
 */
import { inflateSync } from 'node:zlib';

import type { ElectronWebContents } from './electron-types.js';
import { isWebContentsDestroyed } from './webcontents-pool.js';

/** `loadURL` 返回后等待 `did-stop-loading` 落地的默认上限（毫秒）。 */
export const DEFAULT_LOAD_SETTLE_AFTER_COMMIT_MS = 2_000;

/** 截图前等待在途初始主文档加载完成的默认超时上限（毫秒）。 */
export const DEFAULT_CAPTURE_LOAD_WAIT_TIMEOUT_MS = 10_000;

/** `did-finish-load` 已触发但子资源仍未停止时，等待 `did-stop-loading` 的短宽限期（毫秒）。 */
export const FINISH_TO_STOP_GRACE_MS = 300;

/** 截图前等待可见视图双 `requestAnimationFrame` 首帧合成的超时上限（毫秒）。 */
export const FIRST_PAINT_RAF_TIMEOUT_MS = 800;

/** 首次捕获命中疑似未绘制纯色帧时，单次重采前的短间隔等待（毫秒）。 */
export const UNPAINTED_FRAME_RETRY_DELAY_MS = 120;

/** 触发纯色未绘制帧像素校验的 PNG 最大字节上限（真实渲染页面通常远大于此值，O(1) 快速跳过）。 */
export const UNPAINTED_SOLID_PNG_MAX_BYTES = 16_384;

/** 未挂载或零尺寸隐藏视图走 CDP 兜底截图时采用的默认逻辑视口尺寸。 */
export const DEFAULT_OFFSCREEN_CAPTURE_WIDTH = 1280;
export const DEFAULT_OFFSCREEN_CAPTURE_HEIGHT = 800;

const PNG_SIGNATURE = Buffer.from([
  0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
]);
const MAX_INSPECT_INFLATE_BYTES = 32 * 1024 * 1024;
const SOLID_COLOR_CHANNEL_TOLERANCE = 2;

/**
 * 在渲染进程内等待两轮 `requestAnimationFrame`，确保样式计算、布局、绘制与首帧合成器提交落地。
 * 非窗口上下文（无 `requestAnimationFrame`）时直接解析为 `false`，绝不抛错。
 */
export const DOUBLE_RAF_READY_SCRIPT =
  'new Promise(function(resolve){if(typeof requestAnimationFrame!=="function"){resolve(false);return;}requestAnimationFrame(function(){requestAnimationFrame(function(){resolve(true);});});})';

/** 判断底层 `WebContents` 当前是否仍处于主框架或整体加载态（兼容无 `isLoadingMainFrame` 的测试替身）。 */
export function isWebContentsLoading(
  wc: ElectronWebContents | undefined,
): boolean {
  if (!wc || isWebContentsDestroyed(wc)) return false;
  return Boolean(wc.isLoadingMainFrame?.() || wc.isLoading?.());
}

/** 判断 `did-fail-load` 事件参数是否表示主框架的真实失败（忽略子 frame 与正常重定向中断 `ERR_ABORTED`）。 */
export function isMainFrameFatalLoadFailure(args: readonly unknown[]): boolean {
  const errorCode = args[1];
  const errorDescription = args[2];
  const isMainFrame = args[4];
  if (isMainFrame === false) return false;
  if (errorCode === -3 || errorDescription === 'ERR_ABORTED') return false;
  return true;
}

export interface WaitForLoadSettleOptions {
  /** 等待上限（毫秒）；`<= 0` 时立即返回。 */
  timeoutMs: number;
  /** 若调用前 `did-finish-load` 已触发，置为 `true` 以启用短宽限期避免无限等流式子资源。 */
  alreadyFinishedLoad?: boolean;
  /** 可选自定义加载态探针（缺省使用 `isWebContentsLoading(wc)`）。 */
  isStillLoading?: () => boolean;
  /** 可选标签级取消注册表：标签销毁或切分区时立刻解绑所有事件与定时器。 */
  pendingWaitCleanups?: Set<() => void>;
}

/**
 * 等待 `WebContents` 当前在途导航完成（`did-stop-loading`、主框架 `did-fail-load`、
 * `did-finish-load` 后短宽限期、视图销毁或超时），并保证在任何退出路径零监听器/定时器泄漏。
 */
export function waitForWebContentsLoadSettle(
  wc: ElectronWebContents,
  options: WaitForLoadSettleOptions,
): Promise<void> {
  const { timeoutMs, pendingWaitCleanups } = options;
  const checkLoading = (): boolean =>
    !isWebContentsDestroyed(wc) &&
    (options.isStillLoading
      ? options.isStillLoading()
      : isWebContentsLoading(wc));

  if (timeoutMs <= 0 || !checkLoading()) {
    return Promise.resolve();
  }

  return new Promise<void>((resolve) => {
    let settled = false;
    let mainTimer: ReturnType<typeof setTimeout> | null = null;
    let finishGraceTimer: ReturnType<typeof setTimeout> | null = null;

    const cleanupAndResolve = () => {
      if (settled) return;
      settled = true;
      if (mainTimer !== null) {
        clearTimeout(mainTimer);
        mainTimer = null;
      }
      if (finishGraceTimer !== null) {
        clearTimeout(finishGraceTimer);
        finishGraceTimer = null;
      }
      pendingWaitCleanups?.delete(cleanupAndResolve);
      if (!isWebContentsDestroyed(wc)) {
        try {
          wc.removeListener('did-finish-load', onFinishLoad);
          wc.removeListener('did-stop-loading', onStopOrClose);
          wc.removeListener('did-fail-load', onFailLoad);
          wc.removeListener('destroyed', onStopOrClose);
          wc.removeListener('render-process-gone', onStopOrClose);
        } catch {
          // 忽略销毁期间事件解绑异常
        }
      }
      resolve();
    };

    const scheduleFinishGrace = () => {
      if (settled || finishGraceTimer !== null) return;
      if (!checkLoading()) {
        cleanupAndResolve();
        return;
      }
      finishGraceTimer = setTimeout(
        cleanupAndResolve,
        Math.min(FINISH_TO_STOP_GRACE_MS, timeoutMs),
      );
    };

    const onFinishLoad = () => {
      scheduleFinishGrace();
    };

    const onStopOrClose = () => {
      cleanupAndResolve();
    };

    const onFailLoad = (...args: unknown[]) => {
      if (isMainFrameFatalLoadFailure(args)) {
        cleanupAndResolve();
      }
    };

    pendingWaitCleanups?.add(cleanupAndResolve);
    wc.on('did-finish-load', onFinishLoad);
    wc.on('did-stop-loading', onStopOrClose);
    wc.on('did-fail-load', onFailLoad);
    wc.on('destroyed', onStopOrClose);
    wc.on('render-process-gone', onStopOrClose);
    mainTimer = setTimeout(cleanupAndResolve, timeoutMs);

    // 二次检查避免监听挂载瞬间已落地导致的竞态
    if (!checkLoading()) {
      cleanupAndResolve();
      return;
    }
    if (options.alreadyFinishedLoad) {
      scheduleFinishGrace();
    }
  });
}

/**
 * 在受超时上限保护的前提下执行双 `requestAnimationFrame`，等待渲染进程完成首帧合成。
 * 对非 HTML、错误页或销毁中的 `WebContents` 安全兜底，绝不向外抛错。
 */
export function waitForWebContentsFirstPaint(
  wc: ElectronWebContents,
  options: {
    timeoutMs: number;
    pendingWaitCleanups?: Set<() => void>;
  },
): Promise<void> {
  const { timeoutMs, pendingWaitCleanups } = options;
  if (timeoutMs <= 0 || !wc.executeJavaScript || isWebContentsDestroyed(wc)) {
    return Promise.resolve();
  }

  const effectiveTimeout = Math.min(timeoutMs, FIRST_PAINT_RAF_TIMEOUT_MS);
  return new Promise<void>((resolve) => {
    let settled = false;
    let timer: ReturnType<typeof setTimeout> | null = null;

    const finish = () => {
      if (settled) return;
      settled = true;
      if (timer !== null) {
        clearTimeout(timer);
        timer = null;
      }
      pendingWaitCleanups?.delete(finish);
      resolve();
    };

    pendingWaitCleanups?.add(finish);
    timer = setTimeout(finish, effectiveTimeout);
    void wc
      .executeJavaScript?.(DOUBLE_RAF_READY_SCRIPT, false)
      .then(finish, finish);
  });
}

/** 可随标签关闭/销毁立即取消并回收定时器的有界延迟。 */
export function sleepCancellable(
  delayMs: number,
  pendingWaitCleanups?: Set<() => void>,
): Promise<void> {
  if (delayMs <= 0) {
    return Promise.resolve();
  }
  return new Promise<void>((resolve) => {
    let settled = false;
    let timer: ReturnType<typeof setTimeout> | null = null;

    const finish = () => {
      if (settled) return;
      settled = true;
      if (timer !== null) {
        clearTimeout(timer);
        timer = null;
      }
      pendingWaitCleanups?.delete(finish);
      resolve();
    };

    pendingWaitCleanups?.add(finish);
    timer = setTimeout(finish, delayMs);
  });
}

/** 从 PNG `IHDR` 头直接解析像素宽高；非法或截断数据返回 `null`。 */
export function parsePngDimensions(
  png: Buffer,
): { width: number; height: number } | null {
  if (png.length < 24) return null;
  if (!png.subarray(0, 8).equals(PNG_SIGNATURE)) return null;
  if (png.subarray(12, 16).toString('ascii') !== 'IHDR') return null;
  const width = png.readUInt32BE(16);
  const height = png.readUInt32BE(20);
  if (width <= 0 || height <= 0) return null;
  return { width, height };
}

function paethPredictor(a: number, b: number, c: number): number {
  const p = a + b - c;
  const pa = Math.abs(p - a);
  const pb = Math.abs(p - b);
  const pc = Math.abs(p - c);
  if (pa <= pb && pa <= pc) return a;
  if (pb <= pc) return b;
  return c;
}

/**
 * 判断 PNG 缓冲区是否疑似未绘制的纯色空帧（例如 `WebContentsView` 首帧尚未光栅化时
 * 返回的 ~4KB 纯暗 `#0a0a0b` 合成缓冲帧）：
 * - 体积超过 `UNPAINTED_SOLID_PNG_MAX_BYTES` 或非真实 PNG 时 O(1) 立即返回 `false`，零开销；
 * - 仅对极小视口级（`>= 64x64`）8-bit RGB/RGBA PNG 解压并校验全图像素是否高度一致。
 */
export function isLikelyUnpaintedSolidPng(png: Buffer): boolean {
  if (png.length === 0 || png.length > UNPAINTED_SOLID_PNG_MAX_BYTES) {
    return false;
  }
  const dims = parsePngDimensions(png);
  if (!dims || dims.width < 64 || dims.height < 64) {
    return false;
  }
  const bitDepth = png[24];
  const colorType = png[25];
  if (bitDepth !== 8 || (colorType !== 2 && colorType !== 6)) {
    return false;
  }
  const bpp = colorType === 6 ? 4 : 3;
  const rowBytes = dims.width * bpp;
  const stride = rowBytes + 1;
  const expectedRawBytes = stride * dims.height;
  if (expectedRawBytes <= 0 || expectedRawBytes > MAX_INSPECT_INFLATE_BYTES) {
    return false;
  }

  const idatChunks: Buffer[] = [];
  let offset = 8;
  while (offset + 12 <= png.length) {
    const chunkLen = png.readUInt32BE(offset);
    const dataStart = offset + 8;
    const dataEnd = dataStart + chunkLen;
    if (dataEnd + 4 > png.length) {
      return false;
    }
    const chunkType = png.subarray(offset + 4, dataStart).toString('ascii');
    if (chunkType === 'IDAT') {
      idatChunks.push(png.subarray(dataStart, dataEnd));
    } else if (chunkType === 'IEND') {
      break;
    }
    offset = dataEnd + 4;
  }
  if (idatChunks.length === 0) {
    return false;
  }

  let raw: Buffer;
  try {
    raw = inflateSync(Buffer.concat(idatChunks), {
      maxOutputLength: expectedRawBytes,
    });
  } catch {
    return false;
  }
  if (raw.length < expectedRawBytes) {
    return false;
  }

  let prevRow = new Uint8Array(rowBytes);
  let curRow = new Uint8Array(rowBytes);
  let refR = -1;
  let refG = -1;
  let refB = -1;
  const stepX = Math.max(1, Math.floor(dims.width / 32));
  const stepY = Math.max(1, Math.floor(dims.height / 32));

  for (let y = 0; y < dims.height; y += 1) {
    const rowStart = y * stride;
    const filterType = raw[rowStart];
    for (let i = 0; i < rowBytes; i += 1) {
      const x = raw[rowStart + 1 + i] ?? 0;
      const a = i >= bpp ? (curRow[i - bpp] ?? 0) : 0;
      const b = prevRow[i] ?? 0;
      const c = i >= bpp ? (prevRow[i - bpp] ?? 0) : 0;
      if (filterType === 0) {
        curRow[i] = x;
      } else if (filterType === 1) {
        curRow[i] = (x + a) & 0xff;
      } else if (filterType === 2) {
        curRow[i] = (x + b) & 0xff;
      } else if (filterType === 3) {
        curRow[i] = (x + ((a + b) >> 1)) & 0xff;
      } else if (filterType === 4) {
        curRow[i] = (x + paethPredictor(a, b, c)) & 0xff;
      } else {
        return false;
      }
    }

    if (y === 0 || y === dims.height - 1 || y % stepY === 0) {
      for (let col = 0; col < dims.width; col += stepX) {
        const px = col * bpp;
        const r = curRow[px] ?? 0;
        const g = curRow[px + 1] ?? 0;
        const b = curRow[px + 2] ?? 0;
        if (refR < 0) {
          refR = r;
          refG = g;
          refB = b;
        } else if (
          Math.abs(r - refR) > SOLID_COLOR_CHANNEL_TOLERANCE ||
          Math.abs(g - refG) > SOLID_COLOR_CHANNEL_TOLERANCE ||
          Math.abs(b - refB) > SOLID_COLOR_CHANNEL_TOLERANCE
        ) {
          return false;
        }
      }
    }

    const swapped = prevRow;
    prevRow = curRow;
    curRow = swapped;
  }

  return refR >= 0;
}
