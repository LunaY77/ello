"""把运行事件渲染为终端输出：stdout 只有模型回答的文本，其余进度写到 stderr。"""

from typing import TextIO

from pydantic_ai.messages import (
    PartDeltaEvent,
    PartStartEvent,
    RetryPromptPart,
    TextPart,
    TextPartDelta,
    ThinkingPart,
)

from ello_server.agent import ToolDisplay
from ello_server.agent.events import (
    AgentEvent,
    CompactionFailed,
    CompactionStarted,
    ContextCompacted,
    ContextPruned,
    ModelRetrying,
    ModelStream,
    RunCancelled,
    RunCompleted,
    RunFailed,
    ToolCalled,
    ToolFinished,
)
from ello_server.protocol import run_message

MAX_LABEL = 100


class HumanRenderer:
    """人类可读输出：模型文本流式写到 stdout，工具、重试、压缩和结束摘要写到 stderr。"""

    def __init__(self, stdout: TextIO, stderr: TextIO) -> None:
        self._out = stdout
        self._err = stderr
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
            case ToolCalled(display=display):
                self._note(f"● {tool_label(display)}")
            case ToolFinished():
                self._note(f"  ⎿ {result_label(event)}")
            case ContextPruned(tokens_before=before, tokens_after=after, pruned=pruned):
                self._note(f"[pruned {pruned} old tool results ({before} → {after} tokens)]")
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


def tool_label(display: ToolDisplay) -> str:
    """工具调用的一行标签：标题加参数摘要，过长时截断。"""
    return _clip(f"{display.title} {display.summary}" if display.summary else display.title)


def result_label(event: ToolFinished) -> str:
    """工具结果的一行标签：成功时为结果摘要，失败时为错误文案。"""
    part = event.part
    if isinstance(part, RetryPromptPart):
        return "invalid call, asked the model to retry"
    if part.outcome == "failed":
        content = part.content
        return _clip(f"failed: {content.get('message') if isinstance(content, dict) else content}")
    return _clip(event.summary or "done")


def _clip(label: str) -> str:
    label = " ".join(label.split())
    return label if len(label) <= MAX_LABEL else label[: MAX_LABEL - 1] + "…"
