"""`ello -p` 的输出模型：stream-json 的头行与 json 格式的结果行。"""

from typing import Literal

from ello.runtime import SessionSnapshot
from ello_agent.errors import ErrorInfo
from ello_agent.messages import UsageTotals

from .envelope import ProtocolModel


class StreamHeader(ProtocolModel):
    """stream-json 的第一行：实际连上的 daemon 的版本与订阅时的会话快照。"""

    type: Literal["stream_header"] = "stream_header"
    protocol_version: Literal[1] = 1
    server_version: str
    git_commit: str | None
    snapshot: SessionSnapshot


class PrintResult(ProtocolModel):
    """`ello -p --output-format json` 的唯一一行输出。"""

    session_id: str
    run_id: str
    status: Literal["completed", "failed", "cancelled"]
    result: str | None
    """completed：最后一条模型响应的全部文本；否则 None。"""
    error: ErrorInfo | None
    """failed：run.ended 的错误码与文案；否则 None。"""
    usage: UsageTotals
    """本次运行的用量：终态前最后一条 usage.changed 的 total 减去打开时快照的 usage.total。"""
