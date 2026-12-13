"""验证 Loguru 集中配置、测试注入和本机日志文件边界。"""

import io
import json
from pathlib import Path
from typing import Any

import pytest
from loguru import logger

from ello.core.logging import configure_logging


def test_reconfiguration_does_not_duplicate_records() -> None:
    """重复配置替换已有 sink，不重复输出同一业务日志。"""
    sink = io.StringIO()
    configure_logging(sink)
    configure_logging(sink)
    logger.info("one record")
    lines = sink.getvalue().splitlines()
    assert len(lines) == 1
    assert json.loads(lines[0])["record"]["message"] == "one record"
    logger.remove()


def test_file_logging_also_emits_once_to_stdout(tmp_path: Path, capsys: pytest.CaptureFixture[str]) -> None:
    path = tmp_path / "ello.log"
    configure_logging(path)
    configure_logging(path)
    logger.info("service event")
    logger.remove()
    for output in (capsys.readouterr().out, path.read_text(encoding="utf-8")):
        assert json.loads(output)["record"]["message"] == "service event"


def test_file_logging_rotation_retention_and_directory(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    """本机诊断文件使用规定轮转保留策略，并与会话文件分离。

    Args:
        tmp_path: 测试提供的独立文件目录。
        monkeypatch: 观察 sink 装配参数。
    """
    captured: dict[str, Any] = {}
    original = logger.add

    def add(sink: Any, **options: Any) -> int:
        """记录 sink 配置后执行真实 Loguru 装配。

        Args:
            sink: 目标文件路径。
            options: 轮转、保留和序列化配置。

        Returns:
            真实 Loguru handler 标识。
        """
        captured.update(options)
        return original(sink, **options)

    monkeypatch.setattr(logger, "add", add)
    configure_logging(tmp_path / "logs" / "ello.log")
    logger.info("diagnostic")
    logger.complete()
    logger.remove()
    assert captured["rotation"] == "10 MB"
    assert captured["retention"] == 5
    assert captured["compression"] == "gz"
    assert captured["enqueue"] and captured["serialize"]
    assert json.loads((tmp_path / "logs/ello.log").read_text(encoding="utf-8"))["record"]["message"] == "diagnostic"
    assert [path.name for path in tmp_path.iterdir()] == ["logs"]


MARKER_LOCAL_VALUE = "MARKER-local-value-5e2b"


def _fail_with(api_key: str) -> None:
    prefix = api_key[:24]
    raise RuntimeError("request failed" + prefix[:0])


def _log_failure() -> None:
    try:
        _fail_with(MARKER_LOCAL_VALUE)
    except RuntimeError:
        logger.exception("model request failed")


def test_exception_logs_on_a_stream_carry_the_traceback_but_no_local_values() -> None:
    sink = io.StringIO()
    configure_logging(sink)
    _log_failure()
    logger.remove()
    record = json.loads(sink.getvalue())
    assert "_fail_with" in record["text"] and "RuntimeError: request failed" in record["text"]
    assert MARKER_LOCAL_VALUE not in sink.getvalue()


def test_exception_logs_in_the_file_carry_no_local_values(tmp_path: Path) -> None:
    configure_logging(tmp_path / "logs" / "ello.log")
    _log_failure()
    logger.complete()
    logger.remove()
    text = (tmp_path / "logs/ello.log").read_text(encoding="utf-8")
    assert "RuntimeError: request failed" in json.loads(text)["text"]
    assert MARKER_LOCAL_VALUE not in text


def test_stdlib_intercept_dev_format_and_contextualize(monkeypatch: pytest.MonkeyPatch) -> None:
    import logging

    sink = io.StringIO()
    monkeypatch.setenv("ELLO_LOG_FORMAT", "dev")
    configure_logging(sink, level="INFO")
    with logger.contextualize(request_id="req-1", session_id="s-1", run_id="r-1"):
        logging.getLogger("uvicorn").info("uvicorn ready")
        logging.getLogger("httpx").warning("httpx retry")
    logger.remove()

    output = sink.getvalue()
    assert "uvicorn ready" in output
    assert "httpx retry" in output
    assert "req-1" in output and "s-1" in output and "r-1" in output
