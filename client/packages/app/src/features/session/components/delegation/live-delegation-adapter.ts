/**
 * `GET /v1/sessions/{sid}/delegations` 与前端 `LiveDelegationItem` 的纯函数适配器。
 *
 * 职责：
 * 1. 将后端强类型 `SessionDelegationView` 映射为 `LiveDelegationPill` / `LiveDelegationPopover` /
 *    `DelegatedSessionPeekPane` 直接消费的 `LiveDelegationItem`；
 * 2. 在按需打开右侧围观分屏时，将子会话真实 Transcript 记录与流式 Draft 投影为工具步骤、
 *    实时叙述、实时命令输出块与已发出的插队纠偏消息。
 */

import type { Step } from '../../model/steps';

import { normalizeDelegationStatus } from './live-delegation-helpers';
import type {
  DelegationLiveOutputLine,
  DelegationPendingDecision,
  DelegationSteerMessage,
  DelegationToolStep,
  LiveDelegationItem,
} from './live-delegation-types';

import type { SessionDelegationView } from '@/lib/api';
import type { StreamBuffer } from '@/store/stream-buffer';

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
    branch: view.branch ?? null,
    subWorkerCount: view.sub_worker_count,
    originBotName: view.origin_bot_name ?? null,
    brief: view.brief ?? null,
    pendingDecision,
  };
}

function parseToolArgsRecord(rawArgs: string): Record<string, unknown> {
  if (!rawArgs.trim()) return {};
  try {
    const parsed: unknown = JSON.parse(rawArgs);
    if (
      typeof parsed === 'object' &&
      parsed !== null &&
      !Array.isArray(parsed)
    ) {
      return parsed as Record<string, unknown>;
    }
  } catch {
    // 非 JSON 参数回退空对象
  }
  return {};
}

function summarizeToolArgs(args: Record<string, unknown>): string {
  const cmd = args.command ?? args.cmd;
  if (typeof cmd === 'string' && cmd.trim()) return cmd.trim();
  const path = args.file_path ?? args.path;
  if (typeof path === 'string' && path.trim()) return path.trim();
  const pattern = args.pattern ?? args.query;
  if (typeof pattern === 'string' && pattern.trim()) return pattern.trim();
  return '';
}

function extractFileNameFromArgs(args: Record<string, unknown>): string | null {
  const raw = args.file_path ?? args.path;
  if (typeof raw !== 'string' || !raw.trim()) return null;
  const parts = raw.trim().split('/').filter(Boolean);
  return parts.at(-1) ?? raw.trim();
}

/**
 * 将被围观子会话的真实 `steps` 与实时 `drafts` 叠加到基础 `LiveDelegationItem` 上，
 * 供 `DelegatedSessionPeekPane` 实时展示工具进度、文本叙述与纠偏消息。
 */
export function enrichDelegationItemWithLiveStream(
  base: LiveDelegationItem,
  steps: readonly Step[],
  drafts: readonly StreamBuffer[],
): LiveDelegationItem {
  const toolSteps: DelegationToolStep[] = [];
  const steerMessages: DelegationSteerMessage[] = [];
  let narration: string | null = base.narration ?? null;
  let liveCommand: string | null = base.liveCommand ?? null;
  let liveOutputLines: DelegationLiveOutputLine[] = [];

  let ownerSeenCount = 0;
  for (const step of steps) {
    if (step.kind === 'owner') {
      ownerSeenCount += 1;
      // 第一条通常是委派简报本身；后续用户消息作为围观中发出的纠偏/补充消息展示
      if (ownerSeenCount > 1 && step.input.body.trim()) {
        steerMessages.push({
          id: step.key,
          text: step.input.body.trim(),
        });
      }
      continue;
    }
    if (step.kind === 'text' && step.text.trim()) {
      narration = step.text.trim();
      continue;
    }
    if (step.kind === 'tools') {
      for (const call of step.calls) {
        const parsedArgs = parseToolArgsRecord(call.arguments);
        const argSummary = summarizeToolArgs(parsedArgs);
        const fileName = extractFileNameFromArgs(parsedArgs);
        const stepStatus: DelegationToolStep['status'] =
          call.outcome === 'failed'
            ? 'failed'
            : call.outcome === 'success'
              ? 'completed'
              : 'running';
        toolSteps.push({
          id: call.callId,
          label: argSummary ? `${call.name}: ${argSummary}` : call.name,
          fileName,
          status: stepStatus,
        });
        if (call.name === 'bash' || call.name === 'terminal' || argSummary) {
          liveCommand = argSummary || call.name;
          const outputText =
            typeof call.output === 'string'
              ? call.output
              : call.output != null
                ? JSON.stringify(call.output)
                : '';
          if (outputText.trim()) {
            const lines = outputText
              .split(/\r?\n/)
              .slice(-8)
              .map((line, idx): DelegationLiveOutputLine => ({
                id: `${call.callId}-out-${String(idx)}`,
                text: line,
                tone:
                  stepStatus === 'failed'
                    ? 'error'
                    : stepStatus === 'completed'
                      ? 'success'
                      : 'default',
              }));
            liveOutputLines = lines;
          }
        }
      }
    }
  }

  // 叠加正在流式输出的活跃 StreamBuffer（文本与正在跑的工具）
  const activeDraft = drafts.at(-1);
  if (activeDraft) {
    for (const item of activeDraft.items) {
      if (item.kind === 'text' && item.text.trim()) {
        narration = item.text.trim();
        continue;
      }
      if (item.kind !== 'tool') continue;
      const argSummary = item.argumentsSummary.trim();
      const alreadyListed = toolSteps.some((s) => s.id === item.callId);
      const stepStatus: DelegationToolStep['status'] =
        item.outcome === 'failed' ||
        item.outcome === 'cancelled' ||
        item.outcome === 'interrupted'
          ? 'failed'
          : item.outcome === 'ok'
            ? 'completed'
            : 'running';
      if (!alreadyListed) {
        toolSteps.push({
          id: item.callId,
          label: argSummary
            ? `${item.displayTitle || item.name}: ${argSummary}`
            : item.displayTitle || item.name,
          fileName: null,
          status: stepStatus,
        });
      }
      if (argSummary || item.outputSummary) {
        liveCommand = argSummary || item.name;
        if (item.outputSummary.trim()) {
          liveOutputLines = item.outputSummary
            .split(/\r?\n/)
            .slice(-8)
            .map((line: string, idx: number): DelegationLiveOutputLine => ({
              id: `draft-${item.callId}-${String(idx)}`,
              text: line,
              tone: stepStatus === 'failed' ? 'error' : 'running',
            }));
        }
      }
    }
  }

  return {
    ...base,
    steps: toolSteps.slice(-6),
    narration,
    liveCommand,
    liveOutputLines,
    steerMessages,
  };
}
