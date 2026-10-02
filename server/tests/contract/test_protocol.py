"""跨语言 fixtures：Python 录制的请求、响应与通知，以及 TypeScript 构造的请求，都按方法表的模型往返。"""

import json
import re
from pathlib import Path
from typing import Any

import pytest
from pydantic import TypeAdapter, ValidationError

from ello_server.devtools import codegen
from ello_server.errors import ErrorCode, InternalError
from ello_server.protocol import (
    HANDSHAKE,
    METHODS,
    NOTIFICATIONS,
    ErrorResponse,
    Notification,
    PrintResult,
    Response,
    StreamHeader,
)
from ello_server.protocol.errors import error_response

ROOT = Path(__file__).resolve().parents[3]
FIXTURES = ROOT / "api/fixtures/v1"
PARAMS: dict[str, TypeAdapter[Any]] = {"handshake": TypeAdapter(HANDSHAKE[0])}
PARAMS.update({name: TypeAdapter(method.params) for name, method in METHODS.items()})
RESULTS: dict[str, TypeAdapter[Any]] = {"handshake": TypeAdapter(HANDSHAKE[1])}
RESULTS.update({name: method.result for name, method in METHODS.items()})


def fixture(path: str) -> Any:
    return json.loads((FIXTURES / path).read_text())


def round_trips(adapter: TypeAdapter[Any], raw: Any, *, unset: bool = False) -> None:
    """校验后 dump 回原样；params 方向省略的字段会被填上默认值，以 exclude_unset 比较。"""
    assert adapter.dump_python(adapter.validate_python(raw), mode="json", exclude_unset=unset) == raw


@pytest.mark.parametrize("method", sorted(PARAMS))
def test_every_method_has_a_python_and_a_typescript_fixture(method: str) -> None:
    recorded = fixture(f"methods/{method}.json")
    round_trips(PARAMS[method], recorded["request"]["params"], unset=True)
    round_trips(TypeAdapter(Response), recorded["response"])
    round_trips(RESULTS[method], recorded["response"]["result"])
    typescript = fixture(f"typescript/methods/{method}.json")
    round_trips(PARAMS[method], typescript["params"], unset=True)
    with pytest.raises(ValidationError):
        PARAMS[method].validate_python({**typescript["params"], "unexpected": True})


@pytest.mark.parametrize("name", sorted(NOTIFICATIONS))
def test_every_notification_has_a_fixture(name: str) -> None:
    found = [path for path in (FIXTURES / "notifications").glob(f"{name}*.json")]
    assert found
    for path in found:
        raw = json.loads(path.read_text())
        round_trips(TypeAdapter(Notification), raw)
        round_trips(NOTIFICATIONS[name], raw["params"])


def test_stream_frames_decode_in_order() -> None:
    lines = [json.loads(line) for line in (FIXTURES / "streams/tools.jsonl").read_text().splitlines()]
    round_trips(RESULTS["session.create"], lines[0]["result"])
    revisions = []
    for line in lines[1:]:
        round_trips(NOTIFICATIONS[line["method"]], line["params"])
        revisions.append(line["params"]["revision"])
    assert revisions == sorted(revisions) and revisions[0] > lines[0]["result"]["revision"]
    kinds = [
        line["params"]["body"]["record"]["kind"] for line in lines[1:] if line["params"]["body"]["type"] == "record"
    ]
    assert kinds[0] == "session.updated" and kinds[-1] == "run.ended"


def test_stream_json_is_a_header_then_session_events() -> None:
    lines = [json.loads(line) for line in (FIXTURES / "stream-json/tools.jsonl").read_text().splitlines()]
    round_trips(TypeAdapter(StreamHeader), lines[0])
    header = StreamHeader.model_validate(lines[0])
    assert header.type == "stream_header" and header.snapshot.seq == 0
    for line in lines[1:]:
        round_trips(NOTIFICATIONS["session.event"], line)
    streamed = [json.loads(line)["params"] for line in (FIXTURES / "streams/tools.jsonl").read_text().splitlines()[1:]]
    assert lines[1:] == streamed


def test_print_result_requires_every_field() -> None:
    usage = {"input_tokens": 1}
    PrintResult.model_validate(
        {"session_id": "s", "run_id": "r", "status": "completed", "result": "ok", "error": None, "usage": usage}
    )
    with pytest.raises(ValidationError):
        PrintResult.model_validate({"session_id": "s", "run_id": "r", "status": "interrupted", "result": None})


@pytest.mark.parametrize("path", sorted(p.name for p in (FIXTURES / "errors").glob("*.json")))
def test_error_fixtures_are_error_responses(path: str) -> None:
    raw = fixture(f"errors/{path}")
    round_trips(TypeAdapter(ErrorResponse), raw["response"])


def test_error_codes_are_unique_and_safely_mapped() -> None:
    codes = [code.value for code in ErrorCode]
    assert len(codes) == len(set(codes))
    assert all(re.fullmatch(r"[ABC][0-9]{4}", code) for code in codes)
    cause = RuntimeError("private diagnostic")
    assert "private diagnostic" not in error_response(cause, "request").model_dump_json()
    assert InternalError(cause).__cause__ is cause


def test_schema_check_reports_drift(tmp_path: Path) -> None:
    codegen.generate(tmp_path)
    assert codegen.check(tmp_path) == []
    (tmp_path / "api/schema/v1/protocol.schema.json").write_text("{}")
    (tmp_path / "api/fixtures/v1/methods/session.list.json").unlink()
    assert codegen.check(tmp_path) == [
        "api/schema/v1/protocol.schema.json",
        "api/fixtures/v1/methods/session.list.json",
    ]
