import { ApiError, NetworkError } from './api/errors';
import { sanitizeDesktopIpcErrorMessage } from './desktop/bridge';

/** 错误码 -> 友好文案；表中没有的错误码显示服务返回的 message。 */
const MESSAGES: Record<string, string> = {
  INTERNAL_ERROR: '服务内部错误',
  INVALID_PARAMETER: '请求参数不合法',
  VALIDATION_ERROR: '请求参数校验失败',
  PAYLOAD_TOO_LARGE: '请求体太大或格式不对',
  MISSING_AUTH: '缺少 Token',
  UNAUTHORIZED: 'Token 无效或未授权',
  FORBIDDEN: '不允许这个操作',
  BOT_PROJECT_FORBIDDEN: '该 Bot 未被授权访问此项目',
  NOT_FOUND: '未找到请求的资源',
  CONFLICT_REVISION: '数据已被其他端修改，请刷新后重试',
  RUN_ACTIVE: '当前会话有任务正在运行，请先停止或等待完成',
  MODEL_UNAVAILABLE: '所选模型当前不可用，可切换备选模型或原地交接',
  SERVICE_UNAVAILABLE: '服务正在停止或暂不可用',
  SERVER_DRAINING: '服务正在停止',
  STALE_DISPATCH: '该任务已被改派或取消',
};

export interface ErrorView {
  text: string;
  code: string | null;
  /** 服务返回的原文与 details，显示在“详情”中。 */
  detail: string | null;
}

export function errorText(
  code: string | null | undefined,
  fallback: string,
): string {
  return (code && MESSAGES[code]) || fallback;
}

/** 错误码 -> ErrorView。 */
export function describeCode(code: string): ErrorView {
  return {
    text: errorText(code, code),
    code,
    detail: null,
  };
}

/** 任意错误 -> 文案、错误码与详情。 */
export function describeError(error: unknown): ErrorView {
  if (error instanceof ApiError) {
    const details =
      error.details === undefined ||
      error.details === null ||
      (typeof error.details === 'object' &&
        Object.keys(error.details).length === 0)
        ? ''
        : `\n${JSON.stringify(error.details, null, 2)}`;
    return {
      text: errorText(error.code, error.message || `HTTP ${error.status}`),
      code: error.code,
      detail: error.message ? `${error.message}${details}` : null,
    };
  }
  if (error instanceof NetworkError)
    return { text: '无法连接服务', code: null, detail: error.message };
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
  const rawMessage = error instanceof Error ? error.message : String(error);
  return {
    text: sanitizeDesktopIpcErrorMessage(rawMessage),
    code: null,
    detail: null,
  };
}

/** 服务返回 409 冲突（如乐观锁 `expected_revision` / `expected_etag` 过期）。 */
export function isConflict(error: unknown): boolean {
  return error instanceof ApiError && error.status === 409;
}
