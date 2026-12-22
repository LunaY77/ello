/**
 * 零依赖纯 TypeScript ISO/IEC 18004 QR Code 编码器（Byte 模式，ECC 等级 M，Version 1–15，支持最长 412 字节 UTF-8）。
 *
 * 专用于本地离线渲染 `ello://pair?v=1&...` 高对比度黑白 SVG 二维码（无外网请求、无第三方依赖）。
 */

export interface QrMatrix {
  version: number;
  size: number;
  modules: readonly (readonly boolean[])[];
  /** 合并同行的连续暗码点生成的紧凑 SVG `<path d="...">` 路径（坐标系 `0..size`）。 */
  svgPath: string;
}

/** ISO/IEC 18004 ECC 等级 M 各版本总码字、纠错码字及 RS 分块配置（Version 1..15）。 */
interface VersionEccSpec {
  version: number;
  /** 本版本最大可编码 Byte 载荷字节数（含模式与字符计数头后扣除）。 */
  maxBytes: number;
  ecPerBlock: number;
  blocksGroup1: number;
  dataPerBlock1: number;
  blocksGroup2: number;
  dataPerBlock2: number;
}

// 严格对应 ISO/IEC 18004 Table 7 & Table 9 (Error Correction Level M)
const VERSION_SPECS_M: readonly VersionEccSpec[] = [
  {
    version: 1,
    maxBytes: 14,
    ecPerBlock: 10,
    blocksGroup1: 1,
    dataPerBlock1: 16,
    blocksGroup2: 0,
    dataPerBlock2: 0,
  },
  {
    version: 2,
    maxBytes: 26,
    ecPerBlock: 16,
    blocksGroup1: 1,
    dataPerBlock1: 28,
    blocksGroup2: 0,
    dataPerBlock2: 0,
  },
  {
    version: 3,
    maxBytes: 42,
    ecPerBlock: 26,
    blocksGroup1: 1,
    dataPerBlock1: 44,
    blocksGroup2: 0,
    dataPerBlock2: 0,
  },
  {
    version: 4,
    maxBytes: 62,
    ecPerBlock: 18,
    blocksGroup1: 2,
    dataPerBlock1: 32,
    blocksGroup2: 0,
    dataPerBlock2: 0,
  },
  {
    version: 5,
    maxBytes: 84,
    ecPerBlock: 24,
    blocksGroup1: 2,
    dataPerBlock1: 43,
    blocksGroup2: 0,
    dataPerBlock2: 0,
  },
  {
    version: 6,
    maxBytes: 106,
    ecPerBlock: 16,
    blocksGroup1: 4,
    dataPerBlock1: 27,
    blocksGroup2: 0,
    dataPerBlock2: 0,
  },
  {
    version: 7,
    maxBytes: 122,
    ecPerBlock: 18,
    blocksGroup1: 4,
    dataPerBlock1: 31,
    blocksGroup2: 0,
    dataPerBlock2: 0,
  },
  {
    version: 8,
    maxBytes: 152,
    ecPerBlock: 22,
    blocksGroup1: 2,
    dataPerBlock1: 38,
    blocksGroup2: 2,
    dataPerBlock2: 39,
  },
  {
    version: 9,
    maxBytes: 180,
    ecPerBlock: 22,
    blocksGroup1: 3,
    dataPerBlock1: 36,
    blocksGroup2: 2,
    dataPerBlock2: 37,
  },
  {
    version: 10,
    maxBytes: 213,
    ecPerBlock: 26,
    blocksGroup1: 4,
    dataPerBlock1: 43,
    blocksGroup2: 1,
    dataPerBlock2: 44,
  },
  {
    version: 11,
    maxBytes: 251,
    ecPerBlock: 30,
    blocksGroup1: 1,
    dataPerBlock1: 50,
    blocksGroup2: 4,
    dataPerBlock2: 51,
  },
  {
    version: 12,
    maxBytes: 287,
    ecPerBlock: 22,
    blocksGroup1: 6,
    dataPerBlock1: 36,
    blocksGroup2: 2,
    dataPerBlock2: 37,
  },
  {
    version: 13,
    maxBytes: 331,
    ecPerBlock: 22,
    blocksGroup1: 8,
    dataPerBlock1: 37,
    blocksGroup2: 1,
    dataPerBlock2: 38,
  },
  {
    version: 14,
    maxBytes: 362,
    ecPerBlock: 24,
    blocksGroup1: 4,
    dataPerBlock1: 40,
    blocksGroup2: 5,
    dataPerBlock2: 41,
  },
  {
    version: 15,
    maxBytes: 412,
    ecPerBlock: 24,
    blocksGroup1: 5,
    dataPerBlock1: 41,
    blocksGroup2: 5,
    dataPerBlock2: 42,
  },
];

/** ISO/IEC 18004 Annex E 对齐图形中心坐标表（Version 1..15）。 */
const ALIGNMENT_POSITIONS: Record<number, readonly number[]> = {
  1: [],
  2: [6, 18],
  3: [6, 22],
  4: [6, 26],
  5: [6, 30],
  6: [6, 34],
  7: [6, 22, 38],
  8: [6, 24, 42],
  9: [6, 26, 46],
  10: [6, 28, 50],
  11: [6, 30, 54],
  12: [6, 32, 58],
  13: [6, 34, 62],
  14: [6, 26, 46, 66],
  15: [6, 26, 48, 70],
};

function byteAt(arr: Uint8Array, index: number): number {
  return arr[index] ?? 0;
}

function cellAt(
  grid: readonly (readonly boolean[])[],
  r: number,
  c: number,
): boolean {
  return grid[r]?.[c] ?? false;
}

function setCell(
  grid: boolean[][],
  r: number,
  c: number,
  value: boolean,
): void {
  const row = grid[r];
  if (row) {
    row[c] = value;
  }
}

// GF(256) 指数/对数表（本原多项式 x^8 + x^4 + x^3 + x^2 + 1 = 0x11d）
const GF_EXP = new Uint8Array(512);
const GF_LOG = new Uint8Array(256);
(() => {
  let x = 1;
  for (let i = 0; i < 255; i += 1) {
    GF_EXP[i] = x;
    GF_LOG[x] = i;
    x <<= 1;
    if (x & 0x100) x ^= 0x11d;
  }
  for (let i = 255; i < 512; i += 1) {
    GF_EXP[i] = byteAt(GF_EXP, i - 255);
  }
})();

function gfMul(a: number, b: number): number {
  if (a === 0 || b === 0) return 0;
  return byteAt(GF_EXP, byteAt(GF_LOG, a) + byteAt(GF_LOG, b));
}

function rsGeneratorPoly(degree: number): Uint8Array {
  let poly = new Uint8Array([1]);
  for (let i = 0; i < degree; i += 1) {
    const next = new Uint8Array(poly.length + 1);
    const factor = byteAt(GF_EXP, i);
    for (let j = 0; j < poly.length; j += 1) {
      const p = byteAt(poly, j);
      next[j] = byteAt(next, j) ^ p;
      next[j + 1] = byteAt(next, j + 1) ^ gfMul(p, factor);
    }
    poly = next;
  }
  return poly;
}

function rsComputeRemainder(data: Uint8Array, ecCount: number): Uint8Array {
  const gen = rsGeneratorPoly(ecCount);
  const remainder = new Uint8Array(ecCount);
  for (let i = 0; i < data.length; i += 1) {
    const factor = byteAt(data, i) ^ byteAt(remainder, 0);
    for (let j = 0; j < ecCount - 1; j += 1) {
      remainder[j] = byteAt(remainder, j + 1);
    }
    remainder[ecCount - 1] = 0;
    for (let j = 0; j < ecCount; j += 1) {
      remainder[j] = byteAt(remainder, j) ^ gfMul(byteAt(gen, j + 1), factor);
    }
  }
  return remainder;
}

function encodeDataCodewords(
  bytes: Uint8Array,
  spec: VersionEccSpec,
): Uint8Array {
  const totalDataCodewords =
    spec.blocksGroup1 * spec.dataPerBlock1 +
    spec.blocksGroup2 * spec.dataPerBlock2;
  const totalBits = totalDataCodewords * 8;
  const bits: number[] = [];

  const pushBits = (value: number, length: number) => {
    for (let i = length - 1; i >= 0; i -= 1) {
      bits.push((value >>> i) & 1);
    }
  };

  // Byte mode indicator (0100) + character count (8 bits for V1..9, 16 bits for V10..15)
  pushBits(0b0100, 4);
  pushBits(bytes.length, spec.version <= 9 ? 8 : 16);
  for (let i = 0; i < bytes.length; i += 1) {
    pushBits(byteAt(bytes, i), 8);
  }

  // Terminator (up to 4 zero bits)
  const terminatorLen = Math.min(4, totalBits - bits.length);
  for (let i = 0; i < terminatorLen; i += 1) bits.push(0);

  // Align to byte boundary
  while (bits.length % 8 !== 0) bits.push(0);

  const codewords = new Uint8Array(totalDataCodewords);
  const byteCount = bits.length / 8;
  for (let i = 0; i < byteCount; i += 1) {
    let b = 0;
    for (let j = 0; j < 8; j += 1) {
      b = (b << 1) | (bits[i * 8 + j] ?? 0);
    }
    codewords[i] = b;
  }

  // Pad codewords alternating 0xEC, 0x11
  const padBytes = [0xec, 0x11];
  for (let i = byteCount, p = 0; i < totalDataCodewords; i += 1, p += 1) {
    codewords[i] = padBytes[p % 2] ?? 0xec;
  }
  return codewords;
}

function interleaveBlocks(data: Uint8Array, spec: VersionEccSpec): Uint8Array {
  const dataBlocks: Uint8Array[] = [];
  const ecBlocks: Uint8Array[] = [];
  let offset = 0;

  for (let i = 0; i < spec.blocksGroup1; i += 1) {
    const block = data.subarray(offset, offset + spec.dataPerBlock1);
    offset += spec.dataPerBlock1;
    dataBlocks.push(block);
    ecBlocks.push(rsComputeRemainder(block, spec.ecPerBlock));
  }
  for (let i = 0; i < spec.blocksGroup2; i += 1) {
    const block = data.subarray(offset, offset + spec.dataPerBlock2);
    offset += spec.dataPerBlock2;
    dataBlocks.push(block);
    ecBlocks.push(rsComputeRemainder(block, spec.ecPerBlock));
  }

  const maxDataLen = Math.max(spec.dataPerBlock1, spec.dataPerBlock2);
  const totalLen =
    data.length + (spec.blocksGroup1 + spec.blocksGroup2) * spec.ecPerBlock;
  const out = new Uint8Array(totalLen);
  let outIdx = 0;

  for (let i = 0; i < maxDataLen; i += 1) {
    for (const block of dataBlocks) {
      if (i < block.length) {
        out[outIdx++] = byteAt(block, i);
      }
    }
  }
  for (let i = 0; i < spec.ecPerBlock; i += 1) {
    for (const ec of ecBlocks) {
      out[outIdx++] = byteAt(ec, i);
    }
  }
  return out;
}

function bchFormatBits(ecLevelBits: number, mask: number): number {
  const data = (ecLevelBits << 3) | mask;
  let rem = data << 10;
  for (let i = 14; i >= 10; i -= 1) {
    if ((rem >>> i) & 1) {
      rem ^= 0x537 << (i - 10);
    }
  }
  return ((data << 10) | rem) ^ 0x5412;
}

function bchVersionBits(version: number): number {
  let rem = version << 12;
  for (let i = 17; i >= 12; i -= 1) {
    if ((rem >>> i) & 1) {
      rem ^= 0x1f25 << (i - 12);
    }
  }
  return (version << 12) | rem;
}

function maskCondition(mask: number, row: number, col: number): boolean {
  switch (mask) {
    case 0:
      return (row + col) % 2 === 0;
    case 1:
      return row % 2 === 0;
    case 2:
      return col % 3 === 0;
    case 3:
      return (row + col) % 3 === 0;
    case 4:
      return (Math.floor(row / 2) + Math.floor(col / 3)) % 2 === 0;
    case 5:
      return ((row * col) % 2) + ((row * col) % 3) === 0;
    case 6:
      return (((row * col) % 2) + ((row * col) % 3)) % 2 === 0;
    default:
      return (((row + col) % 2) + ((row * col) % 3)) % 2 === 0;
  }
}

function placeFunctionPatterns(
  size: number,
  version: number,
  modules: boolean[][],
  isFunction: boolean[][],
): void {
  const setFn = (r: number, c: number, dark: boolean) => {
    if (r >= 0 && r < size && c >= 0 && c < size) {
      setCell(modules, r, c, dark);
      setCell(isFunction, r, c, true);
    }
  };

  // 3 Finder patterns + 1-module white separator
  const drawFinder = (top: number, left: number) => {
    for (let dy = -1; dy <= 7; dy += 1) {
      for (let dx = -1; dx <= 7; dx += 1) {
        const r = top + dy;
        const c = left + dx;
        if (r < 0 || r >= size || c < 0 || c >= size) continue;
        const inOuter = dy >= 0 && dy <= 6 && dx >= 0 && dx <= 6;
        const onBorder = dy === 0 || dy === 6 || dx === 0 || dx === 6;
        const inCenter = dy >= 2 && dy <= 4 && dx >= 2 && dx <= 4;
        setFn(r, c, inOuter && (onBorder || inCenter));
      }
    }
  };
  drawFinder(0, 0);
  drawFinder(0, size - 7);
  drawFinder(size - 7, 0);

  // Timing patterns
  for (let i = 8; i < size - 8; i += 1) {
    setFn(6, i, i % 2 === 0);
    setFn(i, 6, i % 2 === 0);
  }

  // Alignment patterns
  const centers = ALIGNMENT_POSITIONS[version] ?? [];
  for (const rCenter of centers) {
    for (const cCenter of centers) {
      if (
        (rCenter <= 8 && cCenter <= 8) ||
        (rCenter <= 8 && cCenter >= size - 9) ||
        (rCenter >= size - 9 && cCenter <= 8)
      ) {
        continue;
      }
      for (let dy = -2; dy <= 2; dy += 1) {
        for (let dx = -2; dx <= 2; dx += 1) {
          const dist = Math.max(Math.abs(dy), Math.abs(dx));
          setFn(rCenter + dy, cCenter + dx, dist !== 1);
        }
      }
    }
  }

  // Dark module
  setFn(4 * version + 9, 8, true);

  // Reserve format info strips
  for (let i = 0; i <= 8; i += 1) {
    if (i !== 6) {
      setCell(isFunction, 8, i, true);
      setCell(isFunction, i, 8, true);
    }
  }
  for (let i = 0; i < 8; i += 1) {
    setCell(isFunction, 8, size - 1 - i, true);
  }
  for (let i = 0; i < 7; i += 1) {
    setCell(isFunction, size - 1 - i, 8, true);
  }

  // Version info blocks (Version >= 7)
  if (version >= 7) {
    const bits = bchVersionBits(version);
    for (let i = 0; i < 18; i += 1) {
      const bit = Boolean((bits >>> i) & 1);
      const a = Math.floor(i / 3);
      const b = size - 11 + (i % 3);
      setFn(a, b, bit);
      setFn(b, a, bit);
    }
  }
}

function writeFormatInfo(
  size: number,
  mask: number,
  modules: boolean[][],
): void {
  // ECC Level M format indicator bits = 00
  const bits = bchFormatBits(0b00, mask);
  const coordsA: readonly [number, number][] = [
    [8, 0],
    [8, 1],
    [8, 2],
    [8, 3],
    [8, 4],
    [8, 5],
    [8, 7],
    [8, 8],
    [7, 8],
    [5, 8],
    [4, 8],
    [3, 8],
    [2, 8],
    [1, 8],
    [0, 8],
  ];
  const coordsB: readonly [number, number][] = [
    [size - 1, 8],
    [size - 2, 8],
    [size - 3, 8],
    [size - 4, 8],
    [size - 5, 8],
    [size - 6, 8],
    [size - 7, 8],
    [8, size - 8],
    [8, size - 7],
    [8, size - 6],
    [8, size - 5],
    [8, size - 4],
    [8, size - 3],
    [8, size - 2],
    [8, size - 1],
  ];
  for (let i = 0; i < 15; i += 1) {
    const dark = Boolean((bits >>> (14 - i)) & 1);
    const pairA = coordsA[i];
    const pairB = coordsB[i];
    if (pairA) setCell(modules, pairA[0], pairA[1], dark);
    if (pairB) setCell(modules, pairB[0], pairB[1], dark);
  }
}

function placeCodewords(
  size: number,
  codewords: Uint8Array,
  modules: boolean[][],
  isFunction: boolean[][],
): void {
  let bitIndex = 0;
  const totalBits = codewords.length * 8;
  let upward = true;

  for (let rightCol = size - 1; rightCol >= 1; rightCol -= 2) {
    if (rightCol === 6) rightCol = 5;
    for (let step = 0; step < size; step += 1) {
      const row = upward ? size - 1 - step : step;
      for (let dx = 0; dx < 2; dx += 1) {
        const col = rightCol - dx;
        if (cellAt(isFunction, row, col)) continue;
        let dark = false;
        if (bitIndex < totalBits) {
          const byte = byteAt(codewords, bitIndex >>> 3);
          dark = Boolean((byte >>> (7 - (bitIndex & 7))) & 1);
          bitIndex += 1;
        }
        setCell(modules, row, col, dark);
      }
    }
    upward = !upward;
  }
}

function scoreMaskPenalty(modules: readonly (readonly boolean[])[]): number {
  const size = modules.length;
  let penalty = 0;

  // Rule 1: adjacent modules in row/column with same color
  for (let r = 0; r < size; r += 1) {
    let runColor = cellAt(modules, r, 0);
    let runLen = 1;
    for (let c = 1; c < size; c += 1) {
      const cur = cellAt(modules, r, c);
      if (cur === runColor) {
        runLen += 1;
      } else {
        if (runLen >= 5) penalty += 3 + (runLen - 5);
        runColor = cur;
        runLen = 1;
      }
    }
    if (runLen >= 5) penalty += 3 + (runLen - 5);
  }
  for (let c = 0; c < size; c += 1) {
    let runColor = cellAt(modules, 0, c);
    let runLen = 1;
    for (let r = 1; r < size; r += 1) {
      const cur = cellAt(modules, r, c);
      if (cur === runColor) {
        runLen += 1;
      } else {
        if (runLen >= 5) penalty += 3 + (runLen - 5);
        runColor = cur;
        runLen = 1;
      }
    }
    if (runLen >= 5) penalty += 3 + (runLen - 5);
  }

  // Rule 2: 2x2 blocks of same color
  for (let r = 0; r < size - 1; r += 1) {
    for (let c = 0; c < size - 1; c += 1) {
      const v = cellAt(modules, r, c);
      if (
        v === cellAt(modules, r, c + 1) &&
        v === cellAt(modules, r + 1, c) &&
        v === cellAt(modules, r + 1, c + 1)
      ) {
        penalty += 3;
      }
    }
  }

  // Rule 4: balance of dark modules
  let darkCount = 0;
  for (let r = 0; r < size; r += 1) {
    for (let c = 0; c < size; c += 1) {
      if (cellAt(modules, r, c)) darkCount += 1;
    }
  }
  const percent = (darkCount * 100) / (size * size);
  const k = Math.floor(Math.abs(percent - 50) / 5);
  penalty += k * 10;

  return penalty;
}

function buildCompactSvgPath(modules: readonly (readonly boolean[])[]): string {
  const parts: string[] = [];
  const size = modules.length;
  for (let r = 0; r < size; r += 1) {
    let c = 0;
    while (c < size) {
      if (!cellAt(modules, r, c)) {
        c += 1;
        continue;
      }
      const start = c;
      while (c < size && cellAt(modules, r, c)) c += 1;
      const run = c - start;
      parts.push(`M${start} ${r}h${run}v1h-${run}z`);
    }
  }
  return parts.join('');
}

/** 将 UTF-8 字符串编码为标准 ISO/IEC 18004 QR Code 矩阵与紧凑 SVG 路径。 */
export function encodeQrMatrix(text: string): QrMatrix {
  const bytes = new TextEncoder().encode(text);
  const spec = VERSION_SPECS_M.find((s) => bytes.length <= s.maxBytes);
  if (!spec) {
    throw new Error(
      `QR payload exceeds supported limit (${bytes.length} bytes > ${VERSION_SPECS_M.at(-1)?.maxBytes ?? 412} bytes)`,
    );
  }

  const size = 17 + spec.version * 4;
  const dataCodewords = encodeDataCodewords(bytes, spec);
  const finalCodewords = interleaveBlocks(dataCodewords, spec);

  const baseModules: boolean[][] = Array.from({ length: size }, () =>
    Array<boolean>(size).fill(false),
  );
  const isFunction: boolean[][] = Array.from({ length: size }, () =>
    Array<boolean>(size).fill(false),
  );

  placeFunctionPatterns(size, spec.version, baseModules, isFunction);
  placeCodewords(size, finalCodewords, baseModules, isFunction);

  let bestMask = 0;
  let bestPenalty = Number.POSITIVE_INFINITY;
  let bestModules = baseModules;

  for (let mask = 0; mask < 8; mask += 1) {
    const candidate = baseModules.map((row, r) =>
      row.map((val, c) =>
        cellAt(isFunction, r, c) ? val : maskCondition(mask, r, c) ? !val : val,
      ),
    );
    writeFormatInfo(size, mask, candidate);
    const penalty = scoreMaskPenalty(candidate);
    if (penalty < bestPenalty) {
      bestPenalty = penalty;
      bestMask = mask;
      bestModules = candidate;
    }
  }

  writeFormatInfo(size, bestMask, bestModules);

  return {
    version: spec.version,
    size,
    modules: bestModules,
    svgPath: buildCompactSvgPath(bestModules),
  };
}
