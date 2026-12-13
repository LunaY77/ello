"""`SearchService` ripgrep (`rg --json`) 与纯 Python 异步扫描引擎一致性、边界及安全测试。"""

from __future__ import annotations

import asyncio
import shutil
from pathlib import Path

import pytest

from ello.services.workspace.search import InvalidSearchQueryError, SearchService, SearchServiceConfig
from tests.unit.services.workspace._win_test_helpers import (
    create_dir_link_or_junction,
    try_create_file_symlink,
)


async def _setup_search_workspace(tmp_path: Path) -> tuple[Path, Path]:
    outside = tmp_path / "outside"
    outside.mkdir()
    (outside / "secret.py").write_text("AlphaBeta SECRET_LEAK_TOKEN\n", encoding="utf-8")

    repo = tmp_path / "repo"
    repo.mkdir()
    git_bin = shutil.which("git")
    assert git_bin is not None
    proc = await asyncio.create_subprocess_exec(
        git_bin,
        "init",
        "-q",
        cwd=str(repo),
        stdout=asyncio.subprocess.PIPE,
        stderr=asyncio.subprocess.PIPE,
    )
    await proc.wait()
    assert proc.returncode == 0

    (repo / ".gitignore").write_text("ignored_dir/\n*.ignored\n", encoding="utf-8")
    (repo / "ignored_dir").mkdir()
    (repo / "ignored_dir" / "hidden.py").write_text("AlphaBeta token\n", encoding="utf-8")
    (repo / "skip.ignored").write_text("AlphaBeta token\n", encoding="utf-8")

    (repo / "src").mkdir()
    (repo / "src" / "alpha.py").write_text(
        "Alpha = 1\nalpha_extended = 2\nalpha = 3\n-dash-flag-needle\n",
        encoding="utf-8",
    )
    (repo / "src" / "beta_helper.ts").write_text(
        "export const ALPHA = 'upper';\nexport const beta = 'lower';\n",
        encoding="utf-8",
    )
    (repo / "src" / "binary.bin").write_bytes(b"\x00\x01alpha\x00\x02")
    create_dir_link_or_junction(repo / "src" / "escape_dir", outside)
    try_create_file_symlink(repo / "src" / "escape_link.py", outside / "secret.py")
    return repo, outside


@pytest.mark.parametrize("engine_mode", ["rg", "python"])
async def test_search_contents_case_whole_word_gitignore_and_containment(
    tmp_path: Path,
    engine_mode: str,
) -> None:
    repo, _ = await _setup_search_workspace(tmp_path)
    cfg = SearchServiceConfig(rg_executable=None if engine_mode == "rg" else "")
    service = SearchService(config=cfg)

    # 1. 不区分大小写 + 整词匹配：命中 Alpha、alpha、ALPHA，跳过 alpha_extended、ignored、binary 与逃逸软链
    whole = await service.search_at(
        repo,
        mode="contents",
        query="alpha",
        case_sensitive=False,
        whole_word=True,
    )
    assert whole.engine == engine_mode
    matched_lines = {(item.path, item.line_number) for item in whole.items}
    assert ("src/alpha.py", 1) in matched_lines
    assert ("src/alpha.py", 3) in matched_lines
    assert ("src/beta_helper.ts", 1) in matched_lines
    assert ("src/alpha.py", 2) not in matched_lines
    assert all("ignored" not in item.path for item in whole.items)
    assert all("escape_link" not in item.path for item in whole.items)
    assert all("binary.bin" not in item.path for item in whole.items)

    # 2. 区分大小写 + 整词匹配：仅命中精确小写 alpha
    sensitive = await service.search_at(
        repo,
        mode="contents",
        query="alpha",
        case_sensitive=True,
        whole_word=True,
    )
    assert sensitive.engine == engine_mode
    assert [(item.path, item.line_number) for item in sensitive.items] == [("src/alpha.py", 3)]
    assert sensitive.items[0].submatches[0].text == "alpha"

    # 3. 含前导 `-` 的查询不得被解析为 CLI 参数
    dash_res = await service.search_at(repo, mode="contents", query="-dash-flag-needle")
    assert dash_res.engine == engine_mode
    assert len(dash_res.items) == 1
    assert dash_res.items[0].path == "src/alpha.py"
    assert dash_res.items[0].line_number == 4

    # 4. 逃逸软链目标内容绝不泄漏
    leak_res = await service.search_at(repo, mode="contents", query="SECRET_LEAK_TOKEN")
    assert leak_res.items == []


@pytest.mark.parametrize("engine_mode", ["rg", "python"])
async def test_search_names_and_limit_truncation(tmp_path: Path, engine_mode: str) -> None:
    repo, _ = await _setup_search_workspace(tmp_path)
    for idx in range(5):
        (repo / "src" / f"item_{idx}.py").write_text(f"val = {idx}\n", encoding="utf-8")

    cfg = SearchServiceConfig(rg_executable=None if engine_mode == "rg" else "")
    service = SearchService(config=cfg)

    names_res = await service.search_at(repo, mode="names", query="alpha", case_sensitive=False)
    assert names_res.engine == engine_mode
    assert [item.path for item in names_res.items] == ["src/alpha.py"]
    assert names_res.items[0].kind == "name"
    assert names_res.items[0].language == "python"

    # limit 截断语义正确
    capped = await service.search_at(repo, mode="names", query="item_", limit=3)
    assert capped.engine == engine_mode
    assert len(capped.items) == 3
    assert capped.truncated is True

    # 空查询返回受控文件列表且不包含 ignored 或逃逸软链
    all_names = await service.search_at(repo, mode="names", query="", limit=50)
    listed_paths = {item.path for item in all_names.items}
    assert "src/alpha.py" in listed_paths
    assert "src/escape_link.py" not in listed_paths
    assert "skip.ignored" not in listed_paths


async def test_missing_rg_binary_automatically_uses_python_engine_and_rejects_bad_query(tmp_path: Path) -> None:
    repo = tmp_path / "repo"
    repo.mkdir()
    (repo / "notes.md").write_text("Ello Workspace Search\n", encoding="utf-8")

    service = SearchService(config=SearchServiceConfig(rg_executable="/nonexistent/path/to/rg"))
    res = await service.search_at(repo, mode="contents", query="Workspace")
    assert res.engine == "python"
    assert len(res.items) == 1
    assert res.items[0].path == "notes.md"
    assert res.items[0].language == "markdown"

    with pytest.raises(InvalidSearchQueryError):
        await service.search_at(repo, mode="contents", query="bad\x00query")
    with pytest.raises(InvalidSearchQueryError):
        await service.search_at(repo, mode="contents", query="ok", limit=0)


@pytest.mark.parametrize("engine_mode", ["rg", "python"])
async def test_search_contents_multibyte_utf8_submatch_char_offsets_match(
    tmp_path: Path,
    engine_mode: str,
) -> None:
    repo = tmp_path / "unicode_repo"
    repo.mkdir()
    (repo / "zh.py").write_text(
        "# 中文注释 target 结尾\n🚀 表情 target 与二次 target 完成\n",
        encoding="utf-8",
    )

    cfg = SearchServiceConfig(rg_executable=None if engine_mode == "rg" else "")
    service = SearchService(config=cfg)
    result = await service.search_at(repo, mode="contents", query="target")
    assert result.engine == engine_mode
    assert len(result.items) == 2

    line1, line2 = result.items[0], result.items[1]
    assert line1.line_number == 1
    assert line1.line_text == "# 中文注释 target 结尾"
    assert len(line1.submatches) == 1
    assert (line1.submatches[0].start, line1.submatches[0].end) == (7, 13)
    assert line1.line_text[line1.submatches[0].start : line1.submatches[0].end] == "target"

    assert line2.line_number == 2
    assert line2.line_text == "🚀 表情 target 与二次 target 完成"
    assert [(m.start, m.end) for m in line2.submatches] == [(5, 11), (16, 22)]
    for sub in line2.submatches:
        assert line2.line_text[sub.start : sub.end] == "target"
