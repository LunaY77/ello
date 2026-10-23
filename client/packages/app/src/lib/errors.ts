import { ConnectError, RpcError, type ConnectFailure } from '@ello/client';

/** 错误码 -> 友好文案；表中没有的错误码显示 Server 的 message。 */
const MESSAGES: Record<string, string> = {
  A0001: '模型或服务内部错误',
  A0004: '请求参数不合法',
  A0005: '认证失败，请检查 token',
  A0008: 'token 已过期',
  A0009: '认证失败，请检查 token',
  B2001: '会话不存在',
  B2002: '会话正在运行，请先中断',
  B2006: '上下文超出模型窗口，压缩后仍放不下',
  B2007: '会话记录已损坏',
  B2009: '会话正被其他进程占用',
  B2010: '当前模型不支持图片',
  B2011: '服务正在停止',
  C1001: '模型或服务内部错误',
  C1002: '模型服务鉴权失败',
  C1003: '模型服务限流',
  C1004: '模型请求超时',
};

export interface ErrorView {
  text: string;
  code: string | null;
  /** Server 返回的原文与 data，显示在“详情”中。 */
  detail: string | null;
}

export function errorText(
  code: string | null | undefined,
  fallback: string,
): string {
  return (code && MESSAGES[code]) || fallback;
}

/** 任意错误 -> 文案、错误码与详情。 */
export function describeError(error: unknown): ErrorView {
  if (error instanceof RpcError) {
    const data =
      error.data === undefined || error.data === null
        ? ''
        : `\n${JSON.stringify(error.data, null, 2)}`;
    return {
      text: errorText(error.code, error.message),
      code: error.code,
      detail: `${error.message}${data}`,
    };
  }
  if (error instanceof ConnectError)
    return { ...connectFailureText(error.failure), detail: null };
  if (
    error &&
    typeof error === 'object' &&
    'code' in error &&
    'message' in error
  ) {
    const code = String((error as { code: unknown }).code);
    const message = String((error as { message: unknown }).message);
    return { text: errorText(code, message), code, detail: message };
  }
  return {
    text: error instanceof Error ? error.message : String(error),
    code: null,
    detail: null,
  };
}

/** 连接失败的文案；本机 daemon 未运行（`daemon_not_running`）单独区分。 */
export function connectFailureText(failure: ConnectFailure): {
  text: string;
  code: string | null;
} {
  switch (failure.kind) {
    case 'transport':
      if (failure.code === 'daemon_not_running')
        return { text: '本机服务未运行', code: null };
      if (failure.code === 'daemon_unavailable')
        return { text: `本机服务启动失败：${failure.message}`, code: null };
      return { text: `无法连接：${failure.message}`, code: failure.code };
    case 'closed':
      return {
        text: failure.reason ? `连接已关闭：${failure.reason}` : '连接已关闭',
        code: null,
      };
    case 'timeout':
      return { text: '连接超时', code: null };
    case 'rejected':
      return {
        text: errorText(failure.error.code, failure.error.message),
        code: failure.error.code,
      };
    case 'protocol':
      return { text: `协议错误：${failure.message}`, code: null };
  }
}

export function isAuthFailure(failure: ConnectFailure): boolean {
  return (
    failure.kind === 'rejected' &&
    ['A0005', 'A0008', 'A0009'].includes(failure.error.code)
  );
}

/** 本机 daemon 未运行（自动重连发现 socket 不存在）：界面提供“启动”。 */
export function isDaemonNotRunning(failure: ConnectFailure): boolean {
  return failure.kind === 'transport' && failure.code === 'daemon_not_running';
}
