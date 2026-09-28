"""验证 Loguru 集中配置、测试注入和本机日志文件边界。"""

import io
import json
from pathlib import Path

import pytest
from loguru import logger

from ello_server.observability import configure_logging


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


def test_file_logging_rotation_retention_and_directory(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    """本机诊断文件使用规定轮转保留策略，并与会话文件分离。

    Args:
        tmp_path: 测试提供的独立文件目录。
        monkeypatch: 临时设置 ELLO_HOME 并观察 sink 装配参数。
    """
    captured = {}
    original = logger.add

    def add(sink, **options):
        """记录 sink 配置后执行真实 Loguru 装配。

        Args:
            sink: 目标文件路径。
            options: 轮转、保留和序列化配置。

        Returns:
            真实 Loguru handler 标识。
        """
        captured.update(options)
        return original(sink, **options)

    monkeypatch.setenv("ELLO_HOME", str(tmp_path))
    monkeypatch.setattr(logger, "add", add)
    configure_logging()
    logger.info("diagnostic")
    logger.complete()
    logger.remove()
    assert captured["rotation"] == "20 MB"
    assert captured["retention"] == "7 days"
    assert captured["compression"] == "gz"
    assert captured["enqueue"] and captured["serialize"]
    assert json.loads((tmp_path / "logs/ello.log").read_text())["record"]["message"] == "diagnostic"
    assert not (tmp_path / "sessions").exists()
