"""可观测性验收：真实模型下的本地 trace 文件。

仅在 ELLO_LIVE_TESTS=1 时运行。临时 ELLO_HOME，配置复制自 `$ELLO_HOME/config.toml`，打开
`[tracing] exporter = "file"`，挂上 `assembly.hooks` 的会话跑一个调用 read 的任务。
"""

import json
import os
from pathlib import Path

import pytest
from loguru import logger

from ello.assembly import Paths, build
from tests.live.support import WriteConfig, facade_deps
from tests.support import HookedSessions

pytestmark = [
    pytest.mark.live,
    pytest.mark.skipif(os.environ.get("ELLO_LIVE_TESTS") != "1", reason="set ELLO_LIVE_TESTS=1 to call a real model"),
]


async def test_trace_file(tmp_path: Path, write_config: WriteConfig) -> None:
    home = tmp_path / "home"
    write_config(home, '[tracing]\nexporter = "file"\n\n[memory]\nextract = false')
    work = tmp_path / "work"
    work.mkdir()
    (work / "notes.txt").write_text("The code word is quokka-marker-5521.\n")
    assembly = build(Paths(home))
    assert assembly.tracing is not None
    sessions = HookedSessions(facade_deps(assembly.deps), (assembly.tracing,))
    try:
        session = await sessions.create(cwd=work, agent="ello")
        await session.run("Read notes.txt with the read tool and tell me the code word in it.")
        session_id = session.id
    finally:
        await sessions.close_all()
        await assembly.close()
        logger.remove()

    [path] = (home / "traces").glob("traces-*.jsonl")
    spans = [json.loads(line) for line in path.read_text().splitlines()]
    by_id = {span["context"]["span_id"]: span for span in spans}
    run = next(span for span in spans if span["name"] == "invoke_agent ello")
    requests = [span for span in spans if span["name"] == "responses_request"]
    assert requests and all(by_id.get(span["parent_id"], {}).get("name") == "invoke_agent ello" for span in requests)
    assert any(span["attributes"].get("gen_ai.usage.input_tokens", 0) > 0 for span in requests)
    assert any(span["name"] == "execute_tool read" for span in spans)
    assert all(span["attributes"].get("session.id") == session_id for span in spans)
    assert "quokka-marker" not in json.dumps(spans)  # metadata：不导出原文
    run_id = run["attributes"]["ello.run_id"]
    assert run["context"]["trace_id"] == f"0x{run_id}"
