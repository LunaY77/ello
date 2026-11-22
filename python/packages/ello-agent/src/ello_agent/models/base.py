"""Responses 模型端口及 SDK 流的生命周期。"""

from collections.abc import AsyncGenerator, Callable, Mapping, Sequence
from dataclasses import dataclass, field, replace
from typing import Any, Protocol, Self, runtime_checkable

from loguru import logger
from openai import AsyncOpenAI, DefaultAsyncHttpxClient, Omit, omit

from ello_agent.errors import ModelConfigError
from ello_agent.messages import ItemMeta, JsonObject, Message, ResponseUsage, project

from .retry import IncompleteResponseError

type Completion = Callable[..., AsyncGenerator[JsonObject]]


class _ProfileClient(AsyncOpenAI):
    """只使用协议默认头；认证由显式 key 提供，附加头由档案逐次传入。"""

    @property
    def default_headers(self) -> dict[str, str | Omit]:
        return {"Accept": "application/json", "Content-Type": "application/json"}


async def responses(*, base_url: str, api_key: str = "", **params: Any) -> AsyncGenerator[JsonObject]:
    """遍历 Responses 流，正常结束、出错和取消都关闭客户端。"""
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
        http_client=DefaultAsyncHttpxClient(trust_env=False, follow_redirects=False),
    ) as client:
        stream = await client.responses.create(**params, stream=True)
        async with stream:
            async for event in stream:
                yield event.model_dump(mode="json", exclude_none=True)


@dataclass(frozen=True)
class ResolvedModel:
    """解析后的模型档案和流入口。"""

    params: Mapping[str, Any] = field(repr=False)
    context_window: int | None = None
    image_input: bool = True
    completion: Completion = field(default=responses)
    efforts: tuple[str, ...] | None = None

    @property
    def name(self) -> str:
        """上游模型名。"""
        return str(self.params["model"])

    def with_params(self, *overrides: Mapping[str, Any] | None) -> Self:
        """在请求参数上依次叠加覆盖（定义、会话）；值为 None 的键表示删去该参数。"""
        params = dict(self.params)
        for override in overrides:
            for key, value in (override or {}).items():
                if key not in {"reasoning_effort", "temperature", "max_output_tokens", "top_p"}:
                    raise ModelConfigError("Only generation parameters can override a model profile")
                if value is None:
                    params.pop(key, None)
                else:
                    params[key] = value
        if (
            self.efforts is not None
            and (effort := params.get("reasoning_effort")) is not None
            and effort not in self.efforts
        ):
            logger.warning("模型不支持指定的推理强度，本次请求不指定 reasoning")
            params.pop("reasoning_effort")
        return replace(self, params=params)

    def stream(self, messages: Sequence[Message], tools: Sequence[JsonObject] = ()) -> AsyncGenerator[JsonObject]:
        """每次独立构建请求，不引用服务端历史。"""
        params = dict(self.params)
        effort = params.pop("reasoning_effort", None)
        if effort is not None:
            params["reasoning"] = {"effort": effort}
        if effort != "none":
            params["include"] = ["reasoning.encrypted_content"]
        if tools:
            params["tools"] = list(tools)
        if instructions := "\n\n".join(m.text for m in messages if m.role == "system"):
            params["instructions"] = instructions
        return self.completion(**params, input=project(messages), store=False)


class ModelResolver(Protocol):
    """把 AgentDefinition.model 中的引用解析为具体模型。"""

    def resolve(self, ref: str) -> ResolvedModel:
        """解析角色名、档案名或 上游模型名。

        Raises:
            ModelConfigError: 引用无法解析或档案配置不完整。
        """
        ...


@runtime_checkable
class RunModelResolver(ModelResolver, Protocol):
    """可变来源在每次运行开始时提供固定快照。"""

    async def for_run(self, ref: str) -> ResolvedModel: ...


@dataclass(frozen=True)
class StaticResolver:
    """总是返回同一个模型；用于测试和嵌入式调用方。"""

    model: ResolvedModel

    def resolve(self, ref: str) -> ResolvedModel:
        """忽略引用，返回固定模型。"""
        return self.model


def output_items(response: JsonObject, run_id: str) -> list[Message]:
    """以终态快照为准，只有最后一项承载用量。"""
    raw = response.get("output") or []
    if not raw:
        raise IncompleteResponseError("The model returned no output items")
    usage = response.get("usage")
    counted = (
        ResponseUsage(
            input_tokens=usage["input_tokens"],
            output_tokens=usage["output_tokens"],
            cached_tokens=(usage.get("input_tokens_details") or {}).get("cached_tokens", 0),
            reasoning_tokens=(usage.get("output_tokens_details") or {}).get("reasoning_tokens", 0),
        )
        if usage
        else None
    )
    return [
        Message(
            item=item,
            meta=ItemMeta(
                run_id=run_id,
                response_id=response["id"],
                model=response["model"],
                usage=counted if i == len(raw) - 1 else None,
            ),
        )
        for i, item in enumerate(raw)
    ]
