"""fork：以一个会话记录的前缀创建新会话；rewind 由 Client 以 fork 加回填输入框组成。"""

import asyncio
import contextlib
import re
from datetime import UTC, datetime

from pydantic_ai.messages import ModelRequest, UserPromptPart

from ello_server.errors import InvalidParameterError, RunBusyError

from .records import (
    CompactionRecord,
    MessageRecord,
    PruneRecord,
    RunEndedRecord,
    RunStartedRecord,
    SessionHeader,
    SessionModelSettings,
    SessionRecord,
    SessionUpdatedData,
    session_params,
)
from .store import SessionStore, new_session_id

TITLE_MAX = 80
_YIELD_EVERY = 256
_FORK_SUFFIX = re.compile(r"^(.*) \(fork(?: (\d+))?\)$", re.DOTALL)


async def fork_session(store: SessionStore, session_id: str, *, before: int | None = None) -> SessionHeader:
    """以会话记录中 seq < before 的部分为前缀创建一个新会话，返回新会话的头记录；原会话不变。

    before 为 None 时复制全部记录。新会话不被打开：返回时 writer 已关闭，调用方按需 resume。

    Raises:
        SessionNotFoundError: 没有该会话（B2001）。
        SessionInvalidError: 原会话记录损坏（B2007）。
        InvalidParameterError: before 不是合法边界：一条只含用户输入的 ModelRequest 记录的 seq（A0004）。
        RunBusyError: before 为 None 而原会话最后一次运行没有结束（B2002）。
    """
    records = await store.read(session_id)
    _check_boundary(records, before)
    prefix = records if before is None else records[:before]  # seq 从 0 连续，等于下标
    origin = records[0].data
    assert isinstance(origin, SessionHeader)
    params = session_params(records)
    at = datetime.now(UTC)
    header = SessionHeader(
        id=new_session_id(at),
        created_at=at,
        cwd=origin.cwd,
        agent=origin.agent,
        model=params.model,
        interactive=origin.interactive,
    )
    writer = await store.create(header)
    try:
        for count, record in enumerate(prefix[1:], start=1):
            if isinstance(record, MessageRecord):
                writer.append(record.data)
            elif isinstance(record, CompactionRecord):
                writer.append_compaction(record.data)
            elif isinstance(record, PruneRecord):
                writer.append_prune(record.data.before)
            if count % _YIELD_EVERY == 0:
                await asyncio.sleep(0)
        title = fork_title(params.title) if params.title is not None else None
        if params.model_settings != SessionModelSettings() or title is not None:
            writer.write(
                SessionUpdatedData(at=at, model=params.model, model_settings=params.model_settings, title=title)
            )
    except BaseException:
        with contextlib.suppress(Exception):
            await writer.close()
        await store.delete(header.id)
        raise
    await writer.close()
    return header


def fork_title(title: str) -> str:
    """分叉会话的标题：`标题 (fork)`、`标题 (fork 2)`……后缀只出现一次，结果不超过 80 个字符。"""
    match = _FORK_SUFFIX.match(title)
    if match is None:
        base, generation = title, 0
    else:
        base, generation = match.group(1), int(match.group(2) or 1)
    suffix = " (fork)" if generation == 0 else f" (fork {generation + 1})"
    if len(base) + len(suffix) > TITLE_MAX:
        base = base[: TITLE_MAX - len(suffix)].rstrip()
    return base + suffix


def _check_boundary(records: list[SessionRecord], before: int | None) -> None:
    if before is None:
        runs = [record for record in records if isinstance(record, RunStartedRecord | RunEndedRecord)]
        if runs and isinstance(runs[-1], RunStartedRecord):
            raise RunBusyError("The last run of this session has not ended; wait for it, interrupt it, or reopen it.")
        return
    record = records[before] if 0 < before < len(records) else None
    if not (
        isinstance(record, MessageRecord)
        and isinstance(record.data, ModelRequest)
        and record.data.parts
        and all(isinstance(part, UserPromptPart) for part in record.data.parts)
    ):
        raise InvalidParameterError(f"before={before} is not a user input of this session")
