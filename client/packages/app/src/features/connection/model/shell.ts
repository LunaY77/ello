import { memoryChangesFromRecords } from './dream-records';
import { messageBody } from './outgoing-body';
import { Serial } from './serial';

import {
  anySignal,
  ApiClient,
  ApiError,
  isAbort,
  NetworkError,
  realSleep,
  watchChanges,
  type ApiTarget,
  type Approval,
  type ApprovalDecision,
  type Change,
  type EventStatus,
  type InstructionFile,
  type InstructionKey,
  type MemoryContent,
  type MemoryTopic,
  type OutboxRow,
  type Page,
  type ResolveAction,
  type Run,
  type Timer,
  type TimerStatus,
  type Fetch,
  type RecordsPage,
  type Session,
  type Sleep,
  type StreamEvent,
  type Visibility,
  type Watcher,
  type WatchState,
} from '@/lib/api';
import { neverRan } from '@/lib/delegation';
import { describeError, errorText } from '@/lib/errors';
import {
  getShellState,
  listKey,
  queryOfKey,
  type ActivityKey,
  type DreamRun,
  type ApprovalKey,
  type ListQuery,
  type OfflineReason,
} from '@/store/shell';
import type { Attachment } from '@/store/ui';

export interface ShellOptions {
  fetch?: Fetch;
  sleep?: Sleep;
  visibility?: Visibility;
  /** 长轮询的 wait 秒数。 */
  wait?: number;
  hiddenInterval?: number;
  backoff?: { initial: number; max: number };
  uuid?: () => string;
  /**
   * 健康信息的定时重读间隔（毫秒）；0 为不重读。模型来源变化经 `changes` 的 `models` 实体
   * 立即刷新；定时重读作为飞书连接等其余健康项的兜底（窗口在后台也读，系统通知要靠它）。
   */
  healthRefresh?: number;
}

/** 健康信息缺省每隔这么久重读一次。 */
export const HEALTH_REFRESH = 15_000;

/** 一页记录的条数：契约里 records 的缺省值。 */
const RECORDS_PAGE = 200;
/** 一页原始记录的条数：契约里 raw 的缺省值。 */
const RAW_PAGE = 200;
/** 找子会话的回执时，父会话的记录最多往前翻这么多页。 */
const RECEIPT_PAGES = 5;
/** 定时器的历史：已完成与已取消，各自分页。 */
const HISTORY_STATUSES = ['done', 'cancelled'] as const;
type HistoryStatus = (typeof HISTORY_STATUSES)[number];
/** 找新写入的发件箱行时最多往回翻这么多页（每页 50 行）。 */
const OUTBOX_PAGES = 3;
/** 整理记录列出最近这么多次。 */
const DREAM_RUNS = 10;
/** 读一次整理的会话记录时一页取的条数（契约的上限）。 */
const DREAM_RECORDS = 1000;
/** 一次 changes 里变了的会话超过这么多时，不逐个读，改为重读列表第一页。 */
const BULK_SESSIONS = 30;
/** 重读失败后的重试间隔：1 秒起每次翻倍，最多 30 秒（与长轮询的退避相同）。 */
const RETRY_BACKOFF = { initial: 1000, max: 30_000 };
/** 等着重试的重读最多这么多个；再多的未打开会话改为重读在看的列表。 */
export const MAX_RETRIES = 50;
/** 审批历史每次读到凑够这么多条（`pending` 的行不算）或读完。 */
const APPROVAL_HISTORY_SCREEN = 20;
/** 审批历史一次最多连读这么多页。 */
const APPROVAL_HISTORY_PAGES = 10;
/** 一次读取（列表、会话、记录）这么久没有响应，按失败处理。 */
export const READ_TIMEOUT = 20_000;
/** 逐字流这么久没有收到任何数据（外壳每 15 秒发一次心跳），按断开处理并重连。 */
export const STREAM_IDLE = 45_000;

/** 翻页时外壳返回的游标和上一次相同：再读只会原地打转，按出错处理。 */
export class StalledCursorError extends Error {
  constructor() {
    super('外壳返回的翻页游标没有前进');
  }
}

/** 下一页的游标；和这一页的相同时抛 `StalledCursorError`。 */
function advance(previous: string | null, next: string | null): string | null {
  if (next !== null && next === previous) throw new StalledCursorError();
  return next;
}

/** 外壳变化的监听函数：一批 `changes`，或 `'reset'`（全部重读）。 */
export type ChangeListener = (changes: readonly Change[] | 'reset') => void;

interface Watched {
  count: number;
  controller: AbortController;
}

/** 一个打开的会话的逐字流循环。`wake` 触发时结束退避等待，马上重连。 */
interface StreamLoop {
  wake: AbortController;
}

/**
 * 和一个外壳的连接：持有 HTTP 客户端与 `/v1/changes` 长轮询循环，把读到的数据写进 `store/shell`。
 * 界面声明自己在看什么（会话列表、某个会话的记录），变化到达时只重读这些资源。
 * `stop()` 取消全部进行中的请求；之后这个实例不再写 store。
 */
export class Shell {
  readonly target: ApiTarget;
  readonly client: ApiClient;
  readonly #options: ShellOptions;
  readonly #life = new AbortController();
  readonly #serial = new Serial();
  readonly #lists = new Map<string, Watched>();
  readonly #transcripts = new Map<string, Watched>();
  readonly #panels = new Map<ActivityKey, Watched>();
  /** 记忆视图在看的东西：`list`、`instructions`、`dream`、`topic:<名字>`。 */
  readonly #memory = new Map<string, Watched>();
  /** 在看的 dream 定时器；整理的会话记录按会话 ID 与 `updated_at` 缓存。 */
  #dreamTimer: number | null = null;
  readonly #dreamCache = new Map<
    string,
    Pick<DreamRun, 'writes' | 'deletes' | 'truncated'> & { updatedAt: string }
  >();
  /** 审批的两个列表一起被看（键固定为 `all`）：审批页和对话里的审批卡片各算一个。 */
  readonly #approvalWatch = new Map<string, Watched>();
  /** 在看原始记录的外部 Harness 子会话（key 是会话 ID）。 */
  readonly #raws = new Map<string, Watched>();
  /** 在看状态、还没有运行过的子会话（key 是子会话 ID）：它的状态要从父会话里的回执找。 */
  readonly #receipts = new Map<string, Watched>();
  /** 有界面要用 Agent 的名字与说明。 */
  #agentsWatched = 0;
  /** 有界面在看模型来源。 */
  #modelsWatched = 0;
  readonly #changeListeners = new Set<ChangeListener>();
  /** 分页的跨会话视图已经读了几页：变化触发的重读读回同样的范围，已加载的行不丢。 */
  readonly #panelPages = new Map<ActivityKey, number>();
  readonly #images = new Map<string, Promise<string>>();
  readonly #streams = new Map<string, StreamLoop>();
  /** 重读失败、等着重试的资源：key 同 `Serial`，值是那次重读。 */
  readonly #retries = new Map<string, () => Promise<void>>();
  #retrying = false;
  /** 每个会话最近一次读记录是否成功：确认待发消息时，读失败不能当成“记录里没有”。 */
  readonly #recordsRead = new Map<string, boolean>();
  /** token 被拒（401）之后不再重读，也不再重试，等主人重新连接。 */
  #rejected = false;
  /** 401 或 `stop()` 时触发：结束重试循环的等待。 */
  readonly #halt = new AbortController();
  #watcher: Watcher | null = null;
  #started = false;

  constructor(target: ApiTarget, options: ShellOptions = {}) {
    this.target = target;
    this.client = new ApiClient(target, options.fetch);
    this.#options = options;
  }

  get stopped(): boolean {
    return this.#life.signal.aborted;
  }

  start(): void {
    if (this.#started) return;
    this.#started = true;
    getShellState().beginConnection();
    this.#watcher = watchChanges({
      client: this.client,
      sleep: this.#options.sleep,
      visibility: this.#options.visibility,
      wait: this.#options.wait,
      hiddenInterval: this.#options.hiddenInterval,
      backoff: this.#options.backoff,
      onState: (state) => {
        this.#onWatchState(state);
      },
      onChanges: (changes) => {
        this.#onChanges(changes);
      },
      onReset: () => {
        this.#reloadAll();
      },
    });
    void this.#refreshHealth();
  }

  stop(): void {
    this.#life.abort();
    this.#halt.abort();
    this.#watcher?.stop();
    for (const watched of [
      ...this.#lists.values(),
      ...this.#transcripts.values(),
      ...this.#panels.values(),
      ...this.#memory.values(),
      ...this.#raws.values(),
      ...this.#receipts.values(),
    ])
      watched.controller.abort();
    this.#streams.clear();
    getShellState().clearDrafts();
    for (const url of this.#images.values())
      void url.then(
        (value) => {
          URL.revokeObjectURL(value);
        },
        () => undefined,
      );
    this.#images.clear();
  }

  /** 断线退避中：马上重试一次。 */
  retryNow(): void {
    this.#watcher?.poke();
  }

  /** 全部进行中的读取都结束（测试用）。 */
  settled(): Promise<void> {
    return this.#serial.idle();
  }

  // ---- 会话列表 ----

  /** 界面开始显示一个列表；返回的函数在不再显示时调用。 */
  watchList(query: ListQuery): () => void {
    const key = listKey(query);
    this.#acquire(this.#lists, key);
    if (getShellState().connection.everLive) void this.#readList(key);
    return () => {
      if (!this.#release(this.#lists, key)) return;
      this.#retries.delete(`list:${key}`);
      // 没有列表在看时，未打开的会话对象也没人看了。
      if (this.#lists.size) return;
      for (const name of [...this.#retries.keys()]) {
        const id = name.startsWith('session:') ? name.slice(8) : null;
        if (id !== null && !this.#transcripts.has(id))
          this.#retries.delete(name);
      }
    };
  }

  /** 读取失败后主人点“重试”：重读列表第一页。 */
  reloadList(query: ListQuery): void {
    const key = listKey(query);
    if (this.#lists.has(key)) void this.#readList(key);
  }

  async loadMoreSessions(query: ListQuery): Promise<void> {
    const key = listKey(query);
    const list = getShellState().lists[key];
    const watched = this.#lists.get(key);
    if (!list?.nextCursor || list.loadingMore || !watched) return;
    getShellState().listLoading(key, true);
    try {
      const page = await this.client.listSessions(
        { ...queryOfKey(key), cursor: list.nextCursor },
        watched.controller.signal,
      );
      if (!this.#alive(watched)) return;
      getShellState().receivePage(key, page, true);
    } catch (error) {
      if (isAbort(error) || !this.#alive(watched)) return;
      if (this.#unauthorized(error)) return;
      getShellState().listFailed(key, describeError(error));
    } finally {
      // 被取消（切走、停止）时没有结果写回：复位，回来之后还能翻页。
      getShellState().listMoreCancelled(key);
    }
  }

  #readList(key: string): Promise<void> {
    const name = `list:${key}`;
    return this.#serial.run(name, async () => {
      const watched = this.#lists.get(key);
      if (!watched || !this.#alive(watched) || this.#rejected) return;
      getShellState().listLoading(key);
      try {
        const page = await this.#timed(watched.controller.signal, (signal) =>
          this.client.listSessions(queryOfKey(key), signal),
        );
        if (!this.#alive(watched)) return;
        getShellState().receivePage(key, page, false);
        this.#retries.delete(name);
      } catch (error) {
        if (isAbort(error) || !this.#alive(watched)) return;
        if (this.#unauthorized(error)) return;
        getShellState().listFailed(key, describeError(error));
        this.#retryLater(name, () => this.#readList(key));
      }
    });
  }

  // ---- 会话与记录 ----

  /** 界面开始显示一个会话：读会话对象与记录尾部，之后随变化追新内容。 */
  openSession(id: string): () => void {
    this.#acquire(this.#transcripts, id);
    if (getShellState().connection.everLive) {
      void this.#readSession(id);
      void this.#readRecords(id);
      void this.#readSessionOutbox(id);
      this.#ensureStream(id);
    }
    return () => {
      if (!this.#release(this.#transcripts, id)) return;
      this.#retries.delete(`outbox:${id}`);
      getShellState().clearSessionOutbox(id);
      this.#retries.delete(`records:${id}`);
      if (!this.#lists.size) this.#retries.delete(`session:${id}`);
      // 不再显示：逐字流随 watched 的 controller 一起断开，草稿也不留。
      this.#streams.delete(id);
      getShellState().clearDrafts(id);
    };
  }

  /** 读取失败后主人点“重试”：重读会话对象与记录。 */
  reloadSession(id: string): void {
    if (!this.#transcripts.has(id)) return;
    void this.#readSession(id);
    void this.#readRecords(id);
    void this.#readSessionOutbox(id);
  }

  async loadOlder(id: string): Promise<void> {
    const watched = this.#transcripts.get(id);
    const transcript = getShellState().transcripts[id];
    if (
      !watched ||
      !transcript ||
      transcript.loadingOlder ||
      !transcript.hasMoreBefore ||
      transcript.firstSeq === null
    )
      return;
    getShellState().olderLoading(id, true);
    try {
      const page = await this.client.records(
        id,
        { before: transcript.firstSeq, limit: RECORDS_PAGE },
        watched.controller.signal,
      );
      if (!this.#alive(watched)) return;
      getShellState().receiveOlder(id, page);
    } catch (error) {
      if (isAbort(error) || !this.#alive(watched)) return;
      if (this.#unauthorized(error)) return;
      getShellState().transcriptFailed(id, describeError(error));
    } finally {
      // 被取消（切到别的会话、停止）时没有结果写回：复位，切回来之后还能往前翻。
      if (getShellState().transcripts[id]?.loadingOlder)
        getShellState().olderLoading(id, false);
    }
  }

  /** 跨会话的视图（主动消息）要显示会话标题：store 里还没有的会话读一次。 */
  loadSessions(ids: readonly string[]): void {
    const known = getShellState().sessions;
    for (const id of new Set(ids)) if (!known[id]) void this.#readSession(id);
  }

  async rename(id: string, title: string): Promise<void> {
    const session = await this.client.renameSession(
      id,
      title,
      this.#life.signal,
    );
    if (!this.stopped) getShellState().upsertSession(session);
  }

  /** 记录里的图片：取一次，之后用同一个 object URL。 */
  imageUrl(sessionId: string, ref: string): Promise<string> {
    const key = `${sessionId}/${ref}`;
    let url = this.#images.get(key);
    if (!url) {
      url = this.client
        .image(sessionId, ref, this.#life.signal)
        .then((blob) => URL.createObjectURL(blob));
      url.catch(() => this.#images.delete(key));
      this.#images.set(key, url);
    }
    return url;
  }

  #readSession(id: string): Promise<void> {
    const name = `session:${id}`;
    return this.#serial.run(name, async () => {
      if (this.stopped || this.#rejected) return;
      try {
        const session = await this.#timed(this.#life.signal, (signal) =>
          this.client.getSession(id, signal),
        );
        if (this.#isStopped()) return;
        getShellState().upsertSession(session);
        this.#retries.delete(name);
        if (this.#receipts.has(id) && session.parent_id && neverRan(session))
          void this.#readReceipts(session.parent_id);
      } catch (error) {
        if (isAbort(error) || this.#isStopped()) return;
        if (this.#unauthorized(error)) return;
        if (error instanceof ApiError && error.status === 404) {
          this.#retries.delete(name);
          if (this.#transcripts.has(id)) getShellState().transcriptMissing(id);
          return;
        }
        // changes 的游标已经过了这次变化：不重试就要等到下一次变化才看得到它。
        this.#retrySession(id);
      }
    });
  }

  /** 已有记录时用 `after=lastSeq` 追新内容（直到没有更多），否则读尾部。 */
  #readRecords(id: string): Promise<void> {
    const name = `records:${id}`;
    return this.#serial.run(name, async () => {
      const watched = this.#transcripts.get(id);
      if (!watched || !this.#alive(watched) || this.#rejected) return;
      const read = (query: { after?: number; limit: number }) =>
        this.#timed(watched.controller.signal, (signal) =>
          this.client.records(id, query, signal),
        );
      // 这次重读开始前已经 `end` 的草稿：它们的输出已经在记录里，这次读到就去掉。
      const ended = (getShellState().drafts[id] ?? [])
        .filter((draft) => draft.ended)
        .map((draft) => draft.id);
      try {
        const current = getShellState().transcripts[id];
        if (current?.status !== 'ready' || current.lastSeq === null) {
          const page = await read({ limit: RECORDS_PAGE });
          if (!this.#alive(watched)) return;
          getShellState().receiveTail(id, page);
          getShellState().dropDrafts(id, ended);
          this.#retries.delete(name);
          this.#recordsRead.set(id, true);
          void this.#checkOutgoing(id);
          return;
        }
        let page: RecordsPage;
        let after = current.lastSeq;
        do {
          page = await read({ after, limit: RECORDS_PAGE });
          if (!this.#alive(watched)) return;
          getShellState().receiveNewer(id, page);
          after = page.last_seq ?? after;
        } while (page.has_more_after && page.records.length > 0);
        getShellState().dropDrafts(id, ended);
        this.#retries.delete(name);
        this.#recordsRead.set(id, true);
        void this.#checkOutgoing(id);
      } catch (error) {
        this.#recordsRead.set(id, false);
        if (isAbort(error) || !this.#alive(watched)) return;
        if (this.#unauthorized(error)) return;
        if (error instanceof ApiError && error.status === 404) {
          this.#retries.delete(name);
          getShellState().transcriptMissing(id);
        } else {
          getShellState().transcriptFailed(id, describeError(error));
          this.#retryLater(name, () => this.#readRecords(id));
        }
      }
    });
  }

  // ---- 逐字流 ----

  /**
   * 打开的会话连着逐字流（契约 §10.10）：断开后按 1、2、4…30 秒退避重连，重连靠 `full` 恢复草稿；
   * 这么久（`STREAM_IDLE`）没有任何数据也算断开。会话不再显示、`stop()`、token 被拒（401）
   * 或会话不存在（404）时结束。已有循环在退避时，马上重连一次。
   */
  #ensureStream(id: string): void {
    const watched = this.#transcripts.get(id);
    if (!watched || !this.#alive(watched) || this.#rejected) return;
    const existing = this.#streams.get(id);
    if (existing) {
      existing.wake.abort();
      return;
    }
    const loop: StreamLoop = { wake: new AbortController() };
    this.#streams.set(id, loop);
    const sleep = this.#options.sleep ?? realSleep;
    const current = () =>
      this.#alive(watched) && !this.#rejected && this.#streams.get(id) === loop;
    // 循环结束时触发 `finished`：合成的 signal 随之触发，挂在长期 signal 上的监听一并移除。
    const finished = new AbortController();
    const stop = anySignal([
      watched.controller.signal,
      this.#halt.signal,
      finished.signal,
    ]);
    void (async () => {
      let failures = 0;
      while (current()) {
        const attempt = new AbortController();
        const onStop = () => {
          attempt.abort();
        };
        stop.addEventListener('abort', onStop, { once: true });
        if (stop.aborted) attempt.abort();
        let idle = false;
        let timer = new AbortController();
        const arm = () => {
          timer.abort();
          const mine = new AbortController();
          timer = mine;
          void sleep(
            STREAM_IDLE,
            anySignal([mine.signal, attempt.signal]),
          ).then(() => {
            if (mine.signal.aborted || attempt.signal.aborted) return;
            idle = true;
            attempt.abort();
          });
        };
        try {
          arm();
          await this.client.stream(
            id,
            {
              onOpen: () => {
                failures = 0;
                getShellState().dropOpenDraft(id);
              },
              onData: arm,
              onEvent: (event) => {
                if (current()) this.#onStreamEvent(id, event);
              },
            },
            attempt.signal,
          );
        } catch (error) {
          if (!current()) return;
          if (isAbort(error) && !(idle as boolean)) return;
          if (this.#unauthorized(error)) return;
          if (error instanceof ApiError && error.status === 404) {
            this.#streams.delete(id);
            getShellState().clearDrafts(id);
            return;
          }
        } finally {
          timer.abort();
          attempt.abort();
          stop.removeEventListener('abort', onStop);
        }
        if (!current()) return;
        // 断开了：正在输出的草稿作废，重连后由 `full` 给出全文；已结束的等记录。
        getShellState().dropOpenDraft(id);
        failures += 1;
        const delay = Math.min(
          RETRY_BACKOFF.max,
          RETRY_BACKOFF.initial * 2 ** (failures - 1),
        );
        loop.wake = new AbortController();
        const paused = new AbortController();
        await sleep(delay, anySignal([loop.wake.signal, stop, paused.signal]));
        paused.abort();
      }
    })().finally(() => {
      finished.abort();
    });
  }

  #onStreamEvent(id: string, event: StreamEvent): void {
    getShellState().applyStreamEvent(id, event);
    // `end` 在记录写入之后才发：马上重读，读到就用记录替换草稿。
    if (event.event === 'end') void this.#readRecords(id);
  }

  /**
   * 记录读完后，这个会话里还等着的待发消息（`queued`）问一次外壳（`GET /v1/events/{id}`）。
   * 外壳已经处理完（`done`、`failed`）却还没出现在记录里时，再读一次记录；仍然没有就是没交付：
   * `failed` 显示为没被处理（例如模型来源出错，运行没开始），`done` 直接移除。
   * `pending`、`claimed` 照旧等。查询失败不重试，下一次读记录会再查。
   */
  #checkOutgoing(id: string): Promise<void> {
    return this.#serial.run(`events:${id}`, async () => {
      const waiting = () =>
        Object.values(getShellState().outgoing).filter(
          (item) =>
            item.sessionId === id &&
            item.status === 'queued' &&
            item.eventId !== null,
        );
      for (const item of waiting()) {
        if (this.stopped || this.#rejected) return;
        const eventId = item.eventId;
        if (eventId === null) continue;
        const watched = this.#transcripts.get(id);
        if (!watched || !this.#alive(watched)) return;
        let status: EventStatus;
        try {
          status = await this.#timed(watched.controller.signal, (signal) =>
            this.client.event(eventId, signal),
          );
        } catch (error) {
          if (this.#unauthorized(error)) return;
          continue;
        }
        if (status.status !== 'done' && status.status !== 'failed') continue;
        if (!this.#alive(watched)) return;
        this.#recordsRead.set(id, false);
        await this.#readRecords(id);
        if (!this.#alive(watched)) return;
        // 二次读记录失败（超时、网络错误）不等于“记录里没有”：保留原状态，下一次读记录再查。
        if (!this.#recordsRead.get(id)) continue;
        const current = getShellState().outgoing[item.clientId];
        if (current?.status !== 'queued') continue;
        if (status.status === 'done')
          getShellState().discardOutgoing(item.clientId);
        else
          getShellState().outgoingDropped(item.clientId, {
            text: errorText(status.error, 'Ello 没能处理这条消息'),
            code: status.error,
            detail: null,
          });
      }
    });
  }

  // ---- 发消息 ----

  /** 往一个会话发消息；返回 client_id。界面立即显示这条“待发”，记录确认之后它消失。 */
  send(
    sessionId: string,
    text: string,
    attachments: readonly Attachment[] = [],
  ): string {
    const clientId = this.#uuid();
    getShellState().putOutgoing({
      clientId,
      sessionId,
      text,
      attachments,
      status: 'sending',
      eventId: null,
      error: null,
      createdAt: Date.now(),
    });
    void this.#deliver(clientId);
    return clientId;
  }

  /**
   * 新会话里直接发第一句（`POST /v1/sessions/new-message`）。成功时返回新会话；
   * 失败时返回 null，这条消息留在“新会话”的待发里，可以重发。
   */
  async sendNew(
    text: string,
    attachments: readonly Attachment[] = [],
  ): Promise<{ clientId: string; session: Session | null }> {
    const clientId = this.#uuid();
    getShellState().putOutgoing({
      clientId,
      sessionId: null,
      text,
      attachments,
      status: 'sending',
      eventId: null,
      error: null,
      createdAt: Date.now(),
    });
    return { clientId, session: await this.#deliver(clientId) };
  }

  /**
   * 外壳收下了、却没交付就结束的消息（`dropped`）重新发送：换一个新的 client_id 当作新消息发出，
   * 原来那条移除。同一个 client_id 会被外壳当成重复消息，不会再处理。返回新消息的 client_id。
   */
  resendDropped(clientId: string): string | null {
    const item = getShellState().outgoing[clientId];
    if (!item || item.status !== 'dropped' || item.sessionId === null)
      return null;
    const fresh = this.send(item.sessionId, item.text, item.attachments);
    getShellState().discardOutgoing(clientId);
    return fresh;
  }

  /** 用同一个 client_id 重发：外壳按 client_id 去重，不会出现两条。 */
  retry(clientId: string): Promise<Session | null> {
    const item = getShellState().outgoing[clientId];
    if (!item || (item.status !== 'failed' && item.status !== 'rejected'))
      return Promise.resolve(null);
    getShellState().putOutgoing(item);
    return this.#deliver(clientId);
  }

  async #deliver(clientId: string): Promise<Session | null> {
    const item = getShellState().outgoing[clientId];
    if (!item) return null;
    const body = messageBody(clientId, item.text, item.attachments);
    try {
      if (item.sessionId === null) {
        const result = await this.client.newMessage(body, this.#life.signal);
        if (this.stopped) return null;
        getShellState().upsertSession(result.session);
        getShellState().outgoingAccepted(
          clientId,
          result.event_id,
          result.session.id,
        );
        return result.session;
      }
      const result = await this.client.sendMessage(
        item.sessionId,
        body,
        this.#life.signal,
      );
      if (this.stopped) return null;
      getShellState().outgoingAccepted(clientId, result.event_id);
      return getShellState().sessions[item.sessionId] ?? null;
    } catch (error) {
      if (isAbort(error) || this.stopped) return null;
      // 403、400、413 重发也不会成功；网络、503、500 可以重发。
      const rejected =
        error instanceof ApiError &&
        (error.forbidden || error.status === 400 || error.status === 413);
      getShellState().outgoingFailed(clientId, describeError(error), rejected);
      return null;
    }
  }

  // ---- 长轮询 ----

  #onWatchState(state: WatchState): void {
    if (this.stopped) return;
    const store = getShellState();
    if (state.kind === 'live') {
      const first = !store.connection.everLive;
      if (store.connection.phase !== 'live') store.markLive();
      if (first || state.recovered) this.#reloadAll();
      return;
    }
    if (state.kind === 'stopped') {
      this.#unauthorized(state.error);
      return;
    }
    store.markOffline(
      offlineReason(state.error),
      describeError(state.error),
      state.attempt,
      state.delay,
    );
  }

  #onChanges(changes: Change[]): void {
    this.#notifyChanges(changes);
    const sessions = changes.filter((change) => change.entity === 'session');
    const runs = changes.filter((change) => change.entity === 'run');
    // 同一批变化里一个会话只重读一次：会话变化和运行变化常常指向同一个会话。
    const reread = new Set<string>();
    if (sessions.length > BULK_SESSIONS) {
      for (const key of this.#lists.keys()) void this.#readList(key);
      for (const id of this.#transcripts.keys()) reread.add(id);
    } else {
      for (const { entity_id: id } of sessions) reread.add(id);
    }
    // 外部 Harness 每写一行原始记录都会让会话变一次；运行的变化也带着会话。
    const rawIds = new Set(sessions.map((change) => change.entity_id));
    for (const { session_id: id } of runs) if (id) rawIds.add(id);
    for (const id of rawIds) if (this.#raws.has(id)) void this.#readRaw(id);
    // 回执写进父会话的记录，父会话随之变化。
    for (const parent of this.#receiptParents())
      if (sessions.some((change) => change.entity_id === parent))
        void this.#readReceipts(parent);
    if (runs.length) this.#onRuns(runs, reread);
    for (const id of reread) {
      void this.#readSession(id);
      if (this.#transcripts.has(id)) void this.#readRecords(id);
    }
    if (runs.length) void this.#readPanel('runs');
    if (changes.some((change) => change.entity === 'timer')) {
      void this.#readPanel('timers');
      void this.#readPanel('timerHistory');
    }
    this.#onMemoryChanges(changes);
    if (changes.some((change) => change.entity === 'approval')) {
      void this.#readApprovalLists();
      void this.#readHealth();
    }
    if (changes.some((change) => change.entity === 'models')) {
      void this.#readHealth(false);
      if (this.#modelsWatched) void this.#readModels();
    }
    if (changes.some((change) => change.entity === 'outbox')) {
      // outbox 的变化不带会话：重读在看的发件箱视图和打开着的会话。
      void this.#readPanel('proactive');
      void this.#readPanel('attention');
      for (const id of this.#transcripts.keys())
        void this.#readSessionOutbox(id);
      void this.#readHealth();
    }
  }

  /**
   * 运行变了。外壳在 run 变化里带了 `session_id`：把那个会话记进 `reread`，由调用方统一重读
   * （打开着的再读记录）。没带时（旧外壳）找正在跑这个运行的会话；认不出是哪个会话时，
   * 重读列表第一页，`running_run_id` 从会话对象里来。
   */
  #onRuns(runs: Change[], reread: Set<string>): void {
    const sessions = Object.values(getShellState().sessions);
    let unknown = false;
    for (const run of runs) {
      const owner =
        run.session_id ??
        sessions.find((session) => session.running_run_id === run.entity_id)
          ?.id;
      if (owner) reread.add(owner);
      else unknown = true;
    }
    if (unknown) for (const key of this.#lists.keys()) void this.#readList(key);
    void this.#readHealth();
  }

  /** 第一次连通、断线恢复、cursor 过期时：重读全部在看的资源。 */
  #reloadAll(): void {
    this.#notifyChanges('reset');
    void this.#readHealth();
    for (const key of this.#lists.keys()) void this.#readList(key);
    for (const id of this.#transcripts.keys()) {
      void this.#readSession(id);
      void this.#readRecords(id);
      void this.#readSessionOutbox(id);
      this.#ensureStream(id);
    }
    for (const key of this.#panels.keys()) void this.#readPanel(key);
    this.#reloadMemory();
    void this.#readApprovalLists();
    for (const id of this.#raws.keys()) void this.#readRaw(id);
    for (const parent of this.#receiptParents())
      void this.#readReceipts(parent);
    if (this.#agentsWatched) void this.#readAgents();
  }

  #readHealth(refreshModels = true): Promise<void> {
    return this.#serial.run('health', async () => {
      if (this.stopped) return;
      try {
        const health = await this.client.health(this.#life.signal);
        if (!this.#isStopped()) getShellState().setHealth(health);
        if (refreshModels && this.#modelsWatched) void this.#readModels();
      } catch {
        // 健康信息只是补充；连接状态由长轮询决定。
      }
    });
  }

  // ---- 设置与状态：模型来源、变化的监听、给系统通知读的发件箱 ----

  /** 隔一段时间重读一次健康信息，直到停止；还没连上、被拒绝时跳过这一次。 */
  async #refreshHealth(): Promise<void> {
    const every = this.#options.healthRefresh ?? HEALTH_REFRESH;
    if (every <= 0) return;
    const sleep = this.#options.sleep ?? realSleep;
    while (!this.#isStopped()) {
      await sleep(every, this.#life.signal);
      if (this.#isStopped()) return;
      if (!this.#rejected && getShellState().connection.phase === 'live')
        await this.#readHealth();
    }
  }

  /** 界面在看模型来源：读一次，之后随 `models` 变更与健康信息更新重读。 */
  watchModels(): () => void {
    this.#modelsWatched += 1;
    if (this.#modelsWatched === 1 && getShellState().connection.everLive)
      void this.#readModels();
    return () => {
      this.#modelsWatched -= 1;
      if (!this.#modelsWatched) this.#retries.delete('models');
    };
  }

  /** 手动重读模型来源（读取失败后的“重试”）。 */
  reloadModels(): Promise<void> {
    return this.#readModels();
  }

  /** 手动重读 Agent 目录（读取失败后的“重试”）。 */
  reloadAgents(): Promise<void> {
    return this.#readAgents();
  }

  #readModels(): Promise<void> {
    return this.#serial.run('models', async () => {
      if (this.stopped || this.#rejected || !this.#modelsWatched) return;
      getShellState().modelsLoading();
      try {
        const source = await this.#timed(this.#life.signal, (signal) =>
          this.client.getModels(signal),
        );
        if (this.#isStopped()) return;
        getShellState().modelsReceive(source);
        this.#retries.delete('models');
      } catch (error) {
        if (isAbort(error) || this.#isStopped()) return;
        if (this.#unauthorized(error)) return;
        getShellState().modelsFailed();
        this.#retryLater('models', () => this.#readModels());
      }
    });
  }

  /**
   * 订阅外壳的变化：每批 `changes` 到达时调用一次，断线恢复或 cursor 过期后的全部重读用 `'reset'`。
   * 系统通知用它知道什么时候该去看发件箱。返回取消订阅的函数。
   */
  onChanges(listener: ChangeListener): () => void {
    this.#changeListeners.add(listener);
    return () => this.#changeListeners.delete(listener);
  }

  #notifyChanges(changes: readonly Change[] | 'reset'): void {
    for (const listener of this.#changeListeners) listener(changes);
  }

  /** 发件箱当前最大的行号；没有行为 0。 */
  async latestOutboxId(): Promise<number> {
    const page = await this.#timed(this.#life.signal, (signal) =>
      this.client.listOutbox({ limit: 1 }, signal),
    );
    return page.items[0]?.id ?? 0;
  }

  /** `afterId` 之后新写入的发件箱行，按行号升序；最多往回翻 `OUTBOX_PAGES` 页。 */
  async outboxAfter(afterId: number): Promise<OutboxRow[]> {
    const rows: OutboxRow[] = [];
    let cursor: string | null = null;
    for (let page = 0; page < OUTBOX_PAGES; page += 1) {
      const result: Page<OutboxRow> = await this.#timed(
        this.#life.signal,
        (signal) => this.client.listOutbox({ limit: 50, cursor }, signal),
      );
      const fresh = result.items.filter((row) => row.id > afterId);
      rows.push(...fresh);
      if (fresh.length < result.items.length || !result.next_cursor) break;
      cursor = advance(cursor, result.next_cursor);
    }
    return rows.sort((a, b) => a.id - b.id);
  }

  /** 会话的标题：先看已经读到的，没有就读一次；读不到或没有标题为 null。 */
  async titleOf(id: string): Promise<string | null> {
    const known = getShellState().sessions[id];
    if (known) return known.title;
    try {
      const session = await this.#timed(this.#life.signal, (signal) =>
        this.client.getSession(id, signal),
      );
      return session.title;
    } catch {
      return null;
    }
  }

  // ---- 委派：子会话的原始记录、叫停、Agent ----

  /**
   * 界面开始显示一个外部 Harness 子会话的过程：从头读原始记录，之后跟着这个会话与它的运行的变化，
   * 从读到的最后一个 `seq` 往后续取。返回的函数在不再显示时调用。
   */
  watchRaw(id: string): () => void {
    this.#acquire(this.#raws, id);
    if (getShellState().connection.everLive) void this.#readRaw(id);
    return () => {
      if (!this.#release(this.#raws, id)) return;
      this.#retries.delete(`raw:${id}`);
      getShellState().clearRaw(id);
    };
  }

  /** 读取失败后主人点“重试”。 */
  reloadRaw(id: string): void {
    if (this.#raws.has(id)) void this.#readRaw(id);
  }

  /** 从已读到的最后一行往后读到没有更多；`last_seq` 不前进时按出错处理，不原地打转。 */
  #readRaw(id: string): Promise<void> {
    const name = `raw:${id}`;
    return this.#serial.run(name, async () => {
      const watched = this.#raws.get(id);
      if (!watched || !this.#alive(watched) || this.#rejected) return;
      try {
        let after = getShellState().raw[id]?.lastSeq ?? -1;
        for (;;) {
          const page = await this.#timed(watched.controller.signal, (signal) =>
            this.client.rawRecords(id, { after, limit: RAW_PAGE }, signal),
          );
          if (!this.#alive(watched)) return;
          getShellState().rawReceive(id, page);
          if (!page.has_more_after) break;
          if (page.last_seq <= after) throw new StalledCursorError();
          after = page.last_seq;
        }
        this.#retries.delete(name);
      } catch (error) {
        if (isAbort(error) || !this.#alive(watched)) return;
        if (this.#unauthorized(error)) return;
        // 还没有原始记录（运行刚开始、外部进程还没输出）：等下一次变化。
        if (error instanceof ApiError && error.status === 404) {
          this.#retries.delete(name);
          getShellState().rawMissing(id);
          return;
        }
        getShellState().rawFailed(id, describeError(error));
        this.#retryLater(name, () => this.#readRaw(id));
      }
    });
  }

  /**
   * 叫停一个会话正在进行的运行。返回外壳说的是否真的停下了：`false` 表示已经没有在运行
   * （刚好结束了）。之后会话对象重读一次；父会话的回执随 changes 到达。
   */
  async cancelSession(id: string): Promise<boolean> {
    const result = await this.#act(
      () => this.client.cancelSession(id, this.#life.signal),
      () => this.#readSession(id),
    );
    void this.#readSession(id);
    return result.cancelled;
  }

  /**
   * 界面要显示一个尚未拿到终态的子会话的状态（`running_run_id` 与 `last_run_status` 皆为 null）。
   * 若它来自历史数据且排队时已被撤销，从父会话记录尾部往前补找它的 `delegation.done` 回执并写入
   * `receipts`；子会话一旦拿到 `last_run_status`（含排队撤销时的 `'cancelled'`）即不再翻父会话记录。
   * 返回的函数在不再显示时调用。
   */
  watchReceipt(childId: string): () => void {
    this.#acquire(this.#receipts, childId);
    const parent = getShellState().sessions[childId]?.parent_id;
    if (parent && getShellState().connection.everLive)
      void this.#readReceipts(parent);
    return () => void this.#release(this.#receipts, childId);
  }

  /** 有在看的、还没找到回执、也还没有运行过的子会话的父会话。 */
  #receiptParents(): Set<string> {
    const parents = new Set<string>();
    for (const id of this.#receiptWanted()) {
      const parent = getShellState().sessions[id]?.parent_id;
      if (parent) parents.add(parent);
    }
    return parents;
  }

  #receiptWanted(parent?: string): string[] {
    const { sessions, receipts } = getShellState();
    return [...this.#receipts.keys()].filter((id) => {
      const session = sessions[id];
      return (
        session &&
        neverRan(session) &&
        !(id in receipts) &&
        (parent === undefined || session.parent_id === parent)
      );
    });
  }

  /**
   * 从父会话记录的尾部往前，一页页找在看的子会话的回执；找齐了、翻到了把它们交出去的那次调用、
   * 或者翻了 `RECEIPT_PAGES` 页就停（再往前不会有它们的回执）。
   */
  #readReceipts(parent: string): Promise<void> {
    const name = `receipts:${parent}`;
    return this.#serial.run(name, async () => {
      if (this.stopped || this.#rejected) return;
      let wanted = this.#receiptWanted(parent);
      if (!wanted.length) {
        this.#retries.delete(name);
        return;
      }
      const calls = new Map(
        wanted.map((id) => [
          getShellState().sessions[id]?.parent_call_id ?? '',
          id,
        ]),
      );
      try {
        let before: number | undefined;
        for (let pages = 0; pages < RECEIPT_PAGES && wanted.length; pages++) {
          const page = await this.#timed(this.#life.signal, (signal) =>
            this.client.records(
              parent,
              { before, limit: RECORDS_PAGE },
              signal,
            ),
          );
          if (this.#isStopped()) return;
          for (const line of page.records) {
            if (line.kind !== 'item') continue;
            const event = line.data.meta.event;
            const child = event?.payload.child_session_id;
            const status = event?.payload.status;
            if (
              event?.kind === 'delegation.done' &&
              typeof child === 'string' &&
              typeof status === 'string' &&
              wanted.includes(child)
            )
              getShellState().receiptReceive(child, status);
          }
          // 交出去的调用在回执之前：翻过了它，这个子会话的回执就不在更早的记录里。
          const passed = new Set(
            page.records.flatMap((line) =>
              line.kind === 'item' && line.data.item.type === 'function_call'
                ? [calls.get(line.data.item.call_id)]
                : [],
            ),
          );
          wanted = this.#receiptWanted(parent).filter((id) => !passed.has(id));
          if (!page.has_more_before || page.first_seq === null) break;
          if (before !== undefined && page.first_seq >= before)
            throw new StalledCursorError();
          before = page.first_seq;
        }
        this.#retries.delete(name);
      } catch (error) {
        if (isAbort(error) || this.#isStopped()) return;
        if (this.#unauthorized(error)) return;
        // 父会话不在了：没有回执可找。
        if (error instanceof ApiError && error.status === 404) {
          this.#retries.delete(name);
          return;
        }
        this.#retryLater(name, () => this.#readReceipts(parent));
      }
    });
  }

  /** 界面要用 Agent 的名字与说明：没读过时读一次，重连时重读。 */
  watchAgents(): () => void {
    this.#agentsWatched += 1;
    if (
      this.#agentsWatched === 1 &&
      getShellState().agents.status !== 'ready' &&
      getShellState().connection.everLive
    )
      void this.#readAgents();
    return () => {
      this.#agentsWatched -= 1;
      if (!this.#agentsWatched) this.#retries.delete('agents');
    };
  }

  #readAgents(): Promise<void> {
    return this.#serial.run('agents', async () => {
      if (this.stopped || this.#rejected || !this.#agentsWatched) return;
      getShellState().agentsLoading();
      try {
        const page = await this.#timed(this.#life.signal, (signal) =>
          this.client.listAgents(signal),
        );
        if (this.#isStopped()) return;
        getShellState().agentsReceive(page.items);
        this.#retries.delete('agents');
      } catch (error) {
        if (isAbort(error) || this.#isStopped()) return;
        if (this.#unauthorized(error)) return;
        // 说明只是补充：读不到时只显示名字。
        getShellState().agentsFailed();
        this.#retryLater('agents', () => this.#readAgents());
      }
    });
  }

  // ---- 进行中的事：运行、定时器、主动消息 ----

  /** 界面开始显示一个跨会话的视图；返回的函数在不再显示时调用。 */
  watchPanel(key: ActivityKey): () => void {
    // 已经有人在看的视图，数据一直跟着变化通知更新：再来一个订阅者复用它，不再读一遍。
    // 上一次读取失败时例外，重新读一次。
    const shared =
      this.#panels.has(key) && getShellState().activity[key].status !== 'error';
    this.#acquire(this.#panels, key);
    if (getShellState().connection.everLive && !shared)
      void this.#readPanel(key);
    return () => {
      if (!this.#release(this.#panels, key)) return;
      this.#retries.delete(`panel:${key}`);
      this.#panelPages.delete(key);
    };
  }

  /** 读取失败后主人点“重试”：重读第一页。 */
  reloadPanel(key: ActivityKey): void {
    if (this.#panels.has(key)) void this.#readPanel(key);
  }

  async loadMorePanel(key: ActivityKey): Promise<void> {
    const list = getShellState().activity[key];
    const watched = this.#panels.get(key);
    if (!list.nextCursor || list.loadingMore || !watched) return;
    getShellState().activityLoading(key, true);
    try {
      const page = await this.#fetchPanel(
        key,
        list.nextCursor,
        watched.controller.signal,
      );
      if (!this.#alive(watched)) return;
      getShellState().activityReceive(
        key,
        page.items as never,
        page.next,
        true,
      );
      this.#panelPages.set(key, (this.#panelPages.get(key) ?? 1) + 1);
    } catch (error) {
      if (isAbort(error) || !this.#alive(watched)) return;
      if (this.#unauthorized(error)) return;
      getShellState().activityFailed(key, describeError(error));
    } finally {
      getShellState().activityMoreCancelled(key);
    }
  }

  async #fetchPanel(
    key: ActivityKey,
    cursor: string | null,
    signal: AbortSignal,
  ): Promise<{ items: unknown[]; next: string | null }> {
    if (key === 'runs') {
      const page = await this.client.listRuns({ cursor, limit: 50 }, signal);
      if (cursor)
        return { items: page.items, next: advance(cursor, page.next_cursor) };
      // 正在跑的单独读全：跑得久的运行不能被后来结束的一批运行挤出第一页。
      const running: Run[] = [];
      let more: string | null = null;
      do {
        const live: Page<Run> = await this.client.listRuns(
          { status: 'running', cursor: more, limit: 200 },
          signal,
        );
        running.push(...live.items);
        more = advance(more, live.next_cursor);
      } while (more);
      const known = new Set(page.items.map((run) => run.id));
      const items = [
        ...page.items,
        ...running.filter((run) => !known.has(run.id)),
      ].sort((a, b) => b.started_at.localeCompare(a.started_at));
      return { items, next: page.next_cursor };
    }
    if (key === 'timers') {
      // 还在生效的（active 与 paused）读到底：它们不多，却一个都不能漏，也不能被历史挤出第一页。
      const items: Timer[] = [];
      for (const status of ['active', 'paused'] as const) {
        let next: string | null = null;
        do {
          const page: Page<Timer> = await this.client.listTimers(
            { status, cursor: next, limit: 200 },
            signal,
          );
          items.push(...page.items);
          next = advance(next, page.next_cursor);
        } while (next);
      }
      return { items: items.sort((a, b) => b.id - a.id), next: null };
    }
    if (key === 'timerHistory') {
      // 已完成与已取消各有自己的游标；合并后按 id 新的在前。游标是两个游标的 JSON，`false` 表示这一种读完了。
      const state: Record<HistoryStatus, string | null | false> = cursor
        ? (JSON.parse(cursor) as Record<HistoryStatus, string | null | false>)
        : { done: null, cancelled: null };
      const pages = await Promise.all(
        HISTORY_STATUSES.map(async (status) => {
          const at = state[status];
          if (at === false) return null;
          return this.client.listTimers(
            { status, cursor: at, limit: 50 },
            signal,
          );
        }),
      );
      const items: Timer[] = [];
      const after = { ...state };
      HISTORY_STATUSES.forEach((status, index) => {
        const page = pages[index];
        if (!page) return;
        items.push(...page.items);
        const at = state[status];
        after[status] =
          advance(typeof at === 'string' ? at : null, page.next_cursor) ??
          false;
      });
      const more = HISTORY_STATUSES.some((status) => after[status] !== false);
      return {
        items: items.sort((a, b) => b.id - a.id),
        next: more ? JSON.stringify(after) : null,
      };
    }
    if (key === 'proactive') {
      const page = await this.client.listOutbox(
        { kind: 'proactive', cursor, limit: 50 },
        signal,
      );
      return { items: page.items, next: advance(cursor, page.next_cursor) };
    }
    // 需要看一眼的投递：不确定和已放弃的各读到底再合并，新的在前。
    const items: OutboxRow[] = [];
    for (const status of ['uncertain', 'dead'] as const) {
      let next: string | null = null;
      do {
        const page: Page<OutboxRow> = await this.client.listOutbox(
          { status, cursor: next, limit: 200 },
          signal,
        );
        items.push(...page.items);
        next = advance(next, page.next_cursor);
      } while (next);
    }
    return { items: items.sort((a, b) => b.id - a.id), next: null };
  }

  /**
   * 从第一页读回已经加载的范围：至少读到原来的页数；新行插在前面把原来最后一行挤到后面时，
   * 再多读至多一页等它出现。合并去重，游标是最后读到的那一页的。
   */
  async #fetchRange(
    key: ActivityKey,
    signal: AbortSignal,
  ): Promise<{ items: unknown[]; next: string | null; pages: number }> {
    if (key === 'timerHistory') return this.#fetchHistoryRange(signal);
    const loaded = this.#panelPages.get(key) ?? 1;
    const known = getShellState().activity[key].items as readonly {
      id: string | number;
    }[];
    const last = loaded > 1 ? known.at(-1)?.id : undefined;
    const items: { id: string | number }[] = [];
    const seen = new Set<string | number>();
    let next: string | null = null;
    let pages = 0;
    do {
      const page = await this.#fetchPanel(key, next, signal);
      for (const item of page.items as { id: string | number }[]) {
        if (seen.has(item.id)) continue;
        seen.add(item.id);
        items.push(item);
      }
      next = advance(next, page.next);
      pages++;
    } while (
      next &&
      (pages < loaded ||
        (pages === loaded && last !== undefined && !seen.has(last)))
    );
    return { items, next, pages };
  }

  /**
   * 定时器历史的重读：已完成与已取消各自的游标各自走，不能按合并后的最后一行判断。每一种读回
   * 原来的页数；这一种原来加载到的最老一行被新行挤过页界时，这一种再多读，直到它出现或读完。
   * 只按合并后的最后一行判断时，另一种的末尾会悄悄掉出范围。
   */
  async #fetchHistoryRange(
    signal: AbortSignal,
  ): Promise<{ items: unknown[]; next: string | null; pages: number }> {
    const loaded = this.#panelPages.get('timerHistory') ?? 1;
    const known = getShellState().activity.timerHistory.items;
    const items: Timer[] = [];
    const after = {} as Record<HistoryStatus, string | false>;
    await Promise.all(
      HISTORY_STATUSES.map(async (status) => {
        const oldest =
          loaded > 1
            ? known.filter((timer) => timer.status === status).at(-1)?.id
            : undefined;
        const seen = new Set<number>();
        let next: string | null = null;
        let pages = 0;
        do {
          const page: Page<Timer> = await this.client.listTimers(
            { status, cursor: next, limit: 50 },
            signal,
          );
          for (const timer of page.items) {
            if (seen.has(timer.id)) continue;
            seen.add(timer.id);
            items.push(timer);
          }
          next = advance(next, page.next_cursor);
          pages++;
        } while (
          next &&
          (pages < loaded || (oldest !== undefined && !seen.has(oldest)))
        );
        after[status] = next ?? false;
      }),
    );
    const more = HISTORY_STATUSES.some((status) => after[status] !== false);
    return {
      items: items.sort((a, b) => b.id - a.id),
      next: more ? JSON.stringify(after) : null,
      pages: loaded,
    };
  }

  #readPanel(key: ActivityKey): Promise<void> {
    const name = `panel:${key}`;
    return this.#serial.run(name, async () => {
      const watched = this.#panels.get(key);
      if (!watched || !this.#alive(watched) || this.#rejected) return;
      getShellState().activityLoading(key);
      try {
        const page = await this.#timed(watched.controller.signal, (signal) =>
          this.#fetchRange(key, signal),
        );
        if (!this.#alive(watched)) return;
        getShellState().activityReceive(
          key,
          page.items as never,
          page.next,
          false,
        );
        this.#panelPages.set(key, page.pages);
        this.#retries.delete(name);
      } catch (error) {
        if (isAbort(error) || !this.#alive(watched)) return;
        if (this.#unauthorized(error)) return;
        getShellState().activityFailed(key, describeError(error));
        this.#retryLater(name, () => this.#readPanel(key));
      }
    });
  }

  /** 一个打开的会话的发件箱行。读失败时对话照常显示，只是没有投递状态。 */
  #readSessionOutbox(id: string): Promise<void> {
    const name = `outbox:${id}`;
    return this.#serial.run(name, async () => {
      if (this.stopped || this.#rejected || !this.#transcripts.has(id)) return;
      try {
        const page = await this.#timed(this.#life.signal, (signal) =>
          this.client.sessionOutbox(id, signal),
        );
        if (this.#isStopped() || !this.#transcripts.has(id)) return;
        getShellState().sessionOutboxLoaded(id, page.items);
        this.#retries.delete(name);
      } catch (error) {
        if (isAbort(error) || this.#isStopped()) return;
        if (this.#unauthorized(error)) return;
        if (error instanceof ApiError && error.status === 404) return;
        getShellState().sessionOutboxFailed(id);
        this.#retryLater(name, () => this.#readSessionOutbox(id));
      }
    });
  }

  /** 取消一个运行。失败（含 409 已经结束）抛给调用方显示；成功后列表随 changes 更新。 */
  async cancelRun(id: string): Promise<void> {
    await this.#act(
      () => this.client.cancelRun(id, this.#life.signal),
      () => this.#readPanel('runs'),
    );
    void this.#readPanel('runs');
  }

  async setTimerStatus(
    id: number,
    status: Extract<TimerStatus, 'paused' | 'active'>,
  ): Promise<Timer> {
    const timer = await this.#act(
      () => this.client.setTimerStatus(id, status, this.#life.signal),
      () => this.#rereadTimers(),
    );
    if (!this.stopped) getShellState().upsertTimer(timer);
    return timer;
  }

  #rereadTimers(): Promise<unknown> {
    return Promise.all([
      this.#readPanel('timers'),
      this.#readPanel('timerHistory'),
    ]);
  }

  async deleteTimer(id: number): Promise<void> {
    await this.#act(
      () => this.client.deleteTimer(id, this.#life.signal),
      () => this.#rereadTimers(),
    );
    if (!this.stopped) getShellState().timerCancelled(id);
  }

  async resolveOutbox(id: number, action: ResolveAction): Promise<OutboxRow> {
    const row = await this.#act(
      () => this.client.resolveOutbox(id, action, this.#life.signal),
      () =>
        Promise.all([
          this.#readPanel('proactive'),
          this.#readPanel('attention'),
          this.#readHealth(),
          ...[...this.#transcripts.keys()].map((sid) =>
            this.#readSessionOutbox(sid),
          ),
        ]),
    );
    if (!this.stopped) getShellState().upsertOutboxRow(row);
    void this.#readHealth();
    return row;
  }

  /**
   * 主人触发的操作：401 照常进入“token 被拒”，错误原样抛给调用方。409（状态已经变了）时先重读
   * 相关视图，再抛出：调用方看到错误时，界面已经回到真实状态，可以据此说明原因。
   */
  async #act<T>(
    call: () => Promise<T>,
    reread?: () => Promise<unknown>,
  ): Promise<T> {
    try {
      return await call();
    } catch (error) {
      this.#unauthorized(error);
      if (error instanceof ApiError && error.status === 409 && !this.stopped)
        await reread?.().catch(() => undefined);
      throw error;
    }
  }

  // ---- 记忆、指令与整理记录 ----

  /** 界面开始显示记忆列表；返回的函数在不再显示时调用。 */
  watchMemory(): () => void {
    return this.#watchMemory('list', () => this.#readMemoryList());
  }

  /** 读取失败后主人点“重试”。 */
  reloadMemory(): void {
    if (this.#memory.has('list')) void this.#readMemoryList();
  }

  /** 界面开始显示一条记忆；不再显示时丢掉它的正文。 */
  watchTopic(name: string): () => void {
    const stop = this.#watchMemory(`topic:${name}`, () =>
      this.#readTopic(name),
    );
    return () => {
      stop();
      if (!this.#memory.has(`topic:${name}`))
        getShellState().topicDropped(name);
    };
  }

  reloadTopic(name: string): void {
    if (this.#memory.has(`topic:${name}`)) void this.#readTopic(name);
  }

  watchInstructions(): () => void {
    return this.#watchMemory('instructions', () => this.#readInstructions());
  }

  reloadInstructions(): void {
    if (this.#memory.has('instructions')) void this.#readInstructions();
  }

  /** 看这个 dream 定时器产生的最近几次整理，以及每次写了、删了哪些记忆。 */
  watchDream(timerId: number): () => void {
    this.#dreamTimer = timerId;
    getShellState().dreamLoading(timerId);
    const stop = this.#watchMemory('dream', () => this.#readDream());
    return () => {
      stop();
      if (this.#memory.has('dream')) return;
      this.#dreamTimer = null;
      getShellState().dreamCleared();
    };
  }

  reloadDream(): void {
    if (this.#memory.has('dream')) void this.#readDream();
  }

  #watchMemory(key: string, read: () => Promise<void>): () => void {
    this.#acquire(this.#memory, key);
    if (getShellState().connection.everLive) void read();
    return () => {
      if (this.#release(this.#memory, key))
        this.#retries.delete(`memory:${key}`);
    };
  }

  /** 记忆功能没开（409）重试也不会好，不进入重试。 */
  #memoryReadFailed(
    key: string,
    error: unknown,
    read: () => Promise<void>,
  ): void {
    if (error instanceof ApiError && error.status === 409) return;
    this.#retryLater(`memory:${key}`, read);
  }

  #readMemoryList(): Promise<void> {
    const name = 'memory:list';
    return this.#serial.run(name, async () => {
      const watched = this.#memory.get('list');
      if (!watched || !this.#alive(watched) || this.#rejected) return;
      getShellState().memoryListLoading();
      try {
        const listing = await this.#timed(watched.controller.signal, (signal) =>
          this.client.memory(signal),
        );
        if (!this.#alive(watched)) return;
        getShellState().memoryListLoaded(listing);
        this.#retries.delete(name);
      } catch (error) {
        if (isAbort(error) || !this.#alive(watched)) return;
        if (this.#unauthorized(error)) return;
        getShellState().memoryListFailed(describeError(error));
        this.#memoryReadFailed('list', error, () => this.#readMemoryList());
      }
    });
  }

  #readTopic(topicName: string): Promise<void> {
    const key = `topic:${topicName}`;
    return this.#serial.run(`memory:${key}`, async () => {
      const watched = this.#memory.get(key);
      if (!watched || !this.#alive(watched) || this.#rejected) return;
      getShellState().topicLoading(topicName);
      try {
        const topic = await this.#timed(watched.controller.signal, (signal) =>
          this.client.memoryTopic(topicName, signal),
        );
        if (!this.#alive(watched)) return;
        getShellState().topicLoaded(topic);
        this.#retries.delete(`memory:${key}`);
      } catch (error) {
        if (isAbort(error) || !this.#alive(watched)) return;
        if (this.#unauthorized(error)) return;
        this.#retries.delete(`memory:${key}`);
        if (error instanceof ApiError && error.status === 404) {
          getShellState().topicMissing(topicName);
          return;
        }
        getShellState().topicFailed(topicName, describeError(error));
        // 名字不合法（400）重试也不会好。
        if (!(error instanceof ApiError && error.status === 400))
          this.#memoryReadFailed(key, error, () => this.#readTopic(topicName));
      }
    });
  }

  #readInstructions(): Promise<void> {
    const name = 'memory:instructions';
    return this.#serial.run(name, async () => {
      const watched = this.#memory.get('instructions');
      if (!watched || !this.#alive(watched) || this.#rejected) return;
      getShellState().instructionsLoading();
      try {
        const files = await this.#timed(watched.controller.signal, (signal) =>
          this.client.instructions(signal),
        );
        if (!this.#alive(watched)) return;
        getShellState().instructionsLoaded(files);
        this.#retries.delete(name);
      } catch (error) {
        if (isAbort(error) || !this.#alive(watched)) return;
        if (this.#unauthorized(error)) return;
        getShellState().instructionsFailed(describeError(error));
        this.#memoryReadFailed('instructions', error, () =>
          this.#readInstructions(),
        );
      }
    });
  }

  /**
   * 读整理记录：dream 定时器产生的最近几个会话，再逐个读会话记录，找出 `memory_write`、
   * `memory_delete` 的成功调用。已读过且没变的会话（`updated_at` 相同、不在运行）用缓存。
   */
  #readDream(): Promise<void> {
    const name = 'memory:dream';
    return this.#serial.run(name, async () => {
      const watched = this.#memory.get('dream');
      const timerId = this.#dreamTimer;
      if (!watched || timerId === null || !this.#alive(watched)) return;
      if (this.#rejected) return;
      const current = () =>
        this.#alive(watched) && this.#dreamTimer === timerId;
      try {
        const page = await this.#timed(watched.controller.signal, (signal) =>
          this.client.listSessions(
            { timer: timerId, limit: DREAM_RUNS },
            signal,
          ),
        );
        if (!current()) return;
        const runs: DreamRun[] = page.items.map((session) => {
          const cached = this.#dreamCache.get(session.id);
          const fresh =
            cached?.updatedAt === session.updated_at &&
            session.running_run_id === null;
          return {
            sessionId: session.id,
            title: session.title,
            createdAt: session.created_at,
            updatedAt: session.updated_at,
            running: session.running_run_id !== null,
            lastRunStatus: session.last_run_status,
            writes: cached?.writes ?? [],
            deletes: cached?.deletes ?? [],
            truncated: cached?.truncated ?? false,
            detail: fresh ? 'ready' : 'loading',
          };
        });
        getShellState().dreamRuns(timerId, runs);
        this.#retries.delete(name);
        for (const run of runs) {
          if (run.detail === 'ready') continue;
          try {
            const records = await this.#timed(
              watched.controller.signal,
              (signal) =>
                this.client.records(
                  run.sessionId,
                  { limit: DREAM_RECORDS },
                  signal,
                ),
            );
            if (!current()) return;
            const changes = memoryChangesFromRecords(records.records);
            const detail = {
              writes: changes.writes,
              deletes: changes.deletes,
              truncated: records.has_more_before,
            };
            if (!run.running)
              this.#dreamCache.set(run.sessionId, {
                ...detail,
                updatedAt: run.updatedAt,
              });
            getShellState().dreamRunPatch(run.sessionId, {
              ...detail,
              detail: 'ready',
            });
          } catch (error) {
            if (isAbort(error) || !current()) return;
            if (this.#unauthorized(error)) return;
            getShellState().dreamRunPatch(run.sessionId, { detail: 'error' });
            this.#retryLater(name, () => this.#readDream());
          }
        }
      } catch (error) {
        if (isAbort(error) || !this.#alive(watched)) return;
        if (this.#unauthorized(error)) return;
        getShellState().dreamFailed(timerId, describeError(error));
        this.#retryLater(name, () => this.#readDream());
      }
    });
  }

  // ---- 审批 ----

  /** 界面开始显示审批（审批页、对话里的审批卡片）；返回的函数在不再显示时调用。 */
  watchApprovals(): () => void {
    this.#acquire(this.#approvalWatch, 'all');
    if (getShellState().connection.everLive) void this.#readApprovalLists();
    return () => {
      if (!this.#release(this.#approvalWatch, 'all')) return;
      this.#retries.delete('approvals:pending');
      this.#retries.delete('approvals:history');
    };
  }

  /** 读取失败后主人点“重试”：两个列表都重读第一页。 */
  reloadApprovals(): void {
    void this.#readApprovalLists();
  }

  async loadMoreApprovalHistory(): Promise<void> {
    const list = getShellState().approvals.history;
    const watched = this.#approvalWatch.get('all');
    if (!list.nextCursor || list.loadingMore || !watched) return;
    getShellState().approvalsLoading('history', true);
    try {
      const page = await this.#fetchApprovals(
        'history',
        list.nextCursor,
        watched.controller.signal,
      );
      if (!this.#alive(watched)) return;
      getShellState().approvalsReceive('history', page.items, page.next, true);
    } catch (error) {
      if (isAbort(error) || !this.#alive(watched)) return;
      if (this.#unauthorized(error)) return;
      getShellState().approvalsFailed('history', describeError(error));
    } finally {
      getShellState().approvalsMoreDone('history');
    }
  }

  /**
   * 回答一张审批。成功后用外壳返回的审批更新两个列表；409（已经在飞书或别处回答过）时先重读，
   * 再把错误抛给调用方，调用方看到错误时界面已经回到真实状态。
   */
  async answerApproval(
    id: number,
    decision: ApprovalDecision,
  ): Promise<Approval> {
    const approval = await this.#act(
      () => this.client.answerApproval(id, decision, this.#life.signal),
      () => Promise.all([this.#readApprovalLists(), this.#readHealth()]),
    );
    if (!this.stopped) getShellState().upsertApproval(approval);
    void this.#readHealth();
    return approval;
  }

  #readApprovalLists(): Promise<unknown> {
    return Promise.all([
      this.#readApprovals('pending'),
      this.#readApprovals('history'),
    ]);
  }

  #readApprovals(key: ApprovalKey): Promise<void> {
    const name = `approvals:${key}`;
    return this.#serial.run(name, async () => {
      const watched = this.#approvalWatch.get('all');
      if (!watched || !this.#alive(watched) || this.#rejected) return;
      getShellState().approvalsLoading(key);
      try {
        const page = await this.#timed(watched.controller.signal, (signal) =>
          this.#fetchApprovals(key, null, signal),
        );
        if (!this.#alive(watched)) return;
        getShellState().approvalsReceive(key, page.items, page.next, false);
        this.#retries.delete(name);
      } catch (error) {
        if (isAbort(error) || !this.#alive(watched)) return;
        if (this.#unauthorized(error)) return;
        getShellState().approvalsFailed(key, describeError(error));
        this.#retryLater(name, () => this.#readApprovals(key));
      }
    });
  }

  /** 记忆实体变了：重读在看的列表、打开的记忆和指令；整理的会话有新变化时重读整理记录。 */
  #onMemoryChanges(changes: Change[]): void {
    if (changes.some((change) => change.entity === 'memory')) {
      this.#reloadMemory();
    }
    if (
      this.#memory.has('dream') &&
      changes.some((change) =>
        ['session', 'timer', 'run'].includes(change.entity),
      )
    )
      void this.#readDream();
  }

  #reloadMemory(): void {
    for (const key of this.#memory.keys()) {
      if (key === 'list') void this.#readMemoryList();
      else if (key === 'instructions') void this.#readInstructions();
      else if (key === 'dream') void this.#readDream();
      else void this.#readTopic(key.slice('topic:'.length));
    }
  }

  /**
   * 保存一条记忆（新建时 `expectedRevision` 为 null）。版本不符（409）时先重读这条和列表，
   * 再把错误抛给调用方：调用方看到错误时，store 里已经是最新的版本。
   */
  async saveMemory(
    name: string,
    content: MemoryContent,
    expectedRevision: string | null,
  ): Promise<MemoryTopic> {
    const topic = await this.#act(
      () =>
        this.client.saveMemory(
          name,
          content,
          expectedRevision,
          this.#life.signal,
        ),
      () => Promise.all([this.#readTopic(name), this.#readMemoryList()]),
    );
    if (!this.stopped) getShellState().topicSaved(topic);
    return topic;
  }

  /** 删除一条记忆。409（版本不符）和 404（已经没有了）时先重读，再抛出。 */
  async deleteMemory(name: string, expectedRevision: string): Promise<void> {
    const reread = () =>
      Promise.all([this.#readTopic(name), this.#readMemoryList()]);
    try {
      await this.#act(
        () =>
          this.client.deleteMemory(name, expectedRevision, this.#life.signal),
        reread,
      );
    } catch (error) {
      if (error instanceof ApiError && error.status === 404)
        await reread().catch(() => undefined);
      throw error;
    }
    if (!this.stopped) getShellState().topicRemoved(name);
  }

  /** 保存一份指令。版本不符（409）时先重读，再抛出。 */
  async saveInstruction(
    key: InstructionKey,
    text: string,
    expectedRevision: string | null,
  ): Promise<InstructionFile> {
    const file = await this.#act(
      () =>
        this.client.saveInstruction(
          key,
          text,
          expectedRevision,
          this.#life.signal,
        ),
      () => this.#readInstructions(),
    );
    if (!this.stopped) getShellState().instructionSaved(key, file);
    return file;
  }

  /**
   * `pending` 读到底（等回答的不会多，一张都不能漏）。历史按编号从新到旧分页：外壳的 `status`
   * 筛选只能取一个值，所以不筛，把 `pending` 的行去掉；一页里全是等回答的行时接着读，
   * 直到凑够一屏或没有下一页。
   */
  async #fetchApprovals(
    key: ApprovalKey,
    cursor: string | null,
    signal: AbortSignal,
  ): Promise<{ items: Approval[]; next: string | null }> {
    const items: Approval[] = [];
    let next = cursor;
    if (key === 'pending') {
      do {
        const page: Page<Approval> = await this.client.listApprovals(
          { status: 'pending', cursor: next, limit: 200 },
          signal,
        );
        items.push(...page.items);
        next = page.next_cursor;
      } while (next);
      return { items, next: null };
    }
    for (let pages = 0; pages < APPROVAL_HISTORY_PAGES; pages++) {
      const page: Page<Approval> = await this.client.listApprovals(
        { cursor: next, limit: 50 },
        signal,
      );
      items.push(...page.items.filter((item) => item.status !== 'pending'));
      next = page.next_cursor;
      if (!next || items.length >= APPROVAL_HISTORY_SCREEN) break;
    }
    return { items, next };
  }

  // ---- 重试 ----

  /**
   * 会话对象重读失败后登记重试。等着重试的已满 `MAX_RETRIES` 个时不再逐个登记，
   * 改为重读在看的列表：列表第一页同样会写回这些会话。
   */
  #retrySession(id: string): void {
    // 既不在看的列表里、也没有打开的会话，没有人看它。
    if (!this.#lists.size && !this.#transcripts.has(id)) return;
    const name = `session:${id}`;
    if (this.#retries.has(name) || this.#retries.size < MAX_RETRIES) {
      this.#retryLater(name, () => this.#readSession(id));
      return;
    }
    for (const key of this.#lists.keys())
      this.#retryLater(`list:${key}`, () => this.#readList(key));
  }

  /**
   * 一次重读失败：记下来，按 1、2、4…30 秒的间隔重试，直到成功、资源不再显示（登记被移除，
   * 重读也直接返回）、token 被拒或 `stop()`。每轮把到期的全部重读一遍，又失败的会重新登记；
   * 全部成功后间隔复位。
   */
  #retryLater(name: string, read: () => Promise<void>): void {
    if (this.#rejected) return;
    this.#retries.set(name, read);
    if (this.#retrying || this.stopped) return;
    this.#retrying = true;
    const sleep = this.#options.sleep ?? realSleep;
    void (async () => {
      let attempt = 0;
      try {
        while (!this.#halted && this.#retries.size) {
          const delay = Math.min(
            RETRY_BACKOFF.max,
            RETRY_BACKOFF.initial * 2 ** attempt,
          );
          attempt += 1;
          await sleep(delay, this.#halt.signal);
          if (this.#isHalted()) return;
          const due = [...this.#retries.values()];
          this.#retries.clear();
          await Promise.all(due.map((reread) => reread()));
        }
      } finally {
        this.#retrying = false;
      }
    })();
  }

  /** 401：停止全部重读与重试，连接进入“token 被拒”，等主人重新连接。返回是否是 401。 */
  #unauthorized(error: unknown): boolean {
    if (!(error instanceof ApiError && error.unauthorized)) return false;
    if (this.#rejected) return true;
    this.#rejected = true;
    this.#retries.clear();
    this.#halt.abort();
    this.#watcher?.stop();
    this.#streams.clear();
    getShellState().clearDrafts();
    getShellState().markUnauthorized(describeError(error));
    return true;
  }

  get #halted(): boolean {
    return this.#halt.signal.aborted;
  }

  #isStopped(): boolean {
    return this.stopped;
  }

  #isHalted(): boolean {
    return this.#halt.signal.aborted;
  }

  /**
   * 一次读取，最多等 `READ_TIMEOUT`（经注入的 sleep 计时）。超时取消请求并抛 `NetworkError`，
   * 调用方按失败处理；`parent` 被取消时照常抛 AbortError。
   */
  async #timed<T>(
    parent: AbortSignal,
    call: (signal: AbortSignal) => Promise<T>,
  ): Promise<T> {
    const attempt = new AbortController();
    const done = new AbortController();
    const onParent = () => {
      attempt.abort();
    };
    parent.addEventListener('abort', onParent, { once: true });
    if (parent.aborted) attempt.abort();
    let timedOut: boolean = false;
    const sleep = this.#options.sleep ?? realSleep;
    void sleep(READ_TIMEOUT, anySignal([done.signal, parent])).then(() => {
      if (done.signal.aborted || parent.aborted) return;
      timedOut = true;
      attempt.abort();
    });
    try {
      return await call(attempt.signal);
    } catch (error) {
      if (timedOut as boolean) throw new NetworkError('读取超时');
      throw error;
    } finally {
      done.abort();
      parent.removeEventListener('abort', onParent);
    }
  }

  // ---- 工具 ----

  #acquire(map: Map<string, Watched>, key: string): Watched {
    let watched = map.get(key);
    if (!watched) {
      watched = { count: 0, controller: new AbortController() };
      map.set(key, watched);
    }
    watched.count += 1;
    return watched;
  }

  /** 少一个在看的；返回资源是否从此不再被看。 */
  #release(map: Map<string, Watched>, key: string): boolean {
    const watched = map.get(key);
    if (!watched) return false;
    watched.count -= 1;
    if (watched.count > 0) return false;
    watched.controller.abort();
    map.delete(key);
    return true;
  }

  #alive(watched: Watched): boolean {
    return !this.stopped && !watched.controller.signal.aborted;
  }

  #uuid(): string {
    return (this.#options.uuid ?? (() => crypto.randomUUID()))();
  }
}

/** 503 是外壳在停机；其他 HTTP 错误是外壳出错；拿不到响应（含长轮询超时）是连不上。 */
function offlineReason(error: unknown): OfflineReason {
  if (error instanceof ApiError)
    return error.unavailable ? 'unavailable' : 'other';
  return 'network';
}
