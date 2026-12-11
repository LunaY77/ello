"""Responses 模型端口、强类型流事件及连接池生命周期。"""

import threading
from collections import OrderedDict
from collections.abc import AsyncGenerator, Callable, Mapping, Sequence
from dataclasses import dataclass, field, replace
from types import TracebackType
from typing import Annotated, Any, Literal, Protocol, Self, cast

import httpx
from loguru import logger
from openai import AsyncOpenAI, DefaultAsyncHttpxClient, Omit, omit
from pydantic import BaseModel, ConfigDict, Discriminator, Field, Tag, TypeAdapter

from ello_agent.errors import ModelConfigError
from ello_agent.messages import ItemMeta, JsonObject, Message, MessageItem, ResponseUsage, project

from .retry import IncompleteResponseError

_MAX_POOLED_CLIENTS = 32
_HTTP_TIMEOUT = httpx.Timeout(connect=15.0, read=120.0, write=30.0, pool=15.0)


class _EventModel(BaseModel):
    model_config = ConfigDict(frozen=True, extra="allow")


class StreamUsage(_EventModel):
    """流事件中的用量快照。"""

    input_tokens: int = 0
    output_tokens: int = 0
    input_tokens_details: dict[str, Any] | None = None
    output_tokens_details: dict[str, Any] | None = None


class IncompleteDetails(_EventModel):
    """未完成响应的原因说明。"""

    reason: str | None = None


class StreamError(_EventModel):
    """流事件携带的上游错误详情。"""

    code: str | None = None
    type: str | None = None
    message: str = ""


class StreamResponse(_EventModel):
    """流事件携带的响应对象。"""

    id: str = ""
    model: str = ""
    output: list[MessageItem] = Field(default_factory=lambda: [])
    usage: StreamUsage | None = None
    incomplete_details: IncompleteDetails | None = None
    error: StreamError | None = None


class ResponseCompletedEvent(_EventModel):
    """响应完成事件。"""

    type: Literal["response.completed"] = "response.completed"
    response: StreamResponse


class ResponseIncompleteEvent(_EventModel):
    """响应未完成事件。"""

    type: Literal["response.incomplete"] = "response.incomplete"
    response: StreamResponse


class ResponseFailedEvent(_EventModel):
    """响应失败或错误事件。"""

    type: Literal["response.failed", "error"]
    response: StreamResponse | None = None
    error: StreamError | None = None
    code: str | None = None
    message: str | None = None

    def error_details(self) -> tuple[str | None, str | None, str]:
        """提取上游失败事件中的 `(code, error_type, message)`。"""
        if self.response is not None and self.response.error is not None:
            err = self.response.error
            return err.code, err.type, err.message or "Model response failed"
        if self.error is not None:
            return self.error.code, self.error.type, self.error.message or "Model response failed"
        return self.code, None, self.message or "Model response failed"


class ResponseInProgressEvent(_EventModel):
    """响应进行中事件。"""

    type: Literal["response.in_progress"] = "response.in_progress"
    response: StreamResponse | None = None


class OutputTextDeltaEvent(_EventModel):
    """输出文本增量事件。"""

    type: Literal["response.output_text.delta"] = "response.output_text.delta"
    delta: str = ""
    output_index: int = 0


class ReasoningDeltaEvent(_EventModel):
    """推理文本增量事件。"""

    type: Literal["response.reasoning_summary_text.delta", "response.reasoning_text.delta"]
    delta: str = ""
    output_index: int = 0


class OtherStreamEvent(_EventModel):
    """其他流式生命周期事件。"""

    type: str


_KNOWN_STREAM_TAGS: dict[str, str] = {
    "response.completed": "response.completed",
    "response.incomplete": "response.incomplete",
    "response.failed": "response.failed",
    "error": "response.failed",
    "response.in_progress": "response.in_progress",
    "response.output_text.delta": "response.output_text.delta",
    "response.reasoning_summary_text.delta": "reasoning_delta",
    "response.reasoning_text.delta": "reasoning_delta",
}


def _stream_event_discriminator(value: Any) -> str:
    if isinstance(value, dict):
        raw = cast("dict[str, Any]", value)
        kind = raw.get("type")
    else:
        kind = getattr(value, "type", None)
    return _KNOWN_STREAM_TAGS.get(str(kind), "other")


type StreamEvent = Annotated[
    Annotated[ResponseCompletedEvent, Tag("response.completed")]
    | Annotated[ResponseIncompleteEvent, Tag("response.incomplete")]
    | Annotated[ResponseFailedEvent, Tag("response.failed")]
    | Annotated[ResponseInProgressEvent, Tag("response.in_progress")]
    | Annotated[OutputTextDeltaEvent, Tag("response.output_text.delta")]
    | Annotated[ReasoningDeltaEvent, Tag("reasoning_delta")]
    | Annotated[OtherStreamEvent, Tag("other")],
    Discriminator(_stream_event_discriminator),
]

_STREAM_EVENT_ADAPTER: TypeAdapter[StreamEvent] = TypeAdapter(StreamEvent)


def parse_stream_event(event: StreamEvent | JsonObject) -> StreamEvent:
    """把原始流事件字典规范化为强类型 StreamEvent。"""
    if isinstance(event, dict):
        return _STREAM_EVENT_ADAPTER.validate_python(event)
    return event


type Completion = Callable[..., AsyncGenerator[StreamEvent | JsonObject]]


class _ProfileClient(AsyncOpenAI):
    """只使用协议默认头；认证由显式 key 提供，附加头由档案逐次传入。"""

    @property
    def default_headers(self) -> dict[str, str | Omit]:
        return {"Accept": "application/json", "Content-Type": "application/json"}


class ModelClientPool:
    """进程级共享 HTTP 连接池与 OpenAI 客户端缓存，按 `(base_url, api_key)` 复用 TCP/TLS 连接。"""

    def __init__(self, *, max_clients: int = _MAX_POOLED_CLIENTS) -> None:
        if max_clients < 1:
            raise ValueError("max_clients must be at least 1")
        self._max_clients = max_clients
        self._lock = threading.Lock()
        self._http_client: httpx.AsyncClient | None = None
        self._clients: OrderedDict[tuple[str, str], _ProfileClient] = OrderedDict()
        self._closed = False

    @property
    def is_closed(self) -> bool:
        """连接池是否已关闭。"""
        with self._lock:
            return self._closed

    @property
    def cached_clients(self) -> int:
        """当前缓存的 OpenAI 客户端实例数量。"""
        with self._lock:
            return len(self._clients)

    @property
    def has_http_client(self) -> bool:
        """是否已创建底层共享 httpx.AsyncClient。"""
        with self._lock:
            return self._http_client is not None

    def _get_http_client_locked(self) -> httpx.AsyncClient:
        if self._http_client is None:
            self._http_client = DefaultAsyncHttpxClient(
                trust_env=False,
                follow_redirects=False,
                timeout=_HTTP_TIMEOUT,
            )
            logger.debug("Initialized shared httpx.AsyncClient for ModelClientPool")
        return self._http_client

    def client_for(self, *, base_url: str, api_key: str) -> _ProfileClient:
        """获取或创建指定目标的共享客户端；连接池已关闭时抛出 RuntimeError。"""
        key = (base_url, api_key)
        with self._lock:
            if self._closed:
                raise RuntimeError("ModelClientPool is closed")
            client = self._clients.get(key)
            if client is not None:
                self._clients.move_to_end(key)
                return client
            client = _ProfileClient(
                base_url=base_url,
                api_key=api_key or "unused",
                admin_api_key="",
                organization="",
                project="",
                webhook_secret="",
                max_retries=0,
                http_client=self._get_http_client_locked(),
            )
            self._clients[key] = client
            while len(self._clients) > self._max_clients:
                self._clients.popitem(last=False)
            logger.debug(
                "Cached pooled model client for base_url={} (cached={}/{})",
                base_url,
                len(self._clients),
                self._max_clients,
            )
            return client

    async def complete(self, *, base_url: str, api_key: str = "", **params: Any) -> AsyncGenerator[StreamEvent]:
        """使用共享连接池发起 Responses 流式请求。"""
        if not api_key:
            params["extra_headers"] = {"Authorization": omit, **params.get("extra_headers", {})}
        client = self.client_for(base_url=base_url, api_key=api_key)
        stream = await client.responses.create(**params, stream=True)
        async with stream:
            async for event in stream:
                yield parse_stream_event(event.model_dump(mode="json", exclude_none=True))

    async def aclose(self) -> None:
        """幂等关闭共享 HTTP 连接池并清空客户端缓存，确保零泄漏连接。"""
        with self._lock:
            if self._closed:
                return
            self._closed = True
            cleared = len(self._clients)
            self._clients.clear()
            http_client = self._http_client
            self._http_client = None
        if http_client is not None:
            await http_client.aclose()
        logger.debug("Closed ModelClientPool (cleared_clients={}, had_http={})", cleared, http_client is not None)

    async def __aenter__(self) -> Self:
        return self

    async def __aexit__(
        self, exc_type: type[BaseException] | None, exc: BaseException | None, traceback: TracebackType | None
    ) -> None:
        await self.aclose()


async def responses(*, base_url: str, api_key: str = "", **params: Any) -> AsyncGenerator[StreamEvent]:
    """遍历单次 Responses 流，正常结束、出错和取消都关闭临时客户端。"""
    if not api_key:
        params["extra_headers"] = {"Authorization": omit, **params.get("extra_headers", {})}
    async with _ProfileClient(
        base_url=base_url,
        api_key=api_key or "unused",
        admin_api_key="",
        organization="",
        project="",
        webhook_secret="",
        max_retries=0,
        http_client=DefaultAsyncHttpxClient(trust_env=False, follow_redirects=False, timeout=_HTTP_TIMEOUT),
    ) as client:
        stream = await client.responses.create(**params, stream=True)
        async with stream:
            async for event in stream:
                yield parse_stream_event(event.model_dump(mode="json", exclude_none=True))


@dataclass(frozen=True)
class ResolvedModel:
    """解析后的模型配置和流入口。"""

    params: Mapping[str, Any] = field(repr=False)
    context_window: int | None = None
    image_input: bool = True
    completion: Completion = field(default=responses)
    efforts: tuple[str, ...] | None = None

    @property
    def name(self) -> str:
        """上游模型名。"""
        return str(self.params["model"])

    def with_pool(self, pool: ModelClientPool) -> Self:
        """将未池化的默认 `responses` 入口绑定到共享 ModelClientPool。"""
        if self.completion is responses:
            return replace(self, completion=pool.complete)
        return self

    def with_params(self, *overrides: Mapping[str, Any] | None) -> Self:
        """在请求参数上依次叠加覆盖（定义、会话）；值为 None 的键表示删去该参数。"""
        params = dict(self.params)
        for override in overrides:
            for key, value in (override or {}).items():
                if key not in {"reasoning_effort", "temperature", "max_output_tokens", "top_p", "fast", "service_tier"}:
                    raise ModelConfigError("Only generation parameters can override a model profile")
                if key == "fast" and value is not None and not isinstance(value, bool):
                    raise ModelConfigError("fast override must be a boolean")
                if value is None:
                    params.pop(key, None)
                else:
                    params[key] = value
        if (
            self.efforts is not None
            and (effort := params.get("reasoning_effort")) is not None
            and effort not in self.efforts
        ):
            logger.warning("Model does not support reasoning_effort={}; omitting reasoning", effort)
            params.pop("reasoning_effort")
        return replace(self, params=params)

    async def stream(
        self,
        messages: Sequence[Message],
        tools: Sequence[JsonObject] = (),
        *,
        prompt_cache_key: str | None = None,
        tool_choice: str | None = None,
        cache_control: Mapping[str, Any] | None = None,
    ) -> AsyncGenerator[StreamEvent]:
        """每次独立构建请求，不引用服务端历史。"""
        params = self._build_request_params(
            messages,
            tools,
            prompt_cache_key=prompt_cache_key,
            tool_choice=tool_choice,
            cache_control=cache_control,
        )
        async for event in self.completion(**params, input=project(messages), store=False):
            yield parse_stream_event(event)

    def _build_request_params(
        self,
        messages: Sequence[Message],
        tools: Sequence[JsonObject],
        *,
        prompt_cache_key: str | None,
        tool_choice: str | None,
        cache_control: Mapping[str, Any] | None,
    ) -> dict[str, Any]:
        params = dict(self.params)
        effort = params.pop("reasoning_effort", None)
        if effort is not None:
            params["reasoning"] = {"effort": effort}
            if effort != "none":
                params["include"] = ["reasoning.encrypted_content"]
        if params.pop("fast", None) is True and "service_tier" not in params:
            params["service_tier"] = "priority"
        if prompt_cache_key and "prompt_cache_key" not in params:
            params["prompt_cache_key"] = prompt_cache_key
        if cache_control is not None:
            extra_body = dict(params.get("extra_body") or {})
            extra_body.setdefault("cache_control", dict(cache_control))
            params["extra_body"] = extra_body
        if tools:
            params["tools"] = list(tools)
        if tool_choice is not None and (tools or tool_choice == "none"):
            params["tool_choice"] = tool_choice
        if instructions := "\n\n".join(m.text for m in messages if m.role == "system"):
            params["instructions"] = instructions
        return params


class ModelResolver(Protocol):
    """把 AgentDefinition.model 中的引用解析为具体模型。"""

    async def resolve(self, ref: str) -> ResolvedModel:
        """解析角色名、档案名或上游模型名。

        Raises:
            ModelConfigError: 引用无法解析或档案配置不完整。
        """
        ...

    async def aclose(self) -> None:
        """释放解析器持有的连接池等资源。"""
        ...


@dataclass(frozen=True)
class StaticResolver:
    """总是返回同一个模型；用于测试和嵌入式调用方。"""

    model: ResolvedModel

    async def resolve(self, ref: str) -> ResolvedModel:
        """忽略引用，返回固定模型。"""
        return self.model

    def resolve_sync(self, ref: str) -> ResolvedModel:
        """同步返回固定模型。"""
        return self.model

    async def aclose(self) -> None:
        """无连接池需要释放。"""
        return None


def _extract_non_negative_int(mapping: Mapping[str, Any] | None, *keys: str) -> int:
    """从上游 usage 详情字典按优先级安全提取首个非负整数（排除 bool、负数与嵌套 dict）。"""
    if not mapping:
        return 0
    for key in keys:
        value = mapping.get(key)
        if isinstance(value, int) and not isinstance(value, bool) and value >= 0:
            return value
    return 0


def output_items(response: StreamResponse | JsonObject, run_id: str) -> list[Message]:
    """以终态快照为准，只有最后一项承载用量。"""
    parsed = StreamResponse.model_validate(response) if isinstance(response, dict) else response
    raw = parsed.output
    if not raw:
        raise IncompleteResponseError("The model returned no output items")
    usage = parsed.usage
    counted = (
        ResponseUsage(
            input_tokens=usage.input_tokens,
            output_tokens=usage.output_tokens,
            cached_tokens=_extract_non_negative_int(usage.input_tokens_details, "cached_tokens"),
            cache_write_tokens=_extract_non_negative_int(
                usage.input_tokens_details,
                "cache_write_tokens",
                "cache_creation_input_tokens",
            ),
            reasoning_tokens=_extract_non_negative_int(usage.output_tokens_details, "reasoning_tokens"),
        )
        if usage is not None
        else None
    )
    return [
        Message(
            item=item,
            meta=ItemMeta(
                run_id=run_id,
                response_id=parsed.id,
                model=parsed.model,
                usage=counted if i == len(raw) - 1 else None,
            ),
        )
        for i, item in enumerate(raw)
    ]
