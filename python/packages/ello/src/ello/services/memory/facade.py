"""把门面的运行边界接到记忆服务；系统日程仍走普通运行路径。"""

from collections.abc import Callable
from dataclasses import replace
from importlib import resources
from typing import Literal

from ello.db import Database
from ello.harness import Harness, HarnessRequest, HarnessResult, HarnessRun, RunInput
from ello_agent.environment import LocalEnvironment
from ello_agent.memory import MemoryIndexSource

from .service import MemoryService

DREAM_PROMPT = resources.files("ello.services.memory").joinpath("prompts/dream.md").read_text(encoding="utf-8").strip()
_RULES = (
    "主人纠正你的做法时，立即用 memory_write 写成 feedback 记忆，不要改 AGENTS.md 或 ELLO.md。"
    "每个跨多次运行的任务用一个 project topic 记已做和剩下的事；日程运行开头读相关进展，结束时写回。"
)


class FacadeMemory:
    """在门面开始时应用记忆约定，结束后开始空闲计时。"""

    def __init__(self, harness: Harness, memory: MemoryService, db: Database, feedback_max_chars: int):
        self.feedback_max_chars = feedback_max_chars
        self.name: Literal["native", "claude-code"] = harness.name
        self.harness, self.memory, self.db = harness, memory, db

    async def start(self, request: HarnessRequest) -> HarnessRun:
        if request.definition.name != "ello":
            # 原生子会话的上下文源会注入 feedback；外部运行只追加纠正正文，不引入外壳工具。
            if self.name != "native":
                env = LocalEnvironment(request.cwd, env=request.boundary.env, roots=request.boundary.roots)
                try:
                    source = MemoryIndexSource(self.memory.store, env, feedback_max_chars=self.feedback_max_chars)
                    if feedback := await source.feedback():
                        definition = request.definition.model_copy(
                            update={"prompt": request.definition.prompt + "\n" + feedback}
                        )
                        request = replace(request, definition=definition)
                finally:
                    await env.aclose()
            return await self.harness.start(request)
        sid = request.session_id
        dream = self.db.sql.execute(
            "SELECT 1 FROM sessions s JOIN timers t ON t.id=s.timer_id "
            "WHERE s.id=? AND t.created_by='system' AND t.name='dream'",
            (sid,),
        ).fetchone()
        updates = {"prompt": request.definition.prompt + "\n" + _RULES}
        if dream:
            updates["model"] = "auxiliary"
        self.memory.busy(sid)
        try:
            run = await self.harness.start(replace(request, definition=request.definition.model_copy(update=updates)))
        except BaseException:
            self.memory.idle(sid)
            raise
        return _Run(run, lambda: self.memory.idle(sid))


class _Run:
    def __init__(self, run: HarnessRun, finished: Callable[[], None]):
        self.run, self.finished = run, finished

    async def steer(self, item: RunInput) -> bool:
        return await self.run.steer(item)

    async def cancel(self) -> None:
        await self.run.cancel()

    async def result(self) -> HarnessResult:
        try:
            return await self.run.result()
        finally:
            self.finished()
