import { describe, expect, it } from 'vitest';

import { healthReasons } from './health';

import type { Health } from '@/lib/api';

const CJK_RE = /[\u4e00-\u9fff]/;

function sampleDegradedHealth(failedExports = 2): Health {
  return {
    status: 'draining',
    draining: true,
    db_ok: false,
    version: '1.0.0',
    api_schema_version: 1,
    active_runs: 0,
    connectors_connected: 0,
    desktop_host_online: false,
    desktop_online: false,
    server_time: '2026-12-23T00:00:00Z',
    observability: {
      enabled: true,
      exporter: 'langfuse',
      content_policy: 'metadata',
      exported_spans: 10,
      failed_exports: failedExports,
      langfuse_configured: true,
      langfuse_base_url: null,
    },
  };
}

describe('healthReasons', () => {
  it('returns bilingual reasons in zh-CN and en with zero Chinese residue in en', () => {
    const zhReasons = healthReasons(sampleDegradedHealth(2), 'zh-CN');
    expect(zhReasons.map((r) => r.id)).toEqual([
      'draining',
      'db_error',
      'tracing_failed',
    ]);
    expect(zhReasons[0]?.short).toBe('服务正在停止');
    expect(zhReasons[1]?.short).toBe('控制面数据库异常');
    expect(zhReasons[2]?.short).toBe('2 条追踪导出失败');

    const enReasons = healthReasons(sampleDegradedHealth(1), 'en');
    expect(enReasons.map((r) => r.id)).toEqual([
      'draining',
      'db_error',
      'tracing_failed',
    ]);
    expect(enReasons[0]?.short).toBe('Service is shutting down');
    expect(enReasons[1]?.short).toBe('Control-plane database error');
    expect(enReasons[2]?.short).toBe('1 trace export failure');
    for (const reason of enReasons) {
      expect(reason.short).not.toMatch(CJK_RE);
      expect(reason.detail).not.toMatch(CJK_RE);
      expect(reason.todo).not.toMatch(CJK_RE);
    }

    const enPlural = healthReasons(sampleDegradedHealth(3), 'en');
    expect(enPlural[2]?.short).toBe('3 trace export failures');
  });
});
