"""live 测试共用的配置类型与纯内核 SessionDeps 构造器。"""

from __future__ import annotations

import os
from collections.abc import Callable
from dataclasses import dataclass
from pathlib import Path

from ello.assembly import AppRuntime, Paths, build_runtime
from ello_agent import AgentDefinition, AgentRuntime, DirectoryLibrary, TaskRegistry
from ello_agent.environment import Environment, LocalEnvironment
from ello_agent.session import JsonlSessionStore, SessionDeps

type WriteConfig = Callable[[Path, str], None]

PROFILE = os.environ.get("ELLO_LIVE_PROFILE", "deepseek-v4.1-flash")
"""本机配置中的模型配置名；`primary` 角色指向它。"""


class _LiveDefinitions:
    def __init__(self, library: DirectoryLibrary) -> None:
        self._library = library

    def load(self, ref: str) -> AgentDefinition:
        custom = self._library.definition(ref)
        if custom is not None:
            return custom
        return AgentDefinition(
            name=ref,
            prompt="You are a concise, accurate coding assistant.",
            model="primary",
        )


@dataclass
class LiveKernelEnv:
    """面向 live 内核/可观测性验收的轻量 `SessionDeps` 包装器。"""

    cp: AppRuntime
    sessions: JsonlSessionStore
    deps: SessionDeps

    @property
    def paths(self) -> Paths:
        return self.cp.paths

    @property
    def tracing(self):
        return self.cp.tracing

    async def close(self) -> None:
        await self.cp.close()


def build_live_kernel_env(home: Path) -> LiveKernelEnv:
    """基于 `AppRuntime` 配置构造纯内核 `SessionDeps` 供 live 用例复用。"""
    cp = build_runtime(Paths(home))
    library = DirectoryLibrary(home)
    runtime = AgentRuntime(
        model_resolver=cp.model_resolver,
        task_registry=TaskRegistry(),
        retry=cp.config.model_retry,
        compaction=cp.config.context,
        library=library,
        web_search=cp.config.web_search,
    )
    sessions = JsonlSessionStore(cp.paths.sessions)

    async def _runtime(_env: Environment) -> AgentRuntime:
        return runtime

    deps = SessionDeps(
        store=sessions,
        environment=lambda cwd: LocalEnvironment(cwd),
        definitions=_LiveDefinitions(library),
        runtime=_runtime,
    )
    return LiveKernelEnv(cp=cp, sessions=sessions, deps=deps)
