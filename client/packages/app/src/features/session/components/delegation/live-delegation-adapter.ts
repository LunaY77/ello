/**
 * `GET /v1/sessions/{sid}/delegations` 与前端 `LiveDelegationItem` 的纯函数适配器。
 *
 * 将后端强类型 `SessionDelegationView` 映射为 `LiveDelegationPill` 与 `LiveDelegationPopover`
 * 直接消费的 `LiveDelegationItem`，同时透传 `startedAt` 与可选 `completedAt` 供前端生命周期过滤使用。
 */

import { normalizeDelegationStatus } from './live-delegation-helpers';
import type {
  DelegationPendingDecision,
  LiveDelegationItem,
} from './live-delegation-types';

import type { SessionDelegationView } from '@/lib/api';

type ApiDelegationWithOptionalCompletedAt = SessionDelegationView & {
  completed_at?: string | null;
};

/** 将 `GET /v1/sessions/{sid}/delegations` 单条响应映射为 `LiveDelegationItem`。 */
export function mapApiDelegationToLiveItem(
  view: SessionDelegationView,
): LiveDelegationItem {
  const pd = view.pending_decision;
  const pendingDecision: DelegationPendingDecision | null = pd
    ? {
        askId: pd.ask_id,
        question: pd.question,
        options: pd.options.map((label, idx) => ({
          id: `${pd.inbox_item_id}:${String(idx)}`,
          shortcutKey: String(idx + 1),
          label,
        })),
      }
    : null;

  const optionalCompletedAt = (view as ApiDelegationWithOptionalCompletedAt)
    .completed_at;

  return {
    id: view.id,
    sessionId: view.session_id,
    botId: view.bot_id,
    botName: view.bot_name,
    botAvatar: view.bot_avatar_ref ?? null,
    title: view.title,
    status: normalizeDelegationStatus(view.status),
    currentActivity: view.current_activity ?? '',
    elapsedSeconds: view.elapsed_seconds,
    startedAt: view.started_at || null,
    completedAt: optionalCompletedAt ?? null,
    branch: view.branch ?? null,
    subWorkerCount: view.sub_worker_count,
    originBotName: view.origin_bot_name ?? null,
    brief: view.brief ?? null,
    pendingDecision,
  };
}
