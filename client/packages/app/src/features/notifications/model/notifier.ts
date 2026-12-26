import {
  extractProblemDetail,
  type Bot,
  type BotMessage,
  type GlobalDeltaEvent,
  type Health,
  type InboxItem,
  type RecordLine,
  type Session,
  type WorkItemView,
} from '@/lib/api';
import { errorText } from '@/lib/errors';
import { healthReasons } from '@/lib/health';
import { pickText, type Locale } from '@/lib/i18n';
import type { NotificationSink } from '@/lib/notify';
import {
  getPrefsState,
  isDndActive,
  type NotificationKind,
  type NotificationPrefs,
} from '@/store/prefs';

/** 点击桌面通知后的精准路由与右栏工作项载荷。 */
export type NotifyTarget =
  | {
      kind: 'workspace';
      botId?: string | null;
      sessionId?: string | null;
      workItemId?: string | null;
      inboxId?: string | null;
    }
  | {
      kind: 'session';
      id: string;
      botId?: string | null;
      workItemId?: string | null;
      inboxId?: string | null;
    }
  | {
      kind: 'approvals';
      botId?: string | null;
      sessionId?: string | null;
      workItemId?: string | null;
      inboxId?: string | null;
    }
  | {
      kind: 'messages';
      botId?: string | null;
      sessionId?: string | null;
    }
  | { kind: 'status' };

/** 通知正文摘要最大字符数（对齐 Orca 通知预览长度，既展示完整上下文又避免系统横幅截断）。 */
export const BODY_LENGTH = 120;
/** 已经通知过的事件键最多保留条数，超出时按 FIFO 淘汰最老项。 */
export const SEEN_LIMIT = 500;

export interface NotifierSessionSnapshot {
  session: Session | null;
  bot: Bot | null;
  records?: readonly RecordLine[];
}

export interface NotifierShell {
  onChanges(
    listener: (deltas: GlobalDeltaEvent[] | 'reset') => void,
  ): () => void;
  titleOf(id: string): Promise<string | null>;
  getBot?(botId: string): Promise<Bot | null>;
  inspectSession?(sessionId: string): Promise<NotifierSessionSnapshot>;
  getInboxItem?(inboxId: string): Promise<InboxItem | null>;
  getWorkItem?(itemId: string): Promise<WorkItemView | null>;
  getSwarmMessage?(
    swarmId: string,
    messageId: string,
  ): Promise<BotMessage | null>;
}

export interface NotifierDeps {
  shell: NotifierShell;
  sink: NotificationSink;
  isForeground(): boolean;
  prefs(): NotificationPrefs;
  /** 是否在窗口聚焦时静默通知（读取控制面 `suppress_notifications_while_focused`，默认 `true`）。 */
  suppressWhenFocused?: () => boolean;
  /** 可选时钟注入（便于单元测试精确验证跨午夜 DND 与 `untilIso` 到期）。 */
  now?: () => Date;
  /** 可选语言读取注入（默认读取 `getPrefsState().locale`）。 */
  locale?: () => Locale;
  health: {
    current(): Health | null;
    subscribe(listener: (health: Health | null) => void): () => void;
  };
  open(target: NotifyTarget): void;
}

/** 折叠多余空白并按字符数安全截断通知摘要。 */
export function bodyOf(text: string): string {
  const flat = text.replace(/\s+/g, ' ').trim();
  const chars = Array.from(flat);
  return chars.length > BODY_LENGTH
    ? `${chars.slice(0, BODY_LENGTH).join('')}…`
    : flat;
}

/** 规范化纯 Bot 显示名称，永久剥离任何前导 `@` 符号。 */
export function cleanNotifyBotName(
  raw: string | null | undefined,
): string | null {
  if (typeof raw !== 'string') return null;
  const cleaned = raw.trim().replace(/^@+/, '').trim();
  return cleaned.length > 0 ? cleaned : null;
}

function readNonEmptyString(value: unknown): string | null {
  if (typeof value !== 'string') return null;
  const trimmed = value.replace(/\s+/g, ' ').trim();
  return trimmed.length > 0 ? trimmed : null;
}

/** 从会话记录尾部提取最近一条真实的助手回复摘要或工具调用上下文。 */
export function extractCompletedRunPreview(
  records: readonly RecordLine[] | undefined,
  deltaPayload: Record<string, unknown>,
  locale: Locale = 'zh-CN',
): string | null {
  const direct =
    readNonEmptyString(deltaPayload.summary) ??
    readNonEmptyString(deltaPayload.message) ??
    readNonEmptyString(deltaPayload.text);
  if (direct) return direct;

  if (!records || records.length === 0) return null;

  for (let i = records.length - 1; i >= 0; i -= 1) {
    const rec = records[i];
    if (!rec || rec.kind !== 'item') continue;
    const item = rec.data.item;
    if (item.type === 'message' && item.role === 'assistant') {
      const parts: string[] = [];
      for (const part of item.content) {
        if (part.type === 'output_text') {
          const text = readNonEmptyString(part.text);
          if (text) parts.push(text);
        } else {
          const refusal = readNonEmptyString(part.refusal);
          if (refusal) parts.push(refusal);
        }
      }
      if (parts.length > 0) {
        return parts.join(' ');
      }
    }
  }

  for (let i = records.length - 1; i >= 0; i -= 1) {
    const rec = records[i];
    if (!rec || rec.kind !== 'item') continue;
    const item = rec.data.item;
    if (item.type === 'function_call') {
      const toolName = readNonEmptyString(item.name);
      if (toolName) {
        return pickText(locale, {
          zh: `已执行工具 ${toolName}`,
          en: `Ran tool ${toolName}`,
        });
      }
    }
  }
  return null;
}

/** 从失败运行事件或会话记录尾部提取真实错误原因（支持扁平 RFC 9457 `ProblemDetail`）。 */
export function extractFailedRunPreview(
  records: readonly RecordLine[] | undefined,
  session: Session | null,
  deltaPayload: Record<string, unknown>,
  locale: Locale = 'zh-CN',
): string | null {
  const deltaProblem = extractProblemDetail(deltaPayload);
  const fromDelta =
    readNonEmptyString(deltaProblem?.detail) ??
    readNonEmptyString(deltaPayload.error_message) ??
    readNonEmptyString(deltaPayload.detail) ??
    (typeof deltaPayload.error === 'string'
      ? readNonEmptyString(deltaPayload.error)
      : null) ??
    readNonEmptyString(deltaPayload.message);
  if (fromDelta) return fromDelta;
  if (deltaProblem?.code) {
    return errorText(deltaProblem.code, deltaProblem.code, locale);
  }

  if (records) {
    for (let i = records.length - 1; i >= 0; i -= 1) {
      const rec = records[i];
      if (!rec) continue;
      if (rec.kind === 'run.ended') {
        const problem = extractProblemDetail(rec.data);
        const msg =
          readNonEmptyString(problem?.detail) ??
          readNonEmptyString(rec.data.error_message);
        const code =
          readNonEmptyString(problem?.code) ??
          readNonEmptyString(rec.data.error_code);
        if (msg) return msg;
        if (code) {
          return errorText(
            code,
            pickText(locale, {
              zh: `错误码 ${code}`,
              en: `Error ${code}`,
            }),
            locale,
          );
        }
      }
    }
  }

  const activeProblem = extractProblemDetail(session?.active_run);
  if (activeProblem?.detail) return activeProblem.detail;
  if (activeProblem?.code) {
    return errorText(activeProblem.code, activeProblem.code, locale);
  }
  const activeErr = readNonEmptyString(
    (session?.active_run as { error_message?: unknown } | null)?.error_message,
  );
  return activeErr;
}

/** 从 Inbox 审批/提问项提取具体问题、待批命令或路径摘要（拒绝空洞固定套话）。 */
export function extractInboxPreview(
  item: InboxItem | null,
  deltaPayload: Record<string, unknown>,
  locale: Locale = 'zh-CN',
): { preview: string; workItemId: string | null; isApproval: boolean } {
  const itemPayload = (item?.payload ?? {}) as Record<string, unknown>;
  const workItemId =
    readNonEmptyString(itemPayload.item_id) ??
    readNonEmptyString(deltaPayload.item_id);
  const kind =
    item?.kind ??
    (typeof deltaPayload.kind === 'string' ? deltaPayload.kind : 'choice');
  const isApproval = kind === 'cmd' || kind === 'file_write' || kind === 'net';

  const question =
    readNonEmptyString(itemPayload.question) ??
    readNonEmptyString(itemPayload.prompt);
  const command =
    readNonEmptyString(itemPayload.command) ??
    readNonEmptyString(itemPayload.cmd);
  const targetPath =
    readNonEmptyString(itemPayload.path) ??
    readNonEmptyString(itemPayload.file_path) ??
    readNonEmptyString(itemPayload.url);
  const errorMsg =
    readNonEmptyString(itemPayload.error_message) ??
    readNonEmptyString(itemPayload.reason);
  const summary = readNonEmptyString(item?.summary);
  const title =
    readNonEmptyString(item?.title) ?? readNonEmptyString(deltaPayload.title);
  const sep = locale === 'en' ? ': ' : '：';

  if (question) {
    return {
      preview:
        title && title !== question ? `${title}${sep}${question}` : question,
      workItemId,
      isApproval,
    };
  }
  if (command) {
    return {
      preview:
        title && !command.includes(title)
          ? `${title}${sep}${command}`
          : command,
      workItemId,
      isApproval: true,
    };
  }
  if (targetPath) {
    return {
      preview: title ? `${title}${sep}${targetPath}` : targetPath,
      workItemId,
      isApproval: true,
    };
  }
  if (errorMsg) {
    return {
      preview: title ? `${title}${sep}${errorMsg}` : errorMsg,
      workItemId,
      isApproval,
    };
  }
  return {
    preview:
      summary ??
      title ??
      pickText(locale, {
        zh: '请查看并确认当前待处理事项',
        en: 'Review and confirm the pending item',
      }),
    workItemId,
    isApproval,
  };
}

/** 从跨 Bot 邮箱消息载荷中提取真实主题与正文摘要。 */
export function extractBotMessagePreview(
  msg: BotMessage | null,
  deltaPayload: Record<string, unknown>,
): string | null {
  const p = msg?.payload ?? deltaPayload;
  const subject = readNonEmptyString(p.subject) ?? readNonEmptyString(p.title);
  const body =
    readNonEmptyString(p.body) ??
    readNonEmptyString(p.text) ??
    readNonEmptyString(p.message) ??
    readNonEmptyString(p.answer) ??
    readNonEmptyString(p.summary);
  if (subject && body && subject !== body) {
    return `${subject}：${body}`;
  }
  return body ?? subject;
}

/**
 * 监听 Global Delta SSE 与健康状态变化，按分级偏好、DND（含跨午夜定时与 `untilIso` 到期）、
 * `allowP0Bypass`、单 Bot / 单会话静音及前台焦点策略分发系统桌面通知。
 */
export class Notifier {
  readonly #deps: NotifierDeps;
  readonly #seen = new Set<string>();
  #stopped = false;
  #status: Health['status'] | null = null;
  #offs: (() => void)[] = [];

  constructor(deps: NotifierDeps) {
    this.#deps = deps;
  }

  start(): void {
    const health = this.#deps.health.current();
    this.#status = health?.status ?? null;
    this.#offs = [
      this.#deps.shell.onChanges((deltas) => {
        if (deltas === 'reset' || this.#stopped) return;
        for (const delta of deltas) {
          void this.#onDelta(delta);
        }
      }),
      this.#deps.health.subscribe((next) => {
        this.#onHealth(next);
      }),
    ];
  }

  stop(): void {
    this.#stopped = true;
    for (const off of this.#offs) off();
    this.#offs = [];
  }

  #locale(): Locale {
    return this.#deps.locale ? this.#deps.locale() : getPrefsState().locale;
  }

  #isSuppressedByFocus(): boolean {
    const suppress = this.#deps.suppressWhenFocused
      ? this.#deps.suppressWhenFocused()
      : true;
    return suppress && this.#deps.isForeground();
  }

  #isInactive(): boolean {
    return this.#stopped || this.#isSuppressedByFocus();
  }

  async #onDelta(delta: GlobalDeltaEvent): Promise<void> {
    if (this.#isSuppressedByFocus()) return;

    // 1. P0 · Inbox 待审批 / Needs you 提问
    if (delta.entity === 'inbox' && delta.op === 'created') {
      if (!this.#allowed('p0', 'approval')) return;
      if (!this.#remember(`inbox:${delta.entity_id}`)) return;
      await this.#handleInboxCreated(delta);
      return;
    }

    // 2. P0 · 独立 WorkItem 进入 needs_you（排除已伴随 inbox.created 通知过的关联项）
    if (
      delta.entity === 'work_item' &&
      (delta.op === 'created' ||
        delta.op === 'updated' ||
        delta.op === 'state_changed') &&
      delta.payload.status === 'needs_you'
    ) {
      const linkedInboxId = readNonEmptyString(delta.payload.inbox_item_id);
      if (linkedInboxId) {
        this.#remember(`work_item_needs_you:${delta.entity_id}`);
        return;
      }
      if (!this.#allowed('p0', 'approval')) return;
      if (!this.#remember(`work_item_needs_you:${delta.entity_id}`)) return;
      await this.#handleWorkItemNeedsYou(delta);
      return;
    }

    // 3. P1 完成 / P0 失败 · Run 状态终结
    if (
      delta.entity === 'run' &&
      (delta.op === 'updated' || delta.op === 'state_changed') &&
      (delta.payload.status === 'completed' ||
        delta.payload.status === 'failed')
    ) {
      const failed = delta.payload.status === 'failed';
      if (failed ? !this.#allowed('p0') : !this.#allowed('p1', 'answer')) {
        return;
      }
      if (!this.#remember(`run:${delta.entity_id}:${delta.payload.status}`)) {
        return;
      }
      await this.#handleRunTerminal(delta, failed);
      return;
    }

    // 4. P1 · 跨 Bot 传递消息（bot_message.created）
    if (delta.entity === 'bot_message' && delta.op === 'created') {
      if (!this.#allowed('p1', 'answer')) return;
      if (!this.#remember(`bot_message:${delta.entity_id}`)) return;
      await this.#handleBotMessageCreated(delta);
    }
  }

  async #handleInboxCreated(delta: GlobalDeltaEvent): Promise<void> {
    const inboxItem =
      (await this.#deps.shell.getInboxItem?.(delta.entity_id)) ?? null;
    if (this.#isInactive()) return;

    const botId =
      inboxItem?.bot_id || readNonEmptyString(delta.scope.bot_id) || null;
    const sessionId =
      inboxItem?.session_id ||
      readNonEmptyString(delta.scope.session_id) ||
      null;

    const snapshot = sessionId
      ? await this.#deps.shell.inspectSession?.(sessionId)
      : undefined;
    const bot =
      snapshot?.bot ??
      (botId ? ((await this.#deps.shell.getBot?.(botId)) ?? null) : null);
    const session = snapshot?.session ?? null;
    if (this.#isInactive()) return;
    if (bot?.muted || session?.muted) return;

    const locale = this.#locale();
    const { preview, workItemId, isApproval } = extractInboxPreview(
      inboxItem,
      delta.payload,
      locale,
    );
    if (workItemId) {
      this.#remember(`work_item_needs_you:${workItemId}`);
    }

    const botName = cleanNotifyBotName(bot?.name ?? session?.bot_name);
    const suffix = isApproval
      ? pickText(locale, { zh: '待审批', en: 'Approval needed' })
      : pickText(locale, { zh: '待你处理', en: 'Needs you' });
    const title = botName ? `${botName} · ${suffix}` : 'Ello';

    const target: NotifyTarget =
      botId || sessionId || workItemId
        ? {
            kind: 'workspace',
            botId: botId ?? session?.bot_id ?? null,
            sessionId,
            workItemId,
            inboxId: delta.entity_id,
          }
        : {
            kind: 'approvals',
            inboxId: delta.entity_id,
          };

    await this.#show(
      `inbox-${delta.entity_id}`,
      title,
      bodyOf(preview),
      target,
    );
  }

  async #handleWorkItemNeedsYou(delta: GlobalDeltaEvent): Promise<void> {
    const workItem =
      (await this.#deps.shell.getWorkItem?.(delta.entity_id)) ?? null;
    if (this.#isInactive()) return;

    const botId =
      workItem?.owner_bot_id || readNonEmptyString(delta.scope.bot_id) || null;
    const sessionId =
      workItem?.session_id ||
      readNonEmptyString(delta.scope.session_id) ||
      null;
    const snapshot = sessionId
      ? await this.#deps.shell.inspectSession?.(sessionId)
      : undefined;
    const bot =
      snapshot?.bot ??
      (botId ? ((await this.#deps.shell.getBot?.(botId)) ?? null) : null);
    const session = snapshot?.session ?? null;
    if (this.#isInactive()) return;
    if (bot?.muted || session?.muted) return;

    const locale = this.#locale();
    const botName = cleanNotifyBotName(
      bot?.name ?? workItem?.owner_bot_name ?? session?.bot_name,
    );
    const needsYouSuffix = pickText(locale, {
      zh: '待你处理',
      en: 'Needs you',
    });
    const title = botName
      ? `${botName} · ${needsYouSuffix}`
      : `Ello · ${needsYouSuffix}`;
    const itemTitle =
      readNonEmptyString(workItem?.title) ??
      readNonEmptyString(delta.payload.title);
    const itemDesc = readNonEmptyString(workItem?.description);
    const sep = locale === 'en' ? ': ' : '：';
    const preview =
      itemTitle && itemDesc
        ? `${itemTitle}${sep}${itemDesc}`
        : (itemTitle ??
          itemDesc ??
          pickText(locale, {
            zh: '工作项等待你的决策',
            en: 'A work item is waiting for your decision',
          }));

    await this.#show(`work-item-${delta.entity_id}`, title, bodyOf(preview), {
      kind: 'workspace',
      botId,
      sessionId,
      workItemId: delta.entity_id,
    });
  }

  async #handleRunTerminal(
    delta: GlobalDeltaEvent,
    failed: boolean,
  ): Promise<void> {
    const sessionId = readNonEmptyString(delta.scope.session_id);
    const scopedBotId = readNonEmptyString(delta.scope.bot_id);

    const snapshot = sessionId
      ? await this.#deps.shell.inspectSession?.(sessionId)
      : undefined;
    const session = snapshot?.session ?? null;
    const resolvedBotId = scopedBotId ?? session?.bot_id ?? null;
    const bot =
      snapshot?.bot ??
      (resolvedBotId
        ? ((await this.#deps.shell.getBot?.(resolvedBotId)) ?? null)
        : null);

    if (this.#isInactive()) return;
    if (bot?.muted || session?.muted) return;

    const sessionTitle =
      readNonEmptyString(session?.title) ??
      (sessionId
        ? readNonEmptyString(await this.#deps.shell.titleOf(sessionId))
        : null);
    if (this.#isInactive()) return;

    const locale = this.#locale();
    const botName = cleanNotifyBotName(bot?.name ?? session?.bot_name);
    const failedSuffix = pickText(locale, {
      zh: '运行失败',
      en: 'Run failed',
    });

    const title = failed
      ? botName
        ? `${botName} · ${failedSuffix}`
        : sessionTitle
          ? `${sessionTitle} · ${failedSuffix}`
          : `Ello · ${failedSuffix}`
      : botName
        ? sessionTitle && sessionTitle !== botName
          ? `${botName} · ${sessionTitle}`
          : botName
        : (sessionTitle ?? 'Ello');

    const extracted = failed
      ? extractFailedRunPreview(
          snapshot?.records,
          session,
          delta.payload,
          locale,
        )
      : extractCompletedRunPreview(snapshot?.records, delta.payload, locale);

    const fallbackBody = failed
      ? sessionTitle
        ? pickText(locale, {
            zh: `${sessionTitle} 执行异常中止`,
            en: `${sessionTitle} ended unexpectedly`,
          })
        : pickText(locale, {
            zh: '运行异常中止，请打开会话查看详情',
            en: 'Run ended unexpectedly. Open the conversation for details.',
          })
      : sessionTitle
        ? pickText(locale, {
            zh: `已完成「${sessionTitle}」`,
            en: `Completed "${sessionTitle}"`,
          })
        : pickText(locale, {
            zh: '本轮回复已完成',
            en: 'Reply completed',
          });

    const target: NotifyTarget = sessionId
      ? resolvedBotId
        ? {
            kind: 'workspace',
            botId: resolvedBotId,
            sessionId,
          }
        : { kind: 'session', id: sessionId }
      : resolvedBotId
        ? { kind: 'workspace', botId: resolvedBotId }
        : { kind: 'messages' };

    await this.#show(
      `run-${delta.entity_id}`,
      title,
      bodyOf(extracted ?? fallbackBody),
      target,
    );
  }

  async #handleBotMessageCreated(delta: GlobalDeltaEvent): Promise<void> {
    const swarmId = readNonEmptyString(delta.scope.swarm_id);
    const msg =
      swarmId && this.#deps.shell.getSwarmMessage
        ? await this.#deps.shell.getSwarmMessage(swarmId, delta.entity_id)
        : null;
    if (this.#isInactive()) return;

    const toBotId =
      msg?.to_bot_id ?? readNonEmptyString(delta.scope.bot_id) ?? null;
    const fromBotId =
      msg?.from_bot_id ?? readNonEmptyString(delta.payload.from_bot_id) ?? null;
    const sessionId =
      msg?.to_session_id ??
      readNonEmptyString(delta.scope.session_id) ??
      msg?.from_session_id ??
      null;

    const [fromBot, toBot, sessionSnap] = await Promise.all([
      fromBotId
        ? (this.#deps.shell.getBot?.(fromBotId) ?? Promise.resolve(null))
        : Promise.resolve(null),
      toBotId
        ? (this.#deps.shell.getBot?.(toBotId) ?? Promise.resolve(null))
        : Promise.resolve(null),
      sessionId
        ? (this.#deps.shell.inspectSession?.(sessionId) ??
          Promise.resolve(undefined))
        : Promise.resolve(undefined),
    ]);
    if (this.#isInactive()) return;
    if (toBot?.muted || sessionSnap?.session?.muted) return;

    const senderName = cleanNotifyBotName(fromBot?.name);
    const receiverName = cleanNotifyBotName(toBot?.name);
    const title =
      senderName && receiverName && senderName !== receiverName
        ? `${senderName} → ${receiverName}`
        : (senderName ?? receiverName ?? 'Ello');

    const locale = this.#locale();
    const preview =
      extractBotMessagePreview(msg, delta.payload) ??
      (senderName
        ? pickText(locale, {
            zh: `收到来自 ${senderName} 的协作消息`,
            en: `Message received from ${senderName}`,
          })
        : pickText(locale, {
            zh: '收到新的协作消息',
            en: 'New collaboration message received',
          }));

    await this.#show(`bot-msg-${delta.entity_id}`, title, bodyOf(preview), {
      kind: 'workspace',
      botId: toBotId ?? fromBotId,
      sessionId,
    });
  }

  #onHealth(health: Health | null): void {
    if (this.#stopped) return;
    const status = health?.status ?? null;
    if (
      health &&
      this.#status === 'ok' &&
      status === 'degraded' &&
      this.#allowed('p0', 'degraded') &&
      !this.#isSuppressedByFocus()
    ) {
      const locale = this.#locale();
      const reasons = healthReasons(health, locale)
        .map((reason) => reason.short)
        .join(locale === 'en' ? '; ' : '；');
      void this.#show(
        `degraded-${Date.now()}`,
        'Ello',
        bodyOf(
          reasons
            ? pickText(locale, {
                zh: `服务异常：${reasons}`,
                en: `Service degraded: ${reasons}`,
              })
            : pickText(locale, {
                zh: '服务异常',
                en: 'Service degraded',
              }),
        ),
        { kind: 'status' },
      );
    }
    if (status) this.#status = status;
  }

  #allowed(tier: 'p0' | 'p1', legacyKind?: NotificationKind): boolean {
    const prefs = this.#deps.prefs();
    if (!prefs.enabled) return false;
    if (!prefs.tiers[tier]) return false;
    if (legacyKind && !prefs[legacyKind]) return false;

    const now = this.#deps.now ? this.#deps.now() : new Date();
    if (isDndActive(prefs, now)) {
      if (tier !== 'p0' || !prefs.dnd.allowP0Bypass) {
        return false;
      }
    }
    return true;
  }

  #remember(key: string): boolean {
    if (this.#seen.has(key)) return false;
    this.#seen.add(key);
    if (this.#seen.size > SEEN_LIMIT) {
      const oldest = this.#seen.values().next().value;
      if (oldest !== undefined) this.#seen.delete(oldest);
    }
    return true;
  }

  async #show(
    tag: string,
    title: string,
    body: string,
    target: NotifyTarget,
  ): Promise<void> {
    const stopped = () => this.#stopped;
    if (stopped()) return;
    const { sink } = this.#deps;
    try {
      let permission = await sink.permission();
      if (stopped()) return;
      if (permission === 'default') {
        permission = await sink.request();
        if (stopped()) return;
      }
      if (permission !== 'granted' && permission !== 'unknown') return;
      if (this.#isSuppressedByFocus()) return;
      await sink.show({ title, body, tag }, () => {
        this.#deps.open(target);
      });
    } catch {
      // 忽略通知权限异常
    }
  }
}
