"""TUI 的 PTY 验收：在 120×40 的伪终端中运行 `ello`，真实模型，pyte 还原屏幕与 scrollback。

仅在 ELLO_LIVE_TESTS=1 时运行，需要先构建 `client/packages/tui/dist/cli.js`（`make test-live` 会构建）。
每一步把屏幕文本与原始 ANSI 流保存到 `$ELLO_TUI_SCREENSHOTS`（缺省为临时目录），供人工审阅。
"""

import os
import re
import secrets
import subprocess
import tempfile
import time
from collections.abc import Iterator
from pathlib import Path

import pexpect
import pyte
import pytest

from tests.live.test_live_print import ELLO, MakeHome, make_home  # noqa: F401  # fixture

pytestmark = [
    pytest.mark.live,
    pytest.mark.skipif(os.environ.get("ELLO_LIVE_TESTS") != "1", reason="set ELLO_LIVE_TESTS=1 to call a real model"),
]

COLUMNS, ROWS = 120, 40
CTRL_C = "\x03"
TAB = "\t"


class Tui:
    """一个运行在 PTY 中的 `ello`；pyte 的 HistoryScreen 保留滚出屏幕的行。"""

    def __init__(self, home: Path, cwd: Path, shots: Path, *args: str) -> None:
        self.screen = pyte.HistoryScreen(COLUMNS, ROWS, history=5000)
        self.stream = pyte.ByteStream(self.screen)
        self.raw = b""
        self.shots = shots
        env = {**os.environ, "ELLO_HOME": str(home), "TERM": "xterm-256color", "FORCE_COLOR": "3"}
        self.child = pexpect.spawn("node", [str(ELLO), *args], cwd=str(cwd), env=env, dimensions=(ROWS, COLUMNS))

    def pump(self, seconds: float = 0.2) -> None:
        deadline = time.monotonic() + seconds
        while time.monotonic() < deadline:
            try:
                data = self.child.read_nonblocking(65536, timeout=0.05)
            except pexpect.TIMEOUT:
                continue
            except pexpect.EOF:
                return
            self.raw += data
            self.stream.feed(data)

    def text(self) -> str:
        """scrollback 加当前屏幕的全部文本。"""
        rows = [*self.screen.history.top, *(self.screen.buffer[y] for y in range(self.screen.lines))]
        return "\n".join("".join(row[x].data for x in range(COLUMNS)).rstrip() for row in rows)

    def display(self) -> str:
        return "\n".join(line.rstrip() for line in self.screen.display)

    def wait_for(self, pattern: str, timeout: float = 120) -> str:
        """等到全部文本中出现 pattern（正则），返回匹配的文本。"""
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            self.pump()
            match = re.search(pattern, self.text())
            if match:
                return match.group(0)
        self.shot("timeout")
        raise AssertionError(f"{pattern!r} did not appear:\n{self.display()}")

    def send(self, text: str, pause: float = 0.15) -> None:
        self.child.send(text)
        self.pump(pause)

    def enter(self) -> None:
        self.send("\r", 0.3)

    def shot(self, name: str) -> None:
        self.shots.mkdir(parents=True, exist_ok=True)
        (self.shots / f"{name}.txt").write_text(self.text())
        (self.shots / f"{name}.ansi").write_bytes(self.raw)

    def wait_idle(self, timeout: float = 180) -> None:
        """等到本轮运行结束（终态分隔线或中断行出现在最后一次提交之后）。"""
        start = self.text().count("─ Worked for") + self.text().count("■ Interrupted")
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            self.pump(0.3)
            if self.text().count("─ Worked for") + self.text().count("■ Interrupted") > start:
                return
        self.shot("idle-timeout")
        raise AssertionError(f"run did not end:\n{self.display()}")

    def close(self) -> None:
        if self.child.isalive():
            self.child.terminate(force=True)


@pytest.fixture
def shots() -> Path:
    return Path(os.environ.get("ELLO_TUI_SCREENSHOTS") or tempfile.mkdtemp(prefix="ello-tui-shots-"))


@pytest.fixture
def repo(tmp_path: Path) -> Iterator[Path]:
    root = tmp_path / "repo"
    (root / "notes").mkdir(parents=True)
    (root / "calc.py").write_text("def add(a, b):\n    return a - b\n")
    (root / "README.md").write_text("# Fixture\n")
    (root / "notes/secret.txt").write_text(f"The code word is {secrets.token_hex(3).upper()}-ORCHID.\n")
    yield root


def test_edit_steer_interrupt_and_exit(make_home: MakeHome, repo: Path, shots: Path) -> None:  # noqa: F811
    home = make_home("")
    tui = Tui(home, repo, shots)
    try:
        tui.wait_for(r"Ask anything")
        tui.send("Fix the bug in calc.py so add returns the sum, then reply with one short sentence.")
        tui.enter()
        tui.wait_idle()
        text = tui.text()
        assert "Edit calc.py" in text and re.search(r"\+\s+return a \+ b", text), text
        tui.shot("1-edit")

        tui.send("Run `sleep 8` with bash, then run `ls` with bash, then summarise the listing.")
        tui.enter()
        tui.wait_for(r"Working")
        tui.send("also mention how many files there are")
        tui.send(TAB)
        tui.wait_for(r"next turn")
        tui.shot("2-queued")
        tui.wait_idle()
        tui.wait_for(r"> also mention how many files there are")
        tui.wait_idle()  # 排队的 follow-up 自己是一轮

        tui.send("Run `sleep 30` with bash and then say done.")
        tui.enter()
        tui.wait_for(r"Bash sleep 30")
        tui.send("a queued follow up")
        tui.send(TAB)
        tui.wait_for(r"next turn")
        tui.send(CTRL_C, 0.5)
        tui.wait_for(r"■ Interrupted")
        tui.wait_for(r"1 queued message returned to the input")
        assert "› a queued follow up" in tui.display(), tui.display()
        tui.shot("3-interrupted")

        tui.send(CTRL_C)  # 清空输入框
        tui.send(CTRL_C)
        tui.wait_for(r"ctrl\+c again to exit")
        tui.send(CTRL_C, 1)
        tui.child.expect(pexpect.EOF, timeout=10)
        tui.child.close()
        assert tui.child.exitstatus == 0
        status = subprocess.run(
            ["node", str(ELLO), "daemon", "status"],
            env={**os.environ, "ELLO_HOME": str(home)},
            capture_output=True,
            text=True,
        )
        assert status.returncode == 0, status.stdout + status.stderr
    finally:
        tui.close()


def test_file_reference_and_shell_command(make_home: MakeHome, repo: Path, shots: Path) -> None:  # noqa: F811
    home = make_home("")
    code = re.search(r"[0-9A-F]{6}-ORCHID", (repo / "notes/secret.txt").read_text()).group(0)  # type: ignore[union-attr]
    tui = Tui(home, repo, shots)
    try:
        tui.wait_for(r"Ask anything")
        tui.send("@secret")
        tui.wait_for(r"notes/secret\.txt")
        tui.send(TAB)
        tui.send("what is the code word in this file? Reply with the code word only.")
        tui.enter()
        tui.wait_idle()
        assert "Read notes/secret.txt" in tui.text() and code in tui.text().split("Read notes/secret.txt")[-1], (
            tui.display()
        )
        tui.shot("5-file")

        tui.send("@../")
        tui.wait_for(r"\.\./repo/")
        tui.send(CTRL_C)

        tui.send("!ls")
        tui.enter()
        tui.wait_for(r"! ls")
        tui.wait_for(r"calc\.py")
        tui.send(
            "Which of the files listed by that ls is a markdown file? Answer with the file name only, without tools."
        )
        tui.enter()
        tui.wait_idle()
        assert "README.md" in tui.text().split("Which of the files")[-1], tui.display()
        tui.shot("6-shell")
    finally:
        tui.close()


def test_resume_after_restart(make_home: MakeHome, repo: Path, shots: Path) -> None:  # noqa: F811
    home = make_home("")
    first = Tui(home, repo, shots)
    try:
        first.wait_for(r"Ask anything")
        first.send("Fix the bug in calc.py so add returns the sum. Reply in one sentence.")
        first.enter()
        first.wait_idle()
        first.send(CTRL_C)
        first.send(CTRL_C, 1)
        first.child.expect(pexpect.EOF, timeout=10)
    finally:
        first.close()

    second = Tui(home, repo, shots)
    try:
        second.wait_for(r"Ask anything")
        second.send("/resume")
        second.enter()
        second.wait_for(r"Resume · this directory")
        second.wait_for(r"Fix the bug in calc\.py")
        # 新会话（空）排在最前，标有 current；向下一行是上一个会话
        second.send("\x1b[B")
        second.enter()
        second.wait_for(r"Edit calc\.py")
        second.send("What file did you edit earlier? Answer with the file name only, without tools.")
        second.enter()
        second.wait_idle()
        assert "calc.py" in second.text().split("What file did you edit earlier?")[-1], second.display()
        second.shot("8-resume")
    finally:
        second.close()
