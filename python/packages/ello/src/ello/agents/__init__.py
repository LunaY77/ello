"""启动时加载完整的 Agent 目录；用户文件整份覆盖内置文件。"""

from pathlib import Path
from typing import get_args

from ello_agent import AgentDefinition, load_agent_definition
from ello_agent.models.profile import ReasoningEffort

BUILTIN = Path(__file__).parent / "builtin"
FACADE = {"delegate", "timer", "send_message"}
CODING = (
    "read",
    "write",
    "edit",
    "glob",
    "grep",
    "bash",
    "bash_output",
    "task_status",
    "task_wait",
    "task_cancel",
    "skill",
    "memory_read",
    "web_search",
)


class AgentCatalog:
    def __init__(self, user: Path):
        self.paths = {p.stem: p for root in (BUILTIN, user) for p in sorted(root.glob("*.md"))}
        self.definitions = {name: self._load(path) for name, path in self.paths.items()}

    def load(self, ref: str) -> AgentDefinition:
        try:
            return self.definitions[ref]
        except KeyError:
            raise FileNotFoundError(ref) from None

    @staticmethod
    def _load(path: Path) -> AgentDefinition:
        d = load_agent_definition(path)
        fields = d.model_fields_set
        if not d.description.strip():
            raise ValueError(f"{path}: 缺少 description")
        if any(not (p.startswith("/") or p.startswith("~/")) for p in d.grants):
            raise ValueError(f"{path}: grants 必须是绝对路径或 ~/ 路径")
        if d.boundary == "full" and d.grants:
            raise ValueError(f"{path}: full 不使用 grants")
        tools = set(d.tools or ())
        if d.name == "ello":
            if d.harness != "native" or d.delegable or not FACADE <= tools:
                raise ValueError(f"{path}: 主助手必须原生、不可分派，且包含全部主助手工具")
        elif tools & (FACADE | {"memory_write", "memory_delete"}):
            raise ValueError(f"{path}: 非主助手不能使用主助手工具或写记忆")
        if d.harness in {"claude-code", "antigravity"}:
            if fields & {"model", "model_settings", "tools", "max_turns"}:
                raise ValueError(f"{path}: 外部 Harness 不接受原生工具、模型或轮数设置")
            return d
        if d.model_settings is not None and (
            d.model_settings.keys() - {"reasoning_effort"}
            or (d.model_settings and d.model_settings["reasoning_effort"] not in get_args(ReasoningEffort))
        ):
            raise ValueError(f"{path}: model_settings 只接受有效的 reasoning_effort")
        if tools - (set(CODING) | FACADE | {"memory_write", "memory_delete"}):
            raise ValueError(f"{path}: 未知工具")
        return d.model_copy(update={"model": d.model or "primary", "tools": CODING if d.tools is None else d.tools})
