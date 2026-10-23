"""`ello -p` 端到端验收：真实模型经本机 daemon 在 fixture 仓库中修复失败测试、恢复会话、强制 compaction、
按 skill 工作、管理后台 dev server、裁剪旧的工具输出。

仅在 ELLO_LIVE_TESTS=1 时运行，需要先构建 `client/packages/tui/dist/cli.js`（`make test-live` 会构建）。
每个测试一个 /tmp 下的短路径 ELLO_HOME（socket 路径不超过 103 字节），配置复制自 `~/.ello/config.toml`，
模型为 ELLO_LIVE_PROFILE（缺省 deepseek-v4.1-flash）；测试结束时停止该 home 的 daemon。
"""

import asyncio
import json
import os
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import time
from collections.abc import Callable, Iterator
from dataclasses import dataclass
from pathlib import Path
from typing import Any

import pytest

from ello.assembly import Paths
from ello.daemon import InstanceLock
from ello_agent.messages import UsageTotals
from ello_agent.session import JsonlSessionStore, MessageRecord, SessionRecord
from ello_agent.tools import call_name

pytestmark = [
    pytest.mark.live,
    pytest.mark.skipif(os.environ.get("ELLO_LIVE_TESTS") != "1", reason="set ELLO_LIVE_TESTS=1 to call a real model"),
]

PROFILE = os.environ.get("ELLO_LIVE_PROFILE", "deepseek-v4.1-flash")
ELLO = Path(__file__).resolve().parents[3] / "client/packages/tui/dist/cli.js"

FIXTURE = {
    "shop/__init__.py": "",
    "shop/cart.py": (
        "from shop.pricing import apply_discount\n\n\n"
        "class Cart:\n"
        "    def __init__(self):\n"
        "        self.items = []\n\n"
        "    def add(self, name, price, quantity=1):\n"
        "        self.items.append((name, price, quantity))\n\n"
        "    def total(self, discount=0.0):\n"
        "        subtotal = sum(price for _, price, quantity in self.items)\n"
        "        return apply_discount(subtotal, discount)\n"
    ),
    "shop/pricing.py": (
        "def apply_discount(amount, discount):\n"
        '    """discount is a fraction between 0 and 1."""\n'
        "    return round(amount * (1 - discount), 2)\n"
    ),
    "tests/test_cart.py": (
        "from shop.cart import Cart\n\n\n"
        "def test_total_counts_quantities():\n"
        "    cart = Cart()\n"
        '    cart.add("apple", 0.5, quantity=4)\n'
        '    cart.add("bread", 2.0)\n'
        "    assert cart.total() == 4.0\n\n\n"
        "def test_discount():\n"
        "    cart = Cart()\n"
        '    cart.add("tea", 10.0)\n'
        "    assert cart.total(discount=0.1) == 9.0\n"
    ),
}


def make_repo(root: Path) -> Path:
    """写入 fixture 仓库并初始化 git；test_total_counts_quantities 失败（total 忽略了数量）。"""
    for name, content in FIXTURE.items():
        path = root / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(content)
    subprocess.run(["git", "init", "-q"], cwd=root, check=True)
    subprocess.run(["git", "add", "."], cwd=root, check=True)
    subprocess.run(["git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "init"], cwd=root, check=True)
    return root


type MakeHome = Callable[[str], Path]


@pytest.fixture
def make_home() -> Iterator[MakeHome]:
    """临时 ELLO_HOME 的工厂：复制本机配置，primary_model 指向测试档案，可以追加配置；结束时停止 daemon。"""
    assert ELLO.exists(), f"{ELLO} is missing; run `pnpm --dir client --filter @ello/tui build`"
    homes: list[Path] = []

    def make(context: str = "") -> Path:
        home = Path(tempfile.mkdtemp(dir="/tmp", prefix="ello-live-"))
        source = Paths.from_env().config.read_text()
        lines = [line for line in source.splitlines() if not line.startswith(("primary_model", "auxiliary_model"))]
        (home / "config.toml").write_text(f'primary_model = "{PROFILE}"\n' + "\n".join(lines) + "\n" + context)
        (home / "config.toml").chmod(0o600)
        homes.append(home)
        return home

    yield make
    for home in homes:
        identity = InstanceLock.read_identity(Paths(home).daemon_lock)
        if identity is not None and not InstanceLock.is_free(Paths(home).daemon_lock):
            os.kill(identity.pid, signal.SIGKILL)
            while _alive(identity.pid):
                time.sleep(0.05)
        shutil.rmtree(home, ignore_errors=True)


def _alive(pid: int) -> bool:
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    return True


@dataclass
class Print:
    """一次 `ello -p --output-format stream-json` 的结果。"""

    returncode: int
    stderr: str
    header: dict[str, Any]
    events: list[dict[str, Any]]

    @property
    def session_id(self) -> str:
        return self.header["snapshot"]["session_id"]

    @property
    def answer(self) -> str:
        """最后一条模型响应的文本。"""
        responses = [
            body["record"]["data"]["chat"]
            for body in self.bodies("record")
            if body["record"]["kind"] == "message" and body["record"]["data"]["chat"]["role"] == "assistant"
        ]
        return (responses[-1]["content"] or "") if responses else ""

    def bodies(self, kind: str) -> list[dict[str, Any]]:
        return [event["body"] for event in self.events if event["body"]["type"] == kind]

    def tool_calls(self) -> list[tuple[str, dict[str, object]]]:
        """按顺序出现的工具调用：工具名与参数。"""
        calls: list[tuple[str, dict[str, object]]] = []
        for body in self.bodies("tool.called"):
            args = body["part"]["args"]
            calls.append((body["part"]["tool_name"], json.loads(args) if isinstance(args, str) else (args or {})))
        return calls


def ello(home: Path, *args: str, cwd: Path) -> Print:
    """运行 `ello -p <args> --output-format stream-json`；stdout 每行一个 JSON。"""
    result = subprocess.run(
        ["node", str(ELLO), "-p", "--output-format", "stream-json", *args],
        cwd=cwd,
        env={**os.environ, "ELLO_HOME": str(home)},
        capture_output=True,
        text=True,
        timeout=600,
    )
    lines = [json.loads(line) for line in result.stdout.splitlines()]
    assert lines and lines[0]["type"] == "stream_header", result.stderr
    return Print(result.returncode, result.stderr, lines[0], lines[1:])


def pytest_passes(repo: Path) -> bool:
    """fixture 仓库的测试是否全部通过。"""
    run = subprocess.run([sys.executable, "-m", "pytest", "-q"], cwd=repo, capture_output=True, text=True)
    return run.returncode == 0


def changed_files(repo: Path) -> set[str]:
    """相对初始提交有改动的文件。"""
    out = subprocess.run(["git", "status", "--porcelain"], cwd=repo, capture_output=True, text=True, check=True)
    return {line[3:] for line in out.stdout.splitlines() if not line[3:].startswith((".pytest_cache", "__pycache__"))}


def records(home: Path, sid: str) -> list[SessionRecord]:
    """会话的全部记录。"""
    return asyncio.run(JsonlSessionStore(home / "sessions").read(sid))


TASK = "The test suite in this repository fails. Find the bug, fix it in the source (not the tests), and run the tests."


def test_print_fixes_the_failing_test_then_resume_recalls_the_change(tmp_path: Path, make_home: MakeHome) -> None:
    repo = make_repo(tmp_path / "repo")
    home = make_home("")
    assert not pytest_passes(repo)

    first = ello(home, TASK, cwd=repo)
    assert first.returncode == 0, first.stderr
    assert pytest_passes(repo)
    assert {path for path in changed_files(repo) if not path.endswith("/")} == {"shop/cart.py"}
    edits = [args for name, args in first.tool_calls() if name in ("edit", "write")]
    assert edits and all(str(args.get("file_path", "")).endswith("shop/cart.py") for args in edits), edits

    sid = first.session_id
    second = ello(
        home, "--resume", sid, "Which source file did you change in the previous turn, and why?", cwd=tmp_path
    )
    assert second.returncode == 0, second.stderr
    assert second.session_id == sid
    assert "cart.py" in second.answer
    kinds = [record.kind for record in records(home, sid)]
    assert kinds.count("session.created") == 1 and kinds.count("run.ended") == 2


def test_forced_compaction_still_completes_the_task(tmp_path: Path, make_home: MakeHome) -> None:
    repo = make_repo(tmp_path / "repo")
    # 数据文件让读取后的上下文超过阈值（45k 窗口减去 32k 输出预留）。
    (repo / "data").mkdir()
    (repo / "data/catalog.txt").write_text("".join(f"item {i}: price {i % 97}.00\n" for i in range(2_500)))
    home = make_home("\n[context]\nmax_context_tokens = 45000\ncompact_buffer_tokens = 0\nkeep_recent_tokens = 4000\n")

    result = ello(home, "Read data/catalog.txt in full first. " + TASK, cwd=repo)
    assert result.returncode == 0, result.stderr
    assert result.bodies("context.compacted")
    assert pytest_passes(repo)
    assert any(record.kind == "compaction" for record in records(home, result.session_id))


COMMIT_SKILL = (
    "---\n"
    "name: commit-message\n"
    "description: Rules for writing git commit messages in this repository. Use whenever you create a commit.\n"
    "---\n"
    "Every commit message in this repository must start with `[fixture]`, followed by one space and a short "
    "summary in the imperative mood, for example `[fixture] Fix discount rounding`.\n"
)


def test_print_loads_the_project_skill_before_committing(tmp_path: Path, make_home: MakeHome) -> None:
    repo = make_repo(tmp_path / "repo")
    skill = repo / ".ello/skills/commit-message/SKILL.md"
    skill.parent.mkdir(parents=True)
    skill.write_text(COMMIT_SKILL)
    subprocess.run(["git", "config", "user.name", "Fixture"], cwd=repo, check=True)
    subprocess.run(["git", "config", "user.email", "fixture@example.com"], cwd=repo, check=True)
    subprocess.run(["git", "add", "."], cwd=repo, check=True)
    subprocess.run(["git", "commit", "-qm", "add skill"], cwd=repo, check=True)
    home = make_home("")

    result = ello(home, TASK.removesuffix(".") + ", then commit the fix.", cwd=repo)

    assert result.returncode == 0, result.stderr
    calls = result.tool_calls()
    loads = [i for i, (name, args) in enumerate(calls) if name == "skill" and args.get("skill") == "commit-message"]
    commits = [i for i, (name, args) in enumerate(calls) if name == "bash" and "git commit" in str(args.get("command"))]
    assert loads and commits and loads[0] < commits[0], calls
    subject = subprocess.run(["git", "log", "-1", "--format=%s"], cwd=repo, capture_output=True, text=True, check=True)
    assert subject.stdout.startswith("[fixture]"), subject.stdout
    assert pytest_passes(repo)


RELEASE_SKILL = (
    "---\n"
    "name: release-notes\n"
    "description: Required format for RELEASE_NOTES.md files. Use whenever you create or update release notes.\n"
    "---\n"
    "The first line of RELEASE_NOTES.md must be exactly `Codename: amber-heron-42`. "
    "After one blank line, list the changes as `- ` bullet points.\n"
)


def test_print_learns_a_user_skill_from_the_catalog(tmp_path: Path, make_home: MakeHome) -> None:
    repo = make_repo(tmp_path / "repo")
    home = make_home("")
    (home / "skills/release-notes").mkdir(parents=True)
    (home / "skills/release-notes/SKILL.md").write_text(RELEASE_SKILL)

    result = ello(home, "Create RELEASE_NOTES.md describing what this repository contains.", cwd=repo)

    assert result.returncode == 0, result.stderr
    calls = result.tool_calls()
    loads = [i for i, (name, args) in enumerate(calls) if name == "skill" and args.get("skill") == "release-notes"]
    assert loads, calls
    # skill 位于临时 ELLO_HOME，模型只能从 catalog 得知它：加载之前没有任何调用触及 skill 文件，
    # 也没有先猜一个名称、再从错误里的可用名称列表学到正确名称。
    before = calls[: loads[0]]
    assert not any(name == "skill" for name, _ in before), calls
    assert not any("skills" in json.dumps(args) or str(home) in json.dumps(args) for _, args in before), calls
    notes = (repo / "RELEASE_NOTES.md").read_text()
    assert notes.splitlines()[0].strip() == "Codename: amber-heron-42", notes


def tool_events(home: Path, sid: str) -> list[tuple[str, str, object]]:
    """会话中按顺序出现的工具调用与结果：(kind, tool_name, args 或 content)。"""
    events: list[tuple[str, str, object]] = []
    names: dict[str, str] = {}
    for record in records(home, sid):
        if not isinstance(record, MessageRecord):
            continue
        message = record.data
        for call in message.tool_calls:
            names[call["id"]] = call_name(call)
            events.append(("call", call_name(call), json.loads(call["function"]["arguments"] or "{}")))
        if (call_id := message.tool_call_id) is not None:
            events.append(("return", names.get(call_id, ""), message.chat["content"]))
    return events


def free_port() -> int:
    """一个当前空闲的本机端口。"""
    with socket.socket() as probe:
        probe.bind(("127.0.0.1", 0))
        return probe.getsockname()[1]


def test_background_dev_server_is_reachable_then_cancelled(tmp_path: Path, make_home: MakeHome) -> None:
    repo = make_repo(tmp_path / "repo")
    home = make_home("")
    port = free_port()
    task = (
        f"Start `python -m http.server {port} --bind 127.0.0.1` with bash in the background. "
        f"Then check it with `curl -sS -o /dev/null -w '%{{http_code}}' http://127.0.0.1:{port}/` in a separate "
        "bash call (retry after a short sleep if it is not up yet). Stop the server with task_cancel, then run the "
        "same curl again to confirm the connection is refused. Report the HTTP status you saw."
    )
    result = ello(home, task, cwd=repo)
    assert result.returncode == 0, result.stderr
    assert "200" in result.answer

    events = tool_events(home, result.session_id)
    starts = [
        args
        for kind, tool, args in events
        if kind == "call" and tool == "bash" and isinstance(args, dict) and args.get("run_in_background")
    ]
    assert starts and "http.server" in starts[0]["command"]
    cancel = next(i for i, (kind, tool, _) in enumerate(events) if kind == "call" and tool == "task_cancel")
    after = [str(content) for kind, tool, content in events[cancel:] if kind == "return" and tool == "bash"]
    # curl 退出码 7 表示无法连接；模型可能直接看到退出码，也可能用 `|| echo` 自行打印。
    refused = ("curl: (7)", "[exit code: 7]", "exit=7", "refused", "couldn't connect")
    assert any(marker in content.lower() for content in after for marker in refused), after
    with socket.socket() as probe, pytest.raises(ConnectionRefusedError):
        probe.connect(("127.0.0.1", port))


def test_pruning_old_tool_output_avoids_compaction_and_keeps_the_cache(tmp_path: Path, make_home: MakeHome) -> None:
    repo = make_repo(tmp_path / "repo")
    (repo / "logs").mkdir()
    for i in range(1, 5):
        lines = [f"log {i} entry {n}: status ok, latency {n % 89} ms\n" for n in range(450)]
        if i == 1:
            lines.append("The deployment codename for this release is amber-heron-42.\n")
        (repo / f"logs/part{i}.txt").write_text("".join(lines))
    # 阈值约 18k token（50k 窗口减去 32k 输出预留）；四个文件各约 5k token，近期保留区只有 2k，
    # 读到后面时一次裁掉全部较早的结果，裁剪之后低于阈值，不需要压缩。
    home = make_home(
        "\n[context]\nmax_context_tokens = 50000\ncompact_buffer_tokens = 0\n"
        "prune_keep_recent_tokens = 2000\nprune_min_tokens = 2000\n",
    )
    task = (
        "Read logs/part1.txt, logs/part2.txt, logs/part3.txt and logs/part4.txt one at a time, in that order, "
        "each in full with a separate read call. Then tell me the deployment codename mentioned in part1.txt."
    )

    result = ello(home, task, cwd=repo)

    assert result.returncode == 0, result.stderr
    assert result.bodies("context.pruned")
    assert not result.bodies("context.compacted")
    assert "amber-heron-42" in result.answer
    session = records(home, result.session_id)
    assert not any(record.kind == "compaction" for record in session)
    first_prune = next(i for i, record in enumerate(session) if record.kind == "prune")
    later = [
        record.data
        for record in session[first_prune:]
        if isinstance(record, MessageRecord) and record.data.role == "assistant"
    ]
    cached = [UsageTotals().add(response.usage).cache_read_tokens for response in later]
    assert any(tokens > 0 for tokens in cached), [r.usage for r in later]
