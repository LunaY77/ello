# pyright: strict
"""Git Worktree 排他租约与生命周期 Agent CLI 原语：`ello worktree create|list|release|handover`。"""

from __future__ import annotations

import json
import sys
from typing import Annotated, Any, cast

import typer
from pydantic import ValidationError

from ello.api.internal.worktree_routes import (
    InternalCreateWorktreeRequest,
    InternalHandoverWorktreeRequest,
    InternalReleaseWorktreeRequest,
)
from ello.cli.agent_cli import AgentCliError, InternalBridgeClient, emit_cli_error
from ello.models.enums import WorktreeLeaseMode
from ello.services.workspace.git.models import HandoverHarnessPolicy

worktree_app = typer.Typer(
    name="worktree",
    help="Git Worktree 排他租约与生命周期操作（create/list/release/handover）。",
    no_args_is_help=True,
)


def _emit_json(data: Any, *, as_json: bool) -> None:
    if as_json:
        sys.stdout.write(json.dumps(data, ensure_ascii=False) + "\n")
    else:
        sys.stdout.write(json.dumps(data, ensure_ascii=False, indent=2) + "\n")
    sys.stdout.flush()


@worktree_app.command("list")
def worktree_list_cmd(
    project_id: Annotated[str | None, typer.Option("--project", help="项目 ID（缺省取当前 Run 作用域）。")] = None,
    hide_bot_workspaces: Annotated[bool, typer.Option("--hide-bot-workspaces", help="隐藏 Bot 专属工作区。")] = False,
    limit: Annotated[int, typer.Option("--limit", min=1, max=200)] = 50,
    json_output: Annotated[bool, typer.Option("--json/--no-json")] = True,
) -> None:
    """列举项目下的 Worktree 及租约占用情况。"""
    params: list[str] = [f"limit={limit}"]
    if project_id:
        params.append(f"project_id={project_id}")
    if hide_bot_workspaces:
        params.append("hide_bot_workspaces=true")
    try:
        client = InternalBridgeClient.from_env()
        data = client.request("GET", f"/internal/v1/worktree?{'&'.join(params)}")
    except AgentCliError as exc:
        emit_cli_error(
            error_code=exc.error_code,
            message=exc.message,
            usage_hint="ello worktree list [--project <id>] --json",
        )
    _emit_json(data, as_json=json_output)


@worktree_app.command("create")
def worktree_create_cmd(
    branch: Annotated[str, typer.Option("--branch", help="新分支名。")],
    project_id: Annotated[str | None, typer.Option("--project", help="项目 ID（缺省取当前 Run 作用域）。")] = None,
    base_branch: Annotated[str | None, typer.Option("--base-branch", help="起点分支或 ref。")] = None,
    display_name: Annotated[str | None, typer.Option("--name", help="Worktree 展示名称。")] = None,
    parent_worktree_id: Annotated[str | None, typer.Option("--parent", help="父 Worktree ID。")] = None,
    lease_mode: Annotated[str, typer.Option("--lease-mode", help="exclusive|shared_readonly")] = "exclusive",
    acquire_lease: Annotated[bool, typer.Option("--lease/--no-lease", help="创建后立即绑定租约。")] = True,
    json_output: Annotated[bool, typer.Option("--json/--no-json")] = True,
) -> None:
    """创建隔离 Git Worktree 并按需绑定排他租约。"""
    try:
        req = InternalCreateWorktreeRequest(
            project_id=project_id,
            branch=branch,
            base_branch=base_branch,
            display_name=display_name,
            parent_worktree_id=parent_worktree_id,
            acquire_lease=acquire_lease,
            lease_mode=cast(WorktreeLeaseMode, lease_mode),
        )
        client = InternalBridgeClient.from_env()
        data = client.post_json("/internal/v1/worktree/create", req.model_dump(mode="json"))
    except ValidationError as exc:
        emit_cli_error(
            error_code="VALIDATION_ERROR",
            message=str(exc),
            usage_hint="ello worktree create --branch '<branch>' --json",
            exit_code=2,
        )
    except AgentCliError as exc:
        emit_cli_error(
            error_code=exc.error_code,
            message=exc.message,
            usage_hint="ello worktree create --branch '<branch>' --json",
        )
    _emit_json(data, as_json=json_output)


@worktree_app.command("release")
def worktree_release_cmd(
    worktree_id: Annotated[str, typer.Argument(help="Worktree ID。")],
    delete_worktree: Annotated[bool, typer.Option("--delete", help="释放租约后一并删除非主 Worktree。")] = False,
    delete_branch: Annotated[bool, typer.Option("--delete-branch", help="删除 Worktree 时同步删除本地分支。")] = False,
    force: Annotated[bool, typer.Option("--force", help="强制释放或清理脏目录。")] = False,
    json_output: Annotated[bool, typer.Option("--json/--no-json")] = True,
) -> None:
    """释放 Worktree 租约，并可选删除非主 Worktree。"""
    try:
        req = InternalReleaseWorktreeRequest(
            worktree_id=worktree_id,
            delete_worktree=delete_worktree,
            delete_branch=delete_branch,
            force=force,
        )
        client = InternalBridgeClient.from_env()
        data = client.post_json("/internal/v1/worktree/release", req.model_dump(mode="json"))
    except ValidationError as exc:
        emit_cli_error(
            error_code="VALIDATION_ERROR",
            message=str(exc),
            usage_hint="ello worktree release <worktree_id> --json",
            exit_code=2,
        )
    except AgentCliError as exc:
        emit_cli_error(
            error_code=exc.error_code,
            message=exc.message,
            usage_hint="ello worktree release <worktree_id> --json",
        )
    _emit_json(data, as_json=json_output)


@worktree_app.command("handover")
def worktree_handover_cmd(
    worktree_id: Annotated[str, typer.Argument(help="Worktree ID。")],
    to_bot: Annotated[str, typer.Option("--to", help="目标 Bot ID。")],
    instruction: Annotated[str | None, typer.Option("--instruction", help="交接说明。")] = None,
    harness_policy: Annotated[str, typer.Option("--harness-policy", help="keep_current|switch_to_target_bot")] = (
        "keep_current"
    ),
    expected_revision: Annotated[int | None, typer.Option("--expected-revision", min=1)] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json")] = True,
) -> None:
    """将 Worktree 零中断移交给目标 Bot。"""
    try:
        req = InternalHandoverWorktreeRequest(
            worktree_id=worktree_id,
            target_bot_id=to_bot,
            instruction=instruction,
            harness_policy=cast(HandoverHarnessPolicy, harness_policy),
            expected_revision=expected_revision,
        )
        client = InternalBridgeClient.from_env()
        data = client.post_json("/internal/v1/worktree/handover", req.model_dump(mode="json"))
    except ValidationError as exc:
        emit_cli_error(
            error_code="VALIDATION_ERROR",
            message=str(exc),
            usage_hint="ello worktree handover <worktree_id> --to <bot_id> --json",
            exit_code=2,
        )
    except AgentCliError as exc:
        emit_cli_error(
            error_code=exc.error_code,
            message=exc.message,
            usage_hint="ello worktree handover <worktree_id> --to <bot_id> --json",
        )
    _emit_json(data, as_json=json_output)


def register_worktree_cli(root_app: typer.Typer) -> None:
    """将 `ello worktree` 子命令树注册到根 Typer 应用。"""
    root_app.add_typer(worktree_app, name="worktree")


__all__ = ["register_worktree_cli", "worktree_app"]
