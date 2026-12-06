/** 校验服务端地址是否以 `http://` 或 `https://` 开头且为有效 URL。 */
export function validateConnectionUrl(raw: string): string | null {
  const trimmed = raw.trim();
  if (!trimmed) return '请输入服务端地址';
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
      return '地址必须以 http:// 或 https:// 开头';
    }
    if (!parsed.hostname) return '请输入有效的服务端主机名';
    return null;
  } catch {
    return '请输入有效的 http:// 或 https:// 服务端地址';
  }
}
