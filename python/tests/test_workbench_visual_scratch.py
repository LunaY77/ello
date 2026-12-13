# pyright: strict
"""单元测试与集成测试：`ELLO_CHAT_SCRATCH_DIR` 隔离、防逃逸读取与 visuals 安全契约。"""

from __future__ import annotations

import os
import secrets
import stat
import sys
from pathlib import Path

import httpx
import pytest

from ello.assembly import AppRuntime, Paths, build_runtime
from ello.core.settings import ElloConfig
from ello.main import create_app
from ello.services.bots.models import CreateBotInput
from ello.services.sessions import SessionCreateRequest
from ello.services.workbench import (
    VISUAL_MAX_HTML_BYTES,
    VISUAL_MAX_IMAGE_BYTES,
    VisualPayloadTooLargeError,
    VisualScratchService,
    VisualUnsupportedMediaError,
    VisualValidationError,
    WorkbenchPathForbiddenError,
    ensure_session_scratch_dir_sync,
    read_confined_regular_file_sync,
    session_scratch_dir,
    sniff_image_mime,
    validate_visual_filename,
)
from tests.unit.services.workspace._win_test_helpers import (
    create_dir_link_or_junction,
    try_create_file_symlink,
)

# 最小合法 1x1 PNG 字节流
_TINY_PNG = (
    b"\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01"
    b"\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\rIDATx\x9cc`\x00\x01"
    b"\x00\x00\x05\x00\x01\r\n-\xb4\x00\x00\x00\x00IEND\xaeB`\x82"
)
_TINY_JPEG = b"\xff\xd8\xff\xe0\x00\x10JFIF\x00\x01\x01\x00\x00\x01\x00\x01\x00\x00\xff\xd9"
_TINY_GIF = (
    b"GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff!\xf9\x04\x01"
    b"\x00\x00\x00\x00,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02D\x01\x00;"
)
_TINY_WEBP = b"RIFF\x1a\x00\x00\x00WEBPVP8 \x0e\x00\x00\x00\x00\x00\x00\x00"


def test_session_scratch_dir_permissions_and_isolation(tmp_path: Path) -> None:
    d1 = ensure_session_scratch_dir_sync(tmp_path, "sess_alpha")
    d2 = ensure_session_scratch_dir_sync(tmp_path, "sess_beta")
    assert d1 != d2
    assert d1.parent == tmp_path.resolve() / "chat-scratch"
    assert len(d1.name) == 32
    if sys.platform != "win32":
        assert stat.S_IMODE(d1.stat().st_mode) == 0o700
        assert stat.S_IMODE(d1.parent.stat().st_mode) == 0o700


def test_validate_visual_filename_strict_rules() -> None:
    assert validate_visual_filename("chart-v1_a.html") == "chart-v1_a.html"
    assert validate_visual_filename("延迟对比_2026.html") == "延迟对比_2026.html"

    for bad in (
        "",
        "../secret.html",
        "sub/chart.html",
        "a\\b.html",
        "chart.htm",
        "chart.js",
        ".hidden.html",
        "con.html",
        "NUL.html",
        "com1.html",
        "a" * 181 + ".html",
        "bad name.html",
    ):
        with pytest.raises(VisualValidationError):
            validate_visual_filename(bad)


def test_sniff_image_mime_magic_bytes() -> None:
    assert sniff_image_mime(_TINY_PNG) == "image/png"
    assert sniff_image_mime(_TINY_JPEG) == "image/jpeg"
    assert sniff_image_mime(_TINY_GIF) == "image/gif"
    assert sniff_image_mime(_TINY_WEBP) == "image/webp"
    assert sniff_image_mime(b"<html><script>alert(1)</script></html>") is None
    assert sniff_image_mime(b"not an image") is None


@pytest.mark.asyncio
async def test_visual_scratch_blocks_symlink_escape_and_oversize(tmp_path: Path) -> None:
    service = VisualScratchService(tmp_path)
    scratch = await service.ensure_scratch_dir("sess_sec")

    # 外部敏感文件 + 符号链接穿透尝试（无文件软链权限的 Windows 使用目录联接实测拦截）
    secret = tmp_path / "secret.html"
    secret.write_text("<html><body>TOP_SECRET</body></html>", encoding="utf-8")
    symlink_html = scratch / "leak.html"
    if try_create_file_symlink(symlink_html, secret):
        with pytest.raises(WorkbenchPathForbiddenError):
            await service.read_visual_html("sess_sec", "leak.html")
    else:
        outside_dir = tmp_path / "outside_secret_dir"
        outside_dir.mkdir()
        (outside_dir / "leak.html").write_text("<html><body>TOP_SECRET</body></html>", encoding="utf-8")
        create_dir_link_or_junction(scratch / "leak_dir", outside_dir)
        with pytest.raises(WorkbenchPathForbiddenError):
            read_confined_regular_file_sync(scratch, ("leak_dir", "leak.html"), max_bytes=VISUAL_MAX_HTML_BYTES)

    # 超 512 KiB 体积限制
    oversize_html = scratch / "huge.html"
    oversize_html.write_bytes(b"a" * (VISUAL_MAX_HTML_BYTES + 1))
    with pytest.raises(VisualPayloadTooLargeError):
        await service.read_visual_html("sess_sec", "huge.html")

    # 伪装成 .png 的非图片文件必须被魔法字节嗅探拒绝
    fake_png = scratch / "fake.png"
    fake_png.write_text("not a png at all", encoding="utf-8")
    with pytest.raises(VisualUnsupportedMediaError):
        await service.read_visual_image("sess_sec", "fake.png")

    # 符号链接图片逃逸阻断
    outside_img = tmp_path / "outside.png"
    outside_img.write_bytes(_TINY_PNG)
    symlink_img = scratch / "escape.png"
    if try_create_file_symlink(symlink_img, outside_img):
        with pytest.raises(WorkbenchPathForbiddenError):
            await service.read_visual_image("sess_sec", "escape.png")
    else:
        outside_img_dir = tmp_path / "outside_img_dir"
        outside_img_dir.mkdir()
        (outside_img_dir / "escape.png").write_bytes(_TINY_PNG)
        create_dir_link_or_junction(scratch / "img_escape_dir", outside_img_dir)
        with pytest.raises(WorkbenchPathForbiddenError):
            await service.read_visual_image("sess_sec", "img_escape_dir/escape.png")

    # 单图超过 8 MiB 阻断
    huge_img = scratch / "huge.png"
    huge_img.write_bytes(_TINY_PNG + b"\x00" * VISUAL_MAX_IMAGE_BYTES)
    with pytest.raises(VisualPayloadTooLargeError):
        await service.read_visual_image("sess_sec", "huge.png")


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
async def test_visual_html_local_image_hydration_and_v1_endpoints(tmp_path: Path) -> None:
    bearer = secrets.token_hex(12)
    paths, runtime = _make_runtime(tmp_path, bearer)
    await runtime.start(start_internal_bridge=False, start_workflows=False, start_connectors=False)
    try:
        bot = await runtime.modules.bot_registry.create(CreateBotInput(name="visual-bot"))
        session = await runtime.modules.session_manager.create_session(
            SessionCreateRequest(bot_id=bot.id, session_kind="project", title="Visuals")
        )
        scratch = ensure_session_scratch_dir_sync(paths.home, session.id)
        (scratch / "chart.png").write_bytes(_TINY_PNG)
        (scratch / "plain.html").write_text("<html><body><h1>Clean</h1></body></html>", encoding="utf-8")
        (scratch / "with-img.html").write_text(
            '<html><body><img src="chart.png" alt="chart"/></body></html>',
            encoding="utf-8",
        )

        # 外部逃逸符号链接（Windows 无文件软链特权时仅跳过该项断言，目录联接逃逸由专项测试覆盖）
        outside = tmp_path / "outside.html"
        outside.write_text("<html>outside</html>", encoding="utf-8")
        has_file_symlink = try_create_file_symlink(scratch / "symlink.html", outside)

        app = create_app(runtime, bearer)
        headers = {"Authorization": f"Bearer {bearer}"}
        async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://test") as client:
            # 1. 纯 HTML 卡片（无本地图片）
            r1 = await client.get(f"/v1/sessions/{session.id}/visuals/plain.html", headers=headers)
            assert r1.status_code == 200
            body1 = r1.json()
            assert body1["filename"] == "plain.html"
            assert body1["has_local_images"] is False
            assert body1["local_images"] == {}
            assert len(body1["revision"]) == 64

            # 2. 含本地图片的 HTML 卡片自动内联为 data:image/png;base64,... 并标记 has_local_images=True
            r2 = await client.get(f"/v1/sessions/{session.id}/visuals/with-img.html", headers=headers)
            assert r2.status_code == 200
            body2 = r2.json()
            assert body2["has_local_images"] is True
            assert "chart.png" in body2["local_images"]
            assert body2["local_images"]["chart.png"].startswith("data:image/png;base64,")
            assert "data:image/png;base64," in body2["html"]

            # 3. 单独图片接口返回嗅探 MIME + nosniff
            r3 = await client.get(
                f"/v1/sessions/{session.id}/visuals/image",
                params={"path": "chart.png"},
                headers=headers,
            )
            assert r3.status_code == 200
            assert r3.headers["content-type"] == "image/png"
            assert r3.headers["x-content-type-options"] == "nosniff"
            assert r3.content == _TINY_PNG

            # 4. Symlink 逃逸读取返回 403
            if has_file_symlink:
                r4 = await client.get(f"/v1/sessions/{session.id}/visuals/symlink.html", headers=headers)
                assert r4.status_code == 403

            # 5. 非法文件名返回 400
            r5 = await client.get(f"/v1/sessions/{session.id}/visuals/con.html", headers=headers)
            assert r5.status_code == 400

            # 6. ACK 接口正常返回 ok=True
            r6 = await client.post(
                "/v1/workbench/ack",
                json={"command_id": "cmd_test_1", "status": "layout_applied"},
                headers=headers,
            )
            assert r6.status_code == 200
            assert r6.json() == {"ok": True}
    finally:
        await runtime.stop()
        assert session_scratch_dir(paths.home, "any").parent.name == "chat-scratch"


def test_fifo_named_pipe_rejected_without_blocking(tmp_path: Path) -> None:
    """回归 P1-2：命名管道（FIFO）必须借 O_NONBLOCK 立即打开并在 fstat/S_ISREG 阶段返回 403，绝不阻塞线程池。"""
    if sys.platform == "win32" or not hasattr(os, "mkfifo"):
        pytest.skip("POSIX mkfifo not available on this platform")
    scratch = ensure_session_scratch_dir_sync(tmp_path, "sess_fifo")
    fifo_path = scratch / "trap.html"
    os.mkfifo(fifo_path)

    with pytest.raises(WorkbenchPathForbiddenError):
        read_confined_regular_file_sync(scratch, ("trap.html",), max_bytes=1024)


def test_directory_symlink_returns_403_even_on_macos_enotdir(tmp_path: Path) -> None:
    """回归 P2-3：目录符号链接（及 Windows NTFS 目录联接）必须统一返回 403。"""
    root = tmp_path / "root"
    root.mkdir()
    outside = tmp_path / "outside"
    outside.mkdir()
    (outside / "secret.png").write_bytes(_TINY_PNG)
    create_dir_link_or_junction(root / "linked_dir", outside)

    with pytest.raises(WorkbenchPathForbiddenError):
        read_confined_regular_file_sync(root, ("linked_dir", "secret.png"), max_bytes=1024 * 1024)
