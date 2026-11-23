"""从角色和外壳配置解析文件根目录及子进程环境。"""

import json
import os
import tomllib
from pathlib import Path

from loguru import logger

from ello_agent import AgentDefinition
from ello_agent.models.profile import ModelProfile

from .config import ElloConfig
from .config.settings import ApiConfig, FeishuConfig, LangfuseExporter
from .harness import ExecutionBoundary

# 新增配置字段时，配置模型遍历测试会要求明确其凭据属性。
SECRET_ENV_FIELDS = {
    ApiConfig: ("token_env",),
    ModelProfile: ("api_key_env",),
    FeishuConfig: ("app_id_env", "app_secret_env"),
    LangfuseExporter: ("secret_key_env",),
}


def process_env(home: Path, config: ElloConfig, mode: str, extra: tuple[str, ...] = ()) -> dict[str, str]:
    policy = config.execution
    denied = {
        "ELLO_API_TOKEN",
        "OPENAI_API_KEY",
        "ELLO_FEISHU_APP_SECRET",
        "ELLO_FEISHU_APP_ID",
        "LANGFUSE_PUBLIC_KEY",
        "LANGFUSE_SECRET_KEY",
        *policy.env_deny,
    }
    tracing = config.tracing.langfuse
    feishu = config.channels.feishu
    for section in (config.api, tracing, feishu, *config.models.profiles.values()):
        if section is not None:
            denied.update(name for field in SECRET_ENV_FIELDS[type(section)] if (name := getattr(section, field)))
    if feishu:
        denied.update(s[2:-1] for s in feishu.owner_open_ids if s.startswith("${"))
    literals: set[str] = set()
    if config.models.source == "file":
        # 未启用的 TOML 档案不会进入 ModelSource，但其中配置的凭据也不能随环境传出。
        try:
            profiles = tomllib.loads((home / "config.toml").read_text()).get("models", {}).get("profiles", {})
        except FileNotFoundError:
            profiles = {}
        if isinstance(profiles, dict):
            for profile in profiles.values():
                if isinstance(profile, dict):
                    denied.update(
                        profile[f] for f in SECRET_ENV_FIELDS[ModelProfile] if isinstance(profile.get(f), str)
                    )
                    if isinstance(profile.get("api_key"), str):
                        literals.add(profile["api_key"])
    values = literals | {os.environ[k] for k in denied if os.environ.get(k)}
    values.update(p.api_key.get_secret_value() for p in config.models.profiles.values() if p.api_key)
    if tracing:
        values.add(tracing.public_key)
    try:
        values.add((home / "run/api.token").read_text().strip())
    except FileNotFoundError:
        pass
    try:
        data = json.loads((config.models.file or home / "models.json").expanduser().read_bytes())
        if isinstance(data, dict) and isinstance(data.get("api_key"), str):
            values.add(data["api_key"])
    except FileNotFoundError:
        pass
    names = os.environ if mode == "full" else (*policy.env_allow, *extra)
    env = {k: os.environ[k] for k in names if k in os.environ}
    env.update(policy.env)
    for name in extra:
        if name in env and (name in denied or env[name] in values):
            logger.warning("不向 Claude Code 传递外壳凭据变量 {}", name)
    return {k: v for k, v in env.items() if k not in denied and v not in values}


def resolve_boundary(
    home: Path, config: ElloConfig, definition: AgentDefinition, cwd: Path | None = None
) -> ExecutionBoundary:
    workspace = (home / "workspace").resolve()
    directory = (cwd or workspace).expanduser()
    if not directory.is_absolute() or not directory.is_dir():
        raise ValueError("执行目录必须是存在的绝对目录")
    directory = directory.resolve()
    roots: tuple[Path, ...] = ()
    if definition.boundary == "workspace":
        grants = [Path(p).expanduser() for p in (*config.execution.grants, *definition.grants)]
        if any(not p.is_absolute() for p in grants):
            raise ValueError("授权目录必须是绝对路径")
        roots = (workspace, *(p.resolve() for p in grants))
        if not any(directory.is_relative_to(root) for root in roots):
            raise ValueError("路径不在授权目录内")
        roots = tuple(dict.fromkeys((*roots, directory)))
    extra = config.harness.claude_code.env_pass if definition.harness == "claude-code" else ()
    env = process_env(home, config, definition.boundary, extra)
    env["PATH"] = os.pathsep.join(filter(None, (env.get("PATH"), str(home / "run/bin"))))
    return ExecutionBoundary(definition.boundary, directory, roots, env)
