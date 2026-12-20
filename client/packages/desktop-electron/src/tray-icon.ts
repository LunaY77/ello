import { deflateSync } from 'node:zlib';

const BASE_TRAY_ICON_SIZE = 18;
const SUPERSAMPLE_GRID = 4;
const PNG_SIGNATURE = Buffer.from([
  0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
]);

const CRC32_TABLE = (() => {
  const table = new Uint32Array(256);
  for (let n = 0; n < 256; n += 1) {
    let c = n;
    for (let k = 0; k < 8; k += 1) {
      c = (c & 1) !== 0 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    }
    table[n] = c >>> 0;
  }
  return table;
})();

function crc32(buf: Buffer): number {
  let crc = 0xffffffff;
  for (let i = 0; i < buf.length; i += 1) {
    const byte = buf[i] ?? 0;
    crc = (CRC32_TABLE[(crc ^ byte) & 0xff] ?? 0) ^ (crc >>> 8);
  }
  return (crc ^ 0xffffffff) >>> 0;
}

function encodePngChunk(type: string, data: Buffer): Buffer {
  const typeBuf = Buffer.from(type, 'ascii');
  const lenBuf = Buffer.alloc(4);
  lenBuf.writeUInt32BE(data.length, 0);
  const crcInput = Buffer.concat([typeBuf, data]);
  const crcBuf = Buffer.alloc(4);
  crcBuf.writeUInt32BE(crc32(crcInput), 0);
  return Buffer.concat([lenBuf, crcInput, crcBuf]);
}

/** 将直通 RGBA 像素缓冲区编码为标准无损 PNG（零外部原生依赖）。 */
export function encodeRgbaToPng(
  rgba: Uint8Array,
  width: number,
  height: number,
): Buffer {
  const stride = width * 4;
  const rawScanlines = Buffer.alloc((stride + 1) * height);
  for (let y = 0; y < height; y += 1) {
    const dstRowOffset = y * (stride + 1);
    rawScanlines[dstRowOffset] = 0; // Filter type 0 (None)
    const srcStart = y * stride;
    Buffer.from(rgba.buffer, rgba.byteOffset + srcStart, stride).copy(
      rawScanlines,
      dstRowOffset + 1,
    );
  }

  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(width, 0);
  ihdr.writeUInt32BE(height, 4);
  ihdr[8] = 8; // 8-bit depth
  ihdr[9] = 6; // RGBA color type
  ihdr[10] = 0; // deflate compression
  ihdr[11] = 0; // adaptive filtering
  ihdr[12] = 0; // non-interlaced

  const compressed = deflateSync(rawScanlines, { level: 9 });
  return Buffer.concat([
    PNG_SIGNATURE,
    encodePngChunk('IHDR', ihdr),
    encodePngChunk('IDAT', compressed),
    encodePngChunk('IEND', Buffer.alloc(0)),
  ]);
}

/**
 * 计算逻辑坐标 `(lx, ly)`（位于 `18x18` 视口空间）是否在 Ello 单色矢量模板图形内：
 * - 外层圆角对话/Agent 方框描边（中心 `(9, 9)`，半宽 `5.6`，圆角 `3.1`，描边宽 `1.6`）；
 * - 内部双圆点 Agent 眼睛标识（`(6.85, 9.0)` 与 `(11.15, 9.0)`，半径 `1.08`）。
 */
function sampleElloVectorGlyph(lx: number, ly: number): boolean {
  const dx = Math.abs(lx - 9);
  const dy = Math.abs(ly - 9);
  const halfExtent = 5.6;
  const cornerRadius = 3.1;
  const halfStroke = 0.8;

  const qx = Math.max(dx - (halfExtent - cornerRadius), 0);
  const qy = Math.max(dy - (halfExtent - cornerRadius), 0);
  const outsideDist = Math.hypot(qx, qy);
  const insideDist = Math.min(
    Math.max(
      dx - (halfExtent - cornerRadius),
      dy - (halfExtent - cornerRadius),
    ),
    0,
  );
  const sdfBox = outsideDist + insideDist - cornerRadius;
  if (Math.abs(sdfBox) <= halfStroke) {
    return true;
  }

  const leftEyeDist = Math.hypot(lx - 6.85, ly - 9);
  const rightEyeDist = Math.hypot(lx - 11.15, ly - 9);
  return leftEyeDist <= 1.08 || rightEyeDist <= 1.08;
}

/**
 * 栅格化并编码 Ello 单色矢量模板托盘图标 PNG（支持 `1x` 18×18 与 `2x` Retina 36×36）：
 * - macOS 菜单栏模板图使用纯黑 RGB (`#000000`) + 4×4 超采样抗锯齿 Alpha，交由系统自动着色；
 * - Windows / Linux 托盘默认使用浅色高对比单色像素（`useLightGlyph: true`），确保深色任务栏清晰可见。
 */
export function renderElloTrayIconPng(options?: {
  scaleFactor?: 1 | 2;
  useLightGlyph?: boolean;
}): { buffer: Buffer; width: number; height: number } {
  const scale = options?.scaleFactor === 2 ? 2 : 1;
  const width = BASE_TRAY_ICON_SIZE * scale;
  const height = BASE_TRAY_ICON_SIZE * scale;
  const channel = options?.useLightGlyph ? 0xf4 : 0x00;
  const rgba = new Uint8Array(width * height * 4);
  const totalSamples = SUPERSAMPLE_GRID * SUPERSAMPLE_GRID;

  for (let py = 0; py < height; py += 1) {
    for (let px = 0; px < width; px += 1) {
      let hits = 0;
      for (let sy = 0; sy < SUPERSAMPLE_GRID; sy += 1) {
        const ly = (py + (sy + 0.5) / SUPERSAMPLE_GRID) / scale;
        for (let sx = 0; sx < SUPERSAMPLE_GRID; sx += 1) {
          const lx = (px + (sx + 0.5) / SUPERSAMPLE_GRID) / scale;
          if (sampleElloVectorGlyph(lx, ly)) {
            hits += 1;
          }
        }
      }
      if (hits > 0) {
        const offset = (py * width + px) * 4;
        rgba[offset] = channel;
        rgba[offset + 1] = channel;
        rgba[offset + 2] = channel;
        rgba[offset + 3] = Math.round((hits / totalSamples) * 255);
      }
    }
  }

  return {
    buffer: encodeRgbaToPng(rgba, width, height),
    width,
    height,
  };
}

export interface MinimalNativeImageInstance {
  addRepresentation?(options: {
    scaleFactor: number;
    width?: number;
    height?: number;
    buffer?: Buffer;
  }): void;
  setTemplateImage?(option: boolean): void;
  isEmpty?(): boolean;
}

export interface MinimalNativeImageFactory {
  createFromBuffer?(
    buffer: Buffer,
    options?: { width?: number; height?: number; scaleFactor?: number },
  ): MinimalNativeImageInstance;
  createEmpty(): unknown;
}

/**
 * 构造非空 Electron `NativeImage` 托盘图标（含 `@1x` / `@2x` 双分辨率与 macOS `Template` 标记）。
 */
export function createElloTrayNativeImage(
  nativeImage: MinimalNativeImageFactory,
  platform: NodeJS.Platform = process.platform,
): unknown {
  if (typeof nativeImage.createFromBuffer !== 'function') {
    return nativeImage.createEmpty();
  }
  const isMac = platform === 'darwin';
  const icon1x = renderElloTrayIconPng({
    scaleFactor: 1,
    useLightGlyph: !isMac,
  });
  const icon2x = renderElloTrayIconPng({
    scaleFactor: 2,
    useLightGlyph: !isMac,
  });
  const image = nativeImage.createFromBuffer(icon1x.buffer, {
    width: icon1x.width,
    height: icon1x.height,
    scaleFactor: 1,
  });
  image.addRepresentation?.({
    scaleFactor: 2,
    width: icon2x.width,
    height: icon2x.height,
    buffer: icon2x.buffer,
  });
  if (isMac) {
    image.setTemplateImage?.(true);
  }
  return image;
}
