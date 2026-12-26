import { describe, expect, it } from 'vitest';

import {
  ApiError,
  NetworkError,
  RequestTimeoutError,
  requestTimeoutMessage,
} from './api/errors';
import {
  DESKTOP_NOT_ELECTRON_CODE,
  DesktopEnvironmentError,
} from './desktop/bridge';
import { describeCode, describeError, errorText } from './errors';

const CJK_RE = /[\u4e00-\u9fff]/;

describe('errorText harness error codes (RFC-1C §4.2)', () => {
  it('returns bilingual user-friendly messages for Antigravity and harness errors', () => {
    expect(errorText('HARNESS_AUTH_REQUIRED', 'fallback', 'zh-CN')).toContain(
      'Google 账号',
    );
    expect(errorText('HARNESS_AUTH_REQUIRED', 'fallback', 'en')).toContain(
      'Google account',
    );

    expect(errorText('HARNESS_QUOTA_EXCEEDED', 'fallback', 'zh-CN')).toContain(
      '限流',
    );
    expect(errorText('HARNESS_QUOTA_EXCEEDED', 'fallback', 'en')).toContain(
      'quota exceeded',
    );

    expect(errorText('HARNESS_TOS_SUSPENDED', 'fallback', 'zh-CN')).toContain(
      '熔断',
    );
    expect(errorText('HARNESS_TOS_SUSPENDED', 'fallback', 'en')).toContain(
      'circuit breaker',
    );

    expect(errorText('HARNESS_PROCESS_ERROR', 'fallback', 'zh-CN')).toContain(
      '异常退出',
    );
    expect(errorText('HARNESS_PROCESS_ERROR', 'fallback', 'en')).toContain(
      'exited unexpectedly',
    );
  });
});

describe('describeError & describeCode bilingual localization', () => {
  it('localizes ApiError, NetworkError, RequestTimeoutError, DesktopEnvironmentError, and code objects without Chinese residue in en', () => {
    const apiErr = new ApiError(403, 'PERMISSION_DENIED', 'denied');
    expect(describeError(apiErr, 'zh-CN').text).toBe('权限不足，操作被拒绝');
    expect(describeError(apiErr, 'en').text).toBe('Permission denied');
    expect(describeError(apiErr, 'en').text).not.toMatch(CJK_RE);

    const netErr = new NetworkError('Failed to fetch');
    expect(describeError(netErr, 'zh-CN').text).toBe('无法连接服务');
    expect(describeError(netErr, 'en').text).toBe(
      'Unable to connect to service',
    );
    expect(describeError(netErr, 'en').text).not.toMatch(CJK_RE);

    expect(requestTimeoutMessage('zh-CN')).toBe('请求超时');
    expect(requestTimeoutMessage('en')).toBe('Request timed out');
    const timeoutErr = new RequestTimeoutError();
    expect(timeoutErr.message).toBe('请求超时');
    expect(new RequestTimeoutError(undefined, { locale: 'en' }).message).toBe(
      'Request timed out',
    );
    expect(describeError(timeoutErr, 'zh-CN')).toEqual({
      text: '请求超时',
      code: 'REQUEST_TIMEOUT',
      detail: null,
    });
    expect(describeError(timeoutErr, 'en')).toEqual({
      text: 'Request timed out',
      code: 'REQUEST_TIMEOUT',
      detail: null,
    });

    const desktopErr = new DesktopEnvironmentError();
    expect(desktopErr.code).toBe(DESKTOP_NOT_ELECTRON_CODE);
    expect(describeError(desktopErr, 'zh-CN').text).toBe(
      '当前不在 Electron 桌面环境中',
    );
    expect(describeError(desktopErr, 'en')).toEqual({
      text: 'Not running in the Electron desktop app',
      code: DESKTOP_NOT_ELECTRON_CODE,
      detail: null,
    });

    expect(describeCode('RUN_TIMEOUT', 'zh-CN').text).toBe(
      '本次执行已超时终止',
    );
    expect(describeCode('RUN_TIMEOUT', 'en').text).toBe(
      'The run timed out and was terminated',
    );
    expect(
      describeError({ code: 'SERVER_DRAINING', message: 'draining' }, 'en')
        .text,
    ).toBe('Service is shutting down');

    // RESOURCE_NOT_FOUND must localize cleanly in both zh-CN and en instead of surfacing raw "File not found."
    const fileNotFoundErr = new ApiError(
      404,
      'RESOURCE_NOT_FOUND',
      'File not found.',
      { entity: 'file', entity_id: 'plan.md' },
    );
    expect(describeError(fileNotFoundErr, 'zh-CN').text).toBe(
      '未找到目标文件，请检查路径或所属工作区',
    );
    expect(describeError(fileNotFoundErr, 'en').text).toBe(
      'Target file not found; check the path or workspace scope',
    );
    expect(describeError(fileNotFoundErr, 'en').text).not.toBe(
      'File not found.',
    );

    const genericNotFoundErr = new ApiError(
      404,
      'RESOURCE_NOT_FOUND',
      'File not found.',
    );
    expect(describeError(genericNotFoundErr, 'zh-CN').text).toBe(
      '未找到请求的资源或文件',
    );
    expect(describeError(genericNotFoundErr, 'en').text).toBe(
      'Requested resource or file not found',
    );
    expect(
      errorText('WORKBENCH_PATH_FORBIDDEN', 'fallback', 'zh-CN'),
    ).toContain('工作区');
    expect(errorText('WORKBENCH_PATH_FORBIDDEN', 'fallback', 'en')).toContain(
      'workspace scope',
    );
    expect(errorText('HARD_BLOCKED_L3', 'fallback', 'zh-CN')).toContain(
      '安全策略',
    );
  });
});
