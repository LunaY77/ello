# pyright: strict
"""单元测试与集成测试：跨四大引擎 `RunArtifactCollector` 产物采集与 `ELLO_CHAT_SCRATCH_DIR` 注入。"""

from __future__ import annotations

import json
import secrets
from pathlib import Path

import pytest

from ello.assembly import AppRuntime, Paths, build_runtime
from ello.core.settings import ElloConfig
from ello.services.bots.models import CreateBotInput
from ello.services.harness import (
    ExecutionBoundary,
    HarnessRunRequest,
    SkillProbeService,
    build_run_scoped_env,
)
from ello.services.harness.codex import _codex_exec_shell_env_flags  # pyright: ignore[reportPrivateUsage]
from ello.services.harness.codex_rpc import build_codex_thread_config
from ello.services.runs.journal import SessionJournalMessageLog
from ello.services.sessions import SessionCreateRequest
from ello.services.workbench import (
    ELLO_CHAT_SCRATCH_DIR_ENV,
    CollectedToolEvent,
    RunArtifactCollector,
    ensure_session_scratch_dir_sync,
    snapshot_dir_mtimes_sync,
)
from ello_agent import AgentSpec
from ello_agent.messages import (
    AssistantMessageItem,
    FunctionCallItem,
    FunctionCallOutputItem,
    ItemMeta,
    Message,
    OutputTextPart,
)
from ello_agent.session import ChangedFileEntry


@pytest.mark.asyncio
async def test_artifact_collector_aggregates_deduplicates_filters_noise_and_sorts(tmp_path: Path) -> None:
    ws = tmp_path / "workspace"
    ws.mkdir()
    (ws / "docs").mkdir()
    (ws / "assets").mkdir()
    (ws / "src").mkdir()
    (ws / "docs" / "plan.md").write_text("# Plan", encoding="utf-8")
    (ws / "assets" / "arch.png").write_bytes(b"\x89PNG\r\n\x1a\n")
    (ws / "data.json").write_text("{}", encoding="utf-8")
    (ws / "src" / "main.py").write_text("print('hi')", encoding="utf-8")

    scratch = ensure_session_scratch_dir_sync(tmp_path / "ello_home", "sess_art")
    (scratch / "preexisting.html").write_text("<html>old</html>", encoding="utf-8")
    baseline = snapshot_dir_mtimes_sync(scratch)

    # Run 期间在 scratch 新建两张 HTML（其中一张通过 ::ello-visual 嵌入）
    (scratch / "report.html").write_text("<html>new</html>", encoding="utf-8")
    (scratch / "chart-card.html").write_text("<html>card</html>", encoding="utf-8")

    tool_events = (
        CollectedToolEvent(
            name="write_file",
            arguments_json=json.dumps({"path": str(ws / "src" / "main.py")}),
            failed=False,
        ),
        # 噪音路径必须全部剔除
        CollectedToolEvent(
            name="write",
            arguments_json=json.dumps({"file_path": "node_modules/pkg/index.js"}),
            failed=False,
        ),
        CollectedToolEvent(
            name="edit",
            arguments_json=json.dumps({"path": "uv.lock"}),
            failed=False,
        ),
        CollectedToolEvent(
            name="write",
            arguments_json=json.dumps({"path": ".git/config"}),
            failed=False,
        ),
        CollectedToolEvent(
            name="write",
            arguments_json=json.dumps({"path": "pkg/__pycache__/a.pyc"}),
            failed=False,
        ),
        # 失败的工具调用不计入产物
        CollectedToolEvent(
            name="write",
            arguments_json=json.dumps({"path": "src/failed.py"}),
            failed=True,
        ),
    )
    changed_files = (
        ChangedFileEntry(path="data.json", change_type="added"),
        ChangedFileEntry(path="deleted.py", change_type="deleted"),
    )
    assistant_text = (
        f"已完成方案 docs/plan.md，架构图见 file://{(ws / 'assets' / 'arch.png').as_posix()}。\n"
        "```bash\n# 代码块里的虚构路径不应采集\ncat docs/fake.md\n```\n"
        '::ello-visual{file="chart-card.html" title="延迟图"}\n'
        "不存在的引用 docs/missing.md 也不应入列。"
    )

    collector = RunArtifactCollector()
    artifacts = await collector.collect(
        tool_events=tool_events,
        changed_files=changed_files,
        scratch_dir=scratch,
        scratch_baseline_mtimes=baseline,
        assistant_text=assistant_text,
        workspace_root=ws,
    )

    categories = [a.category for a in artifacts]
    # 排序红线：html > markdown > image > data > code
    assert categories == ["html", "html", "markdown", "image", "data", "code"]
    labels = [a.label for a in artifacts]
    assert labels == ["chart-card.html", "report.html", "plan.md", "arch.png", "data.json", "main.py"]
    assert "preexisting.html" not in labels

    chart_item = next(a for a in artifacts if a.label == "chart-card.html")
    assert chart_item.embedded_visual is True
    assert chart_item.source == "scratch"


def test_chat_scratch_dir_env_injected_across_all_harnesses(tmp_path: Path) -> None:
    scratch = ensure_session_scratch_dir_sync(tmp_path, "sess_env_4")
    req = HarnessRunRequest(
        run_id="run_env_1",
        session_id="sess_env_4",
        bot_id="bot_env_1",
        boundary=ExecutionBoundary(cwd=tmp_path, roots=(tmp_path, scratch)),
        agent_spec=AgentSpec(name="dev", prompt="test"),
        bridge_url="http://127.0.0.1:18787",
        run_token=secrets.token_hex(12),
        ello_home=tmp_path,
        chat_scratch_dir=scratch,
    )

    # Native / Claude / AGY(--print) 均经 build_run_scoped_env 注入
    scoped = build_run_scoped_env(req)
    assert scoped[ELLO_CHAT_SCRATCH_DIR_ENV] == str(scratch)

    # Codex exec 轨
    exec_flags = _codex_exec_shell_env_flags(req)
    assert any(f"shell_environment_policy.set.{ELLO_CHAT_SCRATCH_DIR_ENV}=" in f for f in exec_flags)

    # Codex app-server RPC 轨
    rpc_cfg = build_codex_thread_config(req)
    assert rpc_cfg[f"shell_environment_policy.set.{ELLO_CHAT_SCRATCH_DIR_ENV}"] == str(scratch)

    # AGY 共享进程通过 boundary.roots 放行写权限
    assert scratch in req.boundary.roots


_TEST_CONFIG = """
[models.roles]
primary = "flash"

[models.profiles.flash]
base_url = "https://example.invalid/v1"
api_model = "flash-model"
"""


def _make_runtime(tmp_path: Path, token: str) -> tuple[Paths, AppRuntime]:
    home = tmp_path / "ello_home"
    home.mkdir(parents=True, exist_ok=True)
    cfg = home / "config.toml"
    cfg.write_text(_TEST_CONFIG, encoding="utf-8")
    cfg.chmod(0o600)
    paths = Paths(home)
    return paths, build_runtime(paths, config=ElloConfig.load(paths.config), api_token=token, configure_logs=False)


@pytest.mark.asyncio
async def test_native_journal_message_log_enriches_assistant_deliverables(tmp_path: Path) -> None:
    paths, runtime = _make_runtime(tmp_path, "tok-native-deliv")
    await runtime.start(start_internal_bridge=False, start_workflows=False, start_connectors=False)
    try:
        bot = await runtime.modules.bot_registry.create(CreateBotInput(name="deliv-bot"))
        session = await runtime.modules.session_manager.create_session(
            SessionCreateRequest(bot_id=bot.id, session_kind="project", title="Deliv")
        )
        ws = tmp_path / "ws"
        ws.mkdir()
        (ws / "guide.md").write_text("# Guide", encoding="utf-8")
        scratch = ensure_session_scratch_dir_sync(paths.home, session.id)

        msg_log = SessionJournalMessageLog(
            runtime.session_journal,
            session_id=session.id,
            run_id="run_nat_1",
            workspace_root=ws,
            scratch_dir=scratch,
        )
        (scratch / "card.html").write_text("<html>ok</html>", encoding="utf-8")
        msg_log.append(
            Message(
                item=FunctionCallItem(call_id="c1", name="write_file", arguments=json.dumps({"path": "guide.md"})),
                meta=ItemMeta(run_id="run_nat_1"),
            )
        )
        msg_log.append(
            Message(
                item=FunctionCallOutputItem(call_id="c1", output="ok"),
                meta=ItemMeta(run_id="run_nat_1", outcome="success"),
            )
        )
        msg_log.append(
            Message(
                item=AssistantMessageItem(content=[OutputTextPart(text="Done! See guide.md")]),
                meta=ItemMeta(run_id="run_nat_1"),
            )
        )
        await msg_log.sync()

        from ello_agent.session.records_v4 import ItemRecordV4

        records = await runtime.session_journal.read_active_records(session.id)
        assistant_records = [
            rec for rec in records if isinstance(rec, ItemRecordV4) and isinstance(rec.data.item, AssistantMessageItem)
        ]
        assert len(assistant_records) == 1
        meta = assistant_records[0].data.meta.metadata
        assert isinstance(meta, dict)
        deliverables = meta.get("deliverables")
        assert isinstance(deliverables, list)
        labels = [entry["label"] for entry in deliverables if isinstance(entry, dict)]
        assert labels == ["card.html", "guide.md"]
    finally:
        await runtime.stop()


@pytest.mark.asyncio
async def test_builtin_skills_include_ello_space_and_chat_visuals(tmp_path: Path) -> None:
    probe = SkillProbeService(personal_roots=(tmp_path / "skills",), include_builtin=True)
    result = await probe.scan(project_root=tmp_path)
    names = {item.name for item in result.items}
    assert "ello-space" in names
    assert "ello-chat-visuals" in names


@pytest.mark.asyncio
async def test_artifact_collector_io_error_isolated_on_external_and_native_paths(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """回归 P1-1：产物采集发生 OSError 时必须降级跳过，绝不能破坏外部或 Native Run 的完成态与回复落盘。"""
    from ello.services.runs import journal as journal_mod
    from ello.services.runs.consistency import WritebackConsistencyGuard
    from ello.services.runs.outcome import RunOutcomePersister
    from ello.services.runs.ports import HarnessRunOutcome
    from ello.services.runs.state import ActiveRun

    paths, runtime = _make_runtime(tmp_path, "tok-io-err")
    await runtime.start(start_internal_bridge=False, start_workflows=False, start_connectors=False)
    try:
        bot = await runtime.modules.bot_registry.create(CreateBotInput(name="io-err-bot"))
        session = await runtime.modules.session_manager.create_session(
            SessionCreateRequest(bot_id=bot.id, session_kind="project", title="IO Err")
        )
        ws = tmp_path / "ws_io"
        ws.mkdir()
        scratch = ensure_session_scratch_dir_sync(paths.home, session.id)

        def _boom(*_args: object, **_kwargs: object) -> object:
            raise OSError("simulated disk read failure")

        # 1. NativeHarness 路径：_enrich_assistant_deliverables 捕获 OSError，原消息正常落盘
        monkeypatch.setattr(journal_mod, "collect_run_artifacts_sync", _boom)
        msg_log = SessionJournalMessageLog(
            runtime.session_journal,
            session_id=session.id,
            run_id="run_nat_err",
            workspace_root=ws,
            scratch_dir=scratch,
        )
        msg_log.append(
            Message(
                item=AssistantMessageItem(content=[OutputTextPart(text="Native reply survives")]),
                meta=ItemMeta(run_id="run_nat_err"),
            )
        )
        await msg_log.sync()

        from ello_agent.session.records_v4 import ItemRecordV4

        records = await runtime.session_journal.read_active_records(session.id)
        assistant_records = [
            rec for rec in records if isinstance(rec, ItemRecordV4) and isinstance(rec.data.item, AssistantMessageItem)
        ]
        assert len(assistant_records) == 1
        assert assistant_records[0].data.meta.metadata is None

        # 2. 外部 Harness 路径：RunOutcomePersister._collect_assistant_metadata 捕获 OSError 并返回 None
        def _noop_publish(_sid: str, _hid: object, _rid: str, _state: str) -> None:
            return None

        persister = RunOutcomePersister(
            db=runtime.db,
            journal=runtime.session_journal,
            realtime=runtime.realtime_hub,
            consistency=WritebackConsistencyGuard({}),
            publish_run_state=_noop_publish,
        )

        async def _async_boom(*_args: object, **_kwargs: object) -> object:
            raise OSError("simulated external collect failure")

        monkeypatch.setattr(persister._artifact_collector, "collect", _async_boom)  # pyright: ignore[reportPrivateUsage]
        active = ActiveRun(
            run_id="run_ext_err",
            session_id=session.id,
            bot_id=bot.id,
            harness_id="claude",
            priority=0,
            is_background=False,
            effective_cwd=str(ws),
        )
        outcome = HarnessRunOutcome(status="completed", assistant_text="External reply survives")
        meta = await persister._collect_assistant_metadata(active, outcome)  # pyright: ignore[reportPrivateUsage]
        assert meta is None
    finally:
        await runtime.stop()


def test_changed_files_tracker_filters_chat_scratch_paths(tmp_path: Path) -> None:
    """回归 P2-3：ChangedFilesTracker 必须过滤 ELLO_CHAT_SCRATCH_DIR 与 chat-scratch 临时视觉文件噪音。"""
    from ello.services.harness.changed_files import ChangedFilesTracker

    ws = tmp_path / "workspace"
    ws.mkdir()
    ello_home = tmp_path / "ello_home"
    scratch = ensure_session_scratch_dir_sync(ello_home, "sess_cf_filter")
    custom_scratch = tmp_path / "custom-scratch"
    custom_scratch.mkdir()

    tracker = ChangedFilesTracker(exclude_roots=(scratch, custom_scratch))
    tracker.record(str(scratch / "pr144-metrics.html"), cwd=ws, change_type="added", additions=88)
    tracker.record(str(custom_scratch / "chart.html"), cwd=ws, change_type="added", additions=42)
    tracker.record(
        "/Users/demo/.ello/chat-scratch/c4087020512a239fd39a28cf3108849b/card.html",
        cwd=ws,
        change_type="added",
        additions=12,
    )
    tracker.record(str(ws / "docs" / "stage-report.md"), cwd=ws, change_type="added", additions=5)

    snapshot = tracker.snapshot()
    assert [entry.path for entry in snapshot] == ["docs/stage-report.md"]
