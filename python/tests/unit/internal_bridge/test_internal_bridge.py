# pyright: strict
"""Internal Agent Bridge 单元测试：RunTokenRegistry、回环/UDS、Memory/Ask/Browser 与子路由。"""

from __future__ import annotations

import asyncio
import os
import stat
import sys
import tempfile
from collections.abc import Mapping, Sequence
from pathlib import Path
from typing import Annotated, Any

import httpx
import pytest
from fastapi import APIRouter, Depends
from pydantic import JsonValue

from ello.api.internal import (
    AskCreatedItem,
    AskResolution,
    InternalBridgeDependencies,
    LocalInternalBridgeServer,
    MemoryScope,
    RunTokenRegistry,
    RunTokenScope,
    create_internal_bridge_app,
    mount_internal_subrouter,
    require_run_scope,
    validate_bridge_bind_target,
)
from ello.core.errors import HardBlockedL3Error, RevisionConflictError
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


class _FakeMemoryPort:
    def __init__(self) -> None:
        self.calls: list[tuple[str, MemoryScope, str]] = []
        self.revisions: dict[str, str] = {"arch": "rev_1"}

    async def search(
        self,
        *,
        bot_id: str,
        project_id: str | None,
        query: str,
        limit: int,
        scope: MemoryScope = "bot",
    ) -> Sequence[Mapping[str, JsonValue]]:
        self.calls.append(("search", scope, query))
        return [
            {
                "topic": "arch",
                "snippet": f"scope={scope} bot={bot_id} Authorization: Bearer sk-secret-1234567890abcdef",
            }
        ]

    async def read(
        self,
        *,
        bot_id: str,
        project_id: str | None,
        topic: str,
        scope: MemoryScope = "bot",
    ) -> Mapping[str, JsonValue]:
        self.calls.append(("read", scope, topic))
        return {
            "topic": topic,
            "content": f"notes({scope}) token=ghp_1234567890abcdefghijklmnop",
            "revision": self.revisions.get(topic, "rev_1"),
        }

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
        self.calls.append(("write", scope, topic))
        current = self.revisions.get(topic, "rev_1")
        if expected_revision is not None and expected_revision != current:
            raise RevisionConflictError(
                entity="memory_topic",
                entity_id=topic,
                expected_revision=1,
                current_revision=2,
            )
        next_rev = "rev_2"
        self.revisions[topic] = next_rev
        return {"topic": topic, "revision": next_rev, "bytes": len(content)}


class _FakeAskPort:
    def __init__(self, trace: list[str], *, simulate_timeout: bool = False) -> None:
        self._trace = trace
        self._simulate_timeout = simulate_timeout
        self.last_dispatch_id: str | None = None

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
        self._trace.append("create")
        self.last_dispatch_id = dispatch_id
        return AskCreatedItem(
            inbox_item_id="inb_choice_1",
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
        self._trace.append("wait_start")
        await asyncio.sleep(0.01)
        if self._simulate_timeout:
            self._trace.append("wait_timeout")
            raise TimeoutError("decision timed out")
        self._trace.append("wait_end")
        return AskResolution(
            inbox_item_id=inbox_item_id,
            status="resolved",
            approved=True,
            choice="Option A",
            note="Bearer sk-leak-1234567890abcdef",
        )


class _RecordingSlotReleaser:
    def __init__(self, trace: list[str]) -> None:
        self._trace = trace

    async def release_slot(
        self,
        *,
        run_id: str,
        session_id: str,
        bot_id: str,
        inbox_item_id: str,
    ) -> None:
        self._trace.append(f"release:{run_id}:{inbox_item_id}")

    async def reacquire_slot(
        self,
        *,
        run_id: str,
        session_id: str,
        bot_id: str,
        inbox_item_id: str,
    ) -> None:
        self._trace.append(f"reacquire:{run_id}:{inbox_item_id}")


class _FakeBrowserPort:
    def __init__(self) -> None:
        self.closed_actors: list[str] = []
        self.opened_by_list: list[str] = []
        self.last_ctx: BrowserExecutionContext | None = None

    def _sample_tab(self, tab_id: str = "btab_demo1", opened_by: str = "bot:bot_1") -> BrowserTabView:
        return BrowserTabView(
            browser_tab_id=tab_id,
            session_id="ses_1",
            project_id="proj_1",
            profile_id="prof_1",
            url="https://example.test",
            title="Example",
            host_kind="headless",
            opened_by=opened_by,
            last_active_at="2026-12-02T00:00:00Z",
            created_at="2026-12-02T00:00:00Z",
        )

    async def list_tabs(
        self,
        *,
        session_id: str | None = None,
        project_id: str | None = None,
    ) -> list[BrowserTabView]:
        return [self._sample_tab()]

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
        self.opened_by_list.append(opened_by)
        return self._sample_tab("btab_new1", opened_by=opened_by)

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
        self.last_ctx = ctx
        return BrowserSnapshotResult(
            browser_tab_id=browser_tab_id,
            host_kind="headless",
            url="https://example.test",
            title="Example",
            snapshot="@e1 button Submit Authorization: Bearer sk-snap-1234567890abcdef",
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
        self.last_ctx = ctx
        if req.url and "1password.com" in req.url:
            raise HardBlockedL3Error("Password manager origin hard blocked.")
        return BrowserActionResult(
            browser_tab_id=browser_tab_id,
            action=req.action,
            ok=True,
            host_kind="headless",
            output="clicked @e1 token=sk-act-1234567890abcdef",
            effects=BrowserActionEffects(url="https://example.test", title="Example"),
        )

    async def execute_batch(
        self,
        browser_tab_id: str,
        batch_req: BrowserBatchRequest,
        *,
        ctx: BrowserExecutionContext | None = None,
    ) -> BrowserBatchResult:
        self.last_ctx = ctx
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
        self.closed_actors.append(actor)

    async def resume_handoff(
        self,
        browser_tab_id: str,
        *,
        action: str = "completed",
        note: str | None = None,
        expected_args_hash: str | None = None,
        decided_via: str = "app",
    ) -> tuple[BrowserTabView, str | None]:
        return self._sample_tab(browser_tab_id), "inb_handoff_1"


async def test_run_token_registry_issue_verify_revoke_ttl_and_scoped_raii() -> None:
    registry = RunTokenRegistry(max_active=8)
    issued = registry.issue(
        run_id="run_1",
        session_id="ses_1",
        bot_id="bot_1",
        project_id="proj_1",
        dispatch_id="dsp_1",
    )
    # 256-bit urlsafe token 长度 >= 43 字符
    assert len(issued.token) >= 43
    assert registry.active_count == 1

    verified = registry.verify(issued.token)
    assert verified is not None
    assert verified.run_id == "run_1"
    assert verified.session_id == "ses_1"
    assert verified.bot_id == "bot_1"
    assert verified.dispatch_id == "dsp_1"

    assert registry.verify(None) is None
    assert registry.verify("") is None
    assert registry.verify(f"{issued.token}-tampered") is None

    # revoke(run_id) 立即失效
    assert registry.revoke("run_1") == 1
    assert registry.verify(issued.token) is None
    assert registry.active_count == 0

    # TTL 过期自动失效
    short_lived = registry.issue(run_id="run_ttl", session_id="ses_1", bot_id="bot_1", ttl_seconds=0.02)
    await asyncio.sleep(0.05)
    assert registry.verify(short_lived.token) is None

    # async scoped_token 异常退出仍保证吊销
    leaked_token = ""
    with pytest.raises(RuntimeError, match="boom"):
        async with registry.scoped_token(run_id="run_err", session_id="ses_1", bot_id="bot_1") as scoped:
            leaked_token = scoped.token
            assert registry.verify(leaked_token) is not None
            raise RuntimeError("boom")
    assert registry.verify(leaked_token) is None


def test_validate_bridge_bind_target_allows_only_loopback_or_uds(tmp_path: Path) -> None:
    validate_bridge_bind_target(host="127.0.0.1")
    validate_bridge_bind_target(host="::1")
    validate_bridge_bind_target(host="localhost")
    validate_bridge_bind_target(uds_path=tmp_path / "bridge.sock")

    wildcard_ipv4 = ".".join(("0", "0", "0", "0"))
    for forbidden_host in (wildcard_ipv4, "192.168.1.5", "example.com"):
        with pytest.raises(ValueError, match="loopback"):
            validate_bridge_bind_target(host=forbidden_host)

    with pytest.raises(ValueError, match="not both"):
        validate_bridge_bind_target(host="127.0.0.1", uds_path=tmp_path / "bridge.sock")


async def test_internal_bridge_memory_ask_slot_release_browser_and_pluggable_subrouters() -> None:
    registry = RunTokenRegistry()
    mem = _FakeMemoryPort()
    trace: list[str] = []
    ask = _FakeAskPort(trace)
    releaser = _RecordingSlotReleaser(trace)
    browser = _FakeBrowserPort()

    # 模拟包 B (#57) 零冲突挂载 /swarm 与 /mail 子路由
    swarm_router = APIRouter(prefix="/swarm")

    @swarm_router.post("/ping")
    async def _swarm_ping(scope: Annotated[RunTokenScope, Depends(require_run_scope)]) -> dict[str, Any]:
        return {"ok": True, "run_id": scope.run_id, "dispatch_id": scope.dispatch_id}

    mail_router = APIRouter(prefix="/mail")

    @mail_router.post("/inbox")
    async def _mail_inbox(scope: Annotated[RunTokenScope, Depends(require_run_scope)]) -> dict[str, Any]:
        return {"ok": True, "bot_id": scope.bot_id}

    deps = InternalBridgeDependencies(
        token_registry=registry,
        memory_port=mem,
        ask_port=ask,
        slot_releaser=releaser,
        browser_port=browser,
        extra_routers=(swarm_router,),
    )
    app = create_internal_bridge_app(deps)
    mount_internal_subrouter(app, mail_router)

    issued = registry.issue(
        run_id="run_bridge_1",
        session_id="ses_bridge_1",
        bot_id="bot_1",
        project_id="proj_1",
        dispatch_id="dsp_swarm_9",
    )
    headers = {"Authorization": f"Bearer {issued.token}"}

    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=app, raise_app_exceptions=False),
        base_url="http://127.0.0.1",
    ) as client:
        # 1. 未鉴权与无效 Token 一律返回 401
        r_no_auth = await client.post("/internal/v1/memory/search", json={"query": "arch"})
        assert r_no_auth.status_code == 401
        assert r_no_auth.json()["error_code"] == "INVALID_RUN_TOKEN"

        r_bad_auth = await client.post(
            "/internal/v1/memory/search",
            json={"query": "arch"},
            headers={"Authorization": "Bearer wrong-token"},
        )
        assert r_bad_auth.status_code == 401

        # 2. Memory search/read/write（v3 scope + 乐观锁 + redact_tool_output）
        r_search = await client.post(
            "/internal/v1/memory/search",
            json={"query": "arch", "scope": "project", "limit": 5},
            headers=headers,
        )
        assert r_search.status_code == 200
        search_body = r_search.json()
        assert search_body["scope"] == "project"
        assert "sk-secret-1234567890abcdef" not in str(search_body)
        assert "[REDACTED]" in str(search_body)

        r_read = await client.post(
            "/internal/v1/memory/read",
            json={"topic": "arch", "scope": "personal"},
            headers=headers,
        )
        assert r_read.status_code == 200
        assert "ghp_1234567890abcdefghijklmnop" not in str(r_read.json())

        r_conflict = await client.post(
            "/internal/v1/memory/write",
            json={"topic": "arch", "content": "updated", "expected_revision": "stale_rev"},
            headers=headers,
        )
        assert r_conflict.status_code == 409
        assert r_conflict.json()["error_code"] == "REVISION_CONFLICT"

        r_write = await client.post(
            "/internal/v1/memory/write",
            json={"topic": "arch", "content": "updated", "expected_revision": "rev_1", "scope": "bot"},
            headers=headers,
        )
        assert r_write.status_code == 200
        assert r_write.json()["data"]["revision"] == "rev_2"

        # 3. Ask --wait 自动先释放 LLM 槽，决策后重获 LLM 槽，并脱敏返回
        r_ask = await client.post(
            "/internal/v1/ask",
            json={
                "question": "Pick approach",
                "options": ["Option A", "Option B"],
                "recommended": "Option A",
                "wait": True,
                "timeout_seconds": 5.0,
            },
            headers=headers,
        )
        assert r_ask.status_code == 200
        ask_body = r_ask.json()
        assert ask_body["status"] == "resolved"
        assert ask_body["choice"] == "Option A"
        assert "sk-leak-1234567890abcdef" not in (ask_body["note"] or "")
        assert ask.last_dispatch_id == "dsp_swarm_9"
        assert trace == [
            "create",
            "release:run_bridge_1:inb_choice_1",
            "wait_start",
            "wait_end",
            "reacquire:run_bridge_1:inb_choice_1",
        ]

        # 4. Browser tabs/open/snapshot/action/batch/close/handoff_resume + A2 守卫 + L3 阻断 + 跨作用域越权拒绝
        r_tabs_ok = await client.post(
            "/internal/v1/browser/tabs",
            json={"session_id": "ses_bridge_1", "project_id": "proj_1"},
            headers=headers,
        )
        assert r_tabs_ok.status_code == 200
        assert len(r_tabs_ok.json()["data"]["items"]) == 1

        r_tabs_cross_ses = await client.post(
            "/internal/v1/browser/tabs",
            json={"session_id": "ses_other_victim"},
            headers=headers,
        )
        assert r_tabs_cross_ses.status_code == 403
        assert r_tabs_cross_ses.json()["error_code"] == "SCOPE_MISMATCH"

        r_tabs_cross_proj = await client.post(
            "/internal/v1/browser/tabs",
            json={"project_id": "proj_other_victim"},
            headers=headers,
        )
        assert r_tabs_cross_proj.status_code == 403
        assert r_tabs_cross_proj.json()["error_code"] == "SCOPE_MISMATCH"

        r_bad_a2 = await client.post(
            "/internal/v1/browser/snapshot",
            json={"browser_page_id": "btab_1"},
            headers=headers,
        )
        assert r_bad_a2.status_code == 422

        r_open = await client.post(
            "/internal/v1/browser/open",
            json={"profile_id": "prof_1", "url": "https://example.test"},
            headers=headers,
        )
        assert r_open.status_code == 200
        assert browser.opened_by_list == ["bot:bot_1"]

        r_snap = await client.post(
            "/internal/v1/browser/snapshot",
            json={"browser_tab_id": "btab_new1", "delta": True},
            headers=headers,
        )
        assert r_snap.status_code == 200
        assert "sk-snap-1234567890abcdef" not in str(r_snap.json())

        r_l3 = await client.post(
            "/internal/v1/browser/action",
            json={"browser_tab_id": "btab_new1", "action": "goto", "url": "https://my.1password.com"},
            headers=headers,
        )
        assert r_l3.status_code == 403
        assert r_l3.json()["error_code"] == "HARD_BLOCKED_L3"

        r_act = await client.post(
            "/internal/v1/browser/action",
            json={"browser_tab_id": "btab_new1", "action": "click", "ref": "@e1"},
            headers=headers,
        )
        assert r_act.status_code == 200
        assert "sk-act-1234567890abcdef" not in str(r_act.json())

        r_batch = await client.post(
            "/internal/v1/browser/batch",
            json={"browser_tab_id": "btab_new1", "steps": [{"action": "click", "ref": "@e1"}], "bail": True},
            headers=headers,
        )
        assert r_batch.status_code == 200
        assert r_batch.json()["data"]["completed_steps"] == 1

        r_close = await client.post(
            "/internal/v1/browser/close",
            json={"browser_tab_id": "btab_new1"},
            headers=headers,
        )
        assert r_close.status_code == 200
        assert browser.closed_actors == ["bot:bot_1"]

        # 5. 可插拔子路由 /swarm & /mail 零冲突工作且共享 require_run_scope 鉴权
        r_swarm = await client.post("/internal/v1/swarm/ping", headers=headers)
        assert r_swarm.status_code == 200
        assert r_swarm.json() == {"ok": True, "run_id": "run_bridge_1", "dispatch_id": "dsp_swarm_9"}

        r_mail = await client.post("/internal/v1/mail/inbox", headers=headers)
        assert r_mail.status_code == 200
        assert r_mail.json() == {"ok": True, "bot_id": "bot_1"}

        assert (await client.post("/internal/v1/swarm/ping")).status_code == 401

        # 6. Run 结束 revoke() 后同 Token 立即返回 401
        registry.revoke("run_bridge_1")
        r_revoked = await client.post("/internal/v1/memory/search", json={"query": "arch"}, headers=headers)
        assert r_revoked.status_code == 401


async def test_ask_wait_timeout_still_reacquires_llm_slot() -> None:
    registry = RunTokenRegistry()
    trace: list[str] = []
    deps = InternalBridgeDependencies(
        token_registry=registry,
        ask_port=_FakeAskPort(trace, simulate_timeout=True),
        slot_releaser=_RecordingSlotReleaser(trace),
    )
    app = create_internal_bridge_app(deps)
    issued = registry.issue(run_id="run_to", session_id="ses_to", bot_id="bot_to")

    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=app, raise_app_exceptions=False),
        base_url="http://127.0.0.1",
    ) as client:
        resp = await client.post(
            "/internal/v1/ask",
            json={"question": "Proceed?", "wait": True, "timeout_seconds": 0.1},
            headers={"Authorization": f"Bearer {issued.token}"},
        )
        assert resp.status_code == 200
        body = resp.json()
        assert body["status"] == "timeout"
        assert body["approved"] is False
        assert trace == [
            "create",
            "release:run_to:inb_choice_1",
            "wait_start",
            "wait_timeout",
            "reacquire:run_to:inb_choice_1",
        ]


async def test_local_internal_bridge_server_loopback_and_uds_transport() -> None:
    registry = RunTokenRegistry()
    deps = InternalBridgeDependencies(token_registry=registry, memory_port=_FakeMemoryPort())
    app = create_internal_bridge_app(deps)
    issued = registry.issue(run_id="run_net", session_id="ses_net", bot_id="bot_net")
    headers = {"Authorization": f"Bearer {issued.token}"}

    # 1. 真实 127.0.0.1 回环监听
    loopback_srv = LocalInternalBridgeServer(app, host="127.0.0.1", port=0)
    async with loopback_srv.running() as base_url:
        assert base_url.startswith("http://127.0.0.1:")
        async with httpx.AsyncClient(base_url=base_url) as client:
            resp = await client.post("/internal/v1/memory/search", json={"query": "loopback"}, headers=headers)
            assert resp.status_code == 200
            assert resp.json()["ok"] is True

    # 2. POSIX 使用真实 Unix Domain Socket (0600 权限 + 停机自动清理)；Windows 回退本地回环 127.0.0.1:0
    if sys.platform != "win32":
        with tempfile.TemporaryDirectory(dir="/tmp", prefix="ello-uds-") as short_dir:
            uds_path = Path(short_dir) / "bridge.sock"
            uds_srv = LocalInternalBridgeServer(app, uds_path=uds_path)
            async with uds_srv.running() as uds_url:
                assert uds_url == f"unix://{uds_path}"
                mode = stat.S_IMODE(os.stat(uds_path).st_mode)
                assert mode == 0o600
                transport = httpx.AsyncHTTPTransport(uds=str(uds_path))
                async with httpx.AsyncClient(transport=transport, base_url="http://ello-bridge.local") as client:
                    resp = await client.post("/internal/v1/memory/read", json={"topic": "arch"}, headers=headers)
                    assert resp.status_code == 200
                    assert resp.json()["topic"] == "arch"
            assert not uds_path.exists()
    else:
        with tempfile.TemporaryDirectory(prefix="ello-uds-") as short_dir:
            uds_path = Path(short_dir) / "bridge.sock"
            uds_srv = LocalInternalBridgeServer(app, uds_path=uds_path)
            async with uds_srv.running() as fallback_url:
                assert fallback_url.startswith("http://127.0.0.1:")
                async with httpx.AsyncClient(base_url=fallback_url) as client:
                    resp = await client.post("/internal/v1/memory/read", json={"topic": "arch"}, headers=headers)
                    assert resp.status_code == 200
                    assert resp.json()["topic"] == "arch"
            assert not uds_path.exists()
