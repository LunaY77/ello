"""ActiveSession：一个已打开会话的控制器，驱动“输入队列 → 运行 → 发布”的闭环。"""

import asyncio
import hashlib
import json
from collections.abc import Callable, Sequence
from datetime import UTC, datetime
from typing import Literal
from uuid import uuid4

from loguru import logger

from ello_agent import AgentEvent, UserInput
from ello_agent.errors import (
    InvalidParameterError,
    RequestNotPendingError,
    RunBusyError,
    RunCancelledError,
    ServerDrainingError,
    SessionNotFoundError,
    ToolTimeoutError,
)
from ello_agent.events import (
    ContextCompacted,
    ContextPruned,
    ModelRetrying,
    ModelStream,
    UserInputRequested,
    UserInputResolved,
)
from ello_agent.messages import JsonObject, Message, ShellRun, UsageTotals, apply_delta, total_usage
from ello_agent.session import (
    CompactionRecord,
    MessageRecord,
    RunEndedRecord,
    RunStartedRecord,
    Session,
    SessionModelSettings,
    SessionObserver,
    SessionParams,
    SessionRecord,
    SessionUpdatedRecord,
)
from ello_agent.tools import UserInputResponse

from .events import (
    QueueChanged,
    RecordAppended,
    RequestOpened,
    RequestResolved,
    SessionEvent,
    SessionEventBody,
    StatusChanged,
    UsageChanged,
    to_body,
)
from .models import (
    SHELL_OUTPUT_BYTES,
    ContextUsage,
    PendingRequest,
    SessionSnapshot,
    SessionStatus,
    SessionUsage,
    ShellResult,
)
from .ports import InputKind, InputQueue, QueuedInput
from .subscription import Subscription
from .title import generate_title, normalize_title, title_text

type EngineState = Literal["running", "draining", "stopped"]

_SHELL_ENV = {"PAGER": "cat", "GIT_PAGER": "cat"}


class ActiveSession:
    """一个已打开会话：持久化输入、驱动运行、revision、订阅与快照。由 Engine 构造和关闭。

    `Session` 的 observer 回调（`record`、`emit`）是唯一的发布入口：两者都是同步的，在产生它们的
    task 内完成状态更新与分发，快照与事件因此在同一个 revision 上一致。
    """

    def __init__(self, queue: InputQueue, engine_state: Callable[[], EngineState]) -> None:
        self.id = ""
        self._queue = queue
        self._engine_state = engine_state
        self._session: Session | None = None
        self._input_lock = asyncio.Lock()
        self._run_lock = asyncio.Lock()
        self._pending: list[QueuedInput] = []
        self._status = SessionStatus(state="idle")
        # 状态改变或运行锁释放时置位：drain、shell 交付据此等待。
        self._changed = asyncio.Event()
        self._revision = 0
        self._seq = 0
        self._params: SessionParams | None = None
        self._partial: JsonObject | None = None
        self._requests: dict[str, PendingRequest] = {}
        self._total = UsageTotals()
        self._context = ContextUsage(tokens=0, window=None)
        self._subscribers: list[Subscription] = []
        self._hold = False
        self._unhold = asyncio.Event()
        self._driver: asyncio.Task[None] | None = None
        self._title_task: asyncio.Task[None] | None = None
        self._title_started = False
        self._shells: set[asyncio.Task[object]] = set()
        self._interrupted_shells: set[asyncio.Task[object]] = set()
        # 已出现在会话记录中的输入 id -> 内容摘要：同内容的重复提交是幂等的空操作，不同内容是参数错误。
        # 交付后从 InputQueue 移除由 _remover 串行执行。
        self._recorded_inputs: dict[str, str] = {}
        self._to_remove: set[str] = set()
        self._remover: asyncio.Task[None] | None = None
        self._closed = False
        self._observers: list[SessionObserver] = []

    # 装配

    def observe(self, observer: SessionObserver) -> None:
        """追加一个旁路观察者（会话钩子）：本会话自己处理完每条记录与每个事件之后按顺序转发给它。"""
        self._observers.append(observer)

    async def attach(self, session: Session, records: Sequence[SessionRecord], pending: Sequence[QueuedInput]) -> None:
        """挂上打开的 Session：从已有记录折叠用量与参数，把待交付输入放回 Agent 队列，然后启动驱动任务。"""
        self.id = session.id
        self._session = session
        self._params = session.params
        self._seq = records[-1].seq
        for record in records:
            self._fold_usage(record)
            if isinstance(record, MessageRecord) and record.data.input_id is not None:
                self._recorded_inputs[record.data.input_id] = _digest(record.data.chat.get("content"))
        self._context = ContextUsage(tokens=await session.context_tokens(), window=session.context_window)
        # 交付写入记录之后、从队列移除之前进程退出时，输入既在记录中又在队列里：只移除，不再交付。
        if stale := [item.id for item in pending if item.id in self._recorded_inputs]:
            await self._queue.remove(self.id, stale)
        for item in pending:
            if item.id not in self._recorded_inputs:
                await self._deliver(item)
        if session.params.title is None:
            first = next((r.data for r in records if _is_user_input(r)), None)
            if isinstance(first, Message):
                self._start_title(first)
        self._driver = asyncio.create_task(self._drive(), name=f"session-{self.id}")

    # 观察者回调（Session 的 SessionObserver）

    def record(self, record: SessionRecord) -> None:
        """一条记录 flush 之后：更新快照状态并发布。不抛出异常（运行不受发布故障影响）。"""
        if self._session is None:
            return  # resume 的修补记录：attach 时从全部记录折叠
        try:
            self._record(record)
        except Exception:
            logger.exception("Publishing record {} of session {} failed", record.seq, self.id)
        for observer in self._observers:
            try:
                observer.record(record)
            except Exception:
                logger.exception("Session hook failed on record {} of session {}", record.seq, self.id)

    def emit(self, event: AgentEvent) -> None:
        """一个 Agent 事件：维护 partial 与上下文占用，转为会话事件发布。不抛出异常。"""
        try:
            self._emit(event)
        except Exception:
            logger.exception("Publishing an event of session {} failed", self.id)
        for observer in self._observers:
            try:
                observer.emit(event)
            except Exception:
                logger.exception("Session hook failed on an event of session {}", self.id)

    def _record(self, record: SessionRecord) -> None:
        self._seq = record.seq
        bodies: list[SessionEventBody] = []
        if record.kind != "prune":
            bodies.append(RecordAppended(record=record))
        match record:
            case MessageRecord(data=Message(role="assistant") as response):
                self._partial = None
                self._fold_usage(record)
                if (usage := response.usage) is not None:
                    tokens = (usage.prompt_tokens or 0) + (usage.completion_tokens or 0)
                    self._context = self._context.model_copy(update={"tokens": tokens})
                bodies.append(self._usage_body())
            case MessageRecord(data=message):
                bodies += self._delivered(message)
                if self._fold_usage(record):
                    bodies.append(self._usage_body())
                if not self._title_started and self._params is not None and self._params.title is None:
                    if _is_user_input(record):
                        self._start_title(message)
            case CompactionRecord():
                self._fold_usage(record)
                bodies.append(self._usage_body())
            case RunStartedRecord(data=started):
                bodies.append(self._set_status(SessionStatus(state="running", run_id=started.run_id)))
            case RunEndedRecord():
                self._partial = None
                if self._fold_usage(record):
                    bodies.append(self._usage_body())
                bodies.append(self._set_status(SessionStatus(state="idle")))
            case SessionUpdatedRecord(data=updated):
                self._params = SessionParams(
                    model=updated.model, model_settings=updated.model_settings, title=updated.title
                )
            case _:
                pass
        for body in bodies:
            self._publish(body)

    def _emit(self, event: AgentEvent) -> None:
        match event:
            case ModelStream(delta=delta):
                self._partial = apply_delta(self._partial, delta)
            case ModelRetrying():
                self._partial = None
            case UserInputRequested(request_id=request_id, request=request):
                pending = PendingRequest(
                    id=request_id, run_id=event.run_id, created_at=datetime.now(UTC), params=request
                )
                self._requests[request_id] = pending
                self._publish(RequestOpened(request=pending))
            case UserInputResolved(request_id=request_id, outcome=outcome):
                if self._requests.pop(request_id, None) is not None:
                    self._publish(RequestResolved(request_id=request_id, outcome=outcome))
            case _:
                pass
        if (body := to_body(event)) is not None:
            self._publish(body)
        if isinstance(event, ContextPruned | ContextCompacted):
            self._context = self._context.model_copy(update={"tokens": event.tokens_after})
            self._publish(self._usage_body())

    # 快照与订阅

    def snapshot(self) -> SessionSnapshot:
        """当前 revision 上的快照，不登记订阅。"""
        session = self._require()
        assert self._params is not None
        return SessionSnapshot(
            session_id=self.id,
            revision=self._revision,
            seq=self._seq,
            cwd=session.header.cwd,
            agent=session.header.agent,
            interactive=session.header.interactive,
            params=self._params,
            status=self._status,
            partial=self._partial,
            queue=list(self._pending),
            requests=list(self._requests.values()),
            usage=SessionUsage(total=self._total, context=self._context),
        )

    def subscribe(self) -> tuple[SessionSnapshot, Subscription]:
        """在同一个 revision 上取快照并登记订阅：快照之后发布的每个事件都进入该订阅。"""
        snapshot = self.snapshot()
        subscription = Subscription()
        self._subscribers.append(subscription)
        return snapshot, subscription

    @property
    def status(self) -> SessionStatus:
        """会话当前的状态。"""
        return self._status

    # 输入与中断

    async def submit(
        self, content: UserInput, *, kind: InputKind = "steer", input_id: str | None = None
    ) -> QueuedInput:
        """接收一条输入：先校验，再持久化，再交给 Agent 队列；返回即表示 accepted，不等待交付或运行。

        同一 input_id 已交付过（出现在会话记录中）时什么也不做：重发是幂等的。

        Raises:
            InvalidInputError: 输入格式非法；不持久化。
            ImageInputUnsupportedError: 含图片而当前模型不接受图片；不持久化。
            InvalidParameterError: 同一 input_id 已用于队列中另一条不同的输入。
            ServerDrainingError: Engine 已停止。
            SessionNotFoundError: 会话已关闭。
        """
        session = self._open_session()
        if self._engine_state() == "stopped":
            raise ServerDrainingError()
        session.validate_input(content)
        item = QueuedInput(id=input_id or uuid4().hex, kind=kind, content=content)
        async with self._input_lock:
            if (recorded := self._recorded_inputs.get(item.id)) is not None:
                if recorded != _digest(content):
                    raise InvalidParameterError(f"Input id {item.id!r} was already used for a different input")
                return item
            try:
                accepted = await self._queue.enqueue(self.id, item)
            except ValueError as exc:
                raise InvalidParameterError(str(exc)) from None
            if accepted:
                await self._deliver(item)
                self._hold = False
                self._unhold.set()
        return item

    def respond(self, request_id: str, response: UserInputResponse) -> None:
        """回答一个挂起的请求；返回时 request.resolved 已发布。

        Raises:
            RequestNotPendingError: 没有该挂起请求（B2013）；会话已关闭时同样。
            InvalidParameterError: 回答与问题不对齐（A0004）；请求仍挂起。
        """
        if self._session is None:
            raise RequestNotPendingError()
        # broker 是唯一的裁决方：检查、校验与解决之间没有 await，第一个有效回答生效。
        self._session.respond(request_id, response)

    async def interrupt(self, run_id: str | None = None) -> list[QueuedInput]:
        """撤回全部未交付的用户输入并取消当前在做的事；返回撤回的输入（按接收顺序）。

        run_id 给出且不是当前运行时什么也不做；为 None 时同样取消手动压缩与 shell 命令。
        空闲时只撤回，不取消任何东西。Engine 已停止时什么也不做。
        """
        if self._session is None or self._engine_state() == "stopped":
            return []
        session = self._session
        async with self._input_lock:
            if run_id is not None and run_id != self._status.run_id:
                return []
            withdrawn = await self._queue.withdraw(self.id)
            session.withdraw_inputs()
            if self._pending:
                self._pending = []
                self._publish(QueueChanged(queue=[]))
            await self._cancel(shells=run_id is None)
            self._hold = True
            self._unhold.clear()
        return withdrawn

    # 手动压缩、shell 与参数

    async def compact(self, instructions: str | None = None) -> None:
        """空闲时手动压缩上下文；与驱动任务互斥。

        Raises:
            RunBusyError: 有活动运行。
            RunCancelledError: 被 interrupt 取消。
            ServerDrainingError: Engine 正在 drain 或已停止。
            ElloError: 压缩失败。
        """
        session = self._open_session()
        if self._engine_state() != "running":
            raise ServerDrainingError()
        if self._status.state != "idle" or session.busy:
            raise RunBusyError()
        # 状态已回到空闲时驱动任务可能仍在收尾（run.ended 之后的 sync）：等它释放运行锁。
        try:
            async with self._run_lock:
                self._publish(self._set_status(SessionStatus(state="compacting")))
                try:
                    await session.compact(instructions)
                finally:
                    self._publish(self._set_status(SessionStatus(state="idle")))
        finally:
            self._changed.set()

    async def run_shell(self, command: str, *, timeout: float) -> ShellResult:
        """立即在会话的执行环境中运行一条用户命令，按会话状态交付输出。

        Raises:
            ToolTimeoutError: 超时；进程组已终止，不交付。
            RunCancelledError: 被 interrupt(run_id=None) 取消；不交付。
            ServerDrainingError: Engine 正在 drain 或已停止。
        """
        session = self._open_session()
        if self._engine_state() != "running":
            raise ServerDrainingError()
        task = asyncio.current_task()
        assert task is not None
        shell_id = f"shell:{uuid4().hex}"
        self._shells.add(task)
        try:
            try:
                result = await session.environment.commands.run(
                    command, envs=_SHELL_ENV, timeout=timeout, max_output_bytes=SHELL_OUTPUT_BYTES
                )
            except TimeoutError:
                raise ToolTimeoutError(f"Command timed out after {timeout:g}s") from None
            except asyncio.CancelledError:
                if task not in self._interrupted_shells:
                    raise
                task.uncancel()
                raise RunCancelledError() from None
        finally:
            self._shells.discard(task)
            self._interrupted_shells.discard(task)
        text = _shell_text(command, result.stdout, result.stderr, result.exit_code)
        delivery = await self._deliver_shell(session, shell_id, command, text, result.exit_code)
        return ShellResult(id=shell_id, exit_code=result.exit_code, text=text, delivery=delivery)

    async def update(
        self,
        *,
        model: str | None = None,
        model_settings: SessionModelSettings | None = None,
        title: str | None = None,
    ) -> SessionParams:
        """修改会话参数：None 表示该项不变；`model_settings` 整体替换。运行中也可以调用。

        Raises:
            ModelConfigError: model 无法解析；不写记录、不改变 Agent。
            InvalidParameterError: title 为空或超过 80 个字符。
            ServerDrainingError: Engine 已停止。
            SessionNotFoundError: 会话已关闭。
        """
        session = self._open_session()
        if self._engine_state() == "stopped":
            raise ServerDrainingError()
        before = session.params
        params = await session.update(model=model, model_settings=model_settings, title=title)
        if (params.model, params.model_settings) != (before.model, before.model_settings):
            self._context = ContextUsage(tokens=await session.context_tokens(), window=session.context_window)
            self._publish(self._usage_body())
        return params

    # 关闭（由 Engine 调用）

    async def wait_idle(self) -> None:
        """等到会话没有运行、手动压缩。"""
        while self._status.state != "idle" or self._run_lock.locked():
            self._changed.clear()
            await self._changed.wait()

    async def cancel_work(self) -> None:
        """取消当前运行、手动压缩与 shell 命令，不撤回输入；drain 超时与 stop 使用。"""
        await self._cancel(shells=True)

    async def close(self) -> None:
        """依次停止标题任务、取消正在做的事并结束驱动任务、关闭订阅、关闭 Session。

        前几步的异常只记日志；Session 释放失败时向上抛出。
        """
        self._closed = True
        try:
            if self._title_task is not None:
                self._title_task.cancel()
                await asyncio.gather(self._title_task, return_exceptions=True)
            await self._cancel(shells=True)
            if self._driver is not None:
                await self._settle_driver()
        except Exception:
            logger.exception("Stopping session {} failed", self.id)
        finally:
            for subscription in self._subscribers:
                subscription.end("session_closed")
            self._subscribers.clear()
            if self._remover is not None:
                await asyncio.gather(self._remover, return_exceptions=True)
            if self._session is not None:
                await self._session.close()

    # 内部

    async def _drive(self) -> None:
        session = self._require()
        while True:
            await session.wait_input()
            if self._hold:
                await self._unhold.wait()
                continue
            if self._engine_state() != "running":
                return  # drain 期间不开始新的运行；输入留在 InputQueue 中，下次启动交付
            try:
                async with self._run_lock:
                    if self._hold or self._engine_state() != "running":
                        continue
                    try:
                        async for _ in session.stream(None):
                            pass
                    except ValueError:
                        pass  # 队列在取得运行锁之前被撤回
                    except Exception:
                        logger.exception("Run of session {} failed to start", self.id)
            finally:
                self._changed.set()

    async def _settle_driver(self) -> None:
        """等待驱动任务观察到当前运行的终态，然后结束它。"""
        assert self._driver is not None
        await self.wait_idle()
        self._driver.cancel()
        await asyncio.gather(self._driver, return_exceptions=True)

    async def _cancel(self, *, shells: bool) -> None:
        session = self._session
        if session is not None and session.busy:
            await session.cancel()
        if shells:
            for task in self._shells:
                self._interrupted_shells.add(task)
                task.cancel()

    async def _deliver(self, item: QueuedInput) -> None:
        session = self._require()
        if item.kind == "steer":
            await session.steer(item.content, item.id)
        else:
            await session.follow_up(item.content, item.id)
        self._pending.append(item)
        self._publish(QueueChanged(queue=list(self._pending)))

    async def _deliver_shell(
        self, session: Session, shell_id: str, command: str, text: str, exit_code: int
    ) -> Literal["history", "queued"]:
        while True:
            async with self._input_lock:
                if self._status.state == "running":
                    session.shell_output(text, item_id=shell_id, command=command, exit_code=exit_code)
                    return "queued"
                if not self._run_lock.locked() and not session.busy:
                    async with self._run_lock:
                        shell = ShellRun(command=command, exit_code=exit_code)
                        session.append(Message.user(text, input_id=shell_id, shell=shell))
                    return "history"
                self._changed.clear()
            await self._changed.wait()

    def _delivered(self, message: Message) -> list[SessionEventBody]:
        if message.input_id is None:
            return []
        self._recorded_inputs[message.input_id] = _digest(message.chat.get("content"))
        remaining = [item for item in self._pending if item.id != message.input_id]
        if len(remaining) == len(self._pending):
            return []  # shell 输出、任务完成通知：不在 InputQueue 中
        self._pending = remaining
        self._remove_queued(message.input_id)
        return [QueueChanged(queue=list(remaining))]

    def _remove_queued(self, input_id: str) -> None:
        """从 InputQueue 移除一条已交付的输入；失败只记日志，下次打开会话时对账。"""
        self._to_remove.add(input_id)
        if self._remover is None or self._remover.done():
            self._remover = asyncio.get_running_loop().create_task(self._drain_removals())

    async def _drain_removals(self) -> None:
        while self._to_remove:
            batch, self._to_remove = self._to_remove, set()
            try:
                await self._queue.remove(self.id, batch)
            except Exception:
                logger.exception("Removing delivered inputs of session {} from the queue failed", self.id)

    def _fold_usage(self, record: SessionRecord) -> bool:
        """把一条记录计入会话累计用量；返回是否有变化。"""
        match record:
            case MessageRecord(data=message) if message.role in ("assistant", "tool"):
                added = total_usage([message])
                self._total += added
                return added != UsageTotals()
            case CompactionRecord(data=checkpoint):
                self._total += checkpoint.usage
                return True
            case RunEndedRecord(data=ended) if ended.aborted_usage is not None:
                self._total = self._total.add(ended.aborted_usage, requests=1)
                return True
            case _:
                return False

    def _usage_body(self) -> UsageChanged:
        return UsageChanged(usage=SessionUsage(total=self._total, context=self._context))

    def _set_status(self, status: SessionStatus) -> StatusChanged:
        self._status = status
        self._changed.set()
        return StatusChanged(status=status)

    def _publish(self, body: SessionEventBody) -> None:
        self._revision += 1
        event = SessionEvent(session_id=self.id, revision=self._revision, body=body)
        for subscription in self._subscribers:
            subscription.push(event)
        self._subscribers = [s for s in self._subscribers if s.closed is None]

    def _start_title(self, message: Message) -> None:
        text = title_text([message])
        if not text:
            return  # 纯图片输入：不生成，下一次打开会话时重试
        self._title_started = True
        self._title_task = asyncio.create_task(self._title(text), name=f"title-{self.id}")

    async def _title(self, text: str) -> None:
        session = self._require()
        try:
            title = await generate_title(session.runtime, text)
        except asyncio.CancelledError:
            raise
        except Exception as exc:
            logger.warning("Generating the title of session {} failed: {}", self.id, exc)
            title = normalize_title(text)
        if not title or self._closed or session.params.title is not None:
            return
        try:
            await session.update(title=title)
        except Exception:
            logger.exception("Writing the title of session {} failed", self.id)

    def _open_session(self) -> Session:
        if self._closed or self._session is None:
            raise SessionNotFoundError()
        return self._session

    def _require(self) -> Session:
        assert self._session is not None
        return self._session


def _digest(content: object) -> str:
    """输入内容的摘要：与它在会话记录中的 JSON 相同时相同。"""
    return hashlib.sha256(json.dumps(content, sort_keys=True, ensure_ascii=False).encode()).hexdigest()


def _is_user_input(record: SessionRecord) -> bool:
    """用户写给模型的话：user 消息，shell 命令的输出不算。"""
    return isinstance(record, MessageRecord) and record.data.role == "user" and record.data.shell is None


def _shell_text(command: str, stdout: str, stderr: str, exit_code: int) -> str:
    lines = ["The user ran a shell command in the working directory (you did not run it):", f"$ {command}"]
    if stdout:
        lines.append(stdout.rstrip("\n"))
    if stderr:
        lines += ["[stderr]", stderr.rstrip("\n")]
    lines.append(f"[exit code: {exit_code}]")
    return "\n".join(lines)
