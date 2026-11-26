import { ApiError, NetworkError } from './api/errors';

/** 错误码 -> 友好文案；表中没有的错误码显示外壳返回的 message。 */
const MESSAGES: Record<string, string> = {
  A0001: '外壳内部错误',
  A0002: '请求不合法',
  A0003: '请求参数不合法',
  A0004: '请求体太大或格式不对',
  A0005: '缺少 token',
  A0006: '不允许这个操作',
  A0007: '没有这个资源',
  A0009: 'token 不对',
  B2001: '会话不存在',
  B2003: '已取消',
  B2006: '上下文超出模型窗口，压缩后仍放不下',
  B2007: '会话记录已损坏',
  B2010: '当前模型不支持图片',
  B2011: '外壳正在停止',
  B2301: '没有这条记忆',
  B2302: '这条记忆刚被改过',
  B2303: '记忆或指令的格式不对',
  B2304: '记忆已经满了，先合并或删掉一些再新建',
  B2306: '外壳没有开启记忆功能',
  B2013: '这张审批已经回答过了',
  C1001: '模型服务出错',
  C1002: '模型服务鉴权失败',
  C1003: '模型服务限流',
  C1004: '模型请求超时',
};

export interface ErrorView {
  text: string;
  code: string | null;
  /** 外壳返回的原文与 details，显示在“详情”中。 */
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
    return { text: '连不上外壳', code: null, detail: error.message };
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

/** 外壳说“现在的状态不允许这个操作”（409）：多半是界面上的内容已经过时。 */
export function isConflict(error: unknown): boolean {
  return error instanceof ApiError && error.status === 409;
}
