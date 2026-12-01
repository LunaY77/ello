/**
 * 模拟服务里的审批：按契约 §2.7 的状态机和 §10.8 的两个接口实现。
 * 批复（`answer`）只负责 `pending` -> `allowed` 或 `denied`；执行器的几步（`startExecuting`、`finish`、
 * `crash`）由测试或开发脚本显式调用，和真实服务里“执行不依赖事件”的执行器一样独立于批复。
 * 这个文件只用 `import type`，Node 可以直接以类型剥离的方式运行它；不进产品包。
 */
import type {
  Approval,
  ApprovalStatus,
  ItemMeta,
  ResponseItem,
} from '../lib/api/types';

/** 模拟服务交给审批的能力：时间戳、变化通知，以及往会话记录里写条目。 */
export interface ApprovalHost {
  stamp(): string;
  touch(entity: string, id: string): void;
  sessionTitle(sessionId: string): string | null;
  appendItem(
    sessionId: string,
    item: ResponseItem,
    meta?: Partial<ItemMeta>,
  ): number;
}

/** 回答时的冲突：这张单已经不是 `pending`。路由据此返回 409 `B2013`。 */
export class AlreadyAnswered extends Error {}

export interface AddApproval {
  sessionId: string;
  tool: string;
  /** 对象会被序列化成 JSON 文本，和服务存的一样；字符串原样存。 */
  arguments: unknown;
  /** 缺省按顺序生成。 */
  callId?: string;
  /** 在会话记录里写下被询问的那次调用和它的“已提交审批”结果；缺省写。 */
  record?: boolean;
}

/** 终态之后写进会话的 `approval.answered` 事件正文里，`uncertain` 用的说明（契约 §3.3）。 */
export const UNCERTAIN_BODY = '已批准，但执行时服务重启，结果未知，请先检查';

const SUMMARY_MAX = 200;
const RESULT_MAX = 8000;

const STATUSES: readonly ApprovalStatus[] = [
  'pending',
  'allowed',
  'denied',
  'executing',
  'executed',
  'failed',
  'uncertain',
];

export class FakeApprovals {
  readonly #host: ApprovalHost;
  readonly #items: Approval[] = [];
  #counter = 0;
  #eventCounter = 9000;

  constructor(host: ApprovalHost) {
    this.#host = host;
  }

  /** 全部审批，按编号从小到大（测试检查用）。 */
  all(): readonly Approval[] {
    return this.#items.map((item) => ({ ...item }));
  }

  get(id: number): Approval | undefined {
    const item = this.#items.find((entry) => entry.id === id);
    return item ? { ...item } : undefined;
  }

  pendingCount(): number {
    return this.#items.filter((item) => item.status === 'pending').length;
  }

  /** 权限校验询问了一次调用：写一条 `pending` 的请求，并在会话里配对一个带 `approval_id` 的结果。 */
  add(init: AddApproval): Approval {
    const id = ++this.#counter;
    const args =
      typeof init.arguments === 'string'
        ? init.arguments
        : JSON.stringify(init.arguments);
    const at = this.#host.stamp();
    const approval: Approval = {
      id,
      session_id: init.sessionId,
      session_title: this.#host.sessionTitle(init.sessionId),
      call_id: init.callId ?? `call_approval_${id}`,
      tool: init.tool,
      arguments: args,
      summary: `${init.tool} ${args}`.slice(0, SUMMARY_MAX),
      status: 'pending',
      decided_via: null,
      result: null,
      created_at: at,
      updated_at: at,
    };
    this.#items.push(approval);
    if (init.record !== false) {
      this.#host.appendItem(init.sessionId, {
        type: 'function_call',
        call_id: approval.call_id,
        name: init.tool,
        arguments: args,
      });
      this.#host.appendItem(
        init.sessionId,
        {
          type: 'function_call_output',
          call_id: approval.call_id,
          output: `等待你审批（#${id}），不要重试或换别的方式做同一件事；结果会作为新消息到来。`,
        },
        { outcome: 'success', metadata: { approval_id: id } },
      );
    }
    this.#host.touch('approval', String(id));
    return { ...approval };
  }

  /** 用户批复。只能从 `pending` 出发，否则抛 `AlreadyAnswered`；拒绝时同一步写 `approval.answered`。 */
  answer(
    id: number,
    allow: boolean,
    via: 'app' | 'feishu' | 'qq' = 'app',
  ): Approval {
    const item = this.#find(id);
    if (item.status !== 'pending') throw new AlreadyAnswered();
    item.decided_via = via;
    this.#set(item, allow ? 'allowed' : 'denied');
    if (!allow) this.#announce(item, 'denied');
    return { ...item };
  }

  /** 执行器开始执行：`allowed` -> `executing`。 */
  startExecuting(id: number): Approval {
    const item = this.#find(id);
    if (item.status !== 'allowed')
      throw new Error(`approval ${id} is ${item.status}, not allowed`);
    this.#set(item, 'executing');
    return { ...item };
  }

  /** 执行成功：`executing` -> `executed`，`result` 是工具输出。 */
  finish(id: number, result: string): Approval {
    const item = this.#find(id);
    if (item.status !== 'executing')
      throw new Error(`approval ${id} is ${item.status}, not executing`);
    item.result = result.slice(0, RESULT_MAX);
    this.#set(item, 'executed');
    this.#announce(item, 'allowed');
    return { ...item };
  }

  /** 允许后执行失败：`executing` -> `failed`，`result` 是失败原因。 */
  fail(id: number, result: string): Approval {
    const item = this.#find(id);
    if (item.status !== 'executing')
      throw new Error(`approval ${id} is ${item.status}, not executing`);
    item.result = result.slice(0, RESULT_MAX);
    this.#set(item, 'failed');
    this.#announce(item, 'allowed');
    return { ...item };
  }

  /** 启动恢复：`executing` -> `uncertain`。 */
  crash(id: number): Approval {
    const item = this.#find(id);
    if (item.status !== 'executing')
      throw new Error(`approval ${id} is ${item.status}, not executing`);
    this.#set(item, 'uncertain');
    this.#announce(item, 'allowed');
    return { ...item };
  }

  /** 契约 §10.8 的列表：编号从大到小，`status` 只能取一个值。 */
  list(status: string | null): Approval[] | null {
    if (status !== null && !STATUSES.includes(status as ApprovalStatus))
      return null;
    return this.#items
      .filter((item) => status === null || item.status === status)
      .map((item) => ({ ...item }))
      .sort((a, b) => b.id - a.id);
  }

  #find(id: number): Approval {
    const item = this.#items.find((entry) => entry.id === id);
    if (!item) throw new Error(`no approval ${id}`);
    return item;
  }

  #set(item: Approval, status: ApprovalStatus): void {
    item.status = status;
    item.updated_at = this.#host.stamp();
    this.#host.touch('approval', String(item.id));
  }

  /** 审批终结时在会话里写一条 `approval.answered` 事件输入（正文接在 `[approval <call_id> <状态>]` 后面）。 */
  #announce(item: Approval, decision: 'allowed' | 'denied'): void {
    const eventId = ++this.#eventCounter;
    const body =
      item.status === 'uncertain'
        ? UNCERTAIN_BODY
        : item.result || (item.status === 'failed' ? '执行失败。' : '');
    this.#host.appendItem(
      item.session_id,
      {
        type: 'message',
        role: 'user',
        content: [
          {
            type: 'input_text',
            text: `<event kind="approval.answered" time="2026-11-23 16:00 +08:00 Mon" reply="not_expected">\n[approval ${item.call_id} ${item.status}]\n${body}\n</event>`,
          },
        ],
      },
      {
        input_id: `event:${eventId}`,
        event: {
          id: eventId,
          kind: 'approval.answered',
          source: 'approval',
          external_id: `approval:${item.id}`,
          payload: {
            approval_id: item.id,
            call_id: item.call_id,
            tool: item.tool,
            decision,
            status: item.status,
          },
        },
      },
    );
  }
}
