"""自动标题：用 auxiliary 模型为会话的第一条用户输入生成 3–7 个词的标题。"""

import asyncio
import re
from collections.abc import Sequence

from pydantic_ai.direct import model_request
from pydantic_ai.messages import ModelRequest, SystemPromptPart, TextContent, UserPromptPart
from pydantic_ai.settings import ModelSettings

from ello_server.agent import AgentRuntime

TITLE_PROMPT = (
    "Generate a concise, sentence-case title (3-7 words) for this coding session, "
    "in the same language as the user's message. Reply with the title only."
)
TITLE_INPUT_CHARS = 1000
TITLE_MAX_CHARS = 80
TITLE_TIMEOUT = 30.0


def title_text(request: ModelRequest) -> str:
    """请求中全部用户输入的文本部分，以换行拼接、去掉首尾空白，截取前 1000 个字符；图片不计入。"""
    texts: list[str] = []
    for part in request.parts:
        if not isinstance(part, UserPromptPart):
            continue
        content: Sequence[object] = [part.content] if isinstance(part.content, str) else part.content
        for item in content:
            if isinstance(item, str):
                texts.append(item)
            elif isinstance(item, TextContent):
                texts.append(item.content)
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
    resolved = runtime.model_resolver.resolve("auxiliary")
    settings: ModelSettings = {**resolved.settings, "max_tokens": 64, "thinking": False}
    messages = [ModelRequest(parts=[SystemPromptPart(TITLE_PROMPT), UserPromptPart(text)])]
    async with asyncio.timeout(TITLE_TIMEOUT):
        response = await model_request(resolved.model, messages, model_settings=settings)
    title = normalize_title(response.text or "")
    if not title:
        raise ValueError("Model returned an empty title")
    return title
