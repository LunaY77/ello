"""从角色和 Ello 服务配置解析文件根目录及子进程环境。"""

import json
import os
import tomllib
from collections.abc import Generator
from contextlib import contextmanager
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, cast

from loguru import logger

from ello.core.connectors import FeishuConfig, QQConfig
from ello.core.settings import ApiConfig, ElloConfig, LangfuseExporter
from ello.core.web_search import DeepSeekSearchConfig, GoogleSearchConfig
from ello.harness import ExecutionBoundary
from ello_agent import AgentDefinition
from ello_agent.models.profile import ModelProfile

# 新增配置字段时，配置模型遍历测试会要求明确其凭据属性。
SECRET_ENV_FIELDS = {
    ApiConfig: ("token_env",),
    ModelProfile: ("api_key_env",),
    FeishuConfig: ("app_id_env", "app_secret_env"),
    QQConfig: ("access_token_env",),
    LangfuseExporter: ("secret_key_env",),
    GoogleSearchConfig: ("api_key_env",),
    DeepSeekSearchConfig: ("api_key_env",),
}


@dataclass(repr=False)
class CredentialFilter:
    """在本次装配期间保留已识别的凭据，包括已轮换但仍在别名变量中的值。"""

    names: set[str] = field(default_factory=lambda: set[str]())
    values: set[str] = field(default_factory=lambda: set[str]())


@contextmanager
def _optional_source(path: Path) -> Generator[None]:
    """凭据收集不代替配置校验；失败时只报告路径和原因类别。"""
    try:
        yield
    except (OSError, ValueError, RuntimeError) as exc:
        logger.warning("跳过凭据来源 {}（{}）", path, type(exc).__name__)


def process_env(
    home: Path, config: ElloConfig, mode: str, extra: tuple[str, ...] = (), *, known: CredentialFilter | None = None
) -> dict[str, str]:
    policy = config.execution
    denied = {
        "ELLO_API_TOKEN",
        "OPENAI_API_KEY",
        "GEMINI_API_KEY",
        "DEEPSEEK_API_KEY",
        "ELLO_FEISHU_APP_SECRET",
        "ELLO_FEISHU_APP_ID",
        "ELLO_QQ_ACCESS_TOKEN",
        "LANGFUSE_PUBLIC_KEY",
        "LANGFUSE_SECRET_KEY",
        *policy.env_deny,
    }
    tracing = config.tracing.langfuse
    feishu = config.connectors.feishu
    qq = config.connectors.qq
    for section in (
        config.api,
        tracing,
        feishu,
        qq,
        config.web_search.google,
        config.web_search.deepseek,
        *config.models.profiles.values(),
    ):
        if section is not None:
            denied.update(name for field in SECRET_ENV_FIELDS[type(section)] if (name := getattr(section, field)))
    if feishu:
        denied.update(s[2:-1] for s in feishu.owner_open_ids if s.startswith("${"))
    if qq:
        denied.update(s[2:-1] for s in qq.owner_qq_ids if s.startswith("${"))
    literals: set[str] = set()
    if config.models.source == "file":
        # 未启用的 TOML 档案不会进入 ModelSource，但其中配置的凭据也不能随环境传出。
        path = home / "config.toml"
        with _optional_source(path):
            models_raw = tomllib.loads(path.read_text()).get("models", {})
            profiles_raw = (
                cast(dict[str, Any], models_raw).get("profiles", {}) if isinstance(models_raw, dict) else None
            )
            if not isinstance(profiles_raw, dict):
                raise ValueError
            profiles = cast(dict[str, Any], profiles_raw)
            for profile_raw in profiles.values():
                if isinstance(profile_raw, dict):
                    profile = cast(dict[str, Any], profile_raw)
                    for field_name in SECRET_ENV_FIELDS[ModelProfile]:
                        env_name = profile.get(field_name)
                        if isinstance(env_name, str):
                            denied.add(env_name)
                    api_key = profile.get("api_key")
                    if isinstance(api_key, str):
                        literals.add(api_key)
    if known is not None:
        known.names.update(denied)
        denied.update(known.names)
    values = literals | {os.environ[k] for k in denied if os.environ.get(k)}
    values.update(p.api_key.get_secret_value() for p in config.models.profiles.values() if p.api_key)
    if tracing:
        values.add(tracing.public_key)
    token = home / "run/api.token"
    with _optional_source(token):
        values.add(token.read_text().strip())
    path = (config.models.file or home / "models.json").expanduser()
    if config.models.source == "file" or path.exists():
        with _optional_source(path):
            raw_data = json.loads(path.read_bytes())
            if not isinstance(raw_data, dict):
                raise ValueError
            data = cast(dict[str, Any], raw_data)
            api_key_val = data.get("api_key")
            if not isinstance(api_key_val, str):
                raise ValueError
            values.add(api_key_val)
    if known is not None:
        known.values.update(values)
        values.update(known.values)
    names = os.environ if mode == "full" else (*policy.env_allow, *extra)
    env = {k: os.environ[k] for k in names if k in os.environ}
    env.update(policy.env)
    for name in extra:
        if name in env and (name in denied or env[name] in values):
            logger.warning("不向外部 Harness 传递服务凭据变量 {}", name)
    return {k: v for k, v in env.items() if k not in denied and v not in values}


def resolve_boundary(
    home: Path,
    config: ElloConfig,
    definition: AgentDefinition,
    cwd: Path | None = None,
    *,
    known: CredentialFilter | None = None,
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
    if definition.harness == "claude-code":
        extra = config.harness.claude_code.env_pass
    elif definition.harness == "antigravity":
        extra = config.harness.antigravity.env_pass
    else:
        extra = ()
    env = process_env(home, config, definition.boundary, extra, known=known)
    env["PATH"] = os.pathsep.join(filter(None, (env.get("PATH"), str(home / "run/bin"))))
    return ExecutionBoundary(definition.boundary, directory, roots, env)
