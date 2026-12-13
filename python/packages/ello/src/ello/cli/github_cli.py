# pyright: strict
"""GitHub 研发编排 Agent CLI 原语：`ello github status|pr-view|watch-pr|unwatch`。"""

from __future__ import annotations

import json
import sys
from typing import Annotated, Any
from urllib.parse import quote, urlencode

import typer
from pydantic import ValidationError

from ello.api.internal.github_routes import InternalWatchPrRequest
from ello.cli.agent_cli import AgentCliError, InternalBridgeClient, emit_cli_error
from ello.services.github.errors import GitHubValidationError
from ello.services.github.watch_pr import parse_duration_seconds

github_app = typer.Typer(
    name="github",
    help="GitHub 连接器状态自检、ETag 条件 PR 查询与 watch-pr 一次性唤醒编排。",
    no_args_is_help=True,
)


def _emit_json(data: Any, *, as_json: bool) -> None:
    if as_json:
        sys.stdout.write(json.dumps(data, ensure_ascii=False) + "\n")
    else:
        sys.stdout.write(json.dumps(data, ensure_ascii=False, indent=2) + "\n")
    sys.stdout.flush()


@github_app.command("status")
def github_status_cmd(
    require_workflow_scope: Annotated[
        bool, typer.Option("--require-workflow-scope", help="要求校验 workflow scope。")
    ] = False,
    json_output: Annotated[bool, typer.Option("--json/--no-json")] = True,
) -> None:
    """查询本机 `gh` 认证账号、Scope 校验、免配额水位与 SSH 别名仓库映射。"""
    params = {"require_workflow_scope": "true" if require_workflow_scope else "false"}
    try:
        client = InternalBridgeClient.from_env()
        data = client.request("GET", f"/internal/v1/github/status?{urlencode(params)}")
    except AgentCliError as exc:
        emit_cli_error(
            error_code=exc.error_code,
            message=exc.message,
            usage_hint="ello github status --json",
        )
    _emit_json(data, as_json=json_output)


@github_app.command("pr-view")
def github_pr_view_cmd(
    ref: Annotated[str, typer.Argument(help="PR 引用，如 owner/repo#123 或完整 PR URL。")],
    host: Annotated[str, typer.Option("--host", help="GitHub 主机名（默认 github.com）。")] = "github.com",
    refresh: Annotated[bool, typer.Option("--refresh", help="跳过本地 ETag 缓存强制刷新。")] = False,
    json_output: Annotated[bool, typer.Option("--json/--no-json")] = True,
) -> None:
    """使用 ETag 304 免配额查询单个 PR 的实时状态、CI 汇总、冲突态与未解决审阅数。"""
    params = {"ref": ref, "host": host, "refresh": "true" if refresh else "false"}
    try:
        client = InternalBridgeClient.from_env()
        data = client.request("GET", f"/internal/v1/github/pr?{urlencode(params)}")
    except AgentCliError as exc:
        emit_cli_error(
            error_code=exc.error_code,
            message=exc.message,
            usage_hint="ello github pr-view <owner/repo#n> [--refresh] --json",
        )
    _emit_json(data, as_json=json_output)


@github_app.command("watch-pr")
def github_watch_pr_cmd(
    subject: Annotated[str, typer.Argument(help="PR 引用，如 owner/repo#123 或完整 PR URL。")],
    bot: Annotated[str | None, typer.Option("--bot", help="唤醒目标 Bot ID 或名称（默认当前 Bot）。")] = None,
    item_id: Annotated[str | None, typer.Option("--item", help="关联的 Work Item ID。")] = None,
    duration: Annotated[str, typer.Option("--for", help="监听超时兜底时长，如 30m / 2h / 1d。")] = "2h",
    max_fix: Annotated[int, typer.Option("--max-fix", min=0, max=10, help="允许自动修复最大轮次。")] = 2,
    fix_attempt: Annotated[int, typer.Option("--attempt", min=1, max=10, help="当前修复尝试轮次。")] = 1,
    host: Annotated[str, typer.Option("--host", help="GitHub 主机名。")] = "github.com",
    prompt: Annotated[str | None, typer.Option("--prompt", help="自定义唤醒提示词。")] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json")] = True,
) -> None:
    """注册 `watch-pr` 一次性监听（事件到达或截止到期竞争消费唤醒，绝不自动合并 PR）。"""
    try:
        timeout_seconds = parse_duration_seconds(duration)
        req = InternalWatchPrRequest(
            subject=subject,
            bot=bot,
            item_id=item_id,
            timeout_seconds=timeout_seconds,
            max_fix=max_fix,
            fix_attempt=fix_attempt,
            host=host,
            prompt=prompt,
        )
        client = InternalBridgeClient.from_env()
        data = client.post_json("/internal/v1/github/watch-pr", req.model_dump(mode="json"))
    except (GitHubValidationError, ValidationError) as exc:
        emit_cli_error(
            error_code="VALIDATION_ERROR",
            message=str(exc),
            usage_hint="ello github watch-pr <owner/repo#n> --bot <bot> [--item <id>] [--for 2h] [--max-fix 2] --json",
            exit_code=2,
        )
    except AgentCliError as exc:
        emit_cli_error(
            error_code=exc.error_code,
            message=exc.message,
            usage_hint="ello github watch-pr <owner/repo#n> --bot <bot> [--item <id>] [--for 2h] [--max-fix 2] --json",
        )
    _emit_json(data, as_json=json_output)


@github_app.command("unwatch")
def github_unwatch_cmd(
    wait_id: Annotated[str, typer.Argument(help="watch-pr 返回的 wait_id。")],
    json_output: Annotated[bool, typer.Option("--json/--no-json")] = True,
) -> None:
    """取消处于 `armed` 状态的 `watch-pr` 监听。"""
    try:
        client = InternalBridgeClient.from_env()
        data = client.request("DELETE", f"/internal/v1/github/watch-pr/{quote(wait_id, safe='')}")
    except AgentCliError as exc:
        emit_cli_error(
            error_code=exc.error_code,
            message=exc.message,
            usage_hint="ello github unwatch <wait_id> --json",
        )
    _emit_json(data, as_json=json_output)


def register_github_cli(root_app: typer.Typer) -> None:
    """向 Ello 主 CLI 注册 `github` 子命令组。"""
    root_app.add_typer(github_app, name="github")


__all__ = ["github_app", "register_github_cli"]
