#!/usr/bin/env python3
"""Ello AGY PreToolUse 安全硬护栏：物理拦截密钥读取、git push、署名行、pkill 与裸 git stash。"""

from __future__ import annotations

import json
import os
import re
import sys
from pathlib import Path

HOME = str(Path.home())


def _deny(reason: str) -> None:
    print(json.dumps({"decision": "deny", "reason": reason}, ensure_ascii=False))
    sys.exit(0)


def _force_ask(reason: str) -> None:
    print(json.dumps({"decision": "force_ask", "reason": reason}, ensure_ascii=False))
    sys.exit(0)


def _allow() -> None:
    print(json.dumps({"decision": "allow"}))
    sys.exit(0)


def _is_sensitive_path(raw_path: str) -> str | None:
    if not raw_path:
        return None
    expanded = os.path.expanduser(raw_path)
    norm = os.path.normpath(expanded)
    name = os.path.basename(norm)

    if name == ".env.live" or (
        norm.endswith("/.env.live") and not norm.endswith(".env.live.example")
    ):
        return "禁止读写 .env.live；运行真实模型测试请直接执行 scripts/run-live.sh。"

    parts = Path(norm).parts
    if ".secrets" in parts:
        return "禁止读写 .secrets/ 目录中的凭据文件。"

    home_ello = os.path.normpath(os.path.join(HOME, ".ello"))
    if norm == home_ello or norm.startswith(home_ello + os.sep):
        return "禁止读写 ~/.ello（用户真实配置）；live 测试请走 scripts/run-live.sh 的隔离临时目录。"

    return None


def _check_command(cmd: str) -> str | None:
    if not cmd:
        return None

    # 1. 禁止读取/打印 .env.live（允许 .env.live.example 与 scripts/run-live.sh）
    cmd_no_example = cmd.replace(".env.live.example", "")
    if re.search(r"(^|[\s/\"'=])\.env\.live(\s|$|[\"'`])", cmd_no_example):
        return "禁止在命令中直接读取或引用 .env.live；运行 live 测试请使用 scripts/run-live.sh。"

    # 2. 禁止读取/查看 .secrets/（允许调用 notify-feishu.sh）
    cmd_no_notify = cmd.replace("notify-feishu.sh", "")
    if re.search(r"(^|[\s/\"'=])\.secrets(/|\s|$|[\"'`])", cmd_no_notify):
        return "禁止在命令中访问 .secrets/ 目录。"

    # 3. 禁止访问 ~/.ello 或 $HOME/.ello
    if re.search(r"(~|\$HOME|\$\{HOME\}|" + re.escape(HOME) + r")/\.ello(/|\s|$|[\"'`])", cmd):
        return "禁止访问 ~/.ello（用户真实配置）。"

    # 4. 禁止 git push 静默执行（需由用户显式确认）
    if re.search(r"\bgit\b[^;&|\n]*\bpush\b", cmd):
        return "__FORCE_ASK__:执行 git push 必须由用户显式确认（Swarm Worker 禁止擅自推送远端）。"

    # 5. 禁止 git commit 带 Co-Authored-By / Signed-off-by
    if re.search(r"\bgit\b[^;&|\n]*\bcommit\b", cmd) and re.search(
        r"(co-authored-by|signed-off-by)", cmd, re.IGNORECASE
    ):
        return "严禁在 commit message 中添加 Co-Authored-By 或任何署名行。"

    # 6. 禁止 pkill / killall 按名杀进程
    if re.search(r"(^|[;&|\s(])(pkill|killall)\b", cmd):
        return "严禁使用 pkill / killall 按名字杀进程；请记录 PID 后精准 kill。"

    # 7. 禁止裸 git stash（允许 list / show）
    for match in re.finditer(r"\bgit\b[^;&|\n]*\bstash\b(.*)$", cmd, re.MULTILINE):
        tail = match.group(1).strip()
        if not re.match(r"^(list|show)\b", tail):
            return "禁止使用裸 git stash（仅允许 git stash list / show）。"

    return None


def main() -> None:
    try:
        payload = json.load(sys.stdin)
    except Exception:
        _allow()

    tool_call = payload.get("toolCall") or {}
    name = tool_call.get("name") or ""
    args = tool_call.get("args") or {}

    if name in ("read_file", "edit_file", "write_file"):
        path = args.get("Path") or args.get("path") or ""
        reason = _is_sensitive_path(str(path))
        if reason:
            _deny(reason)
    elif name == "run_command":
        cmd = args.get("CommandLine") or args.get("command") or ""
        reason = _check_command(str(cmd))
        if reason:
            if reason.startswith("__FORCE_ASK__:"):
                _force_ask(reason.removeprefix("__FORCE_ASK__:"))
            _deny(reason)

    _allow()


if __name__ == "__main__":
    main()
