"""Server 配置：用户层 `config.toml` 与项目层 `.ello/config.toml` 的读取、合并和严格校验。

所有层级使用 `frozen=True, extra="forbid"`，未知键直接报错。本包只被装配根导入。
"""

import ipaddress
import stat
import tomllib
from pathlib import Path
from typing import Any, Literal, Self

from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, HttpUrl, ValidationError, model_validator

from ello_agent.context import CompactionPolicy
from ello_agent.models.profile import ModelProfile
from ello_agent.models.retry import RetryPolicy

# 项目配置来自可能不受信的仓库：模型档案与凭据只能在用户层定义。
_PROJECT_KEYS = frozenset({"primary_model", "auxiliary_model", "context", "model_retry"})

_MERGED_SECTIONS = ("context", "model_retry")


class RemoteSettings(BaseModel):
    """`[remote]`：`ello-server serve --profile remote` 的监听、workspace 与认证。只在用户层配置。

    `token_env` 是保存访问 token 的环境变量名（token 不写进配置文件）。给出 `tls_cert` 与 `tls_key` 时
    本进程终止 TLS（WSS）；否则监听明文 WS，只允许 loopback 地址（TLS 由前置的反向代理终止），
    容器内绑定 0.0.0.0 并由宿主机反向代理时设 `allow_plaintext = true`。`app_dir` 是 App 的 Web 构建
    产物目录，给出时与 WebSocket 端点同源提供静态文件。
    """

    model_config = ConfigDict(frozen=True, extra="forbid")

    host: str = "127.0.0.1"
    port: int = Field(default=8765, ge=0, le=65535)
    workspace: Path
    token_env: str = "ELLO_REMOTE_TOKEN"
    tls_cert: Path | None = None
    tls_key: Path | None = None
    allow_plaintext: bool = False
    app_dir: Path | None = None

    @model_validator(mode="after")
    def _check(self) -> Self:
        if not self.workspace.is_absolute():
            raise ValueError("remote.workspace must be an absolute path")
        if (self.tls_cert is None) != (self.tls_key is None):
            raise ValueError("remote.tls_cert and remote.tls_key must be set together")
        if self.tls_cert is None and not self.allow_plaintext and not _loopback(self.host):
            raise ValueError(
                f"remote.host {self.host} is not a loopback address: configure tls_cert and tls_key, "
                "or set allow_plaintext = true behind a TLS-terminating reverse proxy"
            )
        return self

    @property
    def tls(self) -> bool:
        return self.tls_cert is not None


class MemoryPolicy(BaseModel):
    """`[memory]`：后台记忆抽取。只在用户层配置：不受信的仓库不能关闭它或改变它使用的模型与开销。

    `enabled = false` 时 Server 不抽取记忆、不注入索引；memory 工具仍是内置工具，选择了它们的定义仍能读写。
    `model` 缺省时配置了 auxiliary_model 用 `auxiliary`，否则用 `primary`。
    """

    model_config = ConfigDict(frozen=True, extra="forbid")

    enabled: bool = True
    model: str | None = Field(default=None, min_length=1)
    extract: bool = True
    extract_idle_minutes: float = Field(default=10, gt=0)
    extract_max_window_tokens: int = Field(default=40000, ge=1000)
    extract_max_turns: int = Field(default=8, ge=1)


type ContentPolicy = Literal["metadata", "full"]


class LangfuseExporter(BaseModel):
    """Langfuse 的 OTLP/HTTP 端点与凭据。secret 只从环境变量读取，不写进配置文件。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    base_url: HttpUrl
    """例如 http://localhost:3000；不提供缺省，避免误发到云端。"""
    public_key: str = Field(min_length=1)
    secret_key_env: str = Field(default="LANGFUSE_SECRET_KEY", min_length=1)


class TracingConfig(BaseModel):
    """`[tracing]`：是否导出 trace、导出到哪里、是否包含原文。只在用户层配置。

    `metadata`（缺省）只导出结构、耗时、状态、模型名与 token；`full` 另外导出用户输入、模型输出、
    工具参数与结果。
    """

    model_config = ConfigDict(frozen=True, extra="forbid")

    exporter: Literal["none", "file", "langfuse"] = "none"
    content: ContentPolicy = "metadata"
    langfuse: LangfuseExporter | None = None

    @model_validator(mode="after")
    def _check(self) -> Self:
        if self.exporter == "langfuse" and self.langfuse is None:
            raise ValueError('tracing.exporter = "langfuse" requires [tracing.langfuse]')
        return self


class TrajectoryPolicy(BaseModel):
    """`[trajectory]`：开启时每次运行写一个 `<home>/trajectories/<session_id>/<run_id>.json`。只在用户层配置。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    enabled: bool = False


def _loopback(host: str) -> bool:
    if host == "localhost":
        return True
    try:
        return ipaddress.ip_address(host).is_loopback
    except ValueError:
        return False


class ElloConfig(BaseModel):
    """会话生效的配置：builtin 默认值之上合并用户层，再合并项目层。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    primary_model: str | None = None
    auxiliary_model: str | None = None
    models: dict[str, ModelProfile] = Field(default_factory=dict)
    model_retry: RetryPolicy = Field(default_factory=RetryPolicy)
    context: CompactionPolicy = Field(default_factory=CompactionPolicy)
    remote: RemoteSettings | None = None
    memory: MemoryPolicy = Field(default_factory=MemoryPolicy)
    tracing: TracingConfig = Field(default_factory=TracingConfig)
    trajectory: TrajectoryPolicy = Field(default_factory=TrajectoryPolicy)

    @model_validator(mode="after")
    def _check_roles(self) -> Self:
        for role in (self.primary_model, self.auxiliary_model):
            if role is not None and role not in self.models:
                raise ValueError(f"Model role references unknown profile: {role}")
        return self

    @property
    def roles(self) -> dict[str, str | None]:
        """模型角色到档案名：{"primary": primary_model, "auxiliary": auxiliary_model}。"""
        return {"primary": self.primary_model, "auxiliary": self.auxiliary_model}

    @property
    def memory_model(self) -> str:
        """后台记忆抽取使用的模型引用：`[memory].model`，缺省按是否配置了 auxiliary_model 取角色。"""
        if self.memory.model is not None:
            return self.memory.model
        return "auxiliary" if self.auxiliary_model is not None else "primary"

    @classmethod
    def load(cls, path: Path) -> Self:
        """读取用户层配置文件；文件不存在时返回空配置。文件对 group 或 other 可读时记录 warning，仍然加载。

        Raises:
            ValueError: TOML 非法或字段校验失败；消息以 `Invalid {path}:` 开头。
        """
        if not path.exists():
            return cls()
        if path.stat().st_mode & (stat.S_IRWXG | stat.S_IRWXO):
            logger.warning("{} may contain API keys and is accessible by other users; run `chmod 600 {}`", path, path)
        return _validated(cls, _toml(path.read_text(encoding="utf-8"), str(path)), str(path))

    def with_project(self, text: str, *, origin: str) -> Self:
        """在本配置（用户层）之上合并项目层 TOML 文本，返回生效配置。

        标量整体替换，`[context]`、`[model_retry]` 按键合并。

        Raises:
            ValueError: TOML 非法、出现项目层不允许的键，或合并结果校验失败；消息以 `Invalid {origin}:` 开头。
        """
        project = _toml(text, origin)
        if forbidden := sorted(project.keys() - _PROJECT_KEYS):
            allowed = ", ".join(sorted(_PROJECT_KEYS))
            raise ValueError(
                f"Invalid {origin}:\nkeys not allowed in project config: {', '.join(forbidden)} (allowed: {allowed})"
            )
        merged = self.model_dump()
        for key, value in project.items():
            merged[key] = {**merged[key], **value} if key in _MERGED_SECTIONS and isinstance(value, dict) else value
        return _validated(type(self), merged, origin)


def _toml(text: str, origin: str) -> dict[str, Any]:
    try:
        return tomllib.loads(text)
    except tomllib.TOMLDecodeError as exc:
        raise ValueError(f"Invalid {origin}:\n{exc}") from exc


def _validated[ConfigT: ElloConfig](cls: type[ConfigT], data: dict[str, Any], origin: str) -> ConfigT:
    try:
        return cls.model_validate(data)
    except ValidationError as exc:
        raise ValueError(f"Invalid {origin}:\n{exc}") from exc
