import type { ApiErrorBody } from './types';

/** 外壳返回的错误（带 HTTP 状态与错误码）。 */
export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly details: unknown;

  constructor(
    status: number,
    code: string,
    message: string,
    details?: unknown,
  ) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
    this.details = details;
  }

  /** 401：缺少 token（A0005）或 token 不对（A0009）。 */
  get unauthorized(): boolean {
    return this.status === 401;
  }

  /** 503：外壳正在停止（B2011），或代理报告后端不可用。 */
  get unavailable(): boolean {
    return this.status === 503;
  }

  /** 403 A0006：例如往子会话发消息。 */
  get forbidden(): boolean {
    return this.status === 403;
  }
}

/** 请求没有拿到 HTTP 响应：地址不对、外壳没在运行、网络断开或 CORS 拒绝。 */
export class NetworkError extends Error {
  constructor(message: string, options?: { cause?: unknown }) {
    super(message, options);
    this.name = 'NetworkError';
  }
}

export function isAbort(error: unknown): boolean {
  return error instanceof DOMException && error.name === 'AbortError';
}

/** 把非 2xx 响应转成 ApiError；响应体不是约定的形状时按状态码兜底。 */
export async function errorFromResponse(response: Response): Promise<ApiError> {
  let body: unknown = null;
  try {
    body = await response.json();
  } catch {
    // 代理返回的 HTML 或空响应体。
  }
  const error = (body as Partial<ApiErrorBody> | null)?.error;
  if (error && typeof error.code === 'string') {
    return new ApiError(
      response.status,
      error.code,
      typeof error.message === 'string' ? error.message : '',
      error.details,
    );
  }
  return new ApiError(
    response.status,
    FALLBACK_CODES[response.status] ?? 'A0001',
    response.statusText || `HTTP ${response.status}`,
  );
}

const FALLBACK_CODES: Record<number, string> = {
  401: 'A0005',
  403: 'A0006',
  404: 'A0007',
  413: 'A0004',
  503: 'B2011',
};
