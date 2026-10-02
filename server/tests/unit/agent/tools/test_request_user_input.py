"""request_user_input：参数与回答的校验、模型文本与展示、broker 的登记与取消。"""

import asyncio
from pathlib import Path

import pytest
from pydantic import ValidationError

from ello_server.agent.events import AgentEvent, UserInputRequested, UserInputResolved
from ello_server.agent.tasks import TaskRegistry
from ello_server.agent.tools import (
    FileReadState,
    ToolContext,
    UserInputBroker,
    UserInputRequest,
    UserInputResponse,
)
from ello_server.agent.tools.builtin import RequestUserInputTool, UserInputResult
from ello_server.errors import InvalidParameterError, RequestNotPendingError

REQUEST = UserInputRequest.model_validate(
    {
        "questions": [
            {
                "header": "Database",
                "question": "Which database?\nPick one.",
                "options": [{"label": "A"}, {"label": "B"}],
            },
            {
                "header": "Tables",
                "question": "Which tables?",
                "options": [{"label": "users"}, {"label": "orders"}],
                "multi_select": True,
            },
            {"header": "Name", "question": "Name the branch?"},
        ]
    }
)


@pytest.mark.parametrize(
    "questions",
    [
        [],
        [{"header": "h", "question": "q"}] * 4,
        [{"header": "h", "question": "q", "options": [{"label": str(i)} for i in range(5)]}],
        [{"header": "h", "question": "q", "options": [{"label": ""}]}],
        [{"header": "h", "question": "q", "options": [{"label": "x"}, {"label": "x"}]}],
        [{"header": "", "question": "q"}],
    ],
)
def test_illegal_parameters_are_rejected(questions: list[object]) -> None:
    with pytest.raises(ValidationError):
        UserInputRequest.model_validate({"questions": questions})


@pytest.mark.parametrize(
    ("answers", "message"),
    [
        ([["A"], ["users"]], "Expected 3 answers, got 2"),
        ([["A", "B"], ["users"], ["x"]], "Question 1 takes exactly one answer"),
        ([["A"], ["users"], ["x", "y"]], "Question 3 takes exactly one answer"),
        ([["A"], [], ["x"]], "Question 2: answers must be non-empty and distinct"),
        ([["A"], ["users", "users"], ["x"]], "Question 2: answers must be non-empty and distinct"),
        ([["A"], ["users", "one", "two"], ["x"]], "Question 2 takes at most one typed answer besides the options"),
    ],
)
def test_illegal_answers_name_the_question(answers: list[list[str]], message: str) -> None:
    with pytest.raises(InvalidParameterError, match=message):
        REQUEST.validate_response(UserInputResponse(answers=answers))


def test_typed_answers_and_several_options_are_accepted() -> None:
    REQUEST.validate_response(UserInputResponse(answers=[["something else"], ["users", "orders", "audit"], ["x"]]))


def test_model_text_display_and_summary() -> None:
    tool = RequestUserInputTool()
    output = UserInputResult(answers=[["A"], ["users", "orders"], ["feature/x"]], questions=REQUEST.questions)
    assert tool.to_content(output) == (
        "The user answered your questions:\n"
        "1. [Database] Which database?\nPick one.\n   Answer: A\n"
        "2. [Tables] Which tables?\n   Answer: users, orders\n"
        "3. [Name] Name the branch?\n   Answer: feature/x\n"
        "Continue the task with these answers."
    )
    assert tool.metadata(output) == {"answers": [["A"], ["users", "orders"], ["feature/x"]]}
    display = tool.display(REQUEST, Path("/"))
    assert (display.title, display.summary) == ("Question", "Which database? (+2 more)")
    assert tool.result_summary(output) == "A; users, orders; feature/x"
    long = UserInputResult(answers=[["x" * 100]])
    assert len(tool.result_summary(long)) == 80 and tool.result_summary(long).endswith("…")


async def test_calling_outside_an_agent_is_a_programming_error() -> None:
    ctx = ToolContext("agent", TaskRegistry(), FileReadState())
    with pytest.raises(RuntimeError):
        await RequestUserInputTool().call(REQUEST, ctx)


async def test_broker_answers_once_and_cancels_with_an_event() -> None:
    broker = UserInputBroker()
    events: list[AgentEvent] = []
    with pytest.raises(RequestNotPendingError):
        broker.respond("missing", UserInputResponse(answers=[["A"]]))

    waiting = asyncio.create_task(broker.ask("q1", REQUEST, events.append))
    await asyncio.sleep(0)
    assert isinstance(events[0], UserInputRequested) and events[0].request_id == "q1"
    with pytest.raises(InvalidParameterError):
        broker.respond("q1", UserInputResponse(answers=[["A"]]))
    answer = UserInputResponse(answers=[["A"], ["users"], ["x"]])
    broker.respond("q1", answer)
    assert await waiting == answer
    assert events[-1] == UserInputResolved(request_id="q1", outcome="answered", response=answer)
    with pytest.raises(RequestNotPendingError):
        broker.respond("q1", answer)

    cancelled = asyncio.create_task(broker.ask("q2", REQUEST, events.append))
    await asyncio.sleep(0)
    cancelled.cancel()
    with pytest.raises(asyncio.CancelledError):
        await cancelled
    assert events[-1] == UserInputResolved(request_id="q2", outcome="cancelled")
    with pytest.raises(RequestNotPendingError):
        broker.respond("q2", answer)
