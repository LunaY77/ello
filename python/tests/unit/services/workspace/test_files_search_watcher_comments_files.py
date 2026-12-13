"""`FileService` 懒加载目录树、`.gitignore` 过滤、软链逃逸防护、强 ETag 原子写入与大文件/二进制测试。"""

from __future__ import annotations

import asyncio
import hashlib
import os
import shutil
import stat
import sys
from pathlib import Path

import pytest

from ello.core.errors import EtagConflictError, HardBlockedL3Error, ResourceNotFoundError
from ello.services.workspace.files import (
    FileService,
    FileServiceConfig,
    FileTooLargeError,
    InvalidWorkspacePathError,
    WorkspacePathKindError,
)
from tests.unit.services.workspace._win_test_helpers import (
    create_dir_link_or_junction,
    try_create_file_symlink,
)


async def _init_git_repo(repo_dir: Path) -> None:
    git_bin = shutil.which("git")
    assert git_bin is not None
    proc = await asyncio.create_subprocess_exec(
        git_bin,
        "init",
        "-q",
        cwd=str(repo_dir),
        stdout=asyncio.subprocess.PIPE,
        stderr=asyncio.subprocess.PIPE,
    )
    await proc.wait()
    assert proc.returncode == 0


async def test_lazy_tree_respects_gitignore_in_git_repo_and_incremental_depth(tmp_path: Path) -> None:
    repo = tmp_path / "repo"
    repo.mkdir()
    await _init_git_repo(repo)

    (repo / ".gitignore").write_text("build/\n*.log\n!keep.log\n", encoding="utf-8")
    (repo / "README.md").write_text("# Demo\n", encoding="utf-8")
    (repo / "debug.log").write_text("noise\n", encoding="utf-8")
    (repo / "keep.log").write_text("important\n", encoding="utf-8")
    (repo / "build").mkdir()
    (repo / "build" / "bundle.js").write_text("console.log(1)\n", encoding="utf-8")
    (repo / "src").mkdir()
    (repo / "src" / "app.tsx").write_text("export const App = () => null;\n", encoding="utf-8")
    (repo / "src" / "nested").mkdir()
    (repo / "src" / "nested" / "deep.rs").write_text("fn main() {}\n", encoding="utf-8")

    service = FileService()

    # depth=1 仅展开顶层，子目录 children 为 None 且 has_children 为 True。
    tree_d1 = await service.get_tree_at(repo, depth=1)
    names_d1 = [node.name for node in tree_d1.entries]
    assert "src" in names_d1
    assert "keep.log" in names_d1
    assert "README.md" in names_d1
    assert "debug.log" not in names_d1
    assert "build" not in names_d1
    assert ".git" not in names_d1

    src_d1 = next(node for node in tree_d1.entries if node.name == "src")
    assert src_d1.kind == "dir"
    assert src_d1.has_children is True
    assert src_d1.children is None

    # 增量展开 src/ 子目录（depth=2）可见 nested/deep.rs 与开放语言标识。
    tree_src = await service.get_tree_at(repo, path="src", depth=2)
    assert tree_src.path == "src"
    nested_node = next(node for node in tree_src.entries if node.name == "nested")
    assert nested_node.children is not None
    assert [child.path for child in nested_node.children] == ["src/nested/deep.rs"]
    assert nested_node.children[0].language == "rust"

    # include_ignored=True 返回被忽略条目并准确标注 ignored=True。
    tree_with_ignored = await service.get_tree_at(repo, depth=1, include_ignored=True)
    by_name = {node.name: node for node in tree_with_ignored.entries}
    assert by_name["build"].ignored is True
    assert by_name["debug.log"].ignored is True
    assert by_name["keep.log"].ignored is False

    # max_entries 上限截断校验
    capped_tree = await service.get_tree_at(repo, depth=3, max_entries=2)
    assert capped_tree.truncated is True
    assert len(capped_tree.entries) <= 2


async def test_lazy_tree_respects_gitignore_without_git_directory(tmp_path: Path) -> None:
    workspace = tmp_path / "plain_dir"
    workspace.mkdir()
    (workspace / ".gitignore").write_text("*.tmp\ndist/\n!important.tmp\n", encoding="utf-8")
    (workspace / "main.py").write_text("print('ok')\n", encoding="utf-8")
    (workspace / "scratch.tmp").write_text("drop\n", encoding="utf-8")
    (workspace / "important.tmp").write_text("keep\n", encoding="utf-8")
    (workspace / "dist").mkdir()
    (workspace / "dist" / "out.js").write_text("1;\n", encoding="utf-8")

    service = FileService()
    tree = await service.get_tree_at(workspace, depth=2)
    names = {node.name for node in tree.entries}
    assert "main.py" in names
    assert "important.tmp" in names
    assert "scratch.tmp" not in names
    assert "dist" not in names


async def test_symlink_and_traversal_escape_rejected_for_read_write_and_tree(tmp_path: Path) -> None:
    outside = tmp_path / "outside"
    outside.mkdir()
    outside_secret = outside / "secret.txt"
    outside_secret.write_text("TOP_SECRET", encoding="utf-8")

    repo = tmp_path / "repo"
    repo.mkdir()
    (repo / "inside.txt").write_text("safe", encoding="utf-8")
    (repo / "sub").mkdir()
    (repo / "sub" / "real.py").write_text("x = 1\n", encoding="utf-8", newline="\n")

    # 1. 指向仓外目录的软链（或 Windows NTFS 目录联接）与仓内目录环
    create_dir_link_or_junction(repo / "escape_dir", outside)
    create_dir_link_or_junction(repo / "sub" / "loop_root", repo)

    # 2. 文件级软链（POSIX 必然创建；Windows 若具备权限同样完整测试）
    has_file_symlinks = try_create_file_symlink(repo / "escape_file.txt", outside_secret)
    if has_file_symlinks:
        os.symlink(outside / "dangling_new.txt", repo / "dangling_escape.txt")
        os.symlink(repo / "escape_file.txt", repo / "chained_escape.txt")
        os.symlink(repo / "sub" / "real.py", repo / "alias.py")

    service = FileService()

    # 路径遍历与绝对路径、空字节、逃逸链接拦截
    bad_paths = [
        "../outside/secret.txt",
        "sub/../../outside/secret.txt",
        "/etc/hosts",
        "escape_dir/secret.txt",
        "escape_dir/brand_new.txt",
        "escape_dir/../inside.txt",
        "inside.txt\x00.py",
    ]
    if has_file_symlinks:
        bad_paths.extend(["escape_file.txt", "chained_escape.txt", "dangling_escape.txt"])
    for bad_path in bad_paths:
        with pytest.raises(HardBlockedL3Error):
            await service.read_file_at(repo, bad_path)
        with pytest.raises(HardBlockedL3Error):
            await service.write_file_at(repo, bad_path, "pwned", expected_etag="")

    # 确认仓外文件未被篡改且未创建悬空目标
    assert outside_secret.read_text(encoding="utf-8") == "TOP_SECRET"
    assert not (outside / "dangling_new.txt").exists()
    assert not (outside / "brand_new.txt").exists()

    # 树接口同样拦截逃逸目录，并在根列表中隐藏逃逸链接、免疫目录环
    with pytest.raises(HardBlockedL3Error):
        await service.get_tree_at(repo, path="escape_dir")
    with pytest.raises(HardBlockedL3Error):
        await service.get_tree_at(repo, path="../outside")

    tree = await service.get_tree_at(repo, depth=4)
    root_names = {node.name for node in tree.entries}
    assert "escape_dir" not in root_names
    if has_file_symlinks:
        assert "escape_file.txt" not in root_names
        assert "dangling_escape.txt" not in root_names
        assert "alias.py" in root_names

        # 仓内合法软链可正常读取
        alias_content = await service.read_file_at(repo, "alias.py")
        assert alias_content.content == "x = 1\n"
        assert alias_content.language == "python"


async def test_strong_etag_read_atomic_write_and_409_conflict(tmp_path: Path) -> None:
    repo = tmp_path / "repo"
    repo.mkdir()
    target = repo / "app.ts"
    initial_bytes = b"export const version = 1;\n"
    target.write_bytes(initial_bytes)
    os.chmod(target, 0o640)

    service = FileService()
    loaded = await service.read_file_at(repo, "app.ts")
    expected_etag = hashlib.sha256(initial_bytes).hexdigest()[:16]
    assert loaded.etag == expected_etag
    assert loaded.language == "typescript"
    assert loaded.is_binary is False
    assert loaded.truncated is False
    assert loaded.size_bytes == len(initial_bytes)
    assert loaded.content == "export const version = 1;\n"

    # 携带正确 ETag 原子写入，保留权限且无残留临时文件
    updated = await service.write_file_at(
        repo,
        "app.ts",
        "export const version = 2;\n",
        expected_etag=loaded.etag,
    )
    assert updated.etag == hashlib.sha256(b"export const version = 2;\n").hexdigest()[:16]
    assert updated.etag != loaded.etag
    if sys.platform != "win32":
        assert stat.S_IMODE(os.stat(target).st_mode) == 0o640
    assert not list(repo.glob(".ello-tmp-*"))

    # 携带过期 ETag 必须抛出 409 EtagConflictError
    with pytest.raises(EtagConflictError) as exc_info:
        await service.write_file_at(
            repo,
            "app.ts",
            "export const version = 3;\n",
            expected_etag=loaded.etag,
        )
    assert exc_info.value.http_status == 409
    assert exc_info.value.details["expected_etag"] == loaded.etag
    assert exc_info.value.details["current_etag"] == updated.etag

    # 并发双写同一版本：严格 1 次成功，1 次 409
    results = await asyncio.gather(
        service.write_file_at(repo, "app.ts", "winner-a\n", expected_etag=updated.etag),
        service.write_file_at(repo, "app.ts", "winner-b\n", expected_etag=updated.etag),
        return_exceptions=True,
    )
    successes = [item for item in results if not isinstance(item, BaseException)]
    conflicts = [item for item in results if isinstance(item, EtagConflictError)]
    assert len(successes) == 1
    assert len(conflicts) == 1

    # 新建文件：expected_etag="" 允许创建，非空 expected_etag 对不存在文件报 404
    with pytest.raises(ResourceNotFoundError):
        await service.write_file_at(repo, "missing.py", "x = 1\n", expected_etag="0123456789abcdef")
    created = await service.write_file_at(repo, "Dockerfile", "FROM python:3.12\n", expected_etag="")
    assert created.language == "dockerfile"
    assert (repo / "Dockerfile").read_text(encoding="utf-8") == "FROM python:3.12\n"


async def test_large_file_rejection_binary_detection_and_open_languages(tmp_path: Path) -> None:
    repo = tmp_path / "repo"
    repo.mkdir()

    # >2MB 文件整读被干净拒绝（413）
    huge_file = repo / "huge.log"
    huge_size = 2 * 1024 * 1024 + 128
    huge_file.write_bytes(b"a" * huge_size)

    # NUL 字节二进制文件与非法 UTF-8 文件
    nul_bin = repo / "image.png"
    nul_payload = b"\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"
    nul_bin.write_bytes(nul_payload)

    bad_utf8 = repo / "raw.dat"
    bad_utf8.write_bytes(b"\xff\xfe\xfd\xfc")

    # 多种开放语言标识（突破旧 3 项枚举）
    (repo / "Cargo.toml").write_text("[package]\nname = 'demo'\n", encoding="utf-8")
    (repo / "lib.rs").write_text("pub fn add(a: i32, b: i32) -> i32 { a + b }\n", encoding="utf-8")
    (repo / "App.vue").write_text("<template><div>hi</div></template>\n", encoding="utf-8")
    (repo / "main.zig").write_text("pub fn main() void {}\n", encoding="utf-8")

    service = FileService(config=FileServiceConfig())

    with pytest.raises(FileTooLargeError) as too_large:
        await service.read_file_at(repo, "huge.log")
    assert too_large.value.http_status == 413
    assert too_large.value.details["size_bytes"] == huge_size

    # allow_truncated=True 返回截断预览且不加载整文件
    preview = await service.read_file_at(repo, "huge.log", allow_truncated=True)
    assert preview.truncated is True
    assert preview.is_binary is False
    assert preview.size_bytes == huge_size
    assert preview.content is not None and len(preview.content) == service.config.preview_bytes

    # 写入超 2MB 同样返回 413
    with pytest.raises(FileTooLargeError):
        await service.write_file_at(repo, "oversized.txt", "x" * (2 * 1024 * 1024 + 1), expected_etag="")

    # 二进制探测：返回 is_binary=True、content=None 与精确 etag
    png_res = await service.read_file_at(repo, "image.png")
    assert png_res.is_binary is True
    assert png_res.content is None
    assert png_res.etag == hashlib.sha256(nul_payload).hexdigest()[:16]
    assert png_res.size_bytes == len(nul_payload)

    dat_res = await service.read_file_at(repo, "raw.dat")
    assert dat_res.is_binary is True
    assert dat_res.content is None

    # 开放语言标识校验
    assert (await service.read_file_at(repo, "Cargo.toml")).language == "toml"
    assert (await service.read_file_at(repo, "lib.rs")).language == "rust"
    assert (await service.read_file_at(repo, "App.vue")).language == "vue"
    assert (await service.read_file_at(repo, "main.zig")).language == "zig"

    # 目录不可按文件读取，非法路径抛 400
    (repo / "subdir").mkdir()
    with pytest.raises(WorkspacePathKindError):
        await service.read_file_at(repo, "subdir")
    with pytest.raises(InvalidWorkspacePathError):
        await service.read_file_at(repo, "a\\b.py")
