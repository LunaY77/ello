"""自动标题：用 auxiliary 模型为会话的第一条用户输入生成 3–7 个词的标题。"""

import asyncio
import re
from collections.abc import Sequence
from contextlib import aclosing

from ello_agent import AgentRuntime, Message
from ello_agent.models.base import RunModelResolver, output_items

TITLE_PROMPT = (
    "Generate a concise, sentence-case title (3-7 words) for this coding session, "
    "in the same language as the user's message. Reply with the title only."
)
TITLE_INPUT_CHARS = 1000
TITLE_MAX_CHARS = 80
TITLE_TIMEOUT = 30.0


def title_text(messages: Sequence[Message]) -> str:
    """一组 user 消息的文本部分，以换行拼接、去掉首尾空白，截取前 1000 个字符；图片不计入。"""
    texts = [message.text for message in messages if message.role == "user"]
    return "\n".join(texts).strip()[:TITLE_INPUT_CHARS]


def normalize_title(text: str) -> str:
    """去掉首尾空白、引号与反引号，合并连续空白，截取前 80 个字符；结果可能为空。"""
    text = text.strip().strip("\"'`").strip()
    return re.sub(r"\s+", " ", text)[:TITLE_MAX_CHARS].strip()


async def generate_title(runtime: AgentRuntime, text: str) -> str:
    """请求 auxiliary 模型生成标题并规范化；不重试、不发事件、不计入会话用量。

    Raises:
        ModelConfigError: 未配置 auxiliary 模型。
        TimeoutError: 30 秒内没有完成。
        ValueError: 规范化后为空。
        Exception: 模型请求的其他错误。
    """
    resolver = runtime.model_resolver
    snapshot = (
        await resolver.for_run("auxiliary") if isinstance(resolver, RunModelResolver) else resolver.resolve("auxiliary")
    )
    resolved = snapshot.with_params({"max_output_tokens": 64})
    messages = [Message.system(TITLE_PROMPT), Message.user(text)]
    title = ""
    async with asyncio.timeout(TITLE_TIMEOUT), aclosing(resolved.stream(messages)) as stream:
        async for event in stream:
            if event["type"] == "response.completed":
                title = normalize_title("".join(m.text for m in output_items(event["response"], "")))
                break
    if not title:
        raise ValueError("Model returned an empty title")
    return title
