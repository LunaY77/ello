import {
  ApiError,
  NetworkError,
  RequestTimeoutError,
  requestTimeoutMessage,
} from './api/errors';
import {
  DESKTOP_NOT_ELECTRON_CODE,
  DesktopEnvironmentError,
  desktopNotElectronMessage,
  sanitizeDesktopIpcErrorMessage,
} from './desktop/bridge';
import type { Locale } from './i18n';

/** 错误码 -> 中文友好文案；表中没有的错误码显示服务返回的 message。 */
const MESSAGES: Record<string, string> = {
  INTERNAL_ERROR: '服务内部错误',
  INVALID_PARAMETER: '请求参数不合法',
  VALIDATION_ERROR: '请求参数校验失败',
  PAYLOAD_TOO_LARGE: '请求体太大或格式不对',
  MISSING_AUTH: '缺少 Token',
  UNAUTHORIZED: 'Token 无效或未授权',
  FORBIDDEN: '不允许这个操作',
  PERMISSION_DENIED: '权限不足，操作被拒绝',
  BOT_PROJECT_FORBIDDEN: '该 Bot 未被授权访问此项目',
  NOT_FOUND: '未找到请求的资源',
  RESOURCE_NOT_FOUND: '未找到请求的资源或文件',
  WORKBENCH_PATH_FORBIDDEN:
    '当前路径不在允许访问的工作区范围内或属于受保护文件',
  HARD_BLOCKED_L3: '该路径触发安全策略限制，已被禁止访问',
  CONFLICT_REVISION: '数据已被其他端修改，请刷新后重试',
  RUN_ACTIVE: '当前会话有任务正在运行，请先停止或等待完成',
  MODEL_UNAVAILABLE: '所选模型当前不可用，可切换备选模型或原地交接',
  HARNESS_AUTH_REQUIRED: 'Antigravity 需要登录 Google 账号后才能继续',
  HARNESS_QUOTA_EXCEEDED:
    '当前引擎额度已达上限或触发限流，请稍后重试或切换模型',
  HARNESS_TOS_SUSPENDED:
    'Antigravity 触发服务条款保护熔断，请检查账号状态或在引擎设置中复位熔断器',
  HARNESS_PROCESS_ERROR: '本地执行引擎进程异常退出，请重试或检查 CLI 状态',
  HARNESS_FULL_ACCESS_FORBIDDEN: '当前引擎策略禁止完全访问模式（full_access）',
  RUN_TIMEOUT: '本次执行已超时终止',
  REQUEST_TIMEOUT: '请求超时',
  [DESKTOP_NOT_ELECTRON_CODE]: desktopNotElectronMessage('zh-CN'),
  SERVICE_UNAVAILABLE: '服务正在停止或暂不可用',
  SERVER_DRAINING: '服务正在停止',
  STALE_DISPATCH: '该任务已被改派或取消',
};

/** 错误码 -> 英文友好文案。 */
const MESSAGES_EN: Record<string, string> = {
  INTERNAL_ERROR: 'Internal server error',
  INVALID_PARAMETER: 'Invalid request parameter',
  VALIDATION_ERROR: 'Request validation failed',
  PAYLOAD_TOO_LARGE: 'Request payload is too large or malformed',
  MISSING_AUTH: 'Missing authentication token',
  UNAUTHORIZED: 'Invalid or unauthorized token',
  FORBIDDEN: 'This action is not allowed',
  PERMISSION_DENIED: 'Permission denied',
  BOT_PROJECT_FORBIDDEN: 'This bot is not authorized to access this project',
  NOT_FOUND: 'Requested resource not found',
  RESOURCE_NOT_FOUND: 'Requested resource or file not found',
  WORKBENCH_PATH_FORBIDDEN:
    'Path is outside the allowed workspace scope or refers to a protected file',
  HARD_BLOCKED_L3: 'Access to this path is blocked by security policy',
  CONFLICT_REVISION:
    'Data was modified elsewhere; please refresh and try again',
  RUN_ACTIVE: 'A run is already active in this session; stop or wait for it',
  MODEL_UNAVAILABLE:
    'Selected model is currently unavailable; switch to a fallback model or hand off',
  HARNESS_AUTH_REQUIRED:
    'Sign in to your Google account to continue using Antigravity',
  HARNESS_QUOTA_EXCEEDED:
    'Engine quota exceeded or rate limited; retry later or switch models',
  HARNESS_TOS_SUSPENDED:
    'Antigravity tripped the ToS safety circuit breaker; check your account or reset it in Settings',
  HARNESS_PROCESS_ERROR:
    'Local execution engine exited unexpectedly; retry or inspect CLI status',
  HARNESS_FULL_ACCESS_FORBIDDEN:
    'Full access mode is forbidden by the current engine policy',
  RUN_TIMEOUT: 'The run timed out and was terminated',
  REQUEST_TIMEOUT: 'Request timed out',
  [DESKTOP_NOT_ELECTRON_CODE]: desktopNotElectronMessage('en'),
  SERVICE_UNAVAILABLE: 'Service is stopping or temporarily unavailable',
  SERVER_DRAINING: 'Service is shutting down',
  STALE_DISPATCH: 'This task has been reassigned or cancelled',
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
  };
}

/** 任意错误 -> 文案、错误码与详情（支持双语）。 */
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
      error.code === 'RESOURCE_NOT_FOUND' &&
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
    };
  }
  if (error instanceof DesktopEnvironmentError) {
    return {
      text: errorText(error.code, desktopNotElectronMessage(locale), locale),
      code: error.code,
      detail: null,
    };
  }
  if (error instanceof NetworkError) {
    return {
      text: locale === 'en' ? 'Unable to connect to service' : '无法连接服务',
      code: null,
      detail: error.message,
    };
  }
  if (
    error &&
    typeof error === 'object' &&
    'code' in error &&
    'message' in error
  ) {
    const code = String((error as { code: unknown }).code);
    const message = String((error as { message: unknown }).message);
    return { text: errorText(code, message, locale), code, detail: message };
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
