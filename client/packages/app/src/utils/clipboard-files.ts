const MIME_EXTENSION_MAP: Readonly<Record<string, string>> = {
  'image/png': 'png',
  'image/jpeg': 'jpg',
  'image/jpg': 'jpg',
  'image/gif': 'gif',
  'image/webp': 'webp',
  'image/bmp': 'bmp',
  'image/svg+xml': 'svg',
  'image/avif': 'avif',
  'image/heic': 'heic',
  'image/tiff': 'tiff',
  'application/pdf': 'pdf',
  'text/plain': 'txt',
};

function resolveMimeExtension(mimeType: string): string {
  const normalized = mimeType.split(';')[0]?.trim().toLowerCase() ?? '';
  if (!normalized) return 'bin';
  if (Object.hasOwn(MIME_EXTENSION_MAP, normalized)) {
    return MIME_EXTENSION_MAP[normalized] ?? 'bin';
  }
  const slashIdx = normalized.indexOf('/');
  if (slashIdx >= 0) {
    const subtype = normalized
      .slice(slashIdx + 1)
      .replace(/[^a-z0-9]+/g, '')
      .slice(0, 8);
    if (subtype) return subtype;
  }
  return 'bin';
}

function fileSignature(file: File): string {
  return `${file.name}\0${file.size}\0${file.type}\0${file.lastModified}`;
}

function normalizeUnnamedFile(file: File, now: number, index: number): File {
  if (file.name.trim().length > 0) {
    return file;
  }
  const ext = resolveMimeExtension(file.type);
  const prefix = file.type.startsWith('image/')
    ? 'pasted-image'
    : 'pasted-file';
  const suffix = index > 0 ? `-${index + 1}` : '';
  const filename = `${prefix}-${now}${suffix}.${ext}`;
  return new File([file], filename, {
    type: file.type || 'application/octet-stream',
    lastModified: file.lastModified || now,
  });
}

/** 兼容真实浏览器 `DataTransfer` 与测试合成载荷的剪贴板/拖拽读取接口。 */
export interface ClipboardTransferLike {
  readonly files?: ArrayLike<File> | null;
  readonly items?: ArrayLike<
    Pick<DataTransferItem, 'kind' | 'getAsFile'>
  > | null;
  readonly types?: ArrayLike<string> | null;
}

/**
 * 从剪贴板或拖拽 `DataTransfer` 中提取上传文件列表：
 * - 同时读取 `dataTransfer.files` 与 `dataTransfer.items`（兼容 macOS / Electron 截图粘贴时
 *   仅在 `items` 出现 `kind === 'file'` 而 `files` 为空的情况），并对两处重叠条目按签名去重；
 * - 对缺少文件名的截图按 MIME 类型补全 `pasted-image-<ts>.<ext>`；
 * - 纯文本粘贴返回空数组，调用方据此保留原生文本粘贴行为而不调用 `preventDefault()`。
 */
export function extractClipboardFiles(
  clipboardData: ClipboardTransferLike | null | undefined,
  now: number = Date.now(),
): File[] {
  if (!clipboardData) return [];

  const collected: File[] = [];
  const fileSigCounts = new Map<string, number>();

  if (clipboardData.files && clipboardData.files.length > 0) {
    for (let i = 0; i < clipboardData.files.length; i += 1) {
      const file = clipboardData.files[i];
      if (!file) continue;
      collected.push(file);
      const sig = fileSignature(file);
      fileSigCounts.set(sig, (fileSigCounts.get(sig) ?? 0) + 1);
    }
  }

  if (clipboardData.items && clipboardData.items.length > 0) {
    for (let i = 0; i < clipboardData.items.length; i += 1) {
      const item = clipboardData.items[i];
      if (!item || item.kind !== 'file') continue;
      const file = item.getAsFile();
      if (!file) continue;
      const sig = fileSignature(file);
      const existingCount = fileSigCounts.get(sig) ?? 0;
      if (existingCount > 0) {
        fileSigCounts.set(sig, existingCount - 1);
        continue;
      }
      collected.push(file);
    }
  }

  return collected.map((file, idx) => normalizeUnnamedFile(file, now, idx));
}

/** 判断拖拽载荷是否包含文件（供 `onDragEnter` / `onDragOver` 拦截与高亮反馈使用）。 */
export function hasTransferFiles(
  dataTransfer: ClipboardTransferLike | null | undefined,
): boolean {
  if (!dataTransfer) return false;
  if (dataTransfer.files && dataTransfer.files.length > 0) return true;
  if (dataTransfer.types) {
    for (let i = 0; i < dataTransfer.types.length; i += 1) {
      if (dataTransfer.types[i] === 'Files') return true;
    }
  }
  if (dataTransfer.items) {
    for (let i = 0; i < dataTransfer.items.length; i += 1) {
      if (dataTransfer.items[i]?.kind === 'file') return true;
    }
  }
  return false;
}
