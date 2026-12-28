/**
 * Deterministic generator for Ello desktop brand icon assets:
 * - build/icon.png  (1024x1024 RGBA PNG)
 * - build/icon.ico  (multi-size Windows ICO: 16, 24, 32, 48, 64, 128, 256 PNG frames)
 * - build/icon.icns (multi-size Apple ICNS container; uses macOS iconutil when available,
 *                    otherwise writes standard PNG-chunk ICNS container: icp4..ic10)
 *
 * Aesthetic matches tray-icon.ts: crisp monochrome obsidian tile (#111214) with
 * subtle inner hairline (#27292E) and off-white (#F4F5F7) geometric rounded Agent frame + twin eyes.
 */
import { execFileSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { deflateSync } from 'node:zlib';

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

function crc32(buf) {
  let crc = 0xffffffff;
  for (let i = 0; i < buf.length; i += 1) {
    crc = (CRC32_TABLE[(crc ^ buf[i]) & 0xff] ?? 0) ^ (crc >>> 8);
  }
  return (crc ^ 0xffffffff) >>> 0;
}

function encodePngChunk(type, data) {
  const typeBuf = Buffer.from(type, 'ascii');
  const lenBuf = Buffer.alloc(4);
  lenBuf.writeUInt32BE(data.length, 0);
  const crcBuf = Buffer.alloc(4);
  crcBuf.writeUInt32BE(crc32(Buffer.concat([typeBuf, data])), 0);
  return Buffer.concat([lenBuf, typeBuf, data, crcBuf]);
}

function encodeRgbaToPng(rgba, size) {
  const stride = size * 4;
  const rawScanlines = Buffer.alloc((stride + 1) * size);
  for (let y = 0; y < size; y += 1) {
    const dstOffset = y * (stride + 1);
    rawScanlines[dstOffset] = 0;
    Buffer.from(rgba.buffer, rgba.byteOffset + y * stride, stride).copy(
      rawScanlines,
      dstOffset + 1,
    );
  }
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(size, 0);
  ihdr.writeUInt32BE(size, 4);
  ihdr[8] = 8;
  ihdr[9] = 6;
  ihdr[10] = 0;
  ihdr[11] = 0;
  ihdr[12] = 0;
  const compressed = deflateSync(rawScanlines, { level: 9 });
  return Buffer.concat([
    PNG_SIGNATURE,
    encodePngChunk('IHDR', ihdr),
    encodePngChunk('IDAT', compressed),
    encodePngChunk('IEND', Buffer.alloc(0)),
  ]);
}

function sdfRoundedBox(dx, dy, halfExtent, cornerRadius) {
  const inner = halfExtent - cornerRadius;
  const qx = Math.max(dx - inner, 0);
  const qy = Math.max(dy - inner, 0);
  const outside = Math.hypot(qx, qy);
  const inside = Math.min(Math.max(dx - inner, dy - inner), 0);
  return outside + inside - cornerRadius;
}

/**
 * Sample normalized coordinate (nx, ny) in [0, 1024] logical icon space.
 * Returns [r, g, b, a] in 0..255.
 */
function sampleIconColor(nx, ny) {
  const dx = Math.abs(nx - 512);
  const dy = Math.abs(ny - 512);

  // Outer macOS/Windows squircle app tile: 824x824 centered in 1024x1024 (half = 412, radius = 186).
  const tileDist = sdfRoundedBox(dx, dy, 412, 186);
  if (tileDist > 0) {
    return null;
  }

  // Ello geometric glyph: rounded Agent frame + twin circular eyes (scaled cleanly from tray-icon.ts 18x18 space).
  const frameDist = sdfRoundedBox(dx, dy, 218, 118);
  const onFrameStroke = Math.abs(frameDist) <= 30;
  const onLeftEye = Math.hypot(nx - 418, ny - 512) <= 44;
  const onRightEye = Math.hypot(nx - 606, ny - 512) <= 44;

  if (onFrameStroke || onLeftEye || onRightEye) {
    return [0xf4, 0xf5, 0xf7, 0xff];
  }

  // Subtle crisp 10px inner tile border (#27292e) over obsidian base (#111214).
  if (tileDist >= -10) {
    return [0x27, 0x29, 0x2e, 0xff];
  }
  return [0x11, 0x12, 0x14, 0xff];
}

function renderIconPng(size) {
  const grid = size >= 512 ? 2 : 4;
  const totalSamples = grid * grid;
  const scale = 1024 / size;
  const rgba = new Uint8Array(size * size * 4);

  for (let py = 0; py < size; py += 1) {
    for (let px = 0; px < size; px += 1) {
      let sumR = 0;
      let sumG = 0;
      let sumB = 0;
      let hits = 0;

      for (let sy = 0; sy < grid; sy += 1) {
        const ny = (py + (sy + 0.5) / grid) * scale;
        for (let sx = 0; sx < grid; sx += 1) {
          const nx = (px + (sx + 0.5) / grid) * scale;
          const sample = sampleIconColor(nx, ny);
          if (sample) {
            sumR += sample[0];
            sumG += sample[1];
            sumB += sample[2];
            hits += 1;
          }
        }
      }

      if (hits > 0) {
        const offset = (py * size + px) * 4;
        rgba[offset] = Math.round(sumR / hits);
        rgba[offset + 1] = Math.round(sumG / hits);
        rgba[offset + 2] = Math.round(sumB / hits);
        rgba[offset + 3] = Math.round((hits / totalSamples) * 255);
      }
    }
  }

  return encodeRgbaToPng(rgba, size);
}

function encodeIco(frames) {
  const count = frames.length;
  const header = Buffer.alloc(6);
  header.writeUInt16LE(0, 0); // Reserved
  header.writeUInt16LE(1, 2); // ICO type
  header.writeUInt16LE(count, 4);

  const dirSize = count * 16;
  const directory = Buffer.alloc(dirSize);
  let dataOffset = 6 + dirSize;

  for (let i = 0; i < count; i += 1) {
    const { size, png } = frames[i];
    const entryOffset = i * 16;
    directory[entryOffset] = size >= 256 ? 0 : size;
    directory[entryOffset + 1] = size >= 256 ? 0 : size;
    directory[entryOffset + 2] = 0; // Palette
    directory[entryOffset + 3] = 0; // Reserved
    directory.writeUInt16LE(1, entryOffset + 4); // Color planes
    directory.writeUInt16LE(32, entryOffset + 6); // Bits per pixel
    directory.writeUInt32LE(png.length, entryOffset + 8);
    directory.writeUInt32LE(dataOffset, entryOffset + 12);
    dataOffset += png.length;
  }

  return Buffer.concat([header, directory, ...frames.map((f) => f.png)]);
}

function encodePngIcnsFallback(pngBySize) {
  const chunks = [
    ['icp4', pngBySize.get(16)],
    ['icp5', pngBySize.get(32)],
    ['icp6', pngBySize.get(64)],
    ['ic07', pngBySize.get(128)],
    ['ic08', pngBySize.get(256)],
    ['ic09', pngBySize.get(512)],
    ['ic10', pngBySize.get(1024)],
  ];
  const encodedChunks = chunks.map(([osType, png]) => {
    const hdr = Buffer.alloc(8);
    hdr.write(osType, 0, 4, 'ascii');
    hdr.writeUInt32BE(png.length + 8, 4);
    return Buffer.concat([hdr, png]);
  });
  const totalLength =
    8 + encodedChunks.reduce((acc, buf) => acc + buf.length, 0);
  const fileHdr = Buffer.alloc(8);
  fileHdr.write('icns', 0, 4, 'ascii');
  fileHdr.writeUInt32BE(totalLength, 4);
  return Buffer.concat([fileHdr, ...encodedChunks]);
}

function main() {
  const pkgRoot = path.resolve(
    path.dirname(fileURLToPath(import.meta.url)),
    '..',
  );
  const buildDir = path.join(pkgRoot, 'build');
  mkdirSync(buildDir, { recursive: true });

  const sizes = [16, 24, 32, 48, 64, 128, 256, 512, 1024];
  const pngBySize = new Map();
  for (const size of sizes) {
    pngBySize.set(size, renderIconPng(size));
  }

  const iconPngPath = path.join(buildDir, 'icon.png');
  writeFileSync(iconPngPath, pngBySize.get(1024));

  const icoSizes = [16, 24, 32, 48, 64, 128, 256];
  const iconIcoPath = path.join(buildDir, 'icon.ico');
  writeFileSync(
    iconIcoPath,
    encodeIco(icoSizes.map((size) => ({ size, png: pngBySize.get(size) }))),
  );

  const iconIcnsPath = path.join(buildDir, 'icon.icns');
  if (process.platform === 'darwin') {
    const tmpRoot = mkdtempSync(path.join(tmpdir(), 'ello-iconset-'));
    try {
      const iconsetDir = path.join(tmpRoot, 'icon.iconset');
      mkdirSync(iconsetDir, { recursive: true });
      const entries = [
        ['icon_16x16.png', 16],
        ['icon_16x16@2x.png', 32],
        ['icon_32x32.png', 32],
        ['icon_32x32@2x.png', 64],
        ['icon_128x128.png', 128],
        ['icon_128x128@2x.png', 256],
        ['icon_256x256.png', 256],
        ['icon_256x256@2x.png', 512],
        ['icon_512x512.png', 512],
        ['icon_512x512@2x.png', 1024],
      ];
      for (const [filename, sz] of entries) {
        writeFileSync(path.join(iconsetDir, filename), pngBySize.get(sz));
      }
      execFileSync('iconutil', ['-c', 'icns', iconsetDir, '-o', iconIcnsPath]);
    } finally {
      rmSync(tmpRoot, { recursive: true, force: true });
    }
  } else {
    writeFileSync(iconIcnsPath, encodePngIcnsFallback(pngBySize));
  }

  console.info(
    `[generate-icons] Wrote ${iconPngPath}, ${iconIcnsPath}, and ${iconIcoPath}`,
  );
}

main();
