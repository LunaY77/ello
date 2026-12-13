/**
 * 将 `file://` URL 解码为本地文件系统路径：
 * - Windows 盘符 URL（如 `file:///C:/...` 或 `file://localhost/C:/...`）剥离多余前导 `/`；
 * - Windows UNC URL（如 `file://server/share/...`）保留 `//server/share/...`；
 * - POSIX URL（如 `file:///Users/...`）保留前导 `/`。
 */
export function decodeFileUrlToPath(rawUrl: string): string {
  const stripWinLeadingSlash = (value: string): string => {
    const slashed = value.replaceAll('\\', '/');
    return /^\/[a-zA-Z]:(?:\/|$)/.test(slashed) ? slashed.slice(1) : slashed;
  };

  try {
    const parsed = new URL(rawUrl);
    if (parsed.protocol === 'file:') {
      let pathname = parsed.pathname;
      try {
        pathname = decodeURIComponent(pathname);
      } catch {
        // 保留原始 pathname，避免未转义 `%` 触发整体解析失败
      }
      if (parsed.hostname && parsed.hostname.toLowerCase() !== 'localhost') {
        return `//${parsed.hostname}${pathname}`;
      }
      return stripWinLeadingSlash(pathname);
    }
  } catch {
    // 回退到前缀剥离路径
  }

  let fallback = rawUrl.replace(/^file:\/\//i, '');
  if (/^localhost\//i.test(fallback)) {
    fallback = fallback.slice('localhost'.length);
  }
  try {
    fallback = decodeURIComponent(fallback);
  } catch {
    // 忽略非法百分号转义序列，按原样回退
  }
  return stripWinLeadingSlash(fallback);
}
