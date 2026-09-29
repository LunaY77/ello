"""把运行事件渲染为终端输出：stdout 只有模型回答的文本，其余进度写到 stderr。"""

import os
import re
from pathlib import Path
from typing import TextIO

from pydantic_ai.messages import (
    PartDeltaEvent,
    PartStartEvent,
    RetryPromptPart,
    TextPart,
    TextPartDelta,
    ThinkingPart,
    ToolCallPart,
    ToolReturnPart,
)

from ello_server.agent.events import (
    AgentEvent,
    CompactionFailed,
    CompactionStarted,
    ContextCompacted,
    ModelRetrying,
    ModelStream,
    RunCancelled,
    RunCompleted,
    RunFailed,
    ToolCalled,
    ToolFinished,
)
from ello_server.agent.tools.builtin.files import display_path
from ello_server.protocol import run_message

MAX_LABEL = 100
# 每个工具最有辨识度的参数。
_KEY_ARGS = {"read": "file_path", "write": "file_path", "edit": "file_path", "glob": "pattern", "grep": "pattern"}
_EXIT_CODE = re.compile(r"\[exit code: (\d+)\]\s*\Z")
_NUMBERED_LINE = re.compile(r"^ *\d+\t", re.MULTILINE)


class HumanRenderer:
    """人类可读输出：模型文本流式写到 stdout，工具、重试、压缩和结束摘要写到 stderr。"""

    def __init__(self, stdout: TextIO, stderr: TextIO, cwd: Path) -> None:
        self._out = stdout
        self._err = stderr
        self._cwd = cwd
        self._text_open = False

    def render(self, event: AgentEvent) -> None:
        """输出一个事件。"""
        match event:
            case ModelStream(event=PartStartEvent(part=TextPart(content=text))):
                self._text(text)
            case ModelStream(event=PartDeltaEvent(delta=TextPartDelta(content_delta=text))):
                self._text(text)
            case ModelStream(event=PartStartEvent(part=ThinkingPart())):
                self._note("[thinking]")
            case ModelRetrying(attempt=attempt, delay=delay, error=error):
                self._note(f"[retrying in {delay:.1f}s (attempt {attempt}): {error.code.value} {error.message}]")
            case ToolCalled(part=part):
                self._note(f"● {tool_label(part, self._cwd)}")
            case ToolFinished(part=part):
                self._note(f"  ⎿ {result_summary(part)}")
            case CompactionStarted(trigger=trigger):
                self._note(f"[compacting context ({trigger})]")
            case ContextCompacted(tokens_before=before, tokens_after=after):
                self._note(f"[context compacted: {before} → {after} tokens]")
            case CompactionFailed(error=error, disabled=disabled):
                suffix = "; auto compaction disabled" if disabled else ""
                self._note(f"[compaction failed: {error.code.value} {error.message}{suffix}]")
            case RunFailed(error=error):
                self._note(f"error {error.code.value}: {error.message}")
            case RunCancelled():
                self._note("[cancelled]")
            case _:
                pass

    def finish(self, session_id: str, terminal: AgentEvent | None) -> None:
        """结束时输出会话摘要行。"""
        if self._text_open:
            self._out.write("\n")
            self._out.flush()
            self._text_open = False
        if isinstance(terminal, RunCompleted):
            result = terminal.result
            usage = f"{result.usage.input_tokens}/{result.usage.output_tokens} tokens"
            self._err.write(f"session {session_id} · {result.turns} turns · {usage}\n")
        else:
            self._err.write(f"session {session_id}\n")
        self._err.flush()

    def _text(self, text: str) -> None:
        self._out.write(text)
        self._out.flush()
        self._text_open = not text.endswith("\n") if text else self._text_open

    def _note(self, line: str) -> None:
        if self._text_open:
            # 进度行单独成行，不接在未结束的回答文本后面。
            self._err.write("\n")
        self._err.write(line + "\n")
        self._err.flush()


class JsonRenderer:
    """每个事件一行 JSON，复用协议的事件编码；结束摘要写到 stderr。"""

    def __init__(self, stdout: TextIO, stderr: TextIO, agent_name: str) -> None:
        self._out = stdout
        self._err = stderr
        self._agent_name = agent_name

    def render(self, event: AgentEvent) -> None:
        """输出一个事件。"""
        self._out.write(run_message(event, self._agent_name).model_dump_json() + "\n")
        self._out.flush()

    def finish(self, session_id: str, terminal: AgentEvent | None) -> None:
        """结束时在 stderr 输出会话 ID。"""
        self._err.write(f"session {session_id}\n")
        self._err.flush()


type Renderer = HumanRenderer | JsonRenderer


def tool_label(part: ToolCallPart, cwd: Path) -> str:
    """工具调用的一行标签：工具名加最有辨识度的一项参数；文件路径按工具输出的约定显示。"""
    args = part.args_as_dict()
    key = _KEY_ARGS.get(part.tool_name, "command" if part.tool_name == "bash" else None)
    value = args.get(key) if key else next((v for v in args.values() if isinstance(v, str)), None)
    if key == "file_path" and isinstance(value, str):
        value = display_path(Path(os.path.normpath(cwd / value)), cwd)
    label = f"{part.tool_name} {' '.join(str(value).split())}" if value else part.tool_name
    return label if len(label) <= MAX_LABEL else label[: MAX_LABEL - 1] + "…"


def result_summary(part: ToolReturnPart | RetryPromptPart) -> str:
    """工具结果的一行摘要。"""
    if isinstance(part, RetryPromptPart):
        return "invalid call, asked the model to retry"
    content = part.content
    if part.outcome == "failed":
        message = content.get("message") if isinstance(content, dict) else content
        return f"failed: {message}"
    text = part.model_response_str()
    if part.tool_name == "bash":
        match = _EXIT_CODE.search(text)
        return f"exit code {match[1] if match else 0}"
    if part.tool_name == "read":
        return f"{len(_NUMBERED_LINE.findall(text))} lines"
    first = text.splitlines()[0] if text else "(empty)"
    return first if len(first) <= MAX_LABEL else first[: MAX_LABEL - 1] + "…"
