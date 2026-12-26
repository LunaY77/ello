import { describe, expect, it } from 'vitest';

import {
  ApiError,
  errorFromResponse,
  NetworkError,
  parseRetryAfterHeader,
  RequestTimeoutError,
  requestTimeoutMessage,
} from './api/errors';
import {
  DESKTOP_NOT_ELECTRON_CODE,
  DesktopEnvironmentError,
} from './desktop/bridge';
import {
  describeCode,
  describeError,
  errorOriginLabel,
  errorText,
} from './errors';

const CJK_RE = /[\u4e00-\u9fff]/;

const ALL_35_CANONICAL_CODES = [
  'common.invalid_request',
  'common.validation_error',
  'common.policy_blocked',
  'common.not_found',
  'common.method_not_allowed',
  'common.conflict',
  'common.revision_conflict',
  'common.resource_busy',
  'common.idempotency_conflict',
  'common.payload_too_large',
  'common.unsupported_media',
  'common.rate_limited',
  'common.upstream_rate_limited',
  'common.internal_error',
  'common.upstream_error',
  'common.service_unavailable',
  'common.timeout',
  'auth.unauthenticated',
  'auth.pairing_invalid',
  'auth.forbidden',
  'auth.host_token_required',
  'workspace.invalid_path',
  'workspace.path_forbidden',
  'workspace.git_error',
  'session.run_cancelled',
  'session.stop_unknown',
  'collab.already_resolved',
  'browser.driver_error',
  'connector.auth_error',
  'harness.auth_required',
  'harness.model_unavailable',
  'harness.policy_violation',
  'harness.context_overflow',
  'harness.execution_error',
  'host.unavailable',
] as const;

describe('35-code bilingual error catalog', () => {
  it('covers 100% of all 35 canonical domain.reason codes in both zh-CN and en with zero English CJK residue', () => {
    expect(ALL_35_CANONICAL_CODES).toHaveLength(35);
    for (const code of ALL_35_CANONICAL_CODES) {
      const zh = errorText(code, '__MISSING__', 'zh-CN');
      const en = errorText(code, '__MISSING__', 'en');
      expect(zh, `zh-CN missing ${code}`).not.toBe('__MISSING__');
      expect(en, `en missing ${code}`).not.toBe('__MISSING__');
      expect(zh.length).toBeGreaterThan(0);
      expect(en.length).toBeGreaterThan(0);
      expect(en, `en leaked CJK for ${code}`).not.toMatch(CJK_RE);
    }
  });

  it('returns bilingual user-friendly messages for harness and security errors', () => {
    expect(errorText('harness.auth_required', 'fallback', 'zh-CN')).toContain(
      '登录',
    );
    expect(errorText('harness.auth_required', 'fallback', 'en')).toContain(
      'sign-in',
    );
    expect(
      errorText('common.upstream_rate_limited', 'fallback', 'zh-CN'),
    ).toContain('限流');
    expect(
      errorText('common.upstream_rate_limited', 'fallback', 'en'),
    ).toContain('rate limit');
    expect(
      errorText('harness.policy_violation', 'fallback', 'zh-CN'),
    ).toContain('服务条款');
    expect(errorText('harness.policy_violation', 'fallback', 'en')).toContain(
      'terms of service',
    );
    expect(
      errorText('harness.context_overflow', 'fallback', 'zh-CN'),
    ).toContain('/compact');
    expect(errorText('harness.context_overflow', 'fallback', 'en')).toContain(
      '/compact',
    );
    expect(
      errorText('workspace.path_forbidden', 'fallback', 'zh-CN'),
    ).toContain('工作区');
    expect(errorText('workspace.path_forbidden', 'fallback', 'en')).toContain(
      'workspace boundary',
    );
    expect(errorText('common.policy_blocked', 'fallback', 'zh-CN')).toContain(
      '安全策略',
    );
  });
});

describe('errorFromResponse flat RFC 9457 parser', () => {
  it('parses flat ProblemDetail fields including origin, retryable, hint, fields, details, request_id, and trace_id', async () => {
    const response = new Response(
      JSON.stringify({
        type: 'urn:ello:error:common.validation_error',
        title: 'Validation Error',
        status: 422,
        detail: 'Invalid automation schedule.',
        instance: '/v1/automations',
        code: 'common.validation_error',
        origin: 'client',
        retryable: false,
        hint: "Use a 5-field cron expression, e.g. '*/5 * * * *'.",
        request_id: 'req_01JXYZ',
        trace_id: '4bf92f3577b34da6a3ce929d0e0e4736',
        fields: [
          {
            path: '/schedule',
            reason: 'invalid_cron',
            message: 'expected 5 fields',
          },
        ],
        details: { entity: 'automation' },
      }),
      {
        status: 422,
        headers: {
          'Content-Type': 'application/problem+json; charset=utf-8',
        },
      },
    );

    const err = await errorFromResponse(response);
    expect(err).toBeInstanceOf(ApiError);
    expect(err.status).toBe(422);
    expect(err.code).toBe('common.validation_error');
    expect(err.message).toBe('Invalid automation schedule.');
    expect(err.origin).toBe('client');
    expect(err.retryable).toBe(false);
    expect(err.hint).toBe("Use a 5-field cron expression, e.g. '*/5 * * * *'.");
    expect(err.requestId).toBe('req_01JXYZ');
    expect(err.traceId).toBe('4bf92f3577b34da6a3ce929d0e0e4736');
    expect(err.fields).toEqual([
      {
        path: '/schedule',
        reason: 'invalid_cron',
        message: 'expected 5 fields',
      },
    ]);
    expect(err.details).toEqual({ entity: 'automation' });
    expect(err.type).toBe('urn:ello:error:common.validation_error');
    expect(err.title).toBe('Validation Error');
    expect(err.instance).toBe('/v1/automations');
  });

  it('falls back to X-Request-ID, X-Trace-ID, and Retry-After headers when body omits them', async () => {
    const response = new Response(
      JSON.stringify({
        type: 'urn:ello:error:common.upstream_rate_limited',
        title: 'Upstream Rate Limited',
        status: 429,
        detail: 'GitHub rate limit exceeded.',
        code: 'common.upstream_rate_limited',
        origin: 'upstream',
        retryable: true,
      }),
      {
        status: 429,
        headers: {
          'Content-Type': 'application/problem+json; charset=utf-8',
          'X-Request-ID': 'req_hdr_1',
          'X-Trace-ID': 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
          'Retry-After': '45',
        },
      },
    );

    const err = await errorFromResponse(response);
    expect(err.code).toBe('common.upstream_rate_limited');
    expect(err.origin).toBe('upstream');
    expect(err.retryable).toBe(true);
    expect(err.requestId).toBe('req_hdr_1');
    expect(err.traceId).toBe('aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa');
    expect(err.retryAfterSeconds).toBe(45);
  });

  it('maps non-JSON fallback HTTP statuses to canonical domain.reason codes', async () => {
    const cases: readonly [number, string, boolean][] = [
      [400, 'common.invalid_request', false],
      [401, 'auth.unauthenticated', false],
      [403, 'auth.forbidden', false],
      [404, 'common.not_found', false],
      [405, 'common.method_not_allowed', false],
      [409, 'common.conflict', false],
      [413, 'common.payload_too_large', false],
      [415, 'common.unsupported_media', false],
      [422, 'common.validation_error', false],
      [429, 'common.rate_limited', true],
      [502, 'common.upstream_error', true],
      [503, 'common.service_unavailable', true],
      [504, 'common.timeout', true],
      [500, 'common.internal_error', false],
    ];
    for (const [status, wantCode, wantRetryable] of cases) {
      const resp = new Response('<html>bad gateway</html>', {
        status,
        statusText: `HTTP ${status}`,
        headers: { 'X-Trace-ID': '1234567890abcdef1234567890abcdef' },
      });
      const err = await errorFromResponse(resp);
      expect(err.code, `status ${status}`).toBe(wantCode);
      expect(err.retryable, `status ${status} retryable`).toBe(wantRetryable);
      expect(err.traceId).toBe('1234567890abcdef1234567890abcdef');
    }
  });

  it('parses Retry-After integer seconds and HTTP-date headers', () => {
    expect(parseRetryAfterHeader('12')).toBe(12);
    expect(parseRetryAfterHeader('0')).toBeNull();
    expect(parseRetryAfterHeader('invalid')).toBeNull();
    const futureMs = Date.parse('2026-12-26T12:00:30.000Z');
    const nowMs = Date.parse('2026-12-26T12:00:00.000Z');
    expect(parseRetryAfterHeader(new Date(futureMs).toUTCString(), nowMs)).toBe(
      30,
    );
  });
});

describe('describeError & describeCode bilingual localization', () => {
  it('propagates origin, retryable, hint, retryAfterSeconds, requestId, traceId, and fields from ApiError', () => {
    const apiErr = new ApiError(
      502,
      'harness.execution_error',
      'Upstream model stream ended',
      { provider: 'anthropic' },
      true,
      {
        origin: 'upstream',
        retryAfterSeconds: 10,
        hint: 'Retry the turn or switch models.',
        requestId: 'req_99',
        traceId: '4bf92f3577b34da6a3ce929d0e0e4736',
      },
    );
    const viewZh = describeError(apiErr, 'zh-CN');
    expect(viewZh.code).toBe('harness.execution_error');
    expect(viewZh.origin).toBe('upstream');
    expect(viewZh.retryable).toBe(true);
    expect(viewZh.retryAfterSeconds).toBe(10);
    expect(viewZh.hint).toBe('Retry the turn or switch models.');
    expect(viewZh.requestId).toBe('req_99');
    expect(viewZh.traceId).toBe('4bf92f3577b34da6a3ce929d0e0e4736');

    const viewEn = describeError(apiErr, 'en');
    expect(viewEn.text).not.toMatch(CJK_RE);
    expect(errorOriginLabel('client', 'zh-CN')).toBe('用户/配置');
    expect(errorOriginLabel('system', 'en')).toBe('Local service');
    expect(errorOriginLabel('upstream', 'en')).toBe('Upstream engine');
  });

  it('localizes NetworkError, RequestTimeoutError, DesktopEnvironmentError, and common.not_found file special cases', () => {
    const forbiddenErr = new ApiError(403, 'auth.forbidden', 'denied');
    expect(describeError(forbiddenErr, 'zh-CN').text).toBe(
      '权限不足，不允许执行此操作',
    );
    expect(describeError(forbiddenErr, 'en').text).toBe(
      'Permission denied; this action is not allowed',
    );
    expect(describeError(forbiddenErr, 'en').text).not.toMatch(CJK_RE);

    const netErr = new NetworkError('Failed to fetch');
    expect(describeError(netErr, 'zh-CN')).toMatchObject({
      text: '无法连接服务',
      code: null,
      origin: 'system',
      retryable: true,
    });
    expect(describeError(netErr, 'en').text).toBe(
      'Unable to connect to service',
    );

    expect(requestTimeoutMessage('zh-CN')).toBe('请求超时');
    expect(requestTimeoutMessage('en')).toBe('Request timed out');
    const timeoutErr = new RequestTimeoutError();
    expect(describeError(timeoutErr, 'zh-CN')).toEqual({
      text: '操作超时，请重试或缩小查询范围',
      code: 'common.timeout',
      detail: null,
      origin: 'system',
      retryable: true,
    });
    expect(describeError(timeoutErr, 'en')).toEqual({
      text: 'Operation timed out; retry or narrow the request scope',
      code: 'common.timeout',
      detail: null,
      origin: 'system',
      retryable: true,
    });

    const desktopErr = new DesktopEnvironmentError();
    expect(desktopErr.code).toBe(DESKTOP_NOT_ELECTRON_CODE);
    expect(describeError(desktopErr, 'en')).toEqual({
      text: 'Not running in the Electron desktop app',
      code: DESKTOP_NOT_ELECTRON_CODE,
      detail: null,
      origin: 'client',
      retryable: false,
    });

    expect(describeCode('harness.context_overflow', 'zh-CN')).toMatchObject({
      code: 'harness.context_overflow',
      hint: expect.stringContaining('/compact') as string,
    });
    expect(
      describeError(
        { code: 'common.service_unavailable', message: 'draining' },
        'en',
      ).text,
    ).toBe(
      'Local service is stopping or temporarily unavailable; try again shortly',
    );

    const fileNotFoundErr = new ApiError(
      404,
      'common.not_found',
      'File not found.',
      { entity: 'file', entity_id: 'plan.md' },
    );
    expect(describeError(fileNotFoundErr, 'zh-CN').text).toBe(
      '未找到目标文件，请检查路径或所属工作区',
    );
    expect(describeError(fileNotFoundErr, 'en').text).toBe(
      'Target file not found; check the path or workspace scope',
    );

    const genericNotFoundErr = new ApiError(
      404,
      'common.not_found',
      'Not found.',
    );
    expect(describeError(genericNotFoundErr, 'zh-CN').text).toBe(
      '未找到请求的资源',
    );
    expect(describeError(genericNotFoundErr, 'en').text).toBe(
      'Requested resource not found',
    );
  });
});
