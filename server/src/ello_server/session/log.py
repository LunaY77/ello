"""SessionLog：会话 JSONL 事实文件的追加与读取，实现 Agent 的 MessageLog 端口。"""

import asyncio
import os
from pathlib import Path
from typing import BinaryIO

from pydantic_ai.messages import ModelMessage
from pydantic_core import from_json

from ello_server.agent import Checkpoint
from ello_server.errors import SessionInvalidError

from .records import (
    RECORD,
    CompactionRecord,
    HeaderRecord,
    MessageRecord,
    RunEndedData,
    RunEndedRecord,
    RunStartedData,
    RunStartedRecord,
    SessionHeader,
    SessionRecord,
)

type RunRecordData = RunStartedData | RunEndedData


class SessionLog:
    """按 seq 连续追加记录；每条记录写入后立即 flush，`sync` 执行 fsync。"""

    def __init__(self, path: Path, file: BinaryIO, next_seq: int) -> None:
        self.path = path
        self._file = file
        self._seq = next_seq

    @classmethod
    def create(cls, path: Path, header: SessionHeader) -> "SessionLog":
        """创建新文件并写入头记录。

        Raises:
            FileExistsError: 文件已存在。
        """
        path.parent.mkdir(parents=True, exist_ok=True)
        log = cls(path, path.open("xb"), 0)
        log._write(HeaderRecord(seq=0, data=header))
        return log

    @classmethod
    def open(cls, path: Path) -> tuple["SessionLog", list[SessionRecord]]:
        """读取已有文件的全部记录，并打开以继续追加。

        最后一行缺少换行或不是完整的 JSON（写入中途退出）时截断该行。

        Raises:
            SessionInvalidError: 缺少头记录、版本不受支持、seq 不连续或中间记录损坏。
        """
        records, valid_bytes = _parse(path.read_bytes())
        file = path.open("r+b")
        file.truncate(valid_bytes)
        file.seek(valid_bytes)
        return cls(path, file, len(records)), records

    def append(self, message: ModelMessage) -> None:
        """写入一条 `message` 记录。"""
        self._write(MessageRecord(seq=self._seq, data=message))

    def append_compaction(self, checkpoint: Checkpoint) -> None:
        """写入一条 `compaction` 记录。"""
        self._write(CompactionRecord(seq=self._seq, data=checkpoint))

    def write(self, data: RunRecordData) -> None:
        """写入一条 `run.started` 或 `run.ended` 记录。"""
        if isinstance(data, RunStartedData):
            self._write(RunStartedRecord(seq=self._seq, data=data))
        else:
            self._write(RunEndedRecord(seq=self._seq, data=data))

    async def sync(self) -> None:
        """把已写入的记录 fsync 到磁盘。"""
        await asyncio.to_thread(os.fsync, self._file.fileno())

    def close(self) -> None:
        """关闭文件句柄。"""
        self._file.close()

    def _write(self, record: SessionRecord) -> None:
        self._file.write(RECORD.dump_json(record, exclude_none=True) + b"\n")
        self._file.flush()
        self._seq += 1


def _parse(data: bytes) -> tuple[list[SessionRecord], int]:
    lines = data.splitlines(keepends=True)
    if lines and _is_partial(lines[-1]):
        lines.pop()
    records = [_record(index, line) for index, line in enumerate(lines)]
    if not records:
        raise SessionInvalidError("Session file has no header")
    return records, sum(map(len, lines))


def _is_partial(line: bytes) -> bool:
    """写入中途退出留下的尾行：每条记录连同换行一次写入，所以缺少换行或 JSON 不完整的只可能是它。"""
    if not line.endswith(b"\n"):
        return True
    try:
        from_json(line)
    except ValueError:
        return True
    return False


def _record(index: int, line: bytes) -> SessionRecord:
    # JSON 完整但校验失败的行（包括新版本写入的未知 kind）不是残行，不能截断。
    try:
        record = RECORD.validate_json(line)
    except ValueError as exc:  # 包括 ValidationError
        raise SessionInvalidError(f"Session file has an invalid record at line {index + 1}") from exc
    if record.seq != index or isinstance(record, HeaderRecord) != (index == 0):
        raise SessionInvalidError(f"Session file has an unexpected record at line {index + 1}")
    return record
