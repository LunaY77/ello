"""fs.search：递归匹配遵守 .gitignore 并按名称、路径、子序列排序；列目录模式支持 `../`。"""

import subprocess
from pathlib import Path
from typing import Any

from ello_server.devtools.scenarios import rig
from tests.unit.protocol.conftest import Models


def make_repo(root: Path) -> Path:
    repo = root / "repo"
    for path in ("app/src/app.py", "app/docs/map.md", "app/build/out.js", "lib/util.py", "README.md"):
        (repo / path).parent.mkdir(parents=True, exist_ok=True)
        (repo / path).write_text("x\n")
    (repo / "app/.env").write_text("x\n")
    (repo / ".gitignore").write_text("build/\n")
    subprocess.run(["git", "init", "-q"], cwd=repo, check=True)
    return repo


async def search(client: Any, cwd: Path, query: str, **extra: object) -> dict[str, Any]:
    response = await client.call("fs.search", {"cwd": str(cwd), "query": query, **extra})
    assert "result" in response, response
    return response["result"]


async def test_recursive_search_respects_gitignore_and_ranks_names_first(tmp_path: Path, models: Models) -> None:
    repo = make_repo(tmp_path)
    async with rig(tmp_path, models) as built:
        client = await built.connect()
        result = await search(client, repo / "app", "ap")
        assert "build/out.js" not in result["paths"]
        assert result["paths"].index("src/app.py") < result["paths"].index("docs/map.md")
        assert result["truncated"] is False


async def test_listing_mode_walks_parent_directories(tmp_path: Path, models: Models) -> None:
    repo = make_repo(tmp_path)
    async with rig(tmp_path, models) as built:
        client = await built.connect()
        up = (await search(client, repo / "app", "../"))["paths"]
        assert "../../" in up and "../lib/" in up and "../README.md" in up
        assert up.index("../lib/") < up.index("../README.md")  # 目录在前
        assert (await search(client, repo / "app", "../li"))["paths"] == ["../lib/"]
        assert (await search(client, repo / "app", "src/"))["paths"] == ["src/app.py"]
        assert (await search(client, repo / "app", "../nope/"))["paths"] == []
        top = (await search(client, repo / "app", ""))["paths"]
        assert ".env" not in top and "src/" in top  # 隐藏条目只在 name 以 . 开头时出现
        assert "../" in top  # 空 query 也提供上一级
        assert (await search(client, repo / "app", "src/", limit=1))["paths"] == ["src/app.py"]


async def test_remote_listing_stays_inside_the_workspace(tmp_path: Path, models: Models) -> None:
    repo = make_repo(tmp_path)

    class Accept:
        async def authenticate(self, token: str | None) -> None:
            return None

    async with rig(tmp_path, models, default_cwd=repo) as built:
        object.__setattr__(built.server.context, "authenticator", Accept())
        client = await built.connect(remote=True)
        at_root = (await search(client, repo, "../"))["paths"]
        assert at_root == []
        inside = (await search(client, repo / "app", "../"))["paths"]
        assert "../../" not in inside and "../lib/" in inside


async def test_relative_or_missing_cwd(tmp_path: Path, models: Models) -> None:
    async with rig(tmp_path, models) as built:
        client = await built.connect()
        relative = await client.call("fs.search", {"cwd": "repo", "query": ""})
        missing = await client.call("fs.search", {"query": ""})
        assert (relative["error"]["code"], missing["error"]["code"]) == ("A0004", "A0003")
