import { z } from 'zod';

import type { Locale } from '../i18n';

const ApiErrorBodySchema = z.object({
  error: z.object({
    code: z.string(),
    message: z.string().optional(),
    retryable: z.boolean().optional(),
    details: z.unknown().optional(),
  }),
});

/** 服务返回的错误（带 HTTP 状态、错误码、可重试标志与详情）。 */
export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly retryable: boolean;
  readonly details: unknown;

  constructor(
    status: number,
    code: string,
    message: string,
    details?: unknown,
    retryable = false,
  ) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
    this.retryable = retryable;
    this.details = details;
  }

  /** 401：缺少或无效 Bearer Token。 */
  get unauthorized(): boolean {
    return this.status === 401;
  }

  /** 503：服务正在排水或后端不可用。 */
  get unavailable(): boolean {
    return this.status === 503;
  }

  /** 403：权限拒绝或项目未授权。 */
  get forbidden(): boolean {
    return this.status === 403;
  }

  /** 409：乐观锁版本冲突（`expected_revision` / `expected_etag`）或并发状态冲突。 */
  get conflict(): boolean {
    return this.status === 409;
  }
}

/** 请求没有拿到 HTTP 响应：地址不对、服务未运行、网络断开或 CORS 拒绝。 */
export class NetworkError extends Error {
  constructor(message: string, options?: { cause?: unknown }) {
    super(message, options);
    this.name = 'NetworkError';
  }
}

/** 默认请求超时文案（支持中英双语）。 */
export function requestTimeoutMessage(locale: Locale = 'zh-CN'): string {
  return locale === 'en' ? 'Request timed out' : '请求超时';
}

/** 请求超过默认超时时间。 */
export class RequestTimeoutError extends Error {
  readonly code = 'REQUEST_TIMEOUT' as const;

  constructor(
    message?: string,
    options?: { cause?: unknown; locale?: Locale },
  ) {
    super(message ?? requestTimeoutMessage(options?.locale), options);
    this.name = 'RequestTimeoutError';
  }
}

export function isAbort(error: unknown): boolean {
  if (error instanceof DOMException) return error.name === 'AbortError';
  if (error instanceof Error) return error.name === 'AbortError';
  return false;
}

/** 把非 2xx 响应转成 ApiError；响应体不是约定的形状时按状态码兜底。 */
export async function errorFromResponse(
  response: Response,
  signal?: AbortSignal,
  preparsedBody?: unknown,
): Promise<ApiError> {
  if (signal?.aborted) {
    throw new DOMException('Aborted', 'AbortError');
  }
  let body: unknown = preparsedBody ?? null;
  if (preparsedBody === undefined && !response.bodyUsed) {
    try {
      body = await response.json();
    } catch (error) {
      if (signal?.aborted || isAbort(error)) throw error;
      // 代理返回的 HTML 或空响应体。
    }
  }
  const parsed = ApiErrorBodySchema.safeParse(body);
  if (parsed.success) {
    const { code, message, details, retryable } = parsed.data.error;
    return new ApiError(
      response.status,
      code,
      message ?? '',
      details,
      retryable ?? response.status === 409,
    );
  }
  return new ApiError(
    response.status,
    FALLBACK_CODES[response.status] ?? 'INTERNAL_ERROR',
    response.statusText || `HTTP ${response.status}`,
    undefined,
    response.status === 409 || response.status === 503,
  );
}

const FALLBACK_CODES: Record<number, string> = {
  401: 'UNAUTHORIZED',
  403: 'FORBIDDEN',
  404: 'NOT_FOUND',
  409: 'CONFLICT_REVISION',
  413: 'PAYLOAD_TOO_LARGE',
  503: 'SERVICE_UNAVAILABLE',
};
