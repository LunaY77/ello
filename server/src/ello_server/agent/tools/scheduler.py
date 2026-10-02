"""ToolCall 的唯一执行边界：校验参数、调度执行、提交后台任务，并为每个调用生成配对结果。"""

import asyncio
from collections.abc import Iterable, Iterator, Sequence
from dataclasses import replace
from uuid import uuid4

from loguru import logger
from pydantic import BaseModel, ValidationError
from pydantic_ai.messages import ModelRequest, RetryPromptPart, ToolCallPart, ToolReturnPart

from ello_server.agent.events import Emit, ToolCalled, ToolFinished
from ello_server.agent.queue import SteerQueue
from ello_server.agent.tasks import TaskExecutor, TaskResult
from ello_server.errors import ElloError, InternalError, RunCancelledError, ToolError, ToolTimeoutError

from .base import AnyTool, TaskAccepted, ToolContext
from .registry import ToolRegistry

type ToolResultPart = ToolReturnPart | RetryPromptPart


def failed_result(call: ToolCallPart, error: ElloError) -> ToolReturnPart:
    """与调用配对的失败结果，携带稳定错误码和安全文案。"""
    return ToolReturnPart(
        call.tool_name,
        {"code": error.code.value, "message": error.message},
        call.tool_call_id,
        outcome="failed",
    )


class ToolRound:
    """一个 ModelResponse 中全部工具调用的结果。

    无论执行成功、失败还是被取消，`to_request()` 都返回与调用一一配对的 ModelRequest，
    历史中因此不会出现未配对的 ToolCallPart。
    """

    def __init__(self, calls: Sequence[ToolCallPart]) -> None:
        self.calls = tuple(calls)
        self.fault: InternalError | None = None
        self._results: dict[str, ToolResultPart] = {}

    def settle(self, call: ToolCallPart, part: ToolResultPart) -> None:
        """记录一个调用的结果。"""
        self._results[call.tool_call_id] = part

    def results(self) -> list[ToolResultPart]:
        """按调用顺序返回结果；尚未完成的调用视为已取消。"""
        return [self._results.get(call.tool_call_id) or failed_result(call, RunCancelledError()) for call in self.calls]

    def to_request(self) -> ModelRequest:
        """承载全部结果的 ModelRequest。"""
        return ModelRequest(parts=self.results())


class ToolScheduler:
    """执行一轮工具调用：相邻的只读并发安全调用并发执行，其余按顺序串行。"""

    def __init__(self, tools: ToolRegistry, context: ToolContext, queue: SteerQueue) -> None:
        self._tools = tools
        self._context = context
        self._queue = queue
        self._cwd = context.environment.cwd if context.environment is not None else None

    async def run(self, tool_round: ToolRound, emit: Emit) -> None:
        """执行本轮全部调用，结果写入 tool_round。

        Raises:
            InternalError: 工具发生未知故障；其余调用的结果仍然保留。
            CancelledError: 运行被取消；未完成的调用由 ToolRound 补齐为已取消。
        """
        for batch in self._batches(tool_round.calls):
            async with asyncio.TaskGroup() as group:
                for call in batch:
                    group.create_task(self._settle(tool_round, call, emit))
        if tool_round.fault is not None:
            raise tool_round.fault

    def _batches(self, calls: Iterable[ToolCallPart]) -> Iterator[list[ToolCallPart]]:
        parallel: list[ToolCallPart] = []
        for call in calls:
            tool = self._tools.get(call.tool_name)
            if tool is not None and tool.parallel:
                parallel.append(call)
                continue
            if parallel:
                yield parallel
                parallel = []
            yield [call]
        if parallel:
            yield parallel

    async def _settle(self, tool_round: ToolRound, call: ToolCallPart, emit: Emit) -> None:
        emit(ToolCalled(part=call, display=self._tools.describe_call(call, self._cwd)))
        part = await self._execute(tool_round, call, replace(self._context, call_id=call.tool_call_id, emit=emit))
        tool_round.settle(call, part)
        emit(ToolFinished(part=part, summary=self._tools.describe_result(part)))

    async def _execute(self, tool_round: ToolRound, call: ToolCallPart, ctx: ToolContext) -> ToolResultPart:
        tool = self._tools.get(call.tool_name)
        if tool is None:
            available = ", ".join(self._tools.names()) or "none"
            return _retry(call, f"Unknown tool {call.tool_name!r}. Available tools: {available}")
        try:
            args = tool.args_type.model_validate_json(call.args_as_json_str())
        except ValidationError as exc:
            return _retry(call, exc)
        try:
            task_id = uuid4().hex
            if (executor := await tool.start(args, ctx, task_id)) is not None:
                return self._submit(executor, task_id, call)
            return await self._call(tool, args, call, ctx)
        except ToolError as exc:
            return failed_result(call, exc)
        except Exception as exc:
            logger.exception("Tool {} failed unexpectedly", call.tool_name)
            tool_round.fault = tool_round.fault or InternalError(exc)
            return failed_result(call, InternalError())

    async def _call(self, tool: AnyTool, args: BaseModel, call: ToolCallPart, ctx: ToolContext) -> ToolReturnPart:
        deadline = asyncio.timeout(tool.timeout)
        try:
            async with deadline:
                output = await tool.call(args, ctx)
        except TimeoutError:
            if deadline.expired():
                raise ToolTimeoutError() from None
            raise
        content, metadata = tool.to_content(output), tool.metadata(output)
        return ToolReturnPart(call.tool_name, content, call.tool_call_id, metadata=metadata)

    def _submit(self, executor: TaskExecutor, task_id: str, call: ToolCallPart) -> ToolReturnPart:
        ref = self._context.task_registry.submit(
            executor, owner_agent_id=self._context.agent_id, task_id=task_id, on_complete=self._task_finished
        )
        accepted = TaskAccepted(task_id=ref.task_id).model_dump(mode="json")
        return ToolReturnPart(call.tool_name, accepted, call.tool_call_id, metadata=accepted)

    def _task_finished(self, result: TaskResult) -> None:
        summary = f"Background task {result.ref.task_id} {result.status.value}"
        self._queue.task_completion(result.ref.task_id, f"{summary}: {result.content}" if result.content else summary)


def _retry(call: ToolCallPart, error: str | ValidationError) -> RetryPromptPart:
    content = error if isinstance(error, str) else error.errors(include_url=False, include_context=False)
    return RetryPromptPart(content, tool_name=call.tool_name, tool_call_id=call.tool_call_id)
