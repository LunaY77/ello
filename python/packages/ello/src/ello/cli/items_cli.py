# pyright: strict
"""WorkItem Agent CLI 原语：`ello items list|show|create|update|done`。"""

from __future__ import annotations

import json
import sys
from typing import Annotated, Any, cast
from urllib.parse import quote, urlencode

import typer
from pydantic import JsonValue, ValidationError

from ello.api.internal.items_routes import InternalCreateWorkItemRequest, InternalUpdateWorkItemRequest
from ello.cli.agent_cli import AgentCliError, InternalBridgeClient, emit_cli_error
from ello.models.enums import WorkItemPriority, WorkItemStatus

items_app = typer.Typer(name="items", help="跨 Bot 工作项管理（list/show/create/update/done）。", no_args_is_help=True)


def _emit_json(data: Any, *, as_json: bool) -> None:
    if as_json:
        sys.stdout.write(json.dumps(data, ensure_ascii=False) + "\n")
    else:
        sys.stdout.write(json.dumps(data, ensure_ascii=False, indent=2) + "\n")
    sys.stdout.flush()


@items_app.command("list")
def items_list_cmd(
    status: Annotated[str | None, typer.Option("--status", help="按工作项状态过滤。")] = None,
    parent_item_id: Annotated[str | None, typer.Option("--parent", help="按父工作项过滤。")] = None,
    root_only: Annotated[bool, typer.Option("--root-only", help="仅列出顶层工作项。")] = False,
    q: Annotated[str | None, typer.Option("--q", help="关键字检索。")] = None,
    limit: Annotated[int, typer.Option("--limit", min=1, max=200)] = 50,
    json_output: Annotated[bool, typer.Option("--json/--no-json")] = True,
) -> None:
    """列举当前 Bot 与同 Swarm 作用域内的工作项。"""
    params: dict[str, str] = {"limit": str(limit)}
    if status:
        params["status"] = status
    if parent_item_id:
        params["parent_item_id"] = parent_item_id
    if root_only:
        params["root_only"] = "true"
    if q:
        params["q"] = q
    try:
        client = InternalBridgeClient.from_env()
        data = client.request("GET", f"/internal/v1/items?{urlencode(params)}")
    except AgentCliError as exc:
        emit_cli_error(
            error_code=exc.error_code,
            message=exc.message,
            usage_hint="ello items list [--status in_progress] --json",
        )
    _emit_json(data, as_json=json_output)


@items_app.command("show")
def items_show_cmd(
    item_id: Annotated[str, typer.Argument(help="工作项 ID（如 witem_...）。")],
    json_output: Annotated[bool, typer.Option("--json/--no-json")] = True,
) -> None:
    """查看单个工作项详情（含评论、关联与依赖）。"""
    try:
        client = InternalBridgeClient.from_env()
        data = client.request("GET", f"/internal/v1/items/{quote(item_id, safe='')}")
    except AgentCliError as exc:
        emit_cli_error(
            error_code=exc.error_code,
            message=exc.message,
            usage_hint="ello items show <item_id> --json",
        )
    _emit_json(data, as_json=json_output)


@items_app.command("create")
def items_create_cmd(
    title: Annotated[str, typer.Option("--title", help="工作项标题。")],
    description: Annotated[str, typer.Option("--description", help="详细说明。")] = "",
    done_means: Annotated[str, typer.Option("--done-means", help="完成标准。")] = "",
    owner: Annotated[str | None, typer.Option("--owner", help="负责人 Bot ID 或名称（缺省为当前 Bot）。")] = None,
    parent_item_id: Annotated[str | None, typer.Option("--parent", help="父工作项 ID。")] = None,
    project_id: Annotated[str | None, typer.Option("--project", help="关联项目 ID。")] = None,
    worktree_id: Annotated[str | None, typer.Option("--worktree", help="关联 Worktree ID。")] = None,
    swarm_task_id: Annotated[str | None, typer.Option("--swarm-task", help="关联 SwarmTask ID。")] = None,
    priority: Annotated[str, typer.Option("--priority", help="优先级 p0|p1|p2|p3。")] = "p2",
    status: Annotated[str, typer.Option("--status", help="初始状态。")] = "planned",
    depends_on: Annotated[list[str] | None, typer.Option("--depends-on", help="前置依赖工作项 ID，可重复。")] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json")] = True,
) -> None:
    """创建新工作项（可通过 `--owner` 显式委派给其他 Bot）。"""
    try:
        req = InternalCreateWorkItemRequest(
            title=title,
            description=description,
            done_means=done_means,
            owner=owner,
            parent_item_id=parent_item_id,
            project_id=project_id,
            worktree_id=worktree_id,
            swarm_task_id=swarm_task_id,
            priority=cast(WorkItemPriority, priority),
            status=cast(WorkItemStatus, status),
            depends_on_item_ids=tuple(depends_on or ()),
        )
        client = InternalBridgeClient.from_env()
        data = client.post_json("/internal/v1/items", req.model_dump(mode="json"))
    except ValidationError as exc:
        emit_cli_error(
            error_code="VALIDATION_ERROR",
            message=str(exc),
            usage_hint="ello items create --title '<title>' [--owner '<Bot Name>'] --json",
            exit_code=2,
        )
    except AgentCliError as exc:
        emit_cli_error(
            error_code=exc.error_code,
            message=exc.message,
            usage_hint="ello items create --title '<title>' [--owner '<Bot Name>'] --json",
        )
    _emit_json(data, as_json=json_output)


@items_app.command("update")
def items_update_cmd(
    item_id: Annotated[str, typer.Argument(help="工作项 ID。")],
    expected_revision: Annotated[int, typer.Option("--expected-revision", help="乐观锁版本号。", min=1)],
    status: Annotated[str | None, typer.Option("--status", help="目标状态。")] = None,
    owner: Annotated[str | None, typer.Option("--owner", help="新负责人 Bot ID 或名称。")] = None,
    title: Annotated[str | None, typer.Option("--title", help="新标题。")] = None,
    description: Annotated[str | None, typer.Option("--description", help="新描述。")] = None,
    waiting_note: Annotated[str | None, typer.Option("--waiting-note", help="等待原因备注。")] = None,
    priority: Annotated[str | None, typer.Option("--priority", help="新优先级。")] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json")] = True,
) -> None:
    """按乐观锁更新工作项字段、负责人或状态。"""
    payload: dict[str, JsonValue] = {"expected_revision": expected_revision}
    if status is not None:
        payload["status"] = status
    if owner is not None:
        payload["owner"] = owner
    if title is not None:
        payload["title"] = title
    if description is not None:
        payload["description"] = description
    if waiting_note is not None:
        payload["waiting_note"] = waiting_note
    if priority is not None:
        payload["priority"] = priority
    try:
        validated = InternalUpdateWorkItemRequest.model_validate(payload)
        client = InternalBridgeClient.from_env()
        data = client.request(
            "PATCH",
            f"/internal/v1/items/{quote(item_id, safe='')}",
            payload=validated.model_dump(mode="json", exclude_unset=True),
        )
    except ValidationError as exc:
        emit_cli_error(
            error_code="VALIDATION_ERROR",
            message=str(exc),
            usage_hint=(
                "ello items update <item_id> --expected-revision <n> "
                "[--status in_progress] [--owner '<Bot Name>'] --json"
            ),
            exit_code=2,
        )
    except AgentCliError as exc:
        emit_cli_error(
            error_code=exc.error_code,
            message=exc.message,
            usage_hint=(
                "ello items update <item_id> --expected-revision <n> "
                "[--status in_progress] [--owner '<Bot Name>'] --json"
            ),
        )
    _emit_json(data, as_json=json_output)


def _extract_item_revision(detail: dict[str, Any]) -> int:
    item_obj: object = detail.get("item")
    if isinstance(item_obj, dict):
        item_map = cast(dict[str, object], item_obj)
        raw_rev: object = item_map.get("revision")
    else:
        raw_rev = detail.get("revision")
    if not isinstance(raw_rev, int):
        raise AgentCliError(
            error_code="INVALID_ITEM_RESPONSE",
            message="Cannot determine current item revision.",
            usage_hint="ello items done <item_id> [--expected-revision <n>] --json",
        )
    return raw_rev


@items_app.command("done")
def items_done_cmd(
    item_id: Annotated[str, typer.Argument(help="工作项 ID。")],
    expected_revision: Annotated[
        int | None,
        typer.Option("--expected-revision", help="乐观锁版本号（缺省自动查询）。"),
    ] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json")] = True,
) -> None:
    """将工作项置为 `done`（控制面强制校验 5 项关单门禁，不满足返回 409）。"""
    try:
        client = InternalBridgeClient.from_env()
        safe_id = quote(item_id, safe="")
        rev = expected_revision
        if rev is None:
            detail = client.request("GET", f"/internal/v1/items/{safe_id}")
            rev = _extract_item_revision(detail)
        body: dict[str, JsonValue] = {"expected_revision": rev, "status": "done"}
        data = client.request("PATCH", f"/internal/v1/items/{safe_id}", payload=body)
    except AgentCliError as exc:
        emit_cli_error(
            error_code=exc.error_code,
            message=exc.message,
            usage_hint="ello items done <item_id> [--expected-revision <n>] --json",
        )
    _emit_json(data, as_json=json_output)


def register_items_cli(root_app: typer.Typer) -> None:
    """将 `ello items` 子命令树注册到根 Typer 应用。"""
    root_app.add_typer(items_app, name="items")


__all__ = ["items_app", "register_items_cli"]
