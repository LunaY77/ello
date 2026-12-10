import { pureBotName } from './items-helpers';

import type { WorkItemComment, WorkItemStatus, WorkItemView } from '@/lib/api';

export interface AskOptionItem {
  label: string;
  recommended?: boolean;
}

export interface ParsedAskPayload {
  question: string;
  options: AskOptionItem[];
  answered?: boolean;
  quoteCommentId?: string;
  quoteSummary?: string;
}

export interface ParsedCommentAttachment {
  ask?: ParsedAskPayload;
  replyToCommentId?: string;
  replyToLabel?: string;
}

/**
 * 解析 `WorkItemComment.attachments_json` 中的可选结构化元信息（提问选项、引用回复等）。
 * 解析失败或无结构化字段时安全返回 `null`，不抛出异常。
 */
export function parseCommentAttachment(
  raw: string | undefined,
): ParsedCommentAttachment | null {
  if (!raw || !raw.trim()) return null;
  try {
    const parsed: unknown = JSON.parse(raw);
    if (!parsed || typeof parsed !== 'object') return null;
    const obj = parsed as Record<string, unknown>;
    const result: ParsedCommentAttachment = {};

    if (obj.ask && typeof obj.ask === 'object') {
      const askObj = obj.ask as Record<string, unknown>;
      const question =
        typeof askObj.question === 'string' ? askObj.question.trim() : '';
      const rawOptions = Array.isArray(askObj.options) ? askObj.options : [];
      const options: AskOptionItem[] = [];
      for (const entry of rawOptions) {
        if (typeof entry === 'string' && entry.trim()) {
          options.push({ label: entry.trim() });
        } else if (entry && typeof entry === 'object') {
          const optObj = entry as Record<string, unknown>;
          if (typeof optObj.label === 'string' && optObj.label.trim()) {
            options.push({
              label: optObj.label.trim(),
              recommended: Boolean(optObj.recommended),
            });
          }
        }
      }
      if (question || options.length > 0) {
        result.ask = {
          question,
          options,
          answered: Boolean(askObj.answered),
        };
      }
    }

    if (typeof obj.reply_to_comment_id === 'string') {
      result.replyToCommentId = obj.reply_to_comment_id;
    }
    if (typeof obj.reply_to_label === 'string') {
      result.replyToLabel = obj.reply_to_label;
    }

    return result.ask || result.replyToCommentId || result.replyToLabel
      ? result
      : null;
  } catch {
    return null;
  }
}

export interface RelayChainModel {
  upstream: {
    botId: string;
    name: string;
    sessionId: string | null;
    sessionLabel: string;
  } | null;
  current: {
    botId: string;
    name: string;
  };
  plannedDownstream: {
    itemId: string;
    botId: string;
    name: string;
  }[];
}

/**
 * 构造诚实可跳协作链（严禁编造未建项的未来节点）：
 * - 仅当存在跨 Bot 交接（origin !== owner）或真实 `planned` 下游子项指派给其他 Bot 时才返回非空模型；
 * - 单 Bot 自建且无下游交接时返回 `null`（自动隐藏不占位）。
 */
export function buildHonestRelayChain(
  item: WorkItemView,
  children: readonly WorkItemView[],
): RelayChainModel | null {
  const currentName = pureBotName(item.owner_bot_handle || item.owner_bot_id);
  const originName = item.origin_bot_id
    ? pureBotName(item.origin_bot_handle || item.origin_bot_id)
    : '';
  const hasUpstream = Boolean(
    item.origin_bot_id && originName && originName !== currentName,
  );

  const sessionLink = (item.links ?? []).find(
    (link) => link.link_kind === 'session' && Boolean(link.target_ref),
  );

  const plannedDownstream: RelayChainModel['plannedDownstream'] = [];
  const seenDownstream = new Set<string>();
  for (const child of children) {
    if (child.status !== 'planned') continue;
    const childOwner = pureBotName(
      child.owner_bot_handle || child.owner_bot_id,
    );
    if (!childOwner || childOwner === currentName) continue;
    if (seenDownstream.has(child.owner_bot_id)) continue;
    seenDownstream.add(child.owner_bot_id);
    plannedDownstream.push({
      itemId: child.id,
      botId: child.owner_bot_id,
      name: childOwner,
    });
  }

  if (!hasUpstream && plannedDownstream.length === 0) {
    return null;
  }

  return {
    upstream:
      hasUpstream && item.origin_bot_id
        ? {
            botId: item.origin_bot_id,
            name: originName,
            sessionId: sessionLink?.target_ref ?? item.session_id ?? null,
            sessionLabel:
              sessionLink?.label ||
              (item.parent_title
                ? `${originName}: ${item.parent_title}`
                : originName),
          }
        : null,
    current: {
      botId: item.owner_bot_id,
      name: currentName,
    },
    plannedDownstream,
  };
}

export const MVP_STATUS_MENU_ITEMS: readonly {
  key: WorkItemStatus;
  label: string;
  zhLabel: string;
  buttonLabel: string;
  zhButtonLabel: string;
}[] = [
  {
    key: 'planned',
    label: 'Planned',
    zhLabel: '已规划',
    buttonLabel: 'Planned',
    zhButtonLabel: '已规划',
  },
  {
    key: 'in_progress',
    label: 'In progress',
    zhLabel: '进行中',
    buttonLabel: 'In progress',
    zhButtonLabel: '进行中',
  },
  {
    key: 'waiting',
    label: 'Waiting…',
    zhLabel: '等待中…',
    buttonLabel: 'Waiting',
    zhButtonLabel: '等待中',
  },
  {
    key: 'needs_you',
    label: 'Needs you',
    zhLabel: '待你处理',
    buttonLabel: 'Needs you',
    zhButtonLabel: '待你处理',
  },
  {
    key: 'done',
    label: 'Done',
    zhLabel: '已完成',
    buttonLabel: 'Done',
    zhButtonLabel: '已完成',
  },
  {
    key: 'cancelled',
    label: 'Canceled',
    zhLabel: '已取消',
    buttonLabel: 'Canceled',
    zhButtonLabel: '已取消',
  },
];

export function botInitials(name: string): string {
  const clean = pureBotName(name);
  if (!clean) return 'BT';
  const parts = clean.split(/[-_\s]+/).filter(Boolean);
  if (parts.length >= 2) {
    return `${parts[0]?.[0] ?? ''}${parts[1]?.[0] ?? ''}`.toUpperCase();
  }
  return clean.slice(0, 2).toUpperCase();
}

export function findOpenAskComment(
  comments: readonly WorkItemComment[],
  answeredIds: ReadonlySet<string>,
): { comment: WorkItemComment; ask: ParsedAskPayload } | null {
  for (let i = comments.length - 1; i >= 0; i -= 1) {
    const comment = comments[i];
    if (!comment || comment.author_kind !== 'bot') continue;
    const meta = parseCommentAttachment(comment.attachments_json);
    if (!meta?.ask) continue;
    if (meta.ask.answered || answeredIds.has(comment.id)) continue;
    return { comment, ask: meta.ask };
  }
  return null;
}

export interface ReadOnlyChecklistStep {
  text: string;
  done: boolean;
}

const CHECKLIST_LINE_RE = /^\s*[-*]\s*\[([ xX])\]\s+(.+)$/;

/**
 * 从单条 WorkItem 的 description 中提取内部只读执行步骤（Markdown task list），
 * 并返回去除步骤行后的纯净正文描述。步骤数为 0 时调用方自动隐藏 Checklist 卡片。
 */
export function extractReadOnlyChecklist(description: string): {
  steps: ReadOnlyChecklistStep[];
  cleanDescription: string;
} {
  if (!description) return { steps: [], cleanDescription: '' };
  const steps: ReadOnlyChecklistStep[] = [];
  const keptLines: string[] = [];
  for (const line of description.split('\n')) {
    const match = CHECKLIST_LINE_RE.exec(line);
    if (match?.[1] && match[2]) {
      steps.push({
        done: match[1].toLowerCase() === 'x',
        text: match[2].trim(),
      });
    } else {
      keptLines.push(line);
    }
  }
  return {
    steps,
    cleanDescription: keptLines.join('\n').trim(),
  };
}
