"""工具调用的唯一执行边界：校验参数、调度执行、提交后台任务，并为每个调用生成配对的 tool 消息。"""

import asyncio
import json
from collections.abc import Awaitable, Callable, Iterable, Iterator, Sequence
from dataclasses import replace
from uuid import uuid4

from loguru import logger
from pydantic import BaseModel, ValidationError

from ello_agent.errors import ElloError, InternalError, RunCancelledError, ToolError, ToolTimeoutError
from ello_agent.events import Emit, ToolCalled, ToolFinished
from ello_agent.messages import FunctionCallItem, JsonObject, Message
from ello_agent.queue import SteerQueue
from ello_agent.tasks import TaskExecutor, TaskResult, TaskStatus

from .base import AnyTool, TaskAccepted, ToolContext
from .registry import ToolRegistry, call_arguments

type ToolGate = Callable[[JsonObject, ToolContext], Awaitable[Message | None]]

RETRY_SUFFIX = "Fix the errors and try again."


def failed_result(call: FunctionCallItem, error: ElloError) -> Message:
    """与调用配对的失败结果：模型看到错误文案，metadata 携带稳定错误码。"""
    return Message.tool(
        call.call_id,
        f"Error ({error.code.value}): {error.message}",
        outcome="failed",
        metadata={"code": error.code.value, "message": error.message},
    )


def retry_result(call: FunctionCallItem, error: str | ValidationError) -> Message:
    """调用本身不合法（未知工具、参数校验失败）：请模型修正后重试。"""
    if isinstance(error, str):
        description = error
    else:
        errors = error.errors(include_url=False, include_context=False)
        plural = "" if len(errors) == 1 else "s"
        description = f"{len(errors)} validation error{plural}:\n```json\n{json.dumps(errors, indent=2)}\n```"
    return Message.tool(call.call_id, f"{description}\n\n{RETRY_SUFFIX}", outcome="retry")


class ToolRound:
    """一条 assistant 消息中全部工具调用的结果。

    无论执行成功、失败还是被取消，`results()` 都返回与调用一一配对的 tool 消息，
    历史中因此不会出现未配对的工具调用。
    """

    def __init__(self, calls: Sequence[FunctionCallItem | JsonObject]) -> None:
        self.calls: tuple[FunctionCallItem, ...] = tuple(
            c if isinstance(c, FunctionCallItem) else FunctionCallItem.model_validate(c) for c in calls
        )
        self.fault: InternalError | None = None
        self._results: dict[str, Message] = {}

    def settle(self, call: FunctionCallItem, result: Message) -> None:
        """记录一个调用的结果。"""
        self._results[call.call_id] = result

    def results(self) -> list[Message]:
        """按调用顺序返回结果；尚未完成的调用视为已取消。"""
        return [self._results.get(call.call_id) or failed_result(call, RunCancelledError()) for call in self.calls]


_MAX_CONCURRENT_READS = 8


class ToolScheduler:
    """执行一轮工具调用：相邻的只读并发安全调用受有界信号量并发执行，其余按顺序串行。"""

    def __init__(
        self,
        tools: ToolRegistry,
        context: ToolContext,
        queue: SteerQueue,
        gate: ToolGate | None = None,
        *,
        max_concurrent_reads: int = _MAX_CONCURRENT_READS,
    ) -> None:
        self._gate = gate
        self._tools = tools
        self._context = context
        self._queue = queue
        self._cwd = context.environment.cwd if context.environment is not None else None
        self._read_semaphore = asyncio.Semaphore(max(1, max_concurrent_reads))

    async def run(self, tool_round: ToolRound, emit: Emit) -> None:
        """执行本轮全部调用，结果写入 tool_round。

        Raises:
            InternalError: 工具发生未知故障；其余调用的结果仍然保留。
            CancelledError: 运行被取消；未完成的调用由 ToolRound 补齐为已取消。
        """
        for batch in self._batches(tool_round.calls):
            if len(batch) == 1:
                await self._settle(tool_round, batch[0], emit)
                continue
            async with asyncio.TaskGroup() as group:
                for call in batch:
                    group.create_task(self._settle_bounded(tool_round, call, emit))
        if tool_round.fault is not None:
            raise tool_round.fault

    async def _settle_bounded(self, tool_round: ToolRound, call: FunctionCallItem, emit: Emit) -> None:
        async with self._read_semaphore:
            await self._settle(tool_round, call, emit)

    def _batches(self, calls: Iterable[FunctionCallItem]) -> Iterator[list[FunctionCallItem]]:
        parallel: list[FunctionCallItem] = []
        for call in calls:
            tool = self._tools.get(call.name)
            if tool is not None and tool.parallel:
                parallel.append(call)
                continue
            if parallel:
                yield parallel
                parallel = []
            yield [call]
        if parallel:
            yield parallel

    async def _settle(self, tool_round: ToolRound, call: FunctionCallItem, emit: Emit) -> None:
        emit(ToolCalled(call=call, display=self._tools.describe_call(call, self._cwd)))
        result = await self._execute(tool_round, call, replace(self._context, call_id=call.call_id))
        tool_round.settle(call, result)
        emit(ToolFinished(result=result, summary=self._tools.describe_result(call.name, result)))

    async def _execute(self, tool_round: ToolRound, call: FunctionCallItem, ctx: ToolContext) -> Message:
        name = call.name
        tool = self._tools.get(name)
        if tool is None:
            logger.debug("Unknown tool call name={} call_id={}", name, call.call_id)
            available = ", ".join(self._tools.names()) or "none"
            return retry_result(call, f"Unknown tool {name!r}. Available tools: {available}")
        try:
            args = tool.args_type.model_validate_json(call_arguments(call))
        except ValidationError as exc:
            logger.debug("Invalid arguments for tool {} call_id={}: {}", name, call.call_id, exc)
            return retry_result(call, exc)
        try:
            if self._gate is not None:
                original_args_json = args.model_dump_json(exclude_unset=True, by_alias=True)
                normalized_call: JsonObject = {
                    **call.model_dump(mode="json"),
                    "arguments": original_args_json,
                }
                if (result := await self._gate(normalized_call, ctx)) is not None:
                    return result
                updated_args_json = normalized_call.get("arguments")
                if isinstance(updated_args_json, str) and updated_args_json != original_args_json:
                    args = tool.args_type.model_validate_json(updated_args_json)
            task_id = uuid4().hex
            if (executor := await tool.start(args, ctx, task_id)) is not None:
                return self._submit(executor, task_id, call, kind=tool.task_kind)
            return await self._call(tool, args, call, ctx)
        except ToolError as exc:
            logger.debug("Tool {} failed with {}: {}", name, exc.code.value, exc.message)
            return failed_result(call, exc)
        except Exception as exc:  # noqa: BLE001  # 工具调度边界统一捕获未知异常并转化为内部故障
            logger.exception("Tool {} failed unexpectedly", name)
            tool_round.fault = tool_round.fault or InternalError(exc)
            return failed_result(call, InternalError())

    async def _call(self, tool: AnyTool, args: BaseModel, call: FunctionCallItem, ctx: ToolContext) -> Message:
        deadline = asyncio.timeout(tool.timeout)
        try:
            async with deadline:
                output = await tool.call(args, ctx)
        except TimeoutError as exc:
            if deadline.expired():
                logger.warning("Tool {} timed out after {}s", tool.name, tool.timeout)
                raise ToolTimeoutError() from exc
            raise
        return Message.tool(call.call_id, tool.to_content(output), metadata=tool.metadata(output))

    def _submit(
        self,
        executor: TaskExecutor,
        task_id: str,
        call: FunctionCallItem,
        *,
        kind: str = "tool",
    ) -> Message:
        task_kind = "agent" if kind == "agent" else "tool"
        ref = self._context.task_registry.submit(
            executor,
            owner_agent_id=self._context.agent_id,
            kind=task_kind,
            task_id=task_id,
            on_complete=self._task_finished,
        )
        logger.debug("Submitted background tool {} task_id={}", call.name, ref.task_id)
        accepted = TaskAccepted(task_id=ref.task_id)
        return Message.tool(call.call_id, accepted.model_dump_json(), metadata=accepted.model_dump(mode="json"))

    def _task_finished(self, result: TaskResult) -> None:
        if result.status == TaskStatus.CANCELLED and self._context.shells.has(result.ref.task_id):
            process = self._context.shells.process(result.ref.task_id)
            try:
                asyncio.get_running_loop().create_task(process.kill())
            except RuntimeError:
                logger.warning("No running loop to kill cancelled shell task {}", result.ref.task_id)
        summary = f"Background task {result.ref.task_id} {result.status.value}"
        self._queue.task_completion(result.ref.task_id, f"{summary}: {result.content}" if result.content else summary)
