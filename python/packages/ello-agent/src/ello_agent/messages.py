"""Responses 原始 item、扩展结构化 ContentPart、会话元数据与无状态请求投影。"""

import json
import re
from collections.abc import Iterable, Sequence
from datetime import UTC, datetime
from typing import Annotated, Any, Literal, Self, cast

from pydantic import BaseModel, ConfigDict, Discriminator, Field, JsonValue, Tag, TypeAdapter

type JsonObject = dict[str, Any]
type ToolSpec = JsonObject
type ToolOutcome = Literal["success", "failed", "retry"]

RESERVED_V3_CONTENT_PART_TYPES: frozenset[str] = frozenset({"kb_context_ref", "highlight_anchor", "canvas_selection"})
"""为后续知识库与画布阶段冻结的 ContentPart 类型名；当前按未知类型保真透传并优雅降级渲染。"""

_BACKTICK_RUN_RE = re.compile(r"`+")
_WHITESPACE_RE = re.compile(r"\s+")


class _Model(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")


class _ExtraModel(BaseModel):
    model_config = ConfigDict(frozen=True, extra="allow")


class SourceCitation(_Model):
    """助手回答的可选来源引用条目。"""

    uri: str = Field(min_length=1)
    title: str = ""
    quote: str | None = None
    score: float | None = None
    metadata: JsonObject | None = None


class InputTextPart(_ExtraModel):
    """用户输入文本块。"""

    type: Literal["input_text"] = "input_text"
    text: str


class OutputTextPart(_ExtraModel):
    """模型输出文本块。"""

    type: Literal["output_text"] = "output_text"
    text: str
    annotations: list[JsonValue] = Field(default_factory=lambda: [])


class InputImagePart(_ExtraModel):
    """图片输入块。"""

    type: Literal["input_image"] = "input_image"
    image_url: str
    detail: Literal["low", "high", "auto"] | None = None


class RefusalPart(_ExtraModel):
    """模型拒答块。"""

    type: Literal["refusal"] = "refusal"
    refusal: str


class DesignAnnotationBatchPart(_ExtraModel):
    """Design Mode 批量页面批注结构化块。"""

    type: Literal["design_annotation_batch"] = "design_annotation_batch"
    page_url: str = ""
    page_title: str = ""
    browser_tab_id: str | None = None
    annotations: list[JsonObject] = Field(default_factory=lambda: [])
    images: list[str] = Field(default_factory=lambda: [])


class CodeCommentBatchPart(_ExtraModel):
    """代码审阅行级批注批量结构化块。"""

    type: Literal["code_comment_batch"] = "code_comment_batch"
    worktree_id: str | None = None
    commit_sha: str | None = None
    comments: list[JsonObject] = Field(default_factory=lambda: [])


class BrowserPageRefPart(_ExtraModel):
    """浏览器页面与 DOM/AX 快照引用块。"""

    type: Literal["browser_page_ref"] = "browser_page_ref"
    browser_tab_id: str = Field(min_length=1)
    url: str = Field(min_length=1)
    title: str = ""
    snapshot_id: str | None = None
    snapshot_text: str | None = None
    summary: str | None = None
    image_url: str | None = None


class ComputerSnapshotRefPart(_ExtraModel):
    """桌面窗口与无障碍树快照引用块。"""

    type: Literal["computer_snapshot_ref"] = "computer_snapshot_ref"
    snapshot_id: str = Field(min_length=1)
    app_bundle_id: str | None = None
    window_title: str = ""
    ax_tree: str | None = None
    summary: str | None = None
    image_url: str | None = None


class UnknownContentPart(_ExtraModel):
    """前向未知类型内容块：原样保留全部 JSON 字段，不阻断历史加载并支持降级渲染。"""

    type: str = Field(min_length=1)

    def raw_payload(self) -> JsonObject:
        """返回完整原始 JSON 载荷（含 type 及全部扩展字段）。"""
        return self.model_dump(mode="json")


_KNOWN_CONTENT_PART_TAGS: dict[str, str] = {
    "input_text": "input_text",
    "output_text": "output_text",
    "input_image": "input_image",
    "refusal": "refusal",
    "design_annotation_batch": "design_annotation_batch",
    "code_comment_batch": "code_comment_batch",
    "browser_page_ref": "browser_page_ref",
    "computer_snapshot_ref": "computer_snapshot_ref",
}

_STANDARD_PARTS = (InputTextPart, OutputTextPart, InputImagePart, RefusalPart)
_ALL_PART_CLASSES = (
    InputTextPart,
    OutputTextPart,
    InputImagePart,
    RefusalPart,
    DesignAnnotationBatchPart,
    CodeCommentBatchPart,
    BrowserPageRefPart,
    ComputerSnapshotRefPart,
    UnknownContentPart,
)


def _content_part_discriminator(value: Any) -> str:
    if isinstance(value, dict):
        raw = cast("dict[str, Any]", value)
        kind = raw.get("type")
    else:
        kind = getattr(value, "type", None)
    if not isinstance(kind, str) or not kind:
        return "invalid"
    return _KNOWN_CONTENT_PART_TAGS.get(kind, "unknown")


type StructuredContentPart = (
    DesignAnnotationBatchPart | CodeCommentBatchPart | BrowserPageRefPart | ComputerSnapshotRefPart
)

type ContentPart = Annotated[
    Annotated[InputTextPart, Tag("input_text")]
    | Annotated[OutputTextPart, Tag("output_text")]
    | Annotated[InputImagePart, Tag("input_image")]
    | Annotated[RefusalPart, Tag("refusal")]
    | Annotated[DesignAnnotationBatchPart, Tag("design_annotation_batch")]
    | Annotated[CodeCommentBatchPart, Tag("code_comment_batch")]
    | Annotated[BrowserPageRefPart, Tag("browser_page_ref")]
    | Annotated[ComputerSnapshotRefPart, Tag("computer_snapshot_ref")]
    | Annotated[UnknownContentPart, Tag("unknown")],
    Discriminator(_content_part_discriminator),
]
type Content = str | list[ContentPart]

_CONTENT_PART_ADAPTER: TypeAdapter[ContentPart] = TypeAdapter(ContentPart)


class ReasoningSummaryPart(_ExtraModel):
    """推理摘要文本块。"""

    type: Literal["summary_text"] = "summary_text"
    text: str


class UserMessageItem(_ExtraModel):
    """用户消息 item。"""

    type: Literal["message"] = "message"
    role: Literal["user"] = "user"
    content: Content


class SystemMessageItem(_ExtraModel):
    """系统指令 item。"""

    type: Literal["message"] = "message"
    role: Literal["system"] = "system"
    content: str


class AssistantMessageItem(_ExtraModel):
    """助手消息 item。"""

    type: Literal["message"] = "message"
    role: Literal["assistant"] = "assistant"
    content: Content = Field(default_factory=lambda: [])


class ReasoningItem(_ExtraModel):
    """推理项，按档案可携带加密推理内容。"""

    type: Literal["reasoning"] = "reasoning"
    id: str | None = None
    summary: list[ReasoningSummaryPart] = Field(default_factory=lambda: [])
    encrypted_content: str | None = None


class FunctionCallItem(_ExtraModel):
    """模型发起的函数调用 item。"""

    type: Literal["function_call"] = "function_call"
    call_id: str
    name: str
    arguments: str = "{}"


class FunctionCallOutputItem(_ExtraModel):
    """工具执行结果 item。"""

    type: Literal["function_call_output"] = "function_call_output"
    call_id: str
    output: Content


def _item_discriminator(value: Any) -> str:
    if isinstance(value, dict):
        raw = cast("dict[str, Any]", value)
        kind = raw.get("type")
        return f"message:{raw.get('role')}" if kind == "message" else str(kind)
    kind = getattr(value, "type", None)
    return f"message:{getattr(value, 'role', None)}" if kind == "message" else str(kind)


type MessageItem = Annotated[
    Annotated[UserMessageItem, Tag("message:user")]
    | Annotated[SystemMessageItem, Tag("message:system")]
    | Annotated[AssistantMessageItem, Tag("message:assistant")]
    | Annotated[ReasoningItem, Tag("reasoning")]
    | Annotated[FunctionCallItem, Tag("function_call")]
    | Annotated[FunctionCallOutputItem, Tag("function_call_output")],
    Discriminator(_item_discriminator),
]


class ResponseUsage(_Model):
    """上游报告的本次请求用量。"""

    input_tokens: int = 0
    output_tokens: int = 0
    cached_tokens: int = 0
    cache_write_tokens: int = 0
    reasoning_tokens: int = 0


class ItemMeta(_Model):
    """会话侧元数据，不发送给上游。"""

    at: datetime = Field(default_factory=lambda: datetime.now(UTC))
    run_id: str
    input_id: str | None = None
    event: JsonObject | None = None
    response_id: str | None = None
    model: str | None = None
    usage: ResponseUsage | None = None
    outcome: ToolOutcome | None = None
    metadata: JsonValue = None


class Message(_Model):
    """原始 item 与其会话元数据。"""

    item: MessageItem
    meta: ItemMeta

    @classmethod
    def user(
        cls, content: str | Sequence[ContentPart | JsonObject], *, input_id: str | None = None, run_id: str = ""
    ) -> Self:
        """以输入块构造用户消息。"""
        parts: Content = [text_part(content)] if isinstance(content, str) else [coerce_part(p) for p in content]
        return cls(
            item=UserMessageItem(content=parts),
            meta=ItemMeta(run_id=run_id, input_id=input_id),
        )

    @classmethod
    def system(cls, text: str) -> Self:
        """请求构建时产生的系统指令，不写入会话。"""
        return cls(item=SystemMessageItem(content=text), meta=ItemMeta(run_id=""))

    @classmethod
    def tool(
        cls,
        call_id: str,
        content: str | Sequence[ContentPart | JsonObject],
        *,
        outcome: ToolOutcome = "success",
        metadata: JsonValue = None,
        run_id: str = "",
    ) -> Self:
        """一个工具结果。"""
        output: Content = content if isinstance(content, str) else [coerce_part(p) for p in content]
        return cls(
            item=FunctionCallOutputItem(call_id=call_id, output=output),
            meta=ItemMeta(outcome=outcome, metadata=metadata, run_id=run_id),
        )

    @property
    def role(self) -> str:
        """item 在对话中的参与方。"""
        match self.item:
            case UserMessageItem() | SystemMessageItem() | AssistantMessageItem():
                return self.item.role
            case FunctionCallOutputItem():
                return "tool"
            case _:
                return "assistant"

    @property
    def content(self) -> Content | None:
        """消息正文或工具输出；推理与函数调用 item 返回 None。"""
        match self.item:
            case FunctionCallOutputItem(output=output):
                return output
            case (
                UserMessageItem(content=content)
                | SystemMessageItem(content=content)
                | AssistantMessageItem(content=content)
            ):
                return content
            case _:
                return None

    @property
    def text(self) -> str:
        """提取消息中的纯文本内容。"""
        return content_text(self.content)

    @property
    def tool_calls(self) -> list[FunctionCallItem]:
        """该消息携带的工具调用列表。"""
        return [self.item] if isinstance(self.item, FunctionCallItem) else []

    @property
    def tool_call_id(self) -> str | None:
        """工具结果消息对应的调用 ID。"""
        return self.item.call_id if isinstance(self.item, FunctionCallOutputItem) else None

    def with_content(self, content: str | Sequence[ContentPart | JsonObject]) -> Self:
        """生成请求视图中的内容替换。"""
        normalized: Content = content if isinstance(content, str) else [coerce_part(p) for p in content]
        match self.item:
            case FunctionCallOutputItem():
                updated = self.item.model_copy(update={"output": normalized})
            case UserMessageItem() | AssistantMessageItem():
                updated = self.item.model_copy(update={"content": normalized})
            case SystemMessageItem():
                updated = self.item.model_copy(
                    update={"content": normalized if isinstance(normalized, str) else content_text(normalized)}
                )
            case _:
                return self
        return self.model_copy(update={"item": updated})

    @property
    def at(self) -> datetime:
        return self.meta.at

    @property
    def usage(self) -> ResponseUsage | None:
        return self.meta.usage

    @property
    def metadata(self) -> JsonValue:
        return self.meta.metadata

    @property
    def outcome(self) -> ToolOutcome | None:
        return self.meta.outcome

    @property
    def model(self) -> str | None:
        return self.meta.model

    @property
    def input_id(self) -> str | None:
        return self.meta.input_id


class UsageTotals(_Model):
    """累计请求、工具调用和 token 用量。"""

    requests: int = 0
    tool_calls: int = 0
    prompt_tokens: int = 0
    completion_tokens: int = 0
    cache_read_tokens: int = 0
    cache_write_tokens: int = 0

    def add(self, usage: ResponseUsage | None = None, *, requests: int = 0, tool_calls: int = 0) -> Self:
        """加上一次响应的用量与计数，返回新的累计。"""
        values = self.model_dump()
        values["requests"] += requests
        values["tool_calls"] += tool_calls
        if usage is not None:
            values["prompt_tokens"] += usage.input_tokens
            values["completion_tokens"] += usage.output_tokens
            values["cache_read_tokens"] += usage.cached_tokens
            values["cache_write_tokens"] += usage.cache_write_tokens
        return type(self)(**values)

    def merge(self, other: "UsageTotals") -> Self:
        """合并另一份累计用量（如子智能体回传账单），返回新的累计对象。"""
        return type(self)(
            requests=self.requests + other.requests,
            tool_calls=self.tool_calls + other.tool_calls,
            prompt_tokens=self.prompt_tokens + other.prompt_tokens,
            completion_tokens=self.completion_tokens + other.completion_tokens,
            cache_read_tokens=self.cache_read_tokens + other.cache_read_tokens,
            cache_write_tokens=self.cache_write_tokens + other.cache_write_tokens,
        )

    def __add__(self, other: Self) -> Self:
        return type(self)(**{key: value + getattr(other, key) for key, value in self.model_dump().items()})


def fenced_block(content: str, language: str = "") -> str:
    """用动态长度反引号包裹文本，彻底防止内容中的反引号逃逸代码块。"""
    longest = max((len(match.group(0)) for match in _BACKTICK_RUN_RE.finditer(content)), default=0)
    fence = "`" * max(3, longest + 1)
    body = content.rstrip("\n")
    return f"{fence}{language}\n{body}\n{fence}"


def _single_line(text: str) -> str:
    return _WHITESPACE_RE.sub(" ", text).strip()


def is_snapshot_part(part: object) -> bool:
    """判断内容块是否为携带重型快照体（DOM/AX 文本或截图）的浏览器或桌面快照引用。"""
    if isinstance(part, BrowserPageRefPart):
        return bool(part.snapshot_text or part.image_url)
    if isinstance(part, ComputerSnapshotRefPart):
        return bool(part.ax_tree or part.image_url)
    return False


def summarize_snapshot_part(part: BrowserPageRefPart | ComputerSnapshotRefPart) -> InputTextPart:
    """把历史轮次的浏览器/桌面快照压缩为单行摘要引用。"""
    if isinstance(part, BrowserPageRefPart):
        title = _single_line(part.title) or "(untitled)"
        summary = f" summary={_single_line(part.summary)}" if part.summary else ""
        snap = part.snapshot_id or "none"
        return InputTextPart(
            text=f"[Earlier browser snapshot pruned: tab={part.browser_tab_id} url={part.url} "
            f"title={title} snapshot={snap}{summary}]"
        )
    window = _single_line(part.window_title) or "(untitled)"
    app = _single_line(part.app_bundle_id or "unknown")
    summary = f" summary={_single_line(part.summary)}" if part.summary else ""
    return InputTextPart(
        text=f"[Earlier computer snapshot pruned: snapshot={part.snapshot_id} app={app} window={window}{summary}]"
    )


def _text_block(text: str, *, for_assistant: bool) -> ContentPart:
    return OutputTextPart(text=text) if for_assistant else InputTextPart(text=text)


def _image_or_ref(url: str, *, for_assistant: bool) -> ContentPart:
    if for_assistant:
        return OutputTextPart(text=f"[Image reference: {url}]")
    return InputImagePart(image_url=url)


def _render_design_batch(part: DesignAnnotationBatchPart, *, for_assistant: bool = False) -> list[ContentPart]:
    header = f"## Design Annotations ({len(part.annotations)})"
    meta_lines: list[str] = []
    if part.page_title or part.page_url:
        meta_lines.append(f"- Page: {part.page_title or part.page_url} ({part.page_url})".strip())
    if part.browser_tab_id:
        meta_lines.append(f"- Tab: `{part.browser_tab_id}`")
    sections: list[str] = [header, *meta_lines]
    for idx, annotation in enumerate(part.annotations, start=1):
        kind = str(annotation.get("kind", "change"))
        comment = str(annotation.get("comment", ""))
        anchor = annotation.get("anchor")
        selector = (
            cast("dict[str, Any]", anchor).get("selector") if isinstance(anchor, dict) else annotation.get("selector")
        )
        loc = f" selector={selector}" if selector else ""
        sections.append(f"### #{idx} [{kind}]{loc}")
        if comment:
            sections.append(fenced_block(comment, "text") if "\n" in comment or "`" in comment else comment)
        extra = {k: v for k, v in annotation.items() if k not in {"kind", "comment"}}
        if extra:
            sections.append(fenced_block(json.dumps(extra, ensure_ascii=False, indent=2), "json"))
    rendered: list[ContentPart] = [_text_block("\n\n".join(sections), for_assistant=for_assistant)]
    rendered.extend(_image_or_ref(url, for_assistant=for_assistant) for url in part.images)
    return rendered


def _render_code_comment_batch(part: CodeCommentBatchPart, *, for_assistant: bool = False) -> list[ContentPart]:
    header = f"## Code Review Comments ({len(part.comments)})"
    meta_lines: list[str] = []
    if part.worktree_id:
        meta_lines.append(f"- Worktree: `{part.worktree_id}`")
    if part.commit_sha:
        meta_lines.append(f"- Commit: `{part.commit_sha}`")
    sections: list[str] = [header, *meta_lines]
    for idx, comment in enumerate(part.comments, start=1):
        file_path = str(comment.get("file_path", "<unknown>"))
        start = comment.get("start_line")
        end = comment.get("end_line")
        line_range = f":{start}-{end}" if start is not None and end is not None else (f":{start}" if start else "")
        sections.append(f"### #{idx} {file_path}{line_range}")
        body = str(comment.get("body", ""))
        if body:
            sections.append(fenced_block(body, "text") if "\n" in body or "`" in body else body)
        snippet = comment.get("code_snippet")
        if isinstance(snippet, str) and snippet:
            sections.append(fenced_block(snippet))
    return [_text_block("\n\n".join(sections), for_assistant=for_assistant)]


def _render_browser_page_ref(part: BrowserPageRefPart, *, for_assistant: bool = False) -> list[ContentPart]:
    title = _single_line(part.title) or part.url
    lines = [f"## Browser Page Reference (`{part.browser_tab_id}`)", f"- Title: {title}", f"- URL: {part.url}"]
    if part.snapshot_id:
        lines.append(f"- Snapshot: `{part.snapshot_id}`")
    if part.summary:
        lines.append(f"- Summary: {_single_line(part.summary)}")
    sections = ["\n".join(lines)]
    if part.snapshot_text:
        sections.append(fenced_block(part.snapshot_text, "text"))
    rendered: list[ContentPart] = [_text_block("\n\n".join(sections), for_assistant=for_assistant)]
    if part.image_url:
        rendered.append(_image_or_ref(part.image_url, for_assistant=for_assistant))
    return rendered


def _render_computer_snapshot_ref(part: ComputerSnapshotRefPart, *, for_assistant: bool = False) -> list[ContentPart]:
    lines = [f"## Computer Snapshot Reference (`{part.snapshot_id}`)"]
    if part.app_bundle_id:
        lines.append(f"- App: `{part.app_bundle_id}`")
    if part.window_title:
        lines.append(f"- Window: {_single_line(part.window_title)}")
    if part.summary:
        lines.append(f"- Summary: {_single_line(part.summary)}")
    sections = ["\n".join(lines)]
    if part.ax_tree:
        sections.append(fenced_block(part.ax_tree, "text"))
    rendered: list[ContentPart] = [_text_block("\n\n".join(sections), for_assistant=for_assistant)]
    if part.image_url:
        rendered.append(_image_or_ref(part.image_url, for_assistant=for_assistant))
    return rendered


def _render_unknown_part(part: UnknownContentPart, *, for_assistant: bool = False) -> list[ContentPart]:
    payload = json.dumps(part.raw_payload(), ensure_ascii=False, indent=2)
    return [_text_block(f"[Context block: {part.type}]\n{fenced_block(payload, 'json')}", for_assistant=for_assistant)]


def render_content_part(part: ContentPart, *, for_assistant: bool = False) -> list[ContentPart]:
    """将扩展结构化块或未知前向块渲染为防逃逸 Markdown 与关联图片块；标准块原样返回。

    `for_assistant=True` 时输出 `output_text`，满足 Responses API 对助手消息内容块的协议约束。
    """
    match part:
        case InputTextPart() | OutputTextPart() | InputImagePart() | RefusalPart():
            return [part]
        case DesignAnnotationBatchPart():
            return _render_design_batch(part, for_assistant=for_assistant)
        case CodeCommentBatchPart():
            return _render_code_comment_batch(part, for_assistant=for_assistant)
        case BrowserPageRefPart():
            return _render_browser_page_ref(part, for_assistant=for_assistant)
        case ComputerSnapshotRefPart():
            return _render_computer_snapshot_ref(part, for_assistant=for_assistant)
        case UnknownContentPart():
            return _render_unknown_part(part, for_assistant=for_assistant)


def render_message_parts(message: Message) -> Message:
    """将消息中的结构化块与未知块按角色渲染为标准 Responses 内容块；仅含标准块时零拷贝返回原消息。"""
    content = message.content
    if not isinstance(content, list) or all(isinstance(part, _STANDARD_PARTS) for part in content):
        return message
    for_assistant = isinstance(message.item, AssistantMessageItem)
    rendered: list[ContentPart] = []
    for part in content:
        rendered.extend(render_content_part(part, for_assistant=for_assistant))
    return message.with_content(rendered)


def coerce_part(part: ContentPart | JsonObject) -> ContentPart:
    """规范化任意 ContentPart 对象或原始字典，保留前向未知类型的全部字段。"""
    if isinstance(part, _ALL_PART_CLASSES):
        return part
    return _CONTENT_PART_ADAPTER.validate_python(part)


def content_text(content: object) -> str:
    """按顺序拼接内容块中的文本。"""
    if isinstance(content, str):
        return content
    if not isinstance(content, list):
        return ""
    items = cast("list[Any]", content)
    texts: list[str] = []
    for part in items:
        if isinstance(part, (InputTextPart, OutputTextPart)):
            texts.append(part.text)
        elif isinstance(part, dict):
            raw = cast("dict[str, Any]", part)
            if raw.get("type") in ("output_text", "input_text") and isinstance(text := raw.get("text"), str):
                texts.append(text)
    return "\n\n".join(texts)


def is_image_part(part: object) -> bool:
    """判断内容块是否为图片输入。"""
    if isinstance(part, InputImagePart):
        return True
    if isinstance(part, dict):
        raw = cast("dict[str, Any]", part)
        return raw.get("type") == "input_image"
    return False


def image_url(part: ContentPart | JsonObject) -> str:
    """提取图片内容块的 URL。"""
    if isinstance(part, InputImagePart):
        return part.image_url
    if isinstance(part, dict):
        return str(part["image_url"])
    raise TypeError(f"Expected InputImagePart, got {type(part).__name__}")


def text_part(text: str) -> InputTextPart:
    """构造输入文本块。"""
    return InputTextPart(text=text)


def total_usage(messages: Iterable[Message]) -> UsageTotals:
    """汇总一组消息的请求、工具调用与 token 用量。"""
    totals = UsageTotals()
    for message in messages:
        if message.usage is not None:
            totals = totals.add(message.usage, requests=1)
        elif message.role == "tool" and message.outcome != "retry":
            totals = totals.add(tool_calls=1)
    return totals


def _sanitize_projected_message_item(dumped: JsonObject) -> JsonObject:
    raw_content = dumped.get("content")
    if not isinstance(raw_content, list):
        return dumped
    cleaned_parts: list[Any] = []
    for entry in cast("list[Any]", raw_content):
        if not isinstance(entry, dict):
            cleaned_parts.append(entry)
            continue
        part_dict = cast("JsonObject", entry)
        part_type = part_dict.get("type")
        if part_type == "input_image":
            img_block: JsonObject = {
                "type": "input_image",
                "image_url": part_dict.get("image_url", ""),
            }
            if part_dict.get("detail") in {"low", "high", "auto"}:
                img_block["detail"] = part_dict["detail"]
            cleaned_parts.append(img_block)
        elif part_type == "input_text":
            cleaned_parts.append({"type": "input_text", "text": part_dict.get("text", "")})
        elif part_type == "output_text":
            cleaned_parts.append(
                {
                    "type": "output_text",
                    "text": part_dict.get("text", ""),
                    "annotations": part_dict.get("annotations", []),
                }
            )
        elif part_type == "refusal":
            cleaned_parts.append({"type": "refusal", "refusal": part_dict.get("refusal", "")})
        else:
            cleaned_parts.append(part_dict)
    return {**dumped, "content": cleaned_parts}


def project(messages: Sequence[Message]) -> list[JsonObject]:
    """只在发送前渲染结构化块、剥离服务端字段与非标准前端元数据，并舍去没有后继输出的推理项。"""
    seen: set[str | None] = set()
    items: list[JsonObject] = []
    for raw_message in reversed(messages):
        message = render_message_parts(raw_message)
        item = message.item
        if isinstance(item, SystemMessageItem):
            continue
        if isinstance(item, ReasoningItem):
            if message.meta.response_id in seen:
                items.append(
                    item.model_dump(
                        mode="json", include={"type", "id", "summary", "encrypted_content"}, exclude_none=True
                    )
                )
        else:
            dumped = item.model_dump(mode="json", exclude={"id", "status"}, exclude_none=True)
            items.append(_sanitize_projected_message_item(dumped))
        if message.meta.response_id:
            seen.add(message.meta.response_id)
    return items[::-1]
