"""Session：持久化的会话。持有一个 Agent，是会话唯一的控制面：运行、排队、取消、压缩、切换参数和关闭。"""

import asyncio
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
from ello_agent.errors import ElloError, InvalidParameterError, RunBusyError, SessionInvalidError
from ello_agent.events import ContextCompacted, RunCancelled, RunCompleted, RunFailed, TerminalEvent
from ello_agent.messages import Message

from .deps import SessionDeps
from .jsonl_store import JsonlWriter
from .memory_store import MemoryWriter
from .records import (
    CompactionRecord,
    HeaderRecord,
    MessageRecord,
    PruneData,
    PruneRecord,
    RunEndedData,
    RunStartedData,
    SessionHeader,
    SessionModelSettings,
    SessionParams,
    SessionRecord,
    SessionUpdatedData,
    record_of,
    session_params,
)
from .repairs import interruption_repairs
from .store import SessionStore, SessionWriter, WriterData, new_session_id, valid_id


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
        *,
        definition: AgentDefinition | None = None,
    ) -> None:
        self.id = header.id
        self.header = header
        resolved_def = definition if definition is not None else agent.definition
        if not isinstance(resolved_def, AgentDefinition):
            raise InvalidParameterError("Session requires an AgentDefinition")
        self.definition: AgentDefinition = resolved_def
        self.runtime = runtime
        self.params = params
        self._agent = agent
        self._writer = writer
        self._environment = environment
        self._running = False
        self._closed = False
        self._update_lock = asyncio.Lock()

    @classmethod
    async def create(
        cls,
        deps: SessionDeps,
        *,
        cwd: Path,
        agent: str,
        model: str | None = None,
        session_id: str | None = None,
        observer: SessionObserver | None = None,
    ) -> Self:
        """创建新会话：写入头记录，以 `deps` 提供的执行环境、定义和运行时创建 Agent。

        `agent` 是定义 ref（内置定义名或定义文件的绝对路径），写入头记录供 resume 重新加载；
        `model` 覆盖定义中的模型引用。`observer` 接收之后的每条记录与每个 Agent 事件（头记录不通知）。
        Agent 创建失败或被取消时删除已写入的头记录。

        Raises:
            FileNotFoundError: 执行目录或定义不存在。
            ValueError: 定义不合法，或引用了不存在的工具。
            ModelConfigError: 定义引用的模型无法解析。
        """
        if session_id is not None and not valid_id(session_id):
            raise ValueError("Invalid session id")
        environment = deps.environment(cwd)
        writer: SessionWriter | None = None
        created_id: str | None = None
        try:
            definition = await asyncio.to_thread(deps.definitions.load, agent)
            runtime = await deps.runtime(environment)
            definition = definition.with_defaults(runtime.defaults)
            if model is not None:
                definition = definition.model_copy(update={"model": model})
            resolved_model = _require_model(definition)
            at = datetime.now(UTC)
            header = SessionHeader(
                id=session_id if session_id is not None else new_session_id(at),
                created_at=at,
                cwd=str(environment.cwd),
                agent=agent,
                model=resolved_model,
            )
            writer = await deps.store.create(header)
            created_id = header.id
            log = writer if observer is None else _ObservedWriter(writer, observer, next_seq=1)
            instance = create_agent(
                definition,
                runtime,
                environment=environment,
                log=log,
                sources=deps.sources(environment, definition),
                sinks=() if observer is None else (observer,),
                agent_id=header.id,
                session_id=header.id,
            )
        except BaseException:
            await asyncio.shield(_rollback_create(deps.store, writer, created_id, environment))
            raise
        logger.info("Created session_id={} agent={} model={}", header.id, agent, resolved_model)
        return cls(
            header, log, instance, environment, runtime, SessionParams(model=resolved_model), definition=definition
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
        environment: Environment | None = None
        try:
            header = _require_header(records)
            params = session_params(records)
            repairs = interruption_repairs(records, at=datetime.now(UTC))
            environment = deps.environment(Path(header.cwd))
            definition = await asyncio.to_thread(deps.definitions.load, agent or header.agent)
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
            )
            for message in repairs.messages:
                log.append(message)
            for ended in repairs.runs:
                log.write(ended)
            if model is not None and model != params.model:
                params = params.model_copy(update={"model": model})
                log.write(SessionUpdatedData(**params.model_dump()))
            await log.sync()
        except BaseException:
            await asyncio.shield(_rollback_resume(writer, environment, session_id))
            raise
        logger.info(
            "Resumed session_id={} records={} repaired_messages={} repaired_runs={}",
            session_id,
            len(records),
            len(repairs.messages),
            len(repairs.runs),
        )
        return cls(header, log, instance, environment, runtime, params, definition=definition)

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

    async def stream(self, user_input: UserInput | None, *, run_id: str | None = None) -> AsyncIterator[AgentEvent]:
        """执行一次运行并产出事件；运行前后写入 `run.started` 与 `run.ended`。

        `user_input` 为 None 时运行从队列开始。输入可以携带图片；提前关闭迭代器或取消时，运行记为 cancelled。

        Raises:
            RunBusyError: 会话已有活动运行或手动压缩。
            InvalidInputError: 输入格式非法；不写 `run.started`。
            ImageInputUnsupportedError: 输入含图片而当前模型不接受图片；不写 `run.started`。
            ValueError: `user_input` 为 None 而队列为空；不写 `run.started`。
        """
        run_id = self._prepare_stream(user_input, run_id)
        # 检查、写 run.started 与 Agent 登记运行之间没有 await：不会出现 run.started 之后才发现繁忙的运行。
        self._running = True
        terminal: TerminalEvent | None = None
        started = False
        failure: BaseException | None = None
        logger.info("Starting run session_id={} run_id={}", self.id, run_id)
        try:
            self._writer.write(RunStartedData(run_id=run_id, at=datetime.now(UTC)))
            started = True
            synced = False
            async for event in self._agent.stream(user_input, run_id=run_id):
                if isinstance(event, TerminalEvent):
                    terminal = event
                yield event
                if not synced:
                    # 投影随这次 sync 提交：会话列表在模型第一次响应之前就显示 running。
                    synced = True
                    await self._writer.sync()
        except BaseException as exc:
            if not isinstance(exc, asyncio.CancelledError | GeneratorExit):
                failure = exc
            raise
        finally:
            self._running = False
            if started:
                ended = _run_ended(run_id, terminal, failure=failure)
                self._writer.write(ended)  # run.ended 一定写入
                await self._writer.sync()
                logger.info("Ended run session_id={} run_id={} status={}", self.id, run_id, ended.status)

    def _prepare_stream(self, user_input: UserInput | None, run_id: str | None) -> str:
        if run_id is not None and not valid_id(run_id):
            raise ValueError("Invalid run id")
        if self.busy:
            raise RunBusyError()
        if user_input is not None:
            self._agent.validate_input(user_input)
        elif not self._agent.queue.has_pending():
            raise ValueError("Nothing to run: no input and the queue is empty")
        return run_id if run_id is not None else uuid4().hex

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
        """从队列移除全部 steer 与 follow_up；任务完成通知保留。"""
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

        模型或请求设置变化时，Agent 从下一次运行起使用新值，运行中也可以调用。

        Raises:
            ModelConfigError: model 无法解析；不写记录、不改变 Agent。
            InvalidParameterError: title 为空或超过 80 个字符。
        """
        async with self._update_lock:
            changes: dict[str, object] = {
                key: value
                for key, value in (("model", model), ("model_settings", model_settings), ("title", title))
                if value is not None
            }
            try:
                params = SessionParams.model_validate({**self.params.model_dump(), **changes})
            except ValidationError as exc:
                raise InvalidParameterError(f"Invalid session parameters: {exc.errors()[0]['msg']}") from exc
            if params == self.params:
                return params
            resolver = self.runtime.model_resolver
            change_model = (params.model, params.model_settings) != (self.params.model, self.params.model_settings)
            if change_model:
                await resolver.resolve(params.model)
            self._writer.write(SessionUpdatedData(**params.model_dump()))
            if change_model:
                self._agent.select_model(params.model, _overrides(params.model_settings))
            self.params = params
            await self._writer.sync()
            logger.info("Updated session_id={} model={} title={}", self.id, params.model, params.title)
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
        except Exception:  # noqa: BLE001  # 关闭阶段需隔离异常以确保后续资源继续清理
            logger.exception("Closing the background tasks of session {} failed", self.id)
        try:
            await self._environment.aclose()
        except Exception:  # noqa: BLE001  # 关闭阶段需隔离异常以确保 writer 仍被关闭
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
        self._notify(record_of(self._take(), message))

    def append_compaction(self, checkpoint: Checkpoint) -> None:
        self._inner.append_compaction(checkpoint)
        self._notify(record_of(self._take(), checkpoint))

    def append_prune(self, before: int) -> None:
        self._inner.append_prune(before)
        self._notify(record_of(self._take(), PruneData(before=before)))

    def write(self, data: WriterData) -> None:
        self._inner.write(data)
        self._notify(record_of(self._take(), data))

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
        except Exception:  # noqa: BLE001  # 观察者异常隔离，避免中断会话写入
            logger.exception("Session observer failed on record {}", record.seq)


def _require_model(definition: AgentDefinition) -> str:
    if definition.model is None:
        raise InvalidParameterError("Agent definition must specify a model")
    return definition.model


def _require_header(records: Sequence[SessionRecord]) -> SessionHeader:
    if not records or not isinstance(records[0], HeaderRecord):
        raise SessionInvalidError("Session record 0 must be a header")
    return records[0].data


def _last_checkpoint(records: Sequence[SessionRecord]) -> Checkpoint | None:
    return next((r.data for r in reversed(records) if isinstance(r, CompactionRecord)), None)


def _overrides(settings: SessionModelSettings) -> dict[str, Any]:
    """会话提供的推理强度覆盖。"""
    return {"reasoning_effort": settings.reasoning_effort} if settings.reasoning_effort is not None else {}


def _run_ended(run_id: str, terminal: TerminalEvent | None, *, failure: BaseException | None = None) -> RunEndedData:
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
            if failure is not None:
                if isinstance(failure, ElloError):
                    return RunEndedData(
                        run_id=run_id,
                        at=at,
                        status="failed",
                        error_code=failure.code,
                        error_message=failure.message,
                    )
                return RunEndedData(run_id=run_id, at=at, status="failed")
            return RunEndedData(run_id=run_id, at=at, status="cancelled")


async def _rollback_create(
    store: SessionStore, writer: SessionWriter | None, session_id: str | None, environment: Environment
) -> None:
    if writer is not None:
        try:
            if isinstance(writer, JsonlWriter | MemoryWriter):
                writer.release()
            else:
                await writer.close()
        except Exception:  # noqa: BLE001  # 回滚阶段隔离单步失败，继续释放其余资源
            logger.exception("Failed to release writer during create rollback for session_id={}", session_id)
    if session_id is not None:
        try:
            await store.delete(session_id)
        except Exception:  # noqa: BLE001  # 回滚阶段隔离单步失败，继续释放其余资源
            logger.exception("Failed to delete session during create rollback for session_id={}", session_id)
    try:
        await environment.aclose()
    except Exception:  # noqa: BLE001  # 回滚阶段隔离单步失败，避免掩盖原始创建异常
        logger.exception("Failed to close environment during create rollback for session_id={}", session_id)


async def _rollback_resume(writer: SessionWriter, environment: Environment | None, session_id: str) -> None:
    if environment is not None:
        try:
            await environment.aclose()
        except Exception:  # noqa: BLE001  # 回滚阶段隔离单步失败，确保 writer 仍释放
            logger.exception("Failed to close environment during resume rollback for session_id={}", session_id)
    try:
        await writer.close()
    except Exception:  # noqa: BLE001  # 回滚阶段隔离单步失败，避免掩盖原始恢复异常
        logger.exception("Failed to close writer during resume rollback for session_id={}", session_id)
