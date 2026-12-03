# pyright: strict
"""可观测性状态与 Run 评分审计 HTTP DTO（`/v1/observability/status`、`/v1/runs/{run_id}/score`）。"""

from __future__ import annotations

from typing import Literal

from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.core.settings import ContentPolicy
from ello.tracing.scores import ScoreDataType


class ExportHealthView(BaseModel):
    """本进程 Trace 导出健康计数视图。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    exported_spans: int = Field(ge=0)
    failed_exports: int = Field(ge=0)
    dropped_spans: int = Field(ge=0)
    last_error: str | None = None
    last_export_at: str | None = None
    last_error_at: str | None = None


class ObservabilityStatusResponse(BaseModel):
    """`GET /v1/observability/status` 响应模型（脱敏后的 Langfuse 配置、深链模板与导出健康状态）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    exporter: Literal["none", "file", "langfuse"]
    content_policy: ContentPolicy
    langfuse_configured: bool
    langfuse_base_url: str | None = None
    trace_url_template: str | None = None
    export_health: ExportHealthView


class RunScoreRequest(BaseModel):
    """`POST /v1/runs/{run_id}/score` 严格请求体（禁止未声明字段）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    name: str = Field(default="user_feedback", min_length=1, max_length=128)
    value: float | int | bool | str
    data_type: ScoreDataType | None = None
    trace_id: str | None = Field(default=None, min_length=1, max_length=128)
    observation_id: str | None = Field(default=None, min_length=1, max_length=128)
    comment: str | None = Field(default=None, max_length=4096)
    source: Literal["user", "verifier", "eval", "system"] = "user"
    metadata: dict[str, JsonValue] = Field(default_factory=dict)


class RunScoreAuditEvent(BaseModel):
    """本地记录的 Run 评分审计事件（所有文本与元数据均已脱敏）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    score_id: str
    run_id: str
    trace_id: str
    observation_id: str | None = None
    name: str
    value: float | int | bool | str
    data_type: ScoreDataType
    source: Literal["user", "verifier", "eval", "system"]
    comment: str | None = None
    metadata: dict[str, JsonValue] = Field(default_factory=dict)
    recorded_at: str


class RunScoreResponse(BaseModel):
    """`POST /v1/runs/{run_id}/score` 响应模型。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    score_id: str
    run_id: str
    trace_id: str
    name: str
    data_type: ScoreDataType
    recorded_locally: bool = True
    langfuse_forwarded: bool = False
    langfuse_error: str | None = None


__all__ = [
    "ExportHealthView",
    "ObservabilityStatusResponse",
    "RunScoreAuditEvent",
    "RunScoreRequest",
    "RunScoreResponse",
]
