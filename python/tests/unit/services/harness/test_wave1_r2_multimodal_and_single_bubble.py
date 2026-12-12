# pyright: strict
"""Wave 1 R2 Unit 3 测试：单源 `parts` 消除气泡双文本与四引擎图片/网页批注多模态透传。"""

from __future__ import annotations

import asyncio
import base64
import json
import os
import stat
from datetime import UTC, datetime
from pathlib import Path

from ello.core.database import Database
from ello.services.bots import BotRepository
from ello.services.harness import (
    AgyHarness,
    ClaudeHarness,
    CodexHarness,
    ExecutionBoundary,
    HarnessConcurrencyGate,
    HarnessRunRequest,
    RunInput,
    render_run_inputs,
)
from ello.services.harness.multimodal import (
    build_agy_acp_prompt_blocks,
    build_claude_message_content,
    build_codex_user_inputs,
    stage_run_inputs_sync,
)
from ello.services.sessions.models import ImageRefSegment, TextSegment
from ello.services.sessions.repository import SessionRepository
from ello.services.sessions.segments import compile_message_payload
from ello_agent import AgentSpec
from ello_agent.images import validate_user_input
from ello_agent.messages import Message, coerce_part, project

_ONE_PIXEL_PNG_BYTES = base64.b64decode(
    "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
)
_ONE_PIXEL_PNG_B64 = base64.b64encode(_ONE_PIXEL_PNG_BYTES).decode("ascii")
_ONE_PIXEL_DATA_URL = f"data:image/png;base64,{_ONE_PIXEL_PNG_B64}"


def _clock() -> datetime:
    return datetime(2026, 12, 12, 13, 0, tzinfo=UTC)


def _write_exec(path: Path, body: str) -> Path:
    path.write_text("#!/usr/bin/env python3\n" + body.lstrip(), encoding="utf-8")
    os.chmod(path, os.stat(path).st_mode | stat.S_IXUSR)
    return path


async def test_compile_message_payload_keeps_single_input_text_with_browser_comments_and_images(
    tmp_path: Path,
) -> None:
    db = Database(tmp_path / "ello-home", _clock)
    try:
        await db.init()
        bot_repo = BotRepository(db)
        sess_repo = SessionRepository(db)
        bot = await bot_repo.create(handle="mm-bot", display_name="MM Bot", default_harness_id="agy")
        sess = await sess_repo.create(session_kind="home", bot_id=bot.id, harness_id="agy")

        annotation_text = (
            'Comments on artifact URI: http://localhost:5173/app (page title: "Demo")\n\n'
            "Selection:\n>[Element: button.cta-submit] Submit\n>Image: 0\n\n"
            'Comment: "Make primary CTA high contrast"\n\n'
            "请一并识别第二张验证码图片"
        )
        compiled = await compile_message_payload(
            segments=(
                ImageRefSegment(index=2, attachment_id="att_user_img"),
                TextSegment(text="请一并识别第二张验证码图片"),
            ),
            parts=(
                {"type": "input_text", "text": annotation_text},
                {"type": "input_image", "image_url": _ONE_PIXEL_DATA_URL, "filename": "crop.png"},
                {"type": "input_image", "image_url": _ONE_PIXEL_DATA_URL, "filename": "captcha.png"},
            ),
            session_row=sess,
            bot_repo=bot_repo,
        )
        text_parts = [p for p in compiled.parts if p.get("type") == "input_text"]
        assert len(text_parts) == 1
        assert text_parts[0]["text"] == annotation_text
        assert compiled.full_text == annotation_text
        assert "[Image" not in str(text_parts[0]["text"])

        # Image-only submission from UI emits zero input_text parts
        img_only = await compile_message_payload(
            segments=(ImageRefSegment(index=1, attachment_id="att_only"),),
            parts=({"type": "input_image", "image_url": _ONE_PIXEL_DATA_URL, "filename": "only.png"},),
            session_row=sess,
            bot_repo=bot_repo,
        )
        assert [p for p in img_only.parts if p.get("type") == "input_text"] == []
    finally:
        await db.close()


async def test_native_projection_strips_filename_and_stages_non_image_files(tmp_path: Path) -> None:
    ello_home = tmp_path / "ello-home"
    raw_input = RunInput(
        input_id="in_mm_1",
        content=[
            {"type": "input_text", "text": "Inspect image and notes"},
            {"type": "input_image", "image_url": _ONE_PIXEL_DATA_URL, "filename": "captcha.png"},
            {
                "type": "input_file",
                "filename": "notes.txt",
                "media_type": "text/plain",
                "data": base64.b64encode(b"hello notes").decode("ascii"),
            },
        ],
    )
    staged = await asyncio.to_thread(
        stage_run_inputs_sync,
        (raw_input,),
        session_id="ses_mm_1",
        ello_home=ello_home,
    )
    # render_run_inputs never leaks raw base64 payload
    rendered_summary = render_run_inputs(staged)
    assert _ONE_PIXEL_PNG_B64 not in rendered_summary
    assert "[image:" in rendered_summary

    content_list = staged[0].content
    assert isinstance(content_list, list)
    validate_user_input(content_list, image_input=True)

    coerced = [coerce_part(p) for p in content_list]
    msg = Message.user(coerced)
    projected = project((msg,))
    assert len(projected) == 1
    proj_content = projected[0]["content"]
    img_items = [c for c in proj_content if c["type"] == "input_image"]
    assert len(img_items) == 1
    assert set(img_items[0].keys()) == {"type", "image_url"}
    assert "filename" not in img_items[0]
    assert "staged_path" not in img_items[0]

    txt_items = [c for c in proj_content if c["type"] == "input_text"]
    assert any("Attached file: notes.txt" in c["text"] for c in txt_items)


async def test_agy_claude_and_codex_multimodal_wire_payloads(tmp_path: Path) -> None:
    ello_home = tmp_path / "ello-home"
    raw_in = RunInput(
        input_id="in_wire_1",
        content=[
            {"type": "input_text", "text": "Read verification code"},
            {"type": "input_image", "image_url": _ONE_PIXEL_DATA_URL, "filename": "code.png"},
        ],
    )
    staged = await asyncio.to_thread(
        stage_run_inputs_sync,
        (raw_in,),
        session_id="ses_wire_1",
        ello_home=ello_home,
    )

    # 1. Claude: images strictly first, single merged text block strictly last
    claude_blocks = build_claude_message_content(
        staged,
        prefix_sections=("## Handoff Context",),
        fallback_prompt_text="Read verification code",
        session_id="ses_wire_1",
        ello_home=ello_home,
    )
    assert isinstance(claude_blocks, list)
    assert [b["type"] for b in claude_blocks] == ["image", "text"]
    assert claude_blocks[0]["source"] == {
        "type": "base64",
        "media_type": "image/png",
        "data": _ONE_PIXEL_PNG_B64,
    }
    assert claude_blocks[1]["text"] == "## Handoff Context\n\nRead verification code"

    req = HarnessRunRequest(
        run_id="r_wire_1",
        session_id="ses_wire_1",
        bot_id="b_wire_1",
        ello_home=ello_home,
        boundary=ExecutionBoundary(cwd=tmp_path),
        agent_spec=AgentSpec(name="mm"),
        inputs=staged,
    )
    claude_frame = json.loads(ClaudeHarness().format_stdin_message(req, "Read verification code").decode("utf-8"))
    assert isinstance(claude_frame["message"]["content"], list)
    assert claude_frame["message"]["content"][0]["type"] == "image"
    assert claude_frame["message"]["content"][-1] == {"type": "text", "text": "Read verification code"}

    # 2. AGY ACP: stripped raw base64 + mimeType
    agy_blocks = build_agy_acp_prompt_blocks(
        staged,
        supports_image=True,
        session_id="ses_wire_1",
        ello_home=ello_home,
    )
    assert agy_blocks == [
        {"type": "text", "text": "Read verification code"},
        {"type": "image", "mimeType": "image/png", "data": _ONE_PIXEL_PNG_B64},
    ]

    observed_agy = tmp_path / "agy_mm_obs.json"
    fake_agy = _write_exec(
        tmp_path / "fake_agy_mm.py",
        f"""
import json, sys
assert sys.argv[1] == "acp"
while raw := sys.stdin.readline():
    msg = json.loads(raw)
    method = msg.get("method")
    req_id = msg.get("id")
    if method == "initialize":
        print(json.dumps({{
            "jsonrpc": "2.0",
            "id": req_id,
            "result": {{
                "protocolVersion": 1,
                "agentInfo": {{"name": "Antigravity ACP Server", "version": "1.5.29"}},
                "agentCapabilities": {{
                    "loadSession": True,
                    "promptCapabilities": {{"image": True}},
                    "sessionCapabilities": {{"resume": True, "list": True}},
                    "_meta": {{"antigravity": {{"systemPrompt": {{"append": True}}}}}},
                }},
            }},
        }}), flush=True)
    elif method == "session/new":
        print(json.dumps({{"jsonrpc": "2.0", "id": req_id, "result": {{"sessionId": "agy_mm_1"}}}}), flush=True)
    elif method == "session/prompt":
        with open({str(observed_agy)!r}, "w", encoding="utf-8") as fp:
            json.dump(msg["params"]["prompt"], fp)
        print(json.dumps({{"jsonrpc": "2.0", "id": req_id, "result": {{"stopReason": "end_turn"}}}}), flush=True)
    elif method == "session/close":
        print(json.dumps({{"jsonrpc": "2.0", "id": req_id, "result": {{}}}}), flush=True)
""",
    )
    agy = AgyHarness(
        binary=str(fake_agy),
        prefer_acp=True,
        concurrency_gate=HarnessConcurrencyGate("agy", max_concurrency=2, stagger_seconds=0.0),
    )
    try:
        res_agy = await asyncio.wait_for((await agy.start(req)).wait(), timeout=5.0)
        assert res_agy.status == "completed"
        sent_prompt = json.loads(await asyncio.to_thread(observed_agy.read_text, encoding="utf-8"))
        assert sent_prompt[1] == {"type": "image", "mimeType": "image/png", "data": _ONE_PIXEL_PNG_B64}
    finally:
        await agy.aclose()

    # 3. Codex: localImage staged file + exec -i flag
    codex_inputs = build_codex_user_inputs(staged, session_id="ses_wire_1", ello_home=ello_home)
    assert len(codex_inputs) == 2
    assert codex_inputs[0] == {"type": "text", "text": "Read verification code"}
    assert codex_inputs[1]["type"] == "localImage"
    assert await asyncio.to_thread(os.path.isfile, codex_inputs[1]["path"])

    codex_argv = CodexHarness().build_argv(req, executable="codex")
    assert "-i" in codex_argv
    i_idx = codex_argv.index("-i")
    assert codex_argv[i_idx + 1] == codex_inputs[1]["path"]
