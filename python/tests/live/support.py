"""live 测试共用的配置类型、配置名与主助手工具占位符。"""

import os
from collections.abc import Callable
from dataclasses import replace
from pathlib import Path

from pydantic import BaseModel

from ello_agent.environment import Environment
from ello_agent.errors import ToolError
from ello_agent.runtime import AgentRuntime
from ello_agent.session import SessionDeps
from ello_agent.tools import AnyTool, Tool, ToolContext

type WriteConfig = Callable[[Path, str], None]

PROFILE = os.environ.get("ELLO_LIVE_PROFILE", "deepseek-v4.1-flash")
"""本机配置中的模型配置名；`primary_model` 指向它。"""


class _StubArgs(BaseModel):
    pass


def _make_stub_tool(tool_name: str) -> AnyTool:
    class _FacadeStubTool(Tool[_StubArgs, str]):
        """仅用于无 Shell 的 live 单测装配内置 `ello` 定义，实际调用时报错。"""

        name = tool_name
        description = f"Unavailable {tool_name} stub in standalone live test."
        args_type = _StubArgs
        output_type = str

        async def call(self, args: _StubArgs, ctx: ToolContext) -> str:
            """无 Shell 环境下不可调用。"""
            raise ToolError(f"{self.name} is unavailable outside Shell")

    return _FacadeStubTool()


def facade_deps(deps: SessionDeps) -> SessionDeps:
    """为不经 Shell 直接运行内置 `ello` 定义的 live 测试补齐主助手工具占位。"""
    stubs: tuple[AnyTool, ...] = tuple(_make_stub_tool(n) for n in ("delegate", "timer", "send_message"))

    async def _runtime(env: Environment) -> AgentRuntime:
        base = await deps.runtime(env)
        return replace(base, tools=(*base.tools, *stubs))

    return replace(deps, runtime=_runtime)
