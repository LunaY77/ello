"""request_user_input 的问题与回答模型，以及一个 Agent 内挂起请求的登记 UserInputBroker。"""

import asyncio
from dataclasses import dataclass
from typing import Self

from pydantic import BaseModel, ConfigDict, Field, model_validator

from ello_server.agent.events import Emit, UserInputRequested, UserInputResolved
from ello_server.errors import InvalidParameterError, RequestNotPendingError


class _Model(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")


class UserInputOption(_Model):
    """一个选项；回答按 label 引用它。"""

    label: str = Field(min_length=1, description="Choice text shown to the user, 1-5 words")
    description: str = Field(default="", description="What choosing this means or its trade-off, one sentence")


class UserInputQuestion(_Model):
    """一道问题：选项为空时是文字题；选项题总是允许用户输入文字。"""

    header: str = Field(
        min_length=1,
        description='Very short topic label shown above the question, e.g. "Database" (at most 12 characters)',
    )
    question: str = Field(min_length=1, description="The full question, ending with a question mark")
    options: list[UserInputOption] = Field(
        default=[], max_length=4, description="2-4 choices; empty for a free-text question"
    )
    multi_select: bool = Field(default=False, description="Allow choosing more than one option")

    @model_validator(mode="after")
    def _distinct_labels(self) -> Self:
        labels = [option.label for option in self.options]
        if len(set(labels)) != len(labels):
            raise ValueError("option labels must be distinct within a question")
        return self


class UserInputResponse(_Model):
    """回答：与 questions 按下标对齐，每题一个或多个字符串（选项的 label，或用户输入的文字）。"""

    answers: list[list[str]]


class UserInputRequest(_Model):
    """request_user_input 的参数：一到三道问题。"""

    questions: list[UserInputQuestion] = Field(
        min_length=1, max_length=3, description="Questions to ask, answered in order"
    )

    def validate_response(self, response: UserInputResponse) -> None:
        """检查回答与问题对齐。

        Raises:
            InvalidParameterError: 回答与问题不对齐（A0004），文案中题号从 1 开始。
        """
        if len(response.answers) != len(self.questions):
            raise InvalidParameterError(f"Expected {len(self.questions)} answers, got {len(response.answers)}")
        for index, (question, answers) in enumerate(zip(self.questions, response.answers, strict=True), start=1):
            if not answers or any(not answer.strip() for answer in answers) or len(set(answers)) != len(answers):
                raise InvalidParameterError(f"Question {index}: answers must be non-empty and distinct")
            if (not question.multi_select or not question.options) and len(answers) != 1:
                raise InvalidParameterError(f"Question {index} takes exactly one answer")
            labels = {option.label for option in question.options}
            if sum(answer not in labels for answer in answers) > 1:
                raise InvalidParameterError(f"Question {index} takes at most one typed answer besides the options")


@dataclass
class _Pending:
    request: UserInputRequest
    future: asyncio.Future[UserInputResponse]
    emit: Emit


class UserInputBroker:
    """一个 Agent 中挂起的 request_user_input 请求；登记、等待、应答和取消都经过它。"""

    def __init__(self) -> None:
        self._pending: dict[str, _Pending] = {}

    async def ask(self, request_id: str, request: UserInputRequest, emit: Emit) -> UserInputResponse:
        """登记请求、发出 UserInputRequested，等待第一个有效回答。

        Raises:
            CancelledError: 等待中被取消；请求已注销并发出 UserInputResolved(outcome="cancelled")。
        """
        future: asyncio.Future[UserInputResponse] = asyncio.get_running_loop().create_future()
        self._pending[request_id] = _Pending(request, future, emit)
        emit(UserInputRequested(request_id=request_id, request=request))
        try:
            return await future
        except asyncio.CancelledError:
            # 条目已被 respond 取走时（回答与取消在同一轮事件循环中先后到达），answered 已经发布。
            if self._pending.pop(request_id, None) is not None:
                emit(UserInputResolved(request_id=request_id, outcome="cancelled"))
            raise

    def respond(self, request_id: str, response: UserInputResponse) -> None:
        """校验并交付回答；同步完成，返回时请求已解决。

        Raises:
            RequestNotPendingError: 没有该挂起请求（B2013）：从未存在、已被回答或已取消。
            InvalidParameterError: 回答与问题不对齐（A0004）；请求仍挂起。
        """
        entry = self._pending.get(request_id)
        if entry is None or entry.future.done():
            raise RequestNotPendingError()
        entry.request.validate_response(response)
        del self._pending[request_id]
        entry.future.set_result(response)
        entry.emit(UserInputResolved(request_id=request_id, outcome="answered", response=response))
