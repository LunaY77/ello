import { z } from 'zod';

import type { Locale } from '../i18n';

/** 错误责任归属方（与服务端 `errno.Origin` 1:1 对齐）。 */
export type ErrorOrigin = 'client' | 'system' | 'upstream';

/** 字段级校验错误条目（与 RFC 9457 `ProblemDetail.fields` 1:1 对齐）。 */
export interface ApiFieldError {
  readonly path: string;
  readonly reason: string;
  readonly message: string;
}

/** 构造 `ApiError` 时的扩展元数据（均来自扁平 RFC 9457 载荷与标准响应头）。 */
export interface ApiErrorMeta {
  readonly origin?: ErrorOrigin;
  readonly retryAfterSeconds?: number | null;
  readonly hint?: string | null;
  readonly requestId?: string | null;
  readonly traceId?: string | null;
  readonly fields?: readonly ApiFieldError[];
  readonly type?: string | null;
  readonly title?: string | null;
  readonly instance?: string | null;
}

/** 解析后的扁平 RFC 9457 `ProblemDetail` 结构（供 HTTP、SSE、Transcript 与通知共用）。 */
export interface ParsedProblemDetail {
  readonly type: string | null;
  readonly title: string | null;
  readonly status: number | null;
  readonly detail: string;
  readonly instance: string | null;
  readonly code: string;
  readonly origin: ErrorOrigin | null;
  readonly retryable: boolean | null;
  readonly retryAfterSeconds: number | null;
  readonly hint: string | null;
  readonly requestId: string | null;
  readonly traceId: string | null;
  readonly fields: readonly ApiFieldError[];
  readonly details: Record<string, string> | null;
  readonly rawDetails: unknown;
}

const ErrorOriginSchema = z.enum(['client', 'system', 'upstream']);

const FieldErrorSchema = z.object({
  path: z.string(),
  reason: z.string(),
  message: z.string(),
});

const ProblemDetailSchema = z.object({
  type: z.string().optional(),
  title: z.string().optional(),
  status: z.number().int().optional(),
  detail: z.string().optional(),
  instance: z.string().optional(),
  code: z.string().min(1),
  origin: ErrorOriginSchema.optional(),
  retryable: z.boolean().optional(),
  retry_after_seconds: z.number().int().nullable().optional(),
  hint: z.string().nullable().optional(),
  request_id: z.string().nullable().optional(),
  trace_id: z.string().nullable().optional(),
  fields: z.array(FieldErrorSchema).nullable().optional(),
  details: z.unknown().optional(),
});

function nonEmptyString(value: unknown): string | null {
  if (typeof value !== 'string') return null;
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed : null;
}

function normalizeStringDetails(raw: unknown): Record<string, string> | null {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
  const entries = Object.entries(raw as Record<string, unknown>);
  if (entries.length === 0) return null;
  const out: Record<string, string> = {};
  for (const [k, v] of entries) {
    if (typeof v === 'string') {
      out[k] = v;
    } else if (typeof v === 'number' || typeof v === 'boolean') {
      out[k] = String(v);
    }
  }
  return Object.keys(out).length > 0 ? out : null;
}

function normalizePositiveInt(value: unknown): number | null {
  if (typeof value === 'number' && Number.isFinite(value) && value > 0) {
    return Math.trunc(value);
  }
  return null;
}

/** 解析 HTTP `Retry-After` 头（支持整数秒或 HTTP-date，非正数返回 `null`）。 */
export function parseRetryAfterHeader(
  raw: string | null | undefined,
  nowMs = Date.now(),
): number | null {
  const trimmed = nonEmptyString(raw);
  if (!trimmed) return null;
  if (/^\d+$/.test(trimmed)) {
    const secs = Number.parseInt(trimmed, 10);
    return Number.isSafeInteger(secs) && secs > 0 ? secs : null;
  }
  const ts = Date.parse(trimmed);
  if (!Number.isFinite(ts)) return null;
  const deltaMs = ts - nowMs;
  if (deltaMs <= 0) return null;
  return Math.max(1, Math.ceil(deltaMs / 1000));
}

function defaultOriginForStatus(status: number): ErrorOrigin {
  if (status === 502) return 'upstream';
  if (status >= 500) return 'system';
  return 'client';
}

function defaultRetryableForStatus(status: number): boolean {
  return status === 429 || status === 502 || status === 503 || status === 504;
}

/**
 * 解析顶层扁平 RFC 9457 `ProblemDetail` JSON 对象；不合法或缺少 `code` 时返回 `null`。
 */
export function parseProblemDetail(raw: unknown): ParsedProblemDetail | null {
  const parsed = ProblemDetailSchema.safeParse(raw);
  if (!parsed.success) return null;
  const data = parsed.data;
  const code = data.code.trim();
  if (!code) return null;
  return {
    type: nonEmptyString(data.type),
    title: nonEmptyString(data.title),
    status: typeof data.status === 'number' ? data.status : null,
    detail: nonEmptyString(data.detail) ?? '',
    instance: nonEmptyString(data.instance),
    code,
    origin: data.origin ?? null,
    retryable: typeof data.retryable === 'boolean' ? data.retryable : null,
    retryAfterSeconds: normalizePositiveInt(data.retry_after_seconds),
    hint: nonEmptyString(data.hint),
    requestId: nonEmptyString(data.request_id),
    traceId: nonEmptyString(data.trace_id),
    fields: data.fields ?? [],
    details: normalizeStringDetails(data.details),
    rawDetails: data.details,
  };
}

/**
 * 从 SSE `event: error`、`run.state (failed)`、`run.ended` 或全局增量载荷中提取标准扁平错误对象：
 * - 优先解析内嵌的 `payload.error` 扁平 `ProblemDetail`（如 `run.ended.data.error`）；
 * - 其次直接解析顶层扁平 `ProblemDetail`（如 SSE `event: error`）；
 * - 同时兼容仅携带 `error_code` / `error_message` / `message` 摘要字段的记录。
 */
export function extractProblemDetail(raw: unknown): ParsedProblemDetail | null {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
  const record = raw as Record<string, unknown>;

  const nested =
    record.error &&
    typeof record.error === 'object' &&
    !Array.isArray(record.error)
      ? parseProblemDetail(record.error)
      : null;

  const flat = nested ?? parseProblemDetail(record);
  const fallbackCode =
    nonEmptyString(record.code) ?? nonEmptyString(record.error_code);
  const fallbackDetail =
    nonEmptyString(record.detail) ??
    nonEmptyString(record.error_message) ??
    nonEmptyString(record.message) ??
    (typeof record.error === 'string' ? nonEmptyString(record.error) : null) ??
    '';

  if (flat) {
    return {
      ...flat,
      detail: flat.detail || fallbackDetail,
      traceId: flat.traceId ?? nonEmptyString(record.trace_id),
      requestId: flat.requestId ?? nonEmptyString(record.request_id),
      hint: flat.hint ?? nonEmptyString(record.hint),
    };
  }

  if (!fallbackCode && !fallbackDetail) return null;

  const originParsed = ErrorOriginSchema.safeParse(record.origin);
  const fieldsParsed = z
    .array(FieldErrorSchema)
    .safeParse(record.fields ?? undefined);

  return {
    type: nonEmptyString(record.type),
    title: nonEmptyString(record.title),
    status:
      typeof record.status === 'number' && Number.isInteger(record.status)
        ? record.status
        : null,
    detail: fallbackDetail,
    instance: nonEmptyString(record.instance),
    code: fallbackCode ?? 'common.internal_error',
    origin: originParsed.success ? originParsed.data : null,
    retryable: typeof record.retryable === 'boolean' ? record.retryable : null,
    retryAfterSeconds: normalizePositiveInt(record.retry_after_seconds),
    hint: nonEmptyString(record.hint),
    requestId: nonEmptyString(record.request_id),
    traceId: nonEmptyString(record.trace_id),
    fields: fieldsParsed.success ? fieldsParsed.data : [],
    details: normalizeStringDetails(record.details),
    rawDetails: record.details,
  };
}

/** 服务返回的扁平 RFC 9457 错误（完整暴露归属方、可重试性、退避秒数、排障提示与链路 ID）。 */
export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly origin: ErrorOrigin;
  readonly retryable: boolean;
  readonly retryAfterSeconds: number | null;
  readonly hint: string | null;
  readonly requestId: string | null;
  readonly traceId: string | null;
  readonly fields: readonly ApiFieldError[];
  readonly details: unknown;
  readonly type: string | null;
  readonly title: string | null;
  readonly instance: string | null;

  constructor(
    status: number,
    code: string,
    message: string,
    details?: unknown,
    retryable = false,
    meta: ApiErrorMeta = {},
  ) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
    this.origin = meta.origin ?? defaultOriginForStatus(status);
    this.retryable = retryable;
    this.retryAfterSeconds = meta.retryAfterSeconds ?? null;
    this.hint = meta.hint ?? null;
    this.requestId = meta.requestId ?? null;
    this.traceId = meta.traceId ?? null;
    this.fields = meta.fields ?? [];
    this.details = details;
    this.type = meta.type ?? null;
    this.title = meta.title ?? null;
    this.instance = meta.instance ?? null;
  }

  /** 401：缺少或无效 Ello 鉴权凭据。 */
  get unauthorized(): boolean {
    return this.status === 401;
  }

  /** 503：服务正在排水或后端不可用。 */
  get unavailable(): boolean {
    return this.status === 503;
  }

  /** 403：权限拒绝或安全策略拦截。 */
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
  readonly code = 'common.timeout' as const;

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

/**
 * 将非 2xx HTTP 响应解析为 `ApiError`：
 * - 优先解析顶层扁平 RFC 9457 `ProblemDetail`；
 * - 读取 `X-Request-ID`、`X-Trace-ID`、`Retry-After` 响应头作为兜底；
 * - 响应体非约定 JSON 时按状态码映射到规范 `domain.reason` 兜底码。
 */
export async function errorFromResponse(
  response: Response,
  signal?: AbortSignal,
  preparsedBody?: unknown,
): Promise<ApiError> {
  if (signal?.aborted) {
    throw new DOMException('Aborted', 'AbortError');
  }

  const headerRequestId = nonEmptyString(response.headers.get('X-Request-ID'));
  const headerTraceId = nonEmptyString(response.headers.get('X-Trace-ID'));
  const headerRetryAfter = parseRetryAfterHeader(
    response.headers.get('Retry-After'),
  );

  let body: unknown = preparsedBody ?? null;
  if (preparsedBody === undefined && !response.bodyUsed) {
    try {
      body = await response.json();
    } catch (error) {
      if (signal?.aborted || isAbort(error)) throw error;
      // 代理返回的 HTML 或空响应体。
    }
  }

  const parsed = parseProblemDetail(body);
  if (parsed) {
    const message =
      parsed.detail ||
      parsed.title ||
      response.statusText ||
      `HTTP ${response.status}`;
    return new ApiError(
      response.status,
      parsed.code,
      message,
      parsed.rawDetails,
      parsed.retryable ?? defaultRetryableForStatus(response.status),
      {
        origin: parsed.origin ?? defaultOriginForStatus(response.status),
        retryAfterSeconds: parsed.retryAfterSeconds ?? headerRetryAfter,
        hint: parsed.hint,
        requestId: parsed.requestId ?? headerRequestId,
        traceId: parsed.traceId ?? headerTraceId,
        fields: parsed.fields,
        type: parsed.type,
        title: parsed.title,
        instance: parsed.instance,
      },
    );
  }

  return new ApiError(
    response.status,
    FALLBACK_CODES[response.status] ?? 'common.internal_error',
    response.statusText || `HTTP ${response.status}`,
    undefined,
    defaultRetryableForStatus(response.status),
    {
      origin: defaultOriginForStatus(response.status),
      retryAfterSeconds: headerRetryAfter,
      requestId: headerRequestId,
      traceId: headerTraceId,
    },
  );
}

const FALLBACK_CODES: Record<number, string> = {
  400: 'common.invalid_request',
  401: 'auth.unauthenticated',
  403: 'auth.forbidden',
  404: 'common.not_found',
  405: 'common.method_not_allowed',
  409: 'common.conflict',
  413: 'common.payload_too_large',
  415: 'common.unsupported_media',
  422: 'common.validation_error',
  429: 'common.rate_limited',
  502: 'common.upstream_error',
  503: 'common.service_unavailable',
  504: 'common.timeout',
};
