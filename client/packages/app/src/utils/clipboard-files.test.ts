import { describe, expect, it } from 'vitest';

import {
  extractClipboardFiles,
  hasTransferFiles,
  MAX_WORK_ITEM_ATTACHMENT_BYTES,
  validateAttachmentFiles,
} from './clipboard-files';

function makeDataTransfer(input: {
  files?: File[];
  items?: Array<{ kind: string; getAsFile?: () => File | null }>;
  types?: string[];
}): DataTransfer {
  const files = input.files ?? [];
  const items = input.items ?? [];
  const types = input.types ?? [];
  return {
    files: Object.assign([...files], {
      item: (i: number) => files[i] ?? null,
    }),
    items: Object.assign([...items], {
      add: () => null,
      clear: () => undefined,
      remove: () => undefined,
    }),
    types,
  } as unknown as DataTransfer;
}

describe('clipboard-files', () => {
  it('returns an empty array for null/undefined or pure text clipboard payloads', () => {
    expect(extractClipboardFiles(null)).toEqual([]);
    expect(extractClipboardFiles(undefined)).toEqual([]);

    const textOnly = makeDataTransfer({
      files: [],
      items: [{ kind: 'string', getAsFile: () => null }],
      types: ['text/plain'],
    });
    expect(extractClipboardFiles(textOnly)).toEqual([]);
    expect(hasTransferFiles(textOnly)).toBe(false);
  });

  it('extracts files from clipboardData.files and preserves non-empty filenames', () => {
    const file = new File(['hello'], 'report.png', { type: 'image/png' });
    const dt = makeDataTransfer({ files: [file], types: ['Files'] });

    const out = extractClipboardFiles(dt, 1_700_000_000_000);
    expect(out).toHaveLength(1);
    expect(out[0]?.name).toBe('report.png');
    expect(out[0]?.type).toBe('image/png');
    expect(hasTransferFiles(dt)).toBe(true);
  });

  it('extracts unnamed macOS/Electron screenshots from clipboardData.items and assigns a timestamped name', () => {
    const unnamedPng = new File([new Uint8Array([137, 80, 78, 71])], '', {
      type: 'image/png',
    });
    const dt = makeDataTransfer({
      files: [],
      items: [{ kind: 'file', getAsFile: () => unnamedPng }],
      types: ['Files'],
    });

    const out = extractClipboardFiles(dt, 1_700_000_000_123);
    expect(out).toHaveLength(1);
    expect(out[0]?.name).toBe('pasted-image-1700000000123.png');
    expect(out[0]?.type).toBe('image/png');
  });

  it('deduplicates identical files exposed in both clipboardData.files and clipboardData.items even when lastModified differs across milliseconds', () => {
    const shotA = new File(['pixels'], 'image.png', {
      type: 'image/png',
      lastModified: 1_700_000_000_000,
    });
    const shotMirror = new File(['pixels'], 'image.png', {
      type: 'image/png',
      lastModified: 1_700_000_000_001,
    });
    const extraPdf = new File(['pdf'], 'spec.pdf', {
      type: 'application/pdf',
      lastModified: 1_700_000_000_002,
    });

    const dt = makeDataTransfer({
      files: [shotA],
      items: [
        { kind: 'file', getAsFile: () => shotMirror },
        { kind: 'file', getAsFile: () => extraPdf },
      ],
      types: ['Files'],
    });

    const out = extractClipboardFiles(dt, 1_700_000_000_555);
    expect(out.map((f) => f.name)).toEqual(['image.png', 'spec.pdf']);
  });

  it('pre-validates attachment sizes by rejecting 0-byte empty files and >20 MiB oversized files while keeping valid entries', () => {
    const emptyFile = new File([], 'empty.png', { type: 'image/png' });
    const okFile = new File(['ok'], 'small.png', { type: 'image/png' });
    const oversizedFile = new File(['x'], 'huge.bin', {
      type: 'application/octet-stream',
    });
    Object.defineProperty(oversizedFile, 'size', {
      value: MAX_WORK_ITEM_ATTACHMENT_BYTES + 1,
    });

    const result = validateAttachmentFiles([emptyFile, okFile, oversizedFile]);
    expect(result.valid).toEqual([okFile]);
    expect(result.rejected).toEqual([
      { file: emptyFile, reason: 'empty' },
      { file: oversizedFile, reason: 'too_large' },
    ]);
  });
});
