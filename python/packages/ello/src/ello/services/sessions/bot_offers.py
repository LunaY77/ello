# pyright: strict
"""对话内 Bot 创建提议（`ello bot create --offer`）领域模型与 `.v4.jsonl` 持久化服务。

设计铁律：
- 零数据库建表、零 Alembic 迁移：提案与决议均作为 `SystemNoticeData` 追加写入当前会话 `.v4.jsonl`
  （`code="bot.create_offer"` 与 `code="bot.create_offer.resolved"`），随会话持久化并在页面刷新后完整保留；
- 绝不绕过用户静默建 Bot：`create_offer` 仅落盘待确认提案并通过单会话 SSE 推送 `system.notice`，
  只有用户在前端卡片点「创建 Bot」或经预填弹窗提交后才真正调用 `/v1/bots` 创建实体并回写 `resolved` 状态。
"""

from __future__ import annotations

from datetime import UTC, datetime
from typing import TYPE_CHECKING, Literal, cast
from uuid import uuid4

from pydantic import BaseModel, ConfigDict, Field, JsonValue, field_validator
from sqlalchemy import select

from ello.core.database import Database
from ello.core.errors import InvalidRequestError, ResourceNotFoundError
from ello.core.logging import log
from ello.models import BotRow, ProjectRow, SessionRow
from ello.models.enums import BotPermissionMode
from ello.services.bots.models import ReasoningEffortLevel
from ello.services.bots.naming import BOT_NAME_MAX_LENGTH, validate_bot_name
from ello.services.realtime.session_models import HARNESS_IDS, HarnessId, SessionEventType
from ello_agent.session import SystemNoticeData

if TYPE_CHECKING:
    from ello.services.realtime.hub import RealtimeHub
    from ello.services.runs.journal import SessionJournal

type BotOfferStatus = Literal["pending", "created", "dismissed"]

BOT_CREATE_OFFER_CODE = "bot.create_offer"
BOT_CREATE_OFFER_RESOLVED_CODE = "bot.create_offer.resolved"


class _StrictModel(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")


class BotOfferToolsConfig(_StrictModel):
    """提议创建的 Bot 默认能力开关（与 `CreateBotInput.tools_config` 对齐）。"""

    web: bool = True
    browser: bool = True
    terminal: bool = True


class BotCreateOfferProposal(_StrictModel):
    """`ello bot create --offer` 提案正文，字段 1:1 对齐 `CreateBotInput`。"""

    name: str = Field(min_length=1, max_length=BOT_NAME_MAX_LENGTH)
    role: str = Field(default="", max_length=500)
    avatar_ref: str | None = Field(default=None, max_length=256)
    initial_soul: str = Field(default="", max_length=8000)
    default_harness_id: HarnessId = "native"
    default_model: str | None = Field(default=None, max_length=128)
    default_effort: ReasoningEffortLevel = "medium"
    default_fast: bool = False
    default_permission_mode: BotPermissionMode = "accept_edits"
    project_ids: tuple[str, ...] = ()
    tools_config: BotOfferToolsConfig = Field(default_factory=BotOfferToolsConfig)
    connector_ids: tuple[str, ...] = ()

    @field_validator("name", mode="before")
    @classmethod
    def _check_name(cls, value: object) -> object:
        """规范化并校验单一 Bot 名称（禁止 `@` 前缀及非法控制字符）。"""
        if isinstance(value, str):
            return validate_bot_name(value)
        return value


class BotCreateOfferRequest(_StrictModel):
    """内部桥接 `POST /internal/v1/bots/offer` 请求体。"""

    name: str = Field(min_length=1, max_length=BOT_NAME_MAX_LENGTH)
    role: str = Field(default="", max_length=500)
    avatar_ref: str | None = Field(default=None, max_length=256)
    initial_soul: str = Field(default="", max_length=8000)
    default_harness_id: HarnessId | None = None
    default_model: str | None = Field(default=None, max_length=128)
    default_effort: ReasoningEffortLevel = "medium"
    default_fast: bool = False
    default_permission_mode: BotPermissionMode = "accept_edits"
    project_ids: tuple[str, ...] = ()
    tools_config: BotOfferToolsConfig = Field(default_factory=BotOfferToolsConfig)
    connector_ids: tuple[str, ...] = ()

    @field_validator("name", mode="before")
    @classmethod
    def _check_name(cls, value: object) -> object:
        """规范化并校验单一 Bot 名称。"""
        if isinstance(value, str):
            return validate_bot_name(value)
        return value


class BotCreateOfferResponse(_StrictModel):
    """发起 Bot 创建提议后的强类型回执（与前端 `BotCreateOfferRecord` 1:1 对齐）。"""

    offer_id: str = Field(min_length=1)
    session_id: str = Field(min_length=1)
    node_id: str = Field(min_length=1)
    seq: int = Field(ge=0)
    proposer_bot_id: str = Field(min_length=1)
    proposer_bot_name: str = Field(min_length=1)
    proposal: BotCreateOfferProposal
    status: BotOfferStatus = "pending"
    created_bot_id: str | None = None
    offered_at: str = Field(min_length=1)


class ResolveBotOfferRequest(_StrictModel):
    """前端持久化更新提议卡状态的请求体（`POST /v1/sessions/{sid}/bot-offers/{offer_id}`）。"""

    status: BotOfferStatus
    created_bot_id: str | None = Field(default=None, max_length=128)
    created_bot_name: str | None = Field(default=None, max_length=BOT_NAME_MAX_LENGTH)
    created_bot_avatar_ref: str | None = Field(default=None, max_length=256)


class ResolveBotOfferResponse(_StrictModel):
    """更新 Bot 创建提议状态后的回执。"""

    offer_id: str = Field(min_length=1)
    session_id: str = Field(min_length=1)
    node_id: str = Field(min_length=1)
    seq: int = Field(ge=0)
    status: BotOfferStatus
    created_bot_id: str | None = None
    created_bot_name: str | None = None
    created_bot_avatar_ref: str | None = None
    resolved_at: str = Field(min_length=1)


def _as_harness_id(raw: str | None) -> HarnessId:
    if raw is not None and raw in HARNESS_IDS:
        return cast(HarnessId, raw)
    return "native"


def _utc_now_iso() -> str:
    return datetime.now(UTC).isoformat().replace("+00:00", "Z")


class BotOfferService:
    """将对话内 Bot 创建提议及其决议落盘至 `.v4.jsonl` 并实时广播单会话 SSE。"""

    def __init__(
        self,
        *,
        db: Database,
        journal: SessionJournal,
        realtime: RealtimeHub | None = None,
    ) -> None:
        self._db = db
        self._journal = journal
        self._realtime = realtime

    async def _resolve_project_refs(self, raw_refs: tuple[str, ...]) -> tuple[str, ...]:
        """支持按项目 ID 或项目名解析关联项目，保持去重与顺序稳定。"""
        cleaned = [ref.strip() for ref in raw_refs if ref.strip()]
        if not cleaned:
            return ()
        async with self._db.read_session() as session:
            rows = (await session.execute(select(ProjectRow.id, ProjectRow.name))).all()
        by_id: set[str] = {str(row[0]) for row in rows}
        by_name: dict[str, str] = {str(row[1]).lower(): str(row[0]) for row in rows}
        resolved: list[str] = []
        seen: set[str] = set()
        for ref in cleaned:
            target = ref if ref in by_id else by_name.get(ref.lower(), ref)
            if target not in seen:
                seen.add(target)
                resolved.append(target)
        return tuple(resolved)

    async def create_offer(
        self,
        *,
        session_id: str,
        proposer_bot_id: str,
        run_id: str | None,
        request: BotCreateOfferRequest,
    ) -> BotCreateOfferResponse:
        """校验提议参数并追加 `bot.create_offer` 通知记录到当前会话，绝不静默建 Bot。"""
        async with self._db.read_session() as session:
            session_row = await session.get(SessionRow, session_id)
            if session_row is None:
                raise ResourceNotFoundError(entity="session", entity_id=session_id)
            bot_row = await session.get(BotRow, proposer_bot_id)
        proposer_name = bot_row.name if bot_row is not None else proposer_bot_id
        inherited_harness = _as_harness_id(
            request.default_harness_id
            or (bot_row.default_harness_id if bot_row is not None else None)
            or session_row.harness_id
        )
        inherited_model = request.default_model
        if inherited_model is None and request.default_harness_id is None and bot_row is not None:
            inherited_model = bot_row.default_model

        effective_tools = BotOfferToolsConfig(
            web=True if inherited_harness == "agy" else request.tools_config.web,
            browser=request.tools_config.browser,
            terminal=request.tools_config.terminal,
        )
        resolved_projects = await self._resolve_project_refs(request.project_ids)
        cleaned_connectors = tuple(dict.fromkeys(cid.strip() for cid in request.connector_ids if cid.strip()))
        proposal = BotCreateOfferProposal(
            name=request.name,
            role=request.role.strip(),
            avatar_ref=request.avatar_ref.strip() if request.avatar_ref and request.avatar_ref.strip() else None,
            initial_soul=request.initial_soul.strip(),
            default_harness_id=inherited_harness,
            default_model=inherited_model.strip() if inherited_model and inherited_model.strip() else None,
            default_effort=request.default_effort,
            default_fast=request.default_fast,
            default_permission_mode=request.default_permission_mode,
            project_ids=resolved_projects,
            tools_config=effective_tools,
            connector_ids=cleaned_connectors,
        )

        offer_id = f"offer_{uuid4().hex[:12]}"
        offered_at = _utc_now_iso()
        metadata: dict[str, JsonValue] = {
            "offer_id": offer_id,
            "proposer_bot_id": proposer_bot_id,
            "proposer_bot_name": proposer_name,
            "proposal": cast(JsonValue, proposal.model_dump(mode="json")),
            "status": "pending",
            "created_bot_id": None,
            "offered_at": offered_at,
        }
        entry = await self._journal.append_notice(
            session_id,
            SystemNoticeData(
                code=BOT_CREATE_OFFER_CODE,
                text=f"Proposed creating bot {proposal.name}.",
                metadata=metadata,
            ),
            run_id=run_id,
        )
        if self._realtime is not None:
            self._realtime.publish_session(
                session_id,
                SessionEventType.SYSTEM_NOTICE,
                harness=_as_harness_id(session_row.harness_id),
                run_id=run_id,
                payload={
                    "code": BOT_CREATE_OFFER_CODE,
                    "offer_id": offer_id,
                    "node_id": entry.node_id,
                    "seq": entry.seq,
                },
            )
        log.info(
            "已在会话流写入待确认 Bot 创建提议",
            event_name="bot_create_offer_emitted",
            session_id=session_id,
            run_id=run_id,
            proposer_bot_id=proposer_bot_id,
            offer_id=offer_id,
            proposed_name=proposal.name,
            harness_id=proposal.default_harness_id,
        )
        return BotCreateOfferResponse(
            offer_id=offer_id,
            session_id=session_id,
            node_id=entry.node_id,
            seq=entry.seq,
            proposer_bot_id=proposer_bot_id,
            proposer_bot_name=proposer_name,
            proposal=proposal,
            status="pending",
            created_bot_id=None,
            offered_at=offered_at,
        )

    async def resolve_offer(
        self,
        *,
        session_id: str,
        offer_id: str,
        request: ResolveBotOfferRequest,
    ) -> ResolveBotOfferResponse:
        """将提议卡的最新状态（`created` / `dismissed` / `pending`）追加持久化至会话日志并广播。"""
        clean_offer_id = offer_id.strip()
        if not clean_offer_id:
            raise InvalidRequestError("offer_id must not be empty")
        async with self._db.read_session() as session:
            session_row = await session.get(SessionRow, session_id)
            if session_row is None:
                raise ResourceNotFoundError(entity="session", entity_id=session_id)

        resolved_at = _utc_now_iso()
        created_bot_id = (
            request.created_bot_id.strip() if request.created_bot_id and request.created_bot_id.strip() else None
        )
        created_bot_name = (
            request.created_bot_name.strip() if request.created_bot_name and request.created_bot_name.strip() else None
        )
        created_bot_avatar_ref = (
            request.created_bot_avatar_ref.strip()
            if request.created_bot_avatar_ref and request.created_bot_avatar_ref.strip()
            else None
        )
        metadata: dict[str, JsonValue] = {
            "offer_id": clean_offer_id,
            "status": request.status,
            "created_bot_id": created_bot_id,
            "created_bot_name": created_bot_name,
            "created_bot_avatar_ref": created_bot_avatar_ref,
            "resolved_at": resolved_at,
        }
        entry = await self._journal.append_notice(
            session_id,
            SystemNoticeData(
                code=BOT_CREATE_OFFER_RESOLVED_CODE,
                text=f"Bot offer {clean_offer_id} updated to {request.status}.",
                metadata=metadata,
            ),
        )
        if self._realtime is not None:
            self._realtime.publish_session(
                session_id,
                SessionEventType.SYSTEM_NOTICE,
                harness=_as_harness_id(session_row.harness_id),
                payload={
                    "code": BOT_CREATE_OFFER_RESOLVED_CODE,
                    "offer_id": clean_offer_id,
                    "status": request.status,
                    "created_bot_id": created_bot_id,
                    "node_id": entry.node_id,
                    "seq": entry.seq,
                },
            )
        log.info(
            "已持久化 Bot 创建提议决议状态",
            event_name="bot_create_offer_resolved",
            session_id=session_id,
            offer_id=clean_offer_id,
            status=request.status,
            created_bot_id=created_bot_id,
        )
        return ResolveBotOfferResponse(
            offer_id=clean_offer_id,
            session_id=session_id,
            node_id=entry.node_id,
            seq=entry.seq,
            status=request.status,
            created_bot_id=created_bot_id,
            created_bot_name=created_bot_name,
            created_bot_avatar_ref=created_bot_avatar_ref,
            resolved_at=resolved_at,
        )


__all__ = [
    "BOT_CREATE_OFFER_CODE",
    "BOT_CREATE_OFFER_RESOLVED_CODE",
    "BotCreateOfferProposal",
    "BotCreateOfferRequest",
    "BotCreateOfferResponse",
    "BotOfferService",
    "BotOfferStatus",
    "BotOfferToolsConfig",
    "ResolveBotOfferRequest",
    "ResolveBotOfferResponse",
]
