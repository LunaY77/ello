"""可观测性验收：真实模型下的本地 trace 文件与 Trajectory。

仅在 ELLO_LIVE_TESTS=1 时运行。临时 ELLO_HOME，配置复制自 `$ELLO_HOME/config.toml`，打开
`[tracing] exporter = "file"` 与 `[trajectory] enabled = true`，经 Engine 跑一个调用 read 的任务。
"""

import json
import os
from pathlib import Path

import pytest
from loguru import logger

from ello.assembly import LOCAL, Paths, build
from ello.runtime import Engine
from ello.trajectory import Trajectory
from tests.live.test_engine import until_idle
from tests.live.test_live_print import PROFILE

pytestmark = [
    pytest.mark.live,
    pytest.mark.skipif(os.environ.get("ELLO_LIVE_TESTS") != "1", reason="set ELLO_LIVE_TESTS=1 to call a real model"),
]


async def test_trace_file_and_trajectory(tmp_path: Path) -> None:
    home = tmp_path / "home"
    home.mkdir()
    source = Paths.from_env().config.read_text()
    lines = [line for line in source.splitlines() if not line.startswith("primary_model")]
    extra = '[tracing]\nexporter = "file"\n\n[trajectory]\nenabled = true\n\n[memory]\nextract = false\n'
    (home / "config.toml").write_text(f'primary_model = "{PROFILE}"\n' + "\n".join(lines) + "\n" + extra)
    (home / "config.toml").chmod(0o600)
    work = tmp_path / "work"
    work.mkdir()
    (work / "notes.txt").write_text("The code word is quokka-marker-5521.\n")
    assembly = build(LOCAL, Paths(home))
    engine = Engine(assembly.deps, assembly.stores.queue, hooks=assembly.hooks)
    try:
        active = await engine.create(cwd=work, agent="ello")
        _, subscription = active.subscribe()
        await active.submit("Read notes.txt with the read tool and tell me the code word in it.")
        await until_idle(subscription)
        session_id = active.id
    finally:
        await engine.stop()
        await assembly.close()
        logger.remove()

    [path] = (home / "traces").glob("traces-*.jsonl")
    spans = [json.loads(line) for line in path.read_text().splitlines()]
    by_id = {span["context"]["span_id"]: span for span in spans}
    run = next(span for span in spans if span["name"] == "invoke_agent ello")
    requests = [span for span in spans if span["name"] == "litellm_request"]
    assert requests and all(by_id.get(span["parent_id"], {}).get("name") == "invoke_agent ello" for span in requests)
    assert any(span["attributes"].get("gen_ai.usage.input_tokens", 0) > 0 for span in requests)
    assert any(span["name"] == "execute_tool read" for span in spans)
    assert all(span["attributes"].get("session.id") == session_id for span in spans)
    assert "quokka-marker" not in json.dumps(spans)  # metadata：不导出原文
    run_id = run["attributes"]["ello.run_id"]
    assert run["context"]["trace_id"] == f"0x{run_id}"

    trajectory = Trajectory.model_validate_json((home / "trajectories" / session_id / f"{run_id}.json").read_text())
    assert trajectory.quality.usable and trajectory.outcome.usage.prompt_tokens > 0
    assert "action" in [step.role for step in trajectory.steps] and "result" in [step.role for step in trajectory.steps]
