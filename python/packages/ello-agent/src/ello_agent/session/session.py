"""Session：持久化的会话。持有一个 Agent，是会话唯一的控制面：运行、排队、取消、压缩、切换参数和关闭。"""

from collections.abc import AsyncIterator, Sequence
from datetime import UTC, datetime
from pathlib import Path
from types import TracebackType
from typing import Any, Protocol, Self
from uuid import uuid4

from loguru import logger
from pydantic import ValidationError

from ello_agent import (
    Agent,
    AgentDefinition,
    AgentEvent,
    AgentResult,
    AgentRuntime,
    Checkpoint,
    EventSink,
    QueueReceipt,
    UserInput,
    create_agent,
    final_result,
)
from ello_agent.environment import Environment
from ello_agent.errors import InvalidParameterError, RunBusyError
from ello_agent.events import ContextCompacted, RunCancelled, RunCompleted, RunFailed, TerminalEvent
from ello_agent.messages import Message
from ello_agent.tools import UserInputResponse

from .deps import SessionDeps, TrajectorySink
from .records import (
    CompactionRecord,
    MessageRecord,
    PruneData,
    PruneRecord,
    RunEndedData,
    RunEndedRecord,
    RunStartedData,
    RunStartedRecord,
    SessionHeader,
    SessionModelSettings,
    SessionParams,
    SessionRecord,
    SessionUpdatedData,
    SessionUpdatedRecord,
    session_params,
)
from .repairs import interruption_repairs
from .store import SessionWriter, WriterData, new_session_id


class SessionObserver(EventSink, Protocol):
    """同步接收本会话的每条记录与每个 Agent 事件；不得阻塞或抛出异常。"""

    def record(self, record: SessionRecord) -> None:
        """writer 接收一条记录并 flush 之后调用；`record.seq` 已分配。"""
        ...


class Session:
    """一个会话：SessionStore 中的事实记录加上以其 writer 为 MessageLog 的 Agent。以 `async with` 使用。

    `definition` 是本次打开加载并补全默认值的定义，`runtime` 是本次使用的共享依赖，
    `params` 是当前的模型、请求设置覆盖与标题。
    """

    def __init__(
        self,
        header: SessionHeader,
        writer: SessionWriter,
        agent: Agent,
        environment: Environment,
        runtime: AgentRuntime,
        params: SessionParams,
        trajectories: TrajectorySink | None = None,
    ) -> None:
        self.id = header.id
        self.header = header
        self.definition: AgentDefinition = agent.definition
        self.runtime = runtime
        self.params = params
        self._agent = agent
        self._writer = writer
        self._environment = environment
        self._trajectories = trajectories
        self._running = False
        self._closed = False

    @classmethod
    async def create(
        cls,
        deps: SessionDeps,
        *,
        cwd: Path,
        agent: str,
        model: str | None = None,
        interactive: bool = True,
        observer: SessionObserver | None = None,
    ) -> Self:
        """创建新会话：写入头记录，以 `deps` 提供的执行环境、定义和运行时创建 Agent。

        `agent` 是定义 ref（内置定义名或定义文件的绝对路径），写入头记录供 resume 重新加载；
        `model` 覆盖定义中的模型引用。`interactive` 为 False 时不暴露需要用户应答的工具，写入头记录，
        会话内不变。`observer` 接收之后的每条记录与每个 Agent 事件（头记录不通知）。
        Agent 创建失败或被取消时删除已写入的头记录。

        Raises:
            FileNotFoundError: 执行目录或定义不存在。
            ValueError: 定义不合法，或引用了不存在的工具。
            ModelConfigError: 定义引用的模型无法解析。
        """
        # TODO(code-mode)：工具模式写入头记录。
        environment = deps.environment(cwd)
        definition = deps.definitions.load(agent)
        runtime = await deps.runtime(environment)
        definition = definition.with_defaults(runtime.defaults)
        if model is not None:
            definition = definition.model_copy(update={"model": model})
        assert definition.model is not None
        at = datetime.now(UTC)
        header = SessionHeader(
            id=new_session_id(at),
            created_at=at,
            cwd=str(environment.cwd),
            agent=agent,
            model=definition.model,
            interactive=interactive,
        )
        writer = await deps.store.create(header)
        log = writer if observer is None else _ObservedWriter(writer, observer, next_seq=1)
        try:
            instance = create_agent(
                definition,
                runtime,
                environment=environment,
                log=log,
                sources=deps.sources(environment, definition),
                sinks=() if observer is None else (observer,),
                agent_id=header.id,
                session_id=header.id,
                interactive=interactive,
            )
        except BaseException:
            await writer.close()
            await deps.store.delete(header.id)
            raise
        return cls(
            header, log, instance, environment, runtime, SessionParams(model=definition.model), deps.trajectories
        )

    @classmethod
    async def resume(
        cls,
        deps: SessionDeps,
        session_id: str,
        *,
        agent: str | None = None,
        model: str | None = None,
        observer: SessionObserver | None = None,
    ) -> Self:
        """恢复会话：重建历史、最新 checkpoint、裁剪水位与会话参数，补齐中断留下的未配对工具调用和未结束的运行。

        `agent` 只在本次进程改用另一个定义 ref；`model` 切换会话模型并写入 `session.updated`，
        之后的 resume 继续使用。Agent 装配成功之后才写入修补记录（通知 `observer`），装配失败时会话记录不变。

        Raises:
            SessionNotFoundError: 没有该会话。
            SessionInvalidError: 会话记录缺少头记录、版本不受支持或记录损坏。
            SessionLockedError: 会话已被其他写入者占用。
            FileNotFoundError: 执行目录或定义不存在。
            ValueError: 定义不合法。
            ModelConfigError: 模型无法解析。
        """
        writer, records = await deps.store.open(session_id)
        log = writer if observer is None else _ObservedWriter(writer, observer, next_seq=len(records))
        try:
            header = records[0].data
            assert isinstance(header, SessionHeader)
            params = session_params(records)
            repairs = interruption_repairs(records, at=datetime.now(UTC))
            environment = deps.environment(Path(header.cwd))
            definition = deps.definitions.load(agent or header.agent)
            runtime = await deps.runtime(environment)
            definition = definition.with_defaults(runtime.defaults).model_copy(update={"model": model or params.model})
            history = [record.data for record in records if isinstance(record, MessageRecord)]
            instance = create_agent(
                definition,
                runtime,
                environment=environment,
                log=log,
                history=[*history, *repairs.messages],
                checkpoint=_last_checkpoint(records),
                pruned_before=next((r.data.before for r in reversed(records) if isinstance(r, PruneRecord)), 0),
                sources=deps.sources(environment, definition),
                sinks=() if observer is None else (observer,),
                model_settings=_overrides(params.model_settings),
                agent_id=header.id,
                session_id=header.id,
                interactive=header.interactive,
            )
            for message in repairs.messages:
                log.append(message)
            if repairs.runs:
                await log.sync()  # 修补消息先落盘，Trajectory 的切片才看得到
            for ended in repairs.runs:
                if deps.trajectories is not None:
                    await deps.trajectories.run_ended(header, definition, ended)
                log.write(ended)
            if model is not None and model != params.model:
                params = params.model_copy(update={"model": model})
                log.write(SessionUpdatedData(at=datetime.now(UTC), **params.model_dump()))
            await log.sync()
        except BaseException:
            await writer.close()
            raise
        return cls(header, log, instance, environment, runtime, params, deps.trajectories)

    @property
    def busy(self) -> bool:
        """是否有活动运行或手动压缩。"""
        return self._running or self._agent.busy

    @property
    def environment(self) -> Environment:
        """create/resume 时经 EnvironmentFactory 构造的执行环境。"""
        return self._environment

    @property
    def context_window(self) -> int | None:
        """当前模型的上下文窗口：min(档案 context_window, max_context_tokens)；档案未声明时为 None。"""
        return self._agent.context_window

    async def context_tokens(self) -> int:
        """当前请求视图的 token 用量，与自动压缩的计量相同。"""
        return await self._agent.context_tokens()

    def validate_input(self, user_input: UserInput) -> None:
        """校验用户输入能否交给当前模型；不改变任何状态。

        Raises:
            InvalidInputError: 输入格式非法。
            ImageInputUnsupportedError: 输入含图片而当前模型不接受图片。
        """
        self._agent.validate_input(user_input)

    async def stream(self, user_input: UserInput | None) -> AsyncIterator[AgentEvent]:
        """执行一次运行并产出事件；运行前后写入 `run.started` 与 `run.ended`。

        `user_input` 为 None 时运行从队列开始。输入可以携带图片；提前关闭迭代器或取消时，运行记为 cancelled。

        Raises:
            RunBusyError: 会话已有活动运行或手动压缩。
            InvalidInputError: 输入格式非法；不写 `run.started`。
            ImageInputUnsupportedError: 输入含图片而当前模型不接受图片；不写 `run.started`。
            ValueError: `user_input` 为 None 而队列为空；不写 `run.started`。
        """
        if self.busy:
            raise RunBusyError()
        if user_input is not None:
            self._agent.validate_input(user_input)
        elif not self._agent.queue.has_pending():
            raise ValueError("Nothing to run: no input and the queue is empty")
        # 检查、写 run.started 与 Agent 登记运行之间没有 await：不会出现 run.started 之后才发现繁忙的运行。
        self._running = True
        run_id = uuid4().hex
        terminal: TerminalEvent | None = None
        try:
            self._writer.write(RunStartedData(run_id=run_id, at=datetime.now(UTC)))
            synced = False
            async for event in self._agent.stream(user_input, run_id=run_id):
                if isinstance(event, TerminalEvent):
                    terminal = event
                yield event
                if not synced:
                    # 投影随这次 sync 提交：会话列表在模型第一次响应之前就显示 running。
                    synced = True
                    await self._writer.sync()
        finally:
            self._running = False
            ended = _run_ended(run_id, terminal)
            try:
                if self._trajectories is not None:
                    await self._writer.sync()
                    await self._trajectories.run_ended(self.header, self.definition, ended)
            finally:
                self._writer.write(ended)  # run.ended 一定写入
                await self._writer.sync()

    async def run(self, user_input: UserInput | None) -> AgentResult:
        """执行一次运行并返回最终结果。

        Raises:
            ElloError: 输入非法、运行失败、超时、被取消或会话繁忙。
        """
        return await final_result(self.stream(user_input))

    async def steer(self, content: UserInput, idempotency_id: str | None = None) -> QueueReceipt:
        """在下一次模型请求前交付输入；空闲时留在队列，由下一次运行交付。

        Raises:
            InvalidInputError, ImageInputUnsupportedError: 同 validate_input；不入队。
        """
        return await self._agent.steer(content, idempotency_id)

    async def follow_up(self, content: UserInput, idempotency_id: str | None = None) -> QueueReceipt:
        """在当前运行结束后交付输入：作为下一次运行的首批。

        Raises:
            InvalidInputError, ImageInputUnsupportedError: 同 validate_input；不入队。
        """
        return await self._agent.follow_up(content, idempotency_id)

    async def wait_input(self) -> None:
        """队列非空时返回，不取出队列项。"""
        await self._agent.wait_input()

    def withdraw_inputs(self) -> None:
        """从队列移除全部 steer 与 follow_up；任务完成通知与 shell 输出保留。"""
        self._agent.withdraw_inputs()

    def append(self, message: Message) -> None:
        """空闲时把一条 user 消息写入记录并追加进历史，不开始运行。

        Raises:
            RunBusyError: 有活动运行或手动压缩。
            ValueError: 不是 user 消息。
        """
        if self.busy:
            raise RunBusyError()
        self._agent.append(message)

    def shell_output(self, text: str, *, item_id: str, command: str, exit_code: int) -> None:
        """运行中排入一条用户 shell 命令的输出：在下一个请求边界交付，运行收尾时仍未交付则直接进入历史。"""
        self._agent.shell_output(text, item_id=item_id, command=command, exit_code=exit_code)

    def respond(self, request_id: str, response: UserInputResponse) -> None:
        """回答运行中挂起的 request_user_input 请求；同步完成。

        Raises:
            RequestNotPendingError: 没有该挂起请求（B2013）。
            InvalidParameterError: 回答与问题不对齐（A0004）；请求仍挂起。
        """
        self._agent.respond(request_id, response)

    async def cancel(self) -> None:
        """取消当前运行或手动压缩；空闲时什么也不做。"""
        await self._agent.cancel()

    async def compact(self, instructions: str | None = None) -> ContextCompacted:
        """空闲时手动压缩上下文；事件经 observer 发出，不属于任何运行。

        Raises:
            RunBusyError: 有活动运行或手动压缩。
            ElloError: 压缩失败。
        """
        if self.busy:
            raise RunBusyError()
        return await self._agent.compact(instructions)

    async def update(
        self,
        *,
        model: str | None = None,
        model_settings: SessionModelSettings | None = None,
        title: str | None = None,
    ) -> SessionParams:
        """修改会话参数并写入一条全量 `session.updated`；None 表示该项不变，没有变化时不写记录。

        模型或请求设置变化时，Agent 从下一次模型请求起使用新值，运行中也可以调用。

        Raises:
            ModelConfigError: model 无法解析；不写记录、不改变 Agent。
            InvalidParameterError: title 为空或超过 80 个字符。
        """
        changes: dict[str, object] = {
            key: value
            for key, value in (("model", model), ("model_settings", model_settings), ("title", title))
            if value is not None
        }
        try:
            params = SessionParams.model_validate({**self.params.model_dump(), **changes})
        except ValidationError as exc:
            raise InvalidParameterError(f"Invalid session parameters: {exc.errors()[0]['msg']}") from None
        if params == self.params:
            return params
        resolved = self.runtime.model_resolver.resolve(params.model)
        self._writer.write(SessionUpdatedData(at=datetime.now(UTC), **params.model_dump()))
        await self._writer.sync()
        if (params.model, params.model_settings) != (self.params.model, self.params.model_settings):
            self._agent.update(resolved, _overrides(params.model_settings))
        self.params = params
        return params

    async def close(self) -> None:
        """依次取消本会话的后台任务、回收执行环境中的进程、持久化记录并释放会话；幂等。

        前两步失败只记日志，会话照常释放；释放失败向上抛出。
        """
        if self._closed:
            return
        self._closed = True
        try:
            await self._agent.aclose()
        except Exception:
            logger.exception("Closing the background tasks of session {} failed", self.id)
        try:
            await self._environment.aclose()
        except Exception:
            logger.exception("Closing the environment of session {} failed", self.id)
        finally:
            await self._writer.close()

    async def __aenter__(self) -> Self:
        return self

    async def __aexit__(
        self, exc_type: type[BaseException] | None, exc: BaseException | None, traceback: TracebackType | None
    ) -> None:
        await self.close()


class _ObservedWriter:
    """包装 writer：每条记录 flush 之后按接收顺序分配 seq，构造 SessionRecord 交给 observer。"""

    def __init__(self, inner: SessionWriter, observer: SessionObserver, *, next_seq: int) -> None:
        self._inner = inner
        self._observer = observer
        self._next_seq = next_seq

    def append(self, message: Message) -> None:
        self._inner.append(message)
        self._notify(MessageRecord(seq=self._take(), data=message))

    def append_compaction(self, checkpoint: Checkpoint) -> None:
        self._inner.append_compaction(checkpoint)
        self._notify(CompactionRecord(seq=self._take(), data=checkpoint))

    def append_prune(self, before: int) -> None:
        self._inner.append_prune(before)
        self._notify(PruneRecord(seq=self._take(), data=PruneData(before=before)))

    def write(self, data: WriterData) -> None:
        self._inner.write(data)
        seq = self._take()
        match data:
            case RunStartedData():
                self._notify(RunStartedRecord(seq=seq, data=data))
            case RunEndedData():
                self._notify(RunEndedRecord(seq=seq, data=data))
            case SessionUpdatedData():
                self._notify(SessionUpdatedRecord(seq=seq, data=data))

    async def sync(self) -> None:
        await self._inner.sync()

    async def close(self) -> None:
        await self._inner.close()

    def _take(self) -> int:
        seq = self._next_seq
        self._next_seq += 1
        return seq

    def _notify(self, record: SessionRecord) -> None:
        try:
            self._observer.record(record)
        except Exception:
            logger.exception("Session observer failed on record {}", record.seq)


def _last_checkpoint(records: Sequence[SessionRecord]) -> Checkpoint | None:
    return next((r.data for r in reversed(records) if isinstance(r, CompactionRecord)), None)


def _overrides(settings: SessionModelSettings) -> dict[str, Any]:
    """会话覆盖转为 LiteLLM 请求参数；`off` 删去推理强度参数（值 None 表示删去）。"""
    match settings.reasoning_effort:
        case None:
            return {}
        case "off":
            return {"reasoning_effort": None}
        case effort:
            return {"reasoning_effort": effort}


def _run_ended(run_id: str, terminal: TerminalEvent | None) -> RunEndedData:
    at = datetime.now(UTC)
    match terminal:
        case RunCompleted(result=result):
            return RunEndedData(run_id=run_id, at=at, status="completed", usage=result.usage)
        case RunFailed(error=error, aborted_usage=aborted):
            return RunEndedData(
                run_id=run_id,
                at=at,
                status="failed",
                error_code=error.code,
                error_message=error.message,
                aborted_usage=aborted,
            )
        case RunCancelled(aborted_usage=aborted):
            return RunEndedData(run_id=run_id, at=at, status="cancelled", aborted_usage=aborted)
        case _:
            return RunEndedData(run_id=run_id, at=at, status="cancelled")
