import { describe, expect, it } from 'vitest';

import { errorText } from './errors';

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
