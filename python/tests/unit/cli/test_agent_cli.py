# pyright: strict
"""`ello` Agent CLI 单元测试：memory/ask/browser 命令、Loopback & UDS 传输与防模型拼错 JSON 错误契约。"""

from __future__ import annotations

import asyncio
import json
import sys
import tempfile
from collections.abc import Mapping, Sequence
from pathlib import Path
from typing import Any

import httpx
import pytest
from pydantic import JsonValue
from typer.testing import CliRunner

from ello.api.internal import (
    AskCreatedItem,
    AskResolution,
    InternalBridgeDependencies,
    LocalInternalBridgeServer,
    MemoryScope,
    RunTokenRegistry,
    create_internal_bridge_app,
)
from ello.cli import app, bridge_transport_override
from ello.services.browser.models import (
    BrowserActionEffects,
    BrowserActionRequest,
    BrowserActionResult,
    BrowserBatchRequest,
    BrowserBatchResult,
    BrowserBatchStepResult,
    BrowserExecutionContext,
    BrowserSnapshotResult,
    BrowserTabView,
)

runner = CliRunner()


class _MemoryStub:
    async def search(
        self,
        *,
        bot_id: str,
        project_id: str | None,
        query: str,
        limit: int,
        scope: MemoryScope = "bot",
    ) -> Sequence[Mapping[str, JsonValue]]:
        return [{"topic": "design", "query": query, "scope": scope, "limit": limit}]

    async def read(
        self,
        *,
        bot_id: str,
        project_id: str | None,
        topic: str,
        scope: MemoryScope = "bot",
    ) -> Mapping[str, JsonValue]:
        return {"topic": topic, "content": f"body:{scope}", "revision": "rev_1"}

    async def write(
        self,
        *,
        bot_id: str,
        project_id: str | None,
        topic: str,
        content: str,
        expected_revision: str | None = None,
        scope: MemoryScope = "bot",
    ) -> Mapping[str, JsonValue]:
        return {
            "topic": topic,
            "revision": "rev_2",
            "expected_revision": expected_revision,
            "scope": scope,
            "len": len(content),
        }


class _AskStub:
    async def create_choice_item(
        self,
        *,
        session_id: str,
        bot_id: str,
        run_id: str,
        question: str,
        options: Sequence[str],
        recommended: str | None = None,
        note: str | None = None,
        dispatch_id: str | None = None,
    ) -> AskCreatedItem:
        return AskCreatedItem(
            inbox_item_id="inb_cli_1",
            session_id=session_id,
            run_id=run_id,
            question=question,
            options=tuple(options),
            recommended=recommended,
        )

    async def wait_for_resolution(
        self,
        inbox_item_id: str,
        *,
        timeout_seconds: float | None = None,
    ) -> AskResolution:
        return AskResolution(
            inbox_item_id=inbox_item_id,
            status="resolved",
            approved=True,
            choice="Blue",
            note="confirmed",
        )


class _BrowserStub:
    def _tab(self, tab_id: str = "btab_cli1") -> BrowserTabView:
        return BrowserTabView(
            browser_tab_id=tab_id,
            session_id="ses_cli",
            profile_id="prof_1",
            url="https://example.test",
            title="Test",
            host_kind="headless",
            opened_by="bot:bot_cli",
            last_active_at="2026-12-02T00:00:00Z",
            created_at="2026-12-02T00:00:00Z",
        )

    async def list_tabs(
        self,
        *,
        session_id: str | None = None,
        project_id: str | None = None,
    ) -> list[BrowserTabView]:
        return [self._tab()]

    async def create_tab(
        self,
        *,
        profile_id: str,
        session_id: str | None = None,
        project_id: str | None = None,
        url: str = "about:blank",
        title: str = "",
        is_pinned: bool = False,
        opened_by: str = "user",
        computer_target: str | None = None,
        is_background_workflow: bool = False,
        preferred_host_id: str | None = None,
    ) -> BrowserTabView:
        return self._tab("btab_opened1")

    async def capture_snapshot(
        self,
        browser_tab_id: str,
        *,
        delta: bool = True,
        interactive_only: bool = True,
        compact: bool = True,
        selector: str | None = None,
        ctx: BrowserExecutionContext | None = None,
    ) -> BrowserSnapshotResult:
        return BrowserSnapshotResult(
            browser_tab_id=browser_tab_id,
            host_kind="headless",
            url="https://example.test",
            title="Test",
            snapshot="@e1 button OK",
            is_delta=delta,
            preserved_refs=("@e1",),
        )

    async def execute_action(
        self,
        browser_tab_id: str,
        req: BrowserActionRequest,
        *,
        ctx: BrowserExecutionContext | None = None,
    ) -> BrowserActionResult:
        return BrowserActionResult(
            browser_tab_id=browser_tab_id,
            action=req.action,
            ok=True,
            host_kind="headless",
            output=f"did:{req.action}",
            effects=BrowserActionEffects(url="https://example.test", title="Test"),
        )

    async def execute_batch(
        self,
        browser_tab_id: str,
        batch_req: BrowserBatchRequest,
        *,
        ctx: BrowserExecutionContext | None = None,
    ) -> BrowserBatchResult:
        return BrowserBatchResult(
            browser_tab_id=browser_tab_id,
            host_kind="headless",
            ok=True,
            bail=batch_req.bail,
            completed_steps=len(batch_req.steps),
            total_steps=len(batch_req.steps),
            results=tuple(
                BrowserBatchStepResult(index=i, action=step.action, ok=True, output="ok")
                for i, step in enumerate(batch_req.steps)
            ),
        )

    async def close_tab(self, browser_tab_id: str, *, actor: str = "user", force: bool = False) -> None:
        return None

    async def resume_handoff(
        self,
        browser_tab_id: str,
        *,
        action: str = "completed",
        note: str | None = None,
        expected_args_hash: str | None = None,
        decided_via: str = "app",
    ) -> tuple[BrowserTabView, str | None]:
        return self._tab(browser_tab_id), "inb_hr_1"


def _parse_json_stdout(output: str) -> dict[str, Any]:
    parsed: object = json.loads(output.strip())
    assert isinstance(parsed, dict)
    return parsed  # type: ignore[return-value]


@pytest.mark.parametrize(
    ("argv", "expected_code", "hint_fragment"),
    [
        (["memory", "search", "--scpoe", "bot"], "INVALID_ARGS", "ello memory search"),
        (["memory", "search", "--query", "hi", "--scope", "invalid"], "INVALID_ARGS", "ello memory search"),
        (["memory", "search"], "INVALID_ARGS", "ello memory search"),
        (["memory", "read", "--topic", "arch", "--scope", "unknown"], "INVALID_ARGS", "ello memory read"),
        (["memory", "write", "--topic", "arch"], "INVALID_ARGS", "ello memory write"),
        (["memory", "unknown-sub"], "INVALID_ARGS", "ello memory search"),
        (["ask"], "INVALID_ARGS", "ello ask --question"),
        (
            ["ask", "--question", "Pick?", "--option", "A", "--option", "B", "--recommended", "C"],
            "INVALID_ARGS",
            "ello ask --question",
        ),
        (
            ["browser", "snapshot", "--tab-id", "page_not_btab"],
            "INVALID_ARGS",
            "ello browser snapshot",
        ),
        (
            ["browser", "action", "--tab-id", "btab_1", "--action", "goto"],
            "INVALID_ARGS",
            "ello browser action",
        ),
        (
            [
                "browser",
                "action",
                "--tab-id",
                "btab_1",
                "--action",
                "fill",
                "--value",
                "abc",
                "--secret-ref",
                "sec_1",
            ],
            "INVALID_ARGS",
            "ello browser action",
        ),
        (
            ["browser", "batch", "--tab-id", "btab_1", "--steps-json", "{not-a-list}"],
            "INVALID_ARGS",
            "ello browser batch",
        ),
        (
            ["browser", "handoff-resume", "--tab-id", "btab_1", "--action", "bogus"],
            "INVALID_ARGS",
            "ello browser handoff-resume",
        ),
    ],
)
def test_agent_cli_typo_and_validation_errors_emit_structured_json_with_usage_hint(
    argv: list[str],
    expected_code: str,
    hint_fragment: str,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setenv("ELLO_BRIDGE_URL", "http://127.0.0.1:41234")
    monkeypatch.setenv("ELLO_RUN_TOKEN", "tok_test_valid_123456")

    result = runner.invoke(app, argv)
    assert result.exit_code != 0
    payload = _parse_json_stdout(result.output)
    assert payload["ok"] is False
    assert payload["error_code"] == expected_code
    assert isinstance(payload["message"], str) and payload["message"]
    assert isinstance(payload["usage_hint"], str)
    assert "\n" not in payload["usage_hint"]
    assert hint_fragment in payload["usage_hint"]


def test_agent_cli_missing_credentials_and_non_loopback_rejected_as_json(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv("ELLO_BRIDGE_URL", raising=False)
    monkeypatch.delenv("ELLO_RUN_TOKEN", raising=False)

    missing_res = runner.invoke(app, ["memory", "search", "--query", "hello", "--json"])
    assert missing_res.exit_code != 0
    missing_json = _parse_json_stdout(missing_res.output)
    assert missing_json["ok"] is False
    assert missing_json["error_code"] == "MISSING_BRIDGE_CREDENTIALS"
    assert "ello memory search" in missing_json["usage_hint"]

    monkeypatch.setenv("ELLO_BRIDGE_URL", "http://10.0.0.5:8080")
    monkeypatch.setenv("ELLO_RUN_TOKEN", "tok_123456")
    remote_res = runner.invoke(app, ["memory", "search", "--query", "hello", "--json"])
    assert remote_res.exit_code != 0
    remote_json = _parse_json_stdout(remote_res.output)
    assert remote_json["ok"] is False
    assert remote_json["error_code"] == "INVALID_BRIDGE_URL"


def test_agent_cli_mock_transport_server_error_forwarding(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("ELLO_BRIDGE_URL", "http://127.0.0.1:41999")
    monkeypatch.setenv("ELLO_RUN_TOKEN", "tok_mock_123456")

    def _handler(request: httpx.Request) -> httpx.Response:
        assert request.headers["authorization"] == "Bearer tok_mock_123456"
        return httpx.Response(
            409,
            json={
                "ok": False,
                "error_code": "REVISION_CONFLICT",
                "message": "expected rev_1, current rev_2",
                "retryable": True,
                "details": {"expected_revision": 1},
            },
        )

    with bridge_transport_override(httpx.MockTransport(_handler)):
        res = runner.invoke(
            app,
            [
                "memory",
                "write",
                "--topic",
                "arch",
                "--content",
                "rev-2",
                "--expected-revision",
                "rev_1",
                "--json",
            ],
        )
    assert res.exit_code != 0
    body = _parse_json_stdout(res.output)
    assert body["ok"] is False
    assert body["error_code"] == "REVISION_CONFLICT"
    assert "ello memory write" in body["usage_hint"]


async def test_agent_cli_end_to_end_over_loopback_and_uds(monkeypatch: pytest.MonkeyPatch) -> None:
    registry = RunTokenRegistry()
    deps = InternalBridgeDependencies(
        token_registry=registry,
        memory_port=_MemoryStub(),
        ask_port=_AskStub(),
        browser_port=_BrowserStub(),
    )
    bridge_app = create_internal_bridge_app(deps)
    issued = registry.issue(run_id="run_cli", session_id="ses_cli", bot_id="bot_cli")

    # 1. Loopback HTTP 传输全命令实测
    loopback_srv = LocalInternalBridgeServer(bridge_app, host="127.0.0.1", port=0)
    async with loopback_srv.running() as base_url:
        monkeypatch.setenv("ELLO_BRIDGE_URL", base_url)
        monkeypatch.setenv("ELLO_RUN_TOKEN", issued.token)

        def _run_cli(argv: list[str]) -> tuple[int, dict[str, Any]]:
            res = runner.invoke(app, argv)
            return res.exit_code, _parse_json_stdout(res.output)

        code, body = await asyncio.to_thread(
            _run_cli, ["memory", "search", "--query", "adr", "--scope", "project", "--json"]
        )
        assert code == 0 and body["ok"] is True and body["scope"] == "project"

        code, body = await asyncio.to_thread(
            _run_cli,
            ["memory", "write", "--topic", "adr", "--content", "hello", "--expected-revision", "rev_1", "--json"],
        )
        assert code == 0 and body["data"]["revision"] == "rev_2"

        code, body = await asyncio.to_thread(
            _run_cli,
            [
                "ask",
                "--question",
                "Favorite color?",
                "--option",
                "Blue",
                "--option",
                "Green",
                "--recommended",
                "Blue",
                "--wait",
                "--json",
            ],
        )
        assert code == 0 and body["status"] == "resolved" and body["choice"] == "Blue"

        code, body = await asyncio.to_thread(
            _run_cli, ["browser", "open", "--profile-id", "prof_1", "--url", "https://example.test", "--json"]
        )
        assert code == 0 and body["data"]["browser_tab_id"] == "btab_opened1"

        code, body = await asyncio.to_thread(
            _run_cli, ["browser", "snapshot", "--tab-id", "btab_opened1", "--delta", "--json"]
        )
        assert code == 0 and body["data"]["is_delta"] is True

        code, body = await asyncio.to_thread(
            _run_cli,
            ["browser", "action", "--tab-id", "btab_opened1", "--action", "click", "--ref", "@e1", "--json"],
        )
        assert code == 0 and body["data"]["output"] == "did:click"

        code, body = await asyncio.to_thread(
            _run_cli,
            [
                "browser",
                "batch",
                "--tab-id",
                "btab_opened1",
                "--steps-json",
                '[{"action":"click","ref":"@e1"}]',
                "--json",
            ],
        )
        assert code == 0 and body["data"]["completed_steps"] == 1

        code, body = await asyncio.to_thread(_run_cli, ["browser", "close", "--tab-id", "btab_opened1", "--json"])
        assert code == 0 and body["data"]["closed"] is True

    # 2. Unix Domain Socket 传输实测（Windows 内部桥接明确回退 loopback，仅在 POSIX 校验 UDS）
    if sys.platform != "win32":
        with tempfile.TemporaryDirectory(dir="/tmp", prefix="ello-cli-uds-") as short_dir:
            uds_path = Path(short_dir) / "bridge.sock"
            uds_srv = LocalInternalBridgeServer(bridge_app, uds_path=uds_path)
            async with uds_srv.running() as uds_url:
                monkeypatch.setenv("ELLO_BRIDGE_URL", uds_url)
                monkeypatch.setenv("ELLO_RUN_TOKEN", issued.token)

                def _run_uds_read() -> tuple[int, dict[str, Any]]:
                    res = runner.invoke(app, ["memory", "read", "--topic", "adr", "--scope", "personal", "--json"])
                    return res.exit_code, _parse_json_stdout(res.output)

                code, body = await asyncio.to_thread(_run_uds_read)
                assert code == 0
                assert body["ok"] is True
                assert body["scope"] == "personal"
                assert body["data"]["content"] == "body:personal"
