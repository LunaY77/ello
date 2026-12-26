import {
  ApiError,
  NetworkError,
  RequestTimeoutError,
  requestTimeoutMessage,
  type ApiFieldError,
  type ErrorOrigin,
} from './api/errors';
import {
  DESKTOP_NOT_ELECTRON_CODE,
  DesktopEnvironmentError,
  desktopNotElectronMessage,
  sanitizeDesktopIpcErrorMessage,
} from './desktop/bridge';
import type { Locale } from './i18n';

/** 错误码 -> 中文友好文案（100% 覆盖服务端 35 个 `domain.reason` 注册码与本地桌面端错误码）。 */
const MESSAGES: Record<string, string> = {
  'common.invalid_request': '请求格式无效，请检查参数后重试',
  'common.validation_error': '请求参数校验失败，请检查输入字段',
  'common.policy_blocked': '操作触发安全策略限制，已被禁止执行',
  'common.not_found': '未找到请求的资源',
  'common.method_not_allowed': '当前接口不支持此请求方法',
  'common.conflict': '当前资源状态冲突，无法完成该操作',
  'common.revision_conflict': '数据已被其他端修改，请刷新后重试',
  'common.resource_busy': '当前资源正忙，请等待现有任务完成或停止后重试',
  'common.idempotency_conflict': '重复使用了幂等键但请求内容不一致，请重新提交',
  'common.payload_too_large': '请求或附件体积超出上限',
  'common.unsupported_media': '不支持的内容类型或附件格式',
  'common.rate_limited': '请求过于频繁，请稍后重试',
  'common.upstream_rate_limited':
    '上游服务或模型触发限流或额度耗尽，请稍后重试或切换模型',
  'common.internal_error': '服务内部错误',
  'common.upstream_error': '上游服务通信异常，请检查网络后重试',
  'common.service_unavailable': '本机服务正在停止或暂不可用，请稍后重试',
  'common.timeout': '操作超时，请重试或缩小查询范围',
  'auth.unauthenticated': '凭据缺失、无效或已失效，请重新认证',
  'auth.pairing_invalid': '配对码无效、已过期或已被使用',
  'auth.forbidden': '权限不足，不允许执行此操作',
  'auth.host_token_required': '该操作仅允许宿主机或已配对客户端执行',
  'workspace.invalid_path': '工作区路径无效、包含禁止的符号链接或类型不符',
  'workspace.path_forbidden': '目标路径超出允许访问的工作区边界',
  'workspace.git_error': '本地 Git 仓库状态或引用异常，请检查仓库配置',
  'session.run_cancelled': '任务或工具调用已取消',
  'session.stop_unknown':
    '已发送停止信号，但尚未确认子进程完全退出，请重试停止',
  'collab.already_resolved': '该审批或决策项已完成处理',
  'browser.driver_error': '内置浏览器驱动或页面操作失败，请刷新页面状态后重试',
  'connector.auth_error': '外部连接器或 Git 远端凭据被拒绝，请在设置中重新授权',
  'harness.auth_required': '上游执行引擎需要登录账号或配置有效密钥后才能继续',
  'harness.model_unavailable':
    '所选模型当前不可用或过载，请稍后重试或切换备选模型',
  'harness.policy_violation': '请求触发上游模型服务条款或安全策略限制',
  'harness.context_overflow':
    '对话上下文超出模型窗口上限，请执行 /compact 压缩历史或开启新会话',
  'harness.execution_error':
    '执行引擎进程或上游模型调用异常，请重试或查看排障追踪信息',
  'host.unavailable': '目标执行主机离线或已断开连接',
  [DESKTOP_NOT_ELECTRON_CODE]: desktopNotElectronMessage('zh-CN'),
};

/** 错误码 -> 英文友好文案（100% 覆盖服务端 35 个 `domain.reason` 注册码与本地桌面端错误码）。 */
const MESSAGES_EN: Record<string, string> = {
  'common.invalid_request':
    'Invalid request format; check parameters and try again',
  'common.validation_error':
    'Request validation failed; check the input fields',
  'common.policy_blocked': 'Operation is blocked by security policy',
  'common.not_found': 'Requested resource not found',
  'common.method_not_allowed': 'HTTP method is not allowed for this endpoint',
  'common.conflict':
    'Resource state conflict prevents completing this operation',
  'common.revision_conflict':
    'Data was modified elsewhere; refresh and try again',
  'common.resource_busy':
    'Resource is currently busy; wait for the active task to finish or stop it',
  'common.idempotency_conflict':
    'Idempotency key was reused with different request parameters',
  'common.payload_too_large':
    'Request or attachment payload exceeds the size limit',
  'common.unsupported_media': 'Unsupported content type or media format',
  'common.rate_limited': 'Too many requests; please wait and try again',
  'common.upstream_rate_limited':
    'Upstream service or model rate limit reached; retry later or switch models',
  'common.internal_error': 'Internal server error',
  'common.upstream_error':
    'Upstream service returned an error; check connectivity and retry',
  'common.service_unavailable':
    'Local service is stopping or temporarily unavailable; try again shortly',
  'common.timeout': 'Operation timed out; retry or narrow the request scope',
  'auth.unauthenticated':
    'Authentication credentials are missing, invalid, or expired',
  'auth.pairing_invalid': 'Pairing code is invalid, expired, or already used',
  'auth.forbidden': 'Permission denied; this action is not allowed',
  'auth.host_token_required':
    'This action requires host credentials and cannot be run by an agent token',
  'workspace.invalid_path':
    'Workspace path is invalid, contains forbidden symlinks, or mismatches type',
  'workspace.path_forbidden':
    'Target path is outside the allowed workspace boundary',
  'workspace.git_error': 'Local Git repository precondition or reference error',
  'session.run_cancelled': 'Session run or tool execution was cancelled',
  'session.stop_unknown':
    'Stop signal sent, but subprocess termination is not yet confirmed',
  'collab.already_resolved':
    'This approval or decision item has already been resolved',
  'browser.driver_error':
    'Built-in browser driver or page action failed; refresh snapshot and retry',
  'connector.auth_error':
    'External connector or Git remote credentials were rejected; re-authorize in Settings',
  'harness.auth_required':
    'Upstream execution engine requires sign-in or a valid API key to continue',
  'harness.model_unavailable':
    'Selected model is unavailable or overloaded; retry later or switch to a fallback model',
  'harness.policy_violation':
    'Request was blocked by upstream provider terms of service or safety policy',
  'harness.context_overflow':
    'Conversation context exceeds the model window; run /compact or start a new session',
  'harness.execution_error':
    'Execution engine subprocess or upstream model call failed; retry or inspect trace diagnostics',
  'host.unavailable': 'Target execution host is offline or disconnected',
  [DESKTOP_NOT_ELECTRON_CODE]: desktopNotElectronMessage('en'),
};

export interface ErrorView {
  text: string;
  code: string | null;
  /** 服务返回的原文与 details，显示在“详情”中。 */
  detail: string | null;
  /** 错误责任归属方（`client` / `system` / `upstream`）。 */
  origin?: ErrorOrigin | null;
  /** 是否可原样重试。 */
  retryable?: boolean;
  /** 可执行的恢复提示（如引导 `/compact` 或检查参数）。 */
  hint?: string | null;
  /** 建议等待的退避秒数（来自 `retry_after_seconds` 或 `Retry-After` 头）。 */
  retryAfterSeconds?: number | null;
  /** 服务端请求关联 ID（`request_id` / `X-Request-ID`）。 */
  requestId?: string | null;
  /** OpenTelemetry 32 位链路追踪 ID（`trace_id` / `X-Trace-ID`）。 */
  traceId?: string | null;
  /** 422 校验错误时的字段级错误列表。 */
  fields?: readonly ApiFieldError[];
}

/** 归属方双语简洁标签（供错误卡片展示责任来源）。 */
export function errorOriginLabel(
  origin: ErrorOrigin,
  locale: Locale = 'zh-CN',
): string {
  switch (origin) {
    case 'client':
      return locale === 'en' ? 'Client' : '用户/配置';
    case 'system':
      return locale === 'en' ? 'Local service' : '本机服务';
    case 'upstream':
      return locale === 'en' ? 'Upstream engine' : '上游引擎';
  }
}

/** 针对关键错误码提供双语兜底操作指引（当服务端未下发 `hint` 时补足）。 */
export function defaultErrorHint(
  code: string | null | undefined,
  locale: Locale = 'zh-CN',
): string | null {
  if (code === 'harness.context_overflow') {
    return locale === 'en'
      ? 'Run /compact to compress history or start a new session.'
      : '可输入 /compact 压缩上下文历史，或开启新会话继续。';
  }
  return null;
}

export function errorText(
  code: string | null | undefined,
  fallback: string,
  locale: Locale = 'zh-CN',
): string {
  const table = locale === 'en' ? MESSAGES_EN : MESSAGES;
  return (code && table[code]) || fallback;
}

/** 错误码 -> ErrorView（支持双语）。 */
export function describeCode(
  code: string,
  locale: Locale = 'zh-CN',
): ErrorView {
  return {
    text: errorText(code, code, locale),
    code,
    detail: null,
    hint: defaultErrorHint(code, locale),
  };
}

/** 任意错误 -> 文案、错误码、可重试性、归属方、提示与链路排障元数据（支持双语）。 */
export function describeError(
  error: unknown,
  locale: Locale = 'zh-CN',
): ErrorView {
  if (error instanceof ApiError) {
    const details =
      error.details === undefined ||
      error.details === null ||
      (typeof error.details === 'object' &&
        Object.keys(error.details).length === 0)
        ? ''
        : `\n${JSON.stringify(error.details, null, 2)}`;
    const entity =
      error.details &&
      typeof error.details === 'object' &&
      !Array.isArray(error.details) &&
      'entity' in error.details &&
      typeof (error.details as { entity?: unknown }).entity === 'string'
        ? (error.details as { entity: string }).entity
        : '';
    const isMissingFile =
      error.code === 'common.not_found' &&
      (entity === 'file' || entity === 'workspace_file');
    const text = isMissingFile
      ? locale === 'en'
        ? 'Target file not found; check the path or workspace scope'
        : '未找到目标文件，请检查路径或所属工作区'
      : errorText(error.code, error.message || `HTTP ${error.status}`, locale);
    return {
      text,
      code: error.code,
      detail: error.message ? `${error.message}${details}` : null,
      origin: error.origin,
      retryable: error.retryable,
      hint: error.hint ?? defaultErrorHint(error.code, locale),
      retryAfterSeconds: error.retryAfterSeconds,
      requestId: error.requestId,
      traceId: error.traceId,
      fields: error.fields.length > 0 ? error.fields : undefined,
    };
  }
  if (error instanceof RequestTimeoutError) {
    const isDefault =
      !error.message ||
      error.message === requestTimeoutMessage('zh-CN') ||
      error.message === requestTimeoutMessage('en');
    return {
      text: errorText(error.code, requestTimeoutMessage(locale), locale),
      code: error.code,
      detail: isDefault ? null : error.message,
      origin: 'system',
      retryable: true,
    };
  }
  if (error instanceof DesktopEnvironmentError) {
    return {
      text: errorText(error.code, desktopNotElectronMessage(locale), locale),
      code: error.code,
      detail: null,
      origin: 'client',
      retryable: false,
    };
  }
  if (error instanceof NetworkError) {
    return {
      text: locale === 'en' ? 'Unable to connect to service' : '无法连接服务',
      code: null,
      detail: error.message,
      origin: 'system',
      retryable: true,
    };
  }
  if (
    error &&
    typeof error === 'object' &&
    'code' in error &&
    'message' in error
  ) {
    const rec = error as Record<string, unknown>;
    const code = String(rec.code);
    const message = String(rec.message);
    const origin =
      rec.origin === 'client' ||
      rec.origin === 'system' ||
      rec.origin === 'upstream'
        ? rec.origin
        : undefined;
    const retryable =
      typeof rec.retryable === 'boolean' ? rec.retryable : undefined;
    const hint =
      typeof rec.hint === 'string' && rec.hint.trim()
        ? rec.hint.trim()
        : defaultErrorHint(code, locale);
    const retryAfterSeconds =
      typeof rec.retryAfterSeconds === 'number' && rec.retryAfterSeconds > 0
        ? rec.retryAfterSeconds
        : typeof rec.retry_after_seconds === 'number' &&
            rec.retry_after_seconds > 0
          ? rec.retry_after_seconds
          : undefined;
    const requestId =
      typeof rec.requestId === 'string' && rec.requestId.trim()
        ? rec.requestId.trim()
        : typeof rec.request_id === 'string' && rec.request_id.trim()
          ? rec.request_id.trim()
          : undefined;
    const traceId =
      typeof rec.traceId === 'string' && rec.traceId.trim()
        ? rec.traceId.trim()
        : typeof rec.trace_id === 'string' && rec.trace_id.trim()
          ? rec.trace_id.trim()
          : undefined;
    return {
      text: errorText(code, message, locale),
      code,
      detail: message,
      ...(origin !== undefined ? { origin } : {}),
      ...(retryable !== undefined ? { retryable } : {}),
      ...(hint ? { hint } : {}),
      ...(retryAfterSeconds !== undefined ? { retryAfterSeconds } : {}),
      ...(requestId ? { requestId } : {}),
      ...(traceId ? { traceId } : {}),
    };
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
