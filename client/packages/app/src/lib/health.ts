import type { Locale } from './i18n';
import { navigate } from './navigation';

import type { Health } from '@/lib/api';

/** 点一条原因去哪里：设置里的某一页，或工作台主页。 */
export type ReasonTarget =
  { kind: 'settings'; tab: 'models' | 'status' } | { kind: 'messages' };

/** `degraded` / `draining` 的一条原因：哪一项不对、你能做什么，以及能点到哪一页。 */
export interface HealthReason {
  id: 'db_error' | 'draining' | 'tracing_failed';
  /** 状态区的一行字，也是系统通知的正文。 */
  short: string;
  /** 哪一项不对。 */
  detail: string;
  /** 你能做什么。 */
  todo: string;
  target: ReasonTarget;
  /** 服务给的出错原文（鼠标悬停和详情里显示）。 */
  raw?: string;
}

/**
 * 服务健康异常原因（基于 `GET /v1/health` 响应，支持中英双语）。
 */
export function healthReasons(
  health: Health,
  locale: Locale = 'zh-CN',
): HealthReason[] {
  const isEn = locale === 'en';
  const reasons: HealthReason[] = [];
  if (health.draining || health.status === 'draining') {
    reasons.push({
      id: 'draining',
      short: isEn ? 'Service is shutting down' : '服务正在停止',
      detail: isEn
        ? 'The control plane is draining; write operations are temporarily restricted.'
        : '控制面正在排水停机，写操作暂时受限。',
      todo: isEn
        ? 'Wait for the service restart to finish, or open Status to check its state.'
        : '等待服务重启完成，或查看「状态」页确认运行情况。',
      target: { kind: 'settings', tab: 'status' },
    });
  }
  if (!health.db_ok) {
    reasons.push({
      id: 'db_error',
      short: isEn ? 'Control-plane database error' : '控制面数据库异常',
      detail: isEn
        ? 'The control-plane SQLite database health check failed; reads or writes may fail.'
        : '控制面 SQLite 数据库健康检查未通过，读写可能失败。',
      todo: isEn
        ? 'Open Status to inspect service health, or restart the local Ello control plane.'
        : '打开「状态」页检查服务状态，或重启本地 Ello 控制面。',
      target: { kind: 'settings', tab: 'status' },
    });
  }
  const failedExports = health.observability.failed_exports;
  if (health.observability.enabled && failedExports > 0) {
    reasons.push({
      id: 'tracing_failed',
      short: isEn
        ? `${failedExports} trace export ${failedExports === 1 ? 'failure' : 'failures'}`
        : `${failedExports} 条追踪导出失败`,
      detail: isEn
        ? `Observability exporter (${health.observability.exporter}) has accumulated ${failedExports} failed ${failedExports === 1 ? 'export' : 'exports'}.`
        : `可观测性导出器（${health.observability.exporter}）累计有 ${failedExports} 次导出失败。`,
      todo: isEn
        ? 'Open Status to check Langfuse / tracing configuration.'
        : '打开「状态」页检查 Langfuse / 追踪配置。',
      target: { kind: 'settings', tab: 'status' },
    });
  }
  return reasons;
}

export interface ReasonActions {
  openSettings: (tab: 'models' | 'status') => void;
  closeDialogs: () => void;
}

/** 打开一条原因对应的页面。 */
export function openReason(target: ReasonTarget, actions: ReasonActions): void {
  if (target.kind === 'settings') {
    actions.openSettings(target.tab);
    return;
  }
  actions.closeDialogs();
  navigate(null);
}
