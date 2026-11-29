import { navigateActivity } from './navigation';

import type { Health } from '@/lib/api';

/** 点一条原因去哪里：设置里的某一页，或“活动”里的主动消息。 */
export type ReasonTarget =
  { kind: 'settings'; tab: 'models' | 'status' } | { kind: 'messages' };

/** `degraded` 的一条原因：哪一项不对、你能做什么，以及能点到哪一页。 */
export interface HealthReason {
  id: 'model_source' | 'feishu' | 'qq' | 'outbox_uncertain' | 'outbox_dead';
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
 * 服务 `status` 为 `degraded` 的原因，按契约 §10.2：模型配置出错、飞书或 QQ 启用了但没连上、
 * 有 `dead` 或 `uncertain` 的待发送队列行。状态区、设置里的状态页和系统通知都用这一份，说法一致。
 */
export function healthReasons(health: Health): HealthReason[] {
  const reasons: HealthReason[] = [];
  if (!health.model_source.ok)
    reasons.push({
      id: 'model_source',
      short: '模型配置出错',
      detail: '模型配置读取失败，每个需要模型的任务都会失败。',
      todo: '去「模型配置」看出错的原因，把那份文件改好。',
      target: { kind: 'settings', tab: 'models' },
      raw: health.model_source.error ?? undefined,
    });
  const feishu = health.connectors.feishu;
  if (feishu?.enabled && !feishu.connected)
    reasons.push({
      id: 'feishu',
      short: '飞书未连接',
      detail: `飞书渠道启用了，但没有连上${feishu.error ? `：${feishu.error}` : '。'}`,
      todo: '检查 config.toml 里 [connectors.feishu] 的配置和网络；连不上时发给飞书的消息会留在待发送队列里。',
      target: { kind: 'settings', tab: 'status' },
      raw: feishu.error ?? undefined,
    });
  const qq = health.connectors.qq;
  if (qq?.enabled && !qq.connected)
    reasons.push({
      id: 'qq',
      short: 'QQ 未连接',
      detail: `QQ 渠道启用了，但没有连上${qq.error ? `：${qq.error}` : '。'}`,
      todo: '检查 config.toml 里 [connectors.qq] 的配置、OneBot 协议端和网络；连不上时发给 QQ 的消息会留在待发送队列里。',
      target: { kind: 'settings', tab: 'status' },
      raw: qq.error ?? undefined,
    });
  const uncertain = health.counts.outbox_uncertain;
  if (uncertain > 0)
    reasons.push({
      id: 'outbox_uncertain',
      short: `${uncertain} 条消息不确定是否送达`,
      detail: `${uncertain} 条消息发出后没有得到确认，服务不知道对方有没有收到。`,
      todo: '请先在飞书中确认是否收到，再在「主动消息」里选“确认已送达”或“重新发送”。',
      target: { kind: 'messages' },
    });
  const dead = health.counts.outbox_dead;
  if (dead > 0)
    reasons.push({
      id: 'outbox_dead',
      short: `${dead} 条消息发送失败`,
      detail: `${dead} 条消息发送失败，服务不会再自动重试。`,
      todo: '去「主动消息」看是哪几条，每条下面有失败的原因。',
      target: { kind: 'messages' },
    });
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
  navigateActivity('messages');
}
