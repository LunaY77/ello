"""内核端到端验收：真实模型以内置定义 `ello` 经 Session 在 fixture 仓库中修复失败测试、恢复会话、强制 compaction、
按 skill 工作、管理后台 dev server、裁剪旧的工具输出。

仅在 ELLO_LIVE_TESTS=1 时运行。每个测试一个临时 ELLO_HOME，配置复制自 `$ELLO_HOME/config.toml`
（`primary_model` 指向 ELLO_LIVE_PROFILE），`build` 装配后直接用 `Session` 驱动。
"""

import asyncio
import json
import os
import shutil
import socket
import subprocess
import sys
from collections.abc import AsyncIterator, Awaitable, Callable
from dataclasses import dataclass
from pathlib import Path
from typing import cast

import pytest
from loguru import logger

from ello_agent.events import AgentEvent, ContextCompacted, ContextPruned, RunCompleted, ToolCalled
from ello_agent.messages import UsageTotals
from ello_agent.session import MessageRecord, Session, SessionRecord
from tests.live.support import LiveKernelEnv, WriteConfig, build_live_kernel_env

pytestmark = [
    pytest.mark.live,
    pytest.mark.skipif(os.environ.get("ELLO_LIVE_TESTS") != "1", reason="set ELLO_LIVE_TESTS=1 to call a real model"),
]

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

TASK = "The test suite in this repository fails. Find the bug, fix it in the source (not the tests), and run the tests."


def _git_bin() -> str:
    return shutil.which("git") or "/usr/bin/git"


def _run_git(repo: Path, *args: str, capture_output: bool = False) -> subprocess.CompletedProcess[str]:
    return subprocess.run(  # noqa: S603  # 测试 fixture 仓库执行受控 git 命令
        [_git_bin(), *args],
        cwd=repo,
        capture_output=capture_output,
        text=True,
        check=True,
    )


def make_repo(root: Path) -> Path:
    """写入 fixture 仓库并初始化 git；test_total_counts_quantities 失败（total 忽略了数量）。"""
    for name, content in FIXTURE.items():
        path = root / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(content)
    _run_git(root, "init", "-q")
    _run_git(root, "add", ".")
    _run_git(root, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "init")
    return root


type MakeAssembly = Callable[[str], LiveKernelEnv]


@pytest.fixture
async def make_assembly(tmp_path: Path, write_config: WriteConfig) -> AsyncIterator[MakeAssembly]:
    """临时 ELLO_HOME 的装配工厂：配置复制自本机配置并追加 extra；结束时关闭装配、移除日志 sink。"""
    built: list[LiveKernelEnv] = []

    def make(extra: str = "") -> LiveKernelEnv:
        home = tmp_path / f"home{len(built)}"
        write_config(home, extra)
        env = build_live_kernel_env(home)
        built.append(env)
        return env

    yield make
    for assembly in built:
        await assembly.close()
    logger.remove()


@dataclass
class Run:
    """一次运行的结果：会话 ID、产生的事件与最终回答。"""

    session_id: str
    events: list[AgentEvent]

    @property
    def completed(self) -> bool:
        """运行以 RunCompleted 结束。"""
        return isinstance(self.events[-1], RunCompleted)

    @property
    def answer(self) -> str:
        terminal = self.events[-1]
        assert isinstance(terminal, RunCompleted), terminal
        return terminal.result.output

    def of[E](self, kind: type[E]) -> list[E]:
        return [event for event in self.events if isinstance(event, kind)]

    def tool_calls(self) -> list[tuple[str, dict[str, object]]]:
        """事件流中按顺序出现的工具调用：工具名与参数。"""
        return [(event.call.name, json.loads(event.call.arguments or "{}")) for event in self.of(ToolCalled)]


RUN_TIMEOUT = 600
"""一次运行的上限（秒）：模型循环调用工具时测试也会结束。"""


async def run(open_session: Awaitable[Session], text: str) -> Run:
    """打开会话、执行一次运行并关闭会话；超过 RUN_TIMEOUT 时抛 TimeoutError。"""
    async with asyncio.timeout(RUN_TIMEOUT), await open_session as session:
        events = [event async for event in session.stream(text)]
        return Run(session.id, events)


async def records(assembly: LiveKernelEnv, session_id: str) -> list[SessionRecord]:
    return await assembly.sessions.read(session_id)


async def tool_events(assembly: LiveKernelEnv, session_id: str) -> list[tuple[str, str, object]]:
    """会话中按顺序出现的工具调用与结果：(kind, tool_name, args 或 content)。"""
    events: list[tuple[str, str, object]] = []
    names: dict[str, str] = {}
    for record in await records(assembly, session_id):
        if not isinstance(record, MessageRecord):
            continue
        message = record.data
        for call in message.tool_calls:
            names[call.call_id] = call.name
            events.append(("call", call.name, json.loads(call.arguments or "{}")))
        if (call_id := message.tool_call_id) is not None:
            events.append(("return", names.get(call_id, ""), message.content))
    return events


def pytest_passes(repo: Path) -> bool:
    """fixture 仓库的测试是否全部通过。"""
    result = subprocess.run([sys.executable, "-m", "pytest", "-q"], cwd=repo, capture_output=True, text=True)
    return result.returncode == 0


def changed_files(repo: Path) -> set[str]:
    """相对初始提交有改动的文件。"""
    out = _run_git(repo, "status", "--porcelain", capture_output=True)
    return {line[3:] for line in out.stdout.splitlines() if not line[3:].startswith((".pytest_cache", "__pycache__"))}


async def test_fixes_the_failing_test_then_resume_recalls_the_change(
    tmp_path: Path, make_assembly: MakeAssembly
) -> None:
    repo = make_repo(tmp_path / "repo")
    assembly = make_assembly("")
    assert not pytest_passes(repo)

    first = await run(Session.create(assembly.deps, cwd=repo, agent="ello"), TASK)
    assert first.completed, first.events[-1]
    assert pytest_passes(repo)
    assert {path for path in changed_files(repo) if not path.endswith("/")} == {"shop/cart.py"}
    edits = [args for name, args in first.tool_calls() if name in ("edit", "write")]
    assert edits and all(str(args.get("file_path", "")).endswith("shop/cart.py") for args in edits), edits

    question = "Which source file did you change in the previous turn, and why?"
    second = await run(Session.resume(assembly.deps, first.session_id), question)
    assert second.session_id == first.session_id
    assert "cart.py" in second.answer
    kinds = [record.kind for record in await records(assembly, first.session_id)]
    assert kinds.count("session.created") == 1 and kinds.count("run.ended") == 2


async def test_forced_compaction_still_completes_the_task(tmp_path: Path, make_assembly: MakeAssembly) -> None:
    repo = make_repo(tmp_path / "repo")
    # 数据文件让读取后的上下文超过阈值（45k 窗口减去 32k 输出预留）。
    (repo / "data").mkdir()
    (repo / "data/catalog.txt").write_text("".join(f"item {i}: price {i % 97}.00\n" for i in range(2_500)))
    assembly = make_assembly(
        "[context]\nmax_context_tokens = 45000\ncompact_buffer_tokens = 0\nkeep_recent_tokens = 4000"
    )

    task = "Read data/catalog.txt in full first. " + TASK
    result = await run(Session.create(assembly.deps, cwd=repo, agent="ello"), task)

    assert result.completed, result.events[-1]
    assert result.of(ContextCompacted)
    assert pytest_passes(repo)
    assert any(record.kind == "compaction" for record in await records(assembly, result.session_id))


COMMIT_SKILL = (
    "---\n"
    "name: commit-message\n"
    "description: Rules for writing git commit messages in this repository. Use whenever you create a commit.\n"
    "---\n"
    "Every commit message in this repository must start with `[fixture]`, followed by one space and a short "
    "summary in the imperative mood, for example `[fixture] Fix discount rounding`.\n"
)


async def test_loads_the_project_skill_before_committing(tmp_path: Path, make_assembly: MakeAssembly) -> None:
    repo = make_repo(tmp_path / "repo")
    skill = repo / ".ello/skills/commit-message/SKILL.md"
    skill.parent.mkdir(parents=True)
    skill.write_text(COMMIT_SKILL)
    await asyncio.to_thread(_run_git, repo, "config", "user.name", "Fixture")
    await asyncio.to_thread(_run_git, repo, "config", "user.email", "fixture@example.com")
    await asyncio.to_thread(_run_git, repo, "add", ".")
    await asyncio.to_thread(_run_git, repo, "commit", "-qm", "add skill")
    assembly = make_assembly("")

    result = await run(
        Session.create(assembly.deps, cwd=repo, agent="ello"), TASK.removesuffix(".") + ", then commit the fix."
    )

    assert result.completed, result.events[-1]
    calls = result.tool_calls()
    loads = [i for i, (name, args) in enumerate(calls) if name == "skill" and args.get("skill") == "commit-message"]
    commits = [i for i, (name, args) in enumerate(calls) if name == "bash" and "git commit" in str(args.get("command"))]
    assert loads and commits and loads[0] < commits[0], calls
    subject = await asyncio.to_thread(_run_git, repo, "log", "-1", "--format=%s", capture_output=True)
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


async def test_learns_a_user_skill_from_the_catalog(tmp_path: Path, make_assembly: MakeAssembly) -> None:
    repo = make_repo(tmp_path / "repo")
    assembly = make_assembly("")
    home = assembly.paths.home
    (home / "skills/release-notes").mkdir(parents=True)
    (home / "skills/release-notes/SKILL.md").write_text(RELEASE_SKILL)

    result = await run(
        Session.create(assembly.deps, cwd=repo, agent="ello"),
        "Create RELEASE_NOTES.md describing what this repository contains.",
    )

    assert result.completed, result.events[-1]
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


def free_port() -> int:
    """一个当前空闲的本机端口。"""
    with socket.socket() as probe:
        probe.bind(("127.0.0.1", 0))
        return probe.getsockname()[1]


async def test_background_dev_server_is_reachable_then_cancelled(tmp_path: Path, make_assembly: MakeAssembly) -> None:
    repo = make_repo(tmp_path / "repo")
    assembly = make_assembly("")
    port = free_port()
    task = (
        f"Start `python -m http.server {port} --bind 127.0.0.1` with bash in the background. "
        f"Then check it with `curl -sS -o /dev/null -w '%{{http_code}}' http://127.0.0.1:{port}/` in a separate "
        "bash call (retry after a short sleep if it is not up yet). Stop the server with task_cancel, then run the "
        "same curl again to confirm the connection is refused. Report the HTTP status you saw."
    )
    result = await run(Session.create(assembly.deps, cwd=repo, agent="ello"), task)
    assert "200" in result.answer

    events = await tool_events(assembly, result.session_id)
    starts: list[dict[str, object]] = [
        cast(dict[str, object], args)
        for kind, tool, args in events
        if (
            kind == "call"
            and tool == "bash"
            and isinstance(args, dict)
            and cast(dict[str, object], args).get("run_in_background")
        )
    ]
    assert starts and "http.server" in str(starts[0]["command"])
    cancel = next(i for i, (kind, tool, _) in enumerate(events) if kind == "call" and tool == "task_cancel")
    after = [str(content) for kind, tool, content in events[cancel:] if kind == "return" and tool == "bash"]
    # curl 退出码 7 表示无法连接；模型可能直接看到退出码，也可能用 `|| echo` 自行打印。
    refused = ("curl: (7)", "[exit code: 7]", "exit=7", "refused", "couldn't connect")
    assert any(marker in content.lower() for content in after for marker in refused), after
    with socket.socket() as probe, pytest.raises(ConnectionRefusedError):
        probe.connect(("127.0.0.1", port))


async def test_pruning_old_tool_output_avoids_compaction_and_keeps_the_cache(
    tmp_path: Path, make_assembly: MakeAssembly
) -> None:
    repo = make_repo(tmp_path / "repo")
    (repo / "logs").mkdir()
    for i in range(1, 5):
        lines = [f"log {i} entry {n}: status ok, latency {n % 89} ms\n" for n in range(450)]
        if i == 1:
            lines.append("The deployment codename for this release is amber-heron-42.\n")
        (repo / f"logs/part{i}.txt").write_text("".join(lines))
    # 阈值约 18k token（50k 窗口减去 32k 输出预留）；四个文件各约 5k token，近期保留区只有 2k，
    # 读到后面时一次裁掉全部较早的结果，裁剪之后低于阈值，不需要压缩。
    assembly = make_assembly(
        "[context]\nmax_context_tokens = 50000\ncompact_buffer_tokens = 0\n"
        "prune_keep_recent_tokens = 2000\nprune_min_tokens = 2000"
    )
    task = (
        "Read logs/part1.txt, logs/part2.txt, logs/part3.txt and logs/part4.txt one at a time, in that order, "
        "each in full with a separate read call. Then tell me the deployment codename mentioned in part1.txt."
    )

    result = await run(Session.create(assembly.deps, cwd=repo, agent="ello"), task)

    assert result.of(ContextPruned)
    assert not result.of(ContextCompacted)
    assert "amber-heron-42" in result.answer
    session = await records(assembly, result.session_id)
    assert not any(record.kind == "compaction" for record in session)
    first_prune = next(i for i, record in enumerate(session) if record.kind == "prune")
    later = [
        record.data
        for record in session[first_prune:]
        if isinstance(record, MessageRecord) and record.data.role == "assistant"
    ]
    cached = [UsageTotals().add(response.usage).cache_read_tokens for response in later]
    assert any(tokens > 0 for tokens in cached), [r.usage for r in later]
