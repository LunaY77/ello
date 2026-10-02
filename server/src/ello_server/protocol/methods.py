"""各方法的 params 与组合结果模型，以及通知 payload；领域模型直接作为 payload，不另建 DTO。"""

from typing import Literal

from pydantic import Field

from ello_server.agent import UserInput
from ello_server.agent.tools import ToolDisplay, UserInputResponse
from ello_server.engine import InputKind, QueuedInput, SessionStatus
from ello_server.models.profile import ReasoningEffort
from ello_server.session import ExportFormat, SessionModelSettings, SessionRecord
from ello_server.storage import SessionSummary

from .envelope import ProtocolModel


class SessionTarget(ProtocolModel):
    """只带会话 ID 的 params：subscribe、unsubscribe、delete。"""

    session_id: str


class SessionCreateParams(ProtocolModel):
    """新建会话；cwd 为 None 时取 profile 的 default_cwd，agent 为 None 时取 default_agent。"""

    cwd: str | None = None
    agent: str | None = None
    model: str | None = None
    interactive: bool = True
    """False 时不暴露需要用户应答的工具；写入头记录，会话内不变。"""
    # TODO(code-mode)：tool_mode。


class SessionRespondParams(ProtocolModel):
    """回答一个挂起的待应答请求。"""

    session_id: str
    request_id: str = Field(min_length=1)
    response: UserInputResponse


class SessionForkParams(ProtocolModel):
    """以 seq < before 的记录为前缀分叉；before 为 None 时复制全部记录。"""

    session_id: str
    before: int | None = None


class SessionExportParams(ProtocolModel):
    """导出格式。"""

    session_id: str
    format: ExportFormat


class SessionExportResult(ProtocolModel):
    """导出内容；由 Client 决定写到哪里。"""

    format: ExportFormat
    content: str


class SessionListParams(ProtocolModel):
    """会话列表的过滤与分页。"""

    cwd: str | None = None
    agent: str | None = None
    cursor: str | None = None
    limit: int = 50


class SessionReadParams(ProtocolModel):
    """读取 seq < before 的最后 limit 条记录；before 为 None 表示从末尾开始。"""

    session_id: str
    before: int | None = Field(default=None, ge=1)
    limit: int = Field(default=200, ge=1, le=1000)


class SessionReadResult(ProtocolModel):
    """一页会话记录（按 seq 升序），以及本页工具调用的通用展示与结果摘要。"""

    records: list[SessionRecord]
    displays: dict[str, ToolDisplay]
    summaries: dict[str, str]
    has_more: bool


class SessionInputParams(ProtocolModel):
    """提交一条输入；input_id 由 Client 生成，重发复用同一个。"""

    session_id: str
    input_id: str = Field(min_length=1, max_length=128)
    kind: InputKind = "steer"
    content: UserInput


class SessionInterruptParams(ProtocolModel):
    """中断；run_id 为 None 表示当前在做的任何事。"""

    session_id: str
    run_id: str | None = None


class SessionInterruptResult(ProtocolModel):
    """被撤回的未交付用户输入，按接收顺序。"""

    withdrawn: list[QueuedInput]


class SessionUpdateParams(ProtocolModel):
    """修改会话参数；None 表示该项不变。"""

    session_id: str
    model: str | None = None
    model_settings: SessionModelSettings | None = None
    title: str | None = Field(default=None, min_length=1, max_length=80)


class SessionCompactParams(ProtocolModel):
    """手动压缩；instructions 是追加给摘要的侧重要求。"""

    session_id: str
    instructions: str | None = Field(default=None, max_length=4000)


class ShellRunParams(ProtocolModel):
    """在会话的执行环境中运行一条用户命令。"""

    session_id: str
    command: str = Field(min_length=1)
    timeout: int = Field(default=120, ge=1, le=600)


class FsSearchParams(ProtocolModel):
    """`@file` 补全：query 是 `@` 之后的文本。"""

    cwd: str | None = None
    query: str = Field(default="", max_length=1024)
    limit: int = Field(default=50, ge=1, le=200)


class FsSearchResult(ProtocolModel):
    """补全候选：POSIX 分隔符，目录以 `/` 结尾，形式与 query 一致。"""

    paths: list[str]
    truncated: bool


class CwdParams(ProtocolModel):
    """可选的执行目录：model.list 合并它的项目层，skill.list 列出它的项目级 skill。"""

    cwd: str | None = None


class ModelInfo(ProtocolModel):
    """一个模型档案的公开信息；不含凭据、base_url 与请求头。"""

    name: str
    image_input: bool
    reasoning_effort: ReasoningEffort | None


class ModelList(ProtocolModel):
    """全部档案（按 name 排序）与模型角色。"""

    models: list[ModelInfo]
    roles: dict[str, str | None]


class OpenSession(ProtocolModel):
    """Engine 中一个已打开的会话。"""

    session_id: str
    cwd: str
    title: str | None
    status: SessionStatus


class ServerInfo(ProtocolModel):
    """profile 的默认值与已打开的会话。"""

    default_agent: str
    default_cwd: str | None
    sessions: list[OpenSession]


class ServerShutdownParams(ProtocolModel):
    """停止请求：reject 在有活动运行时拒绝，drain 等运行结束，force 立即中断。"""

    mode: Literal["reject", "drain", "force"] = "reject"


class SessionUnsubscribed(ProtocolModel):
    """订阅被 Engine 结束：overflow 时重新订阅，session_closed 时会话已关闭或删除。"""

    session_id: str
    reason: Literal["overflow", "session_closed"]


class SessionChanged(ProtocolModel):
    """会话投影变化；summary 为 null 表示会话已删除。"""

    session_id: str
    summary: SessionSummary | None
