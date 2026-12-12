# pyright: strict
"""Swarm 与 Bot Mailbox Agent CLI 原语：`ello swarm` 与 `ello mail`。

遵循防模型拼错与 Unix 管道扇出设计：
- 全量命令支持 `--json/--no-json`（默认 JSON 输出）与 Pydantic `extra="forbid"` 严格校验；
- 参数错误、凭据缺失或桥接拒绝（如 `409 STALE_DISPATCH`）统一输出
  `{ok: false, error_code, message, usage_hint}` 并返回非零退出码；
- 支持 `http://127.0.0.1:<port>` 回环与 `unix:///...` Unix Domain Socket；
- `ello swarm spawn` 支持单任务派发及 `--stdin-jsonl` / `--stdin-lines` Unix 管道批量扇出。
"""

from __future__ import annotations

import json
import os
import sys
from collections.abc import Mapping
from pathlib import Path
from typing import Annotated, Any, cast

import typer
import typer.core
from pydantic import BaseModel, ValidationError

from ello.api.internal.swarm_models import (
    InternalMailAskRequest,
    InternalMailInboxRequest,
    InternalMailReplyRequest,
    InternalMailSendRequest,
    InternalSwarmCompleteRequest,
    InternalSwarmReassignRequest,
    InternalSwarmReviewRequest,
    InternalSwarmSpawnRequest,
    InternalSwarmStatusRequest,
    InternalSwarmSubmitRequest,
)
from ello.cli.agent_cli import (
    DEFAULT_ASK_WAIT_HTTP_BUFFER_SECONDS,
    AgentCliError,
    InternalBridgeClient,
    emit_cli_error,
)
from ello.services.swarm.mailbox import DEFAULT_HOT_WAIT_TIMEOUT_SECONDS

SWARM_USAGE_HINTS: Mapping[str, str] = {
    "swarm": "ello swarm spawn|status|reassign|complete --json",
    "swarm spawn": (
        "ello swarm spawn --to '<Bot Name>' --title '<task>' "
        "[--work-item '<item_id>'] [--spec-json '{...}'] [--swarm-id '<id>'] --json  "
        "| or pipe: ... | ello swarm spawn --stdin-jsonl [--swarm-id '<id>'] --json"
    ),
    "swarm status": "ello swarm status [--swarm-id '<id>'] [--status pending|running|completed|failed] --json",
    "swarm reassign": "ello swarm reassign --task '<task_id>' --to '<Bot Name>' [--reason '<why>'] --json",
    "swarm complete": (
        "ello swarm complete --task '<task_id>' --dispatch '<dispatch_id>' "
        "[--status completed|failed|blocked|running] [--result-json '{...}'] --json"
    ),
    "swarm submit": (
        "ello swarm submit --task '<task_id>' --dispatch '<dispatch_id>' --handoff-file '<handoff.json>' --json"
    ),
    "swarm review": (
        "ello swarm review --task '<task_id>' --receipt '<vrc_id>' "
        "--verdict approved|changes_requested [--notes '<why>'] --json"
    ),
    "mail": "ello mail send|ask|inbox|reply --json",
    "mail send": "ello mail send --to '<Bot Name>' --body '<message>' [--kind status|broadcast|handoff] --json",
    "mail ask": "ello mail ask --to '<Bot Name>' --question '<question>' [--wait] [--timeout 120] --json",
    "mail inbox": "ello mail inbox [--swarm-id '<id>'] [--consume/--no-consume] [--limit 50] --json",
    "mail reply": "ello mail reply --to-msg '<msg_id>' --body '<answer>' --json",
}


def _format_validation_error(exc: ValidationError) -> str:
    parts: list[str] = []
    for err in exc.errors():
        loc = ".".join(str(seg) for seg in err.get("loc", ()))
        msg = str(err.get("msg", "invalid value"))
        parts.append(f"{loc}: {msg}" if loc else msg)
    return "; ".join(parts) if parts else str(exc)


def _usage_hint_for_path(command_path: str) -> str:
    normalized = command_path.strip().lower()
    if normalized in SWARM_USAGE_HINTS:
        return SWARM_USAGE_HINTS[normalized]
    parts = normalized.split()
    if len(parts) >= 2 and " ".join(parts[-2:]) in SWARM_USAGE_HINTS:
        return SWARM_USAGE_HINTS[" ".join(parts[-2:])]
    if parts and parts[-1] in SWARM_USAGE_HINTS:
        return SWARM_USAGE_HINTS[parts[-1]]
    return "ello swarm|mail --help"


def _resolve_hint_from_ctx(ctx: Any, fallback_name: str) -> str:
    names: list[str] = []
    cursor: Any = ctx
    while cursor is not None:
        info = getattr(cursor, "info_name", None)
        if isinstance(info, str) and info and info != "ello":
            names.append(info)
        cursor = getattr(cursor, "parent", None)
    names.reverse()
    if fallback_name and (not names or names[-1] != fallback_name):
        names.append(fallback_name)
    return _usage_hint_for_path(" ".join(names))


def _format_typer_error(exc: typer.TyperException) -> str:
    formatter = getattr(exc, "format_message", None)
    if callable(formatter):
        msg = formatter()
        if isinstance(msg, str) and msg:
            return msg
    return str(exc) or "Invalid command arguments."


class _SwarmCommand(typer.core.TyperCommand):
    """拦截 Swarm/Mail 命令拼错与缺参，输出统一 JSON 错误与 1 行纠正提示。"""

    def make_context(
        self,
        info_name: str | None,
        args: list[str],
        parent: Any = None,
        **extra: Any,
    ) -> Any:
        try:
            return super().make_context(info_name, args, parent=parent, **extra)
        except typer.Exit:
            raise
        except typer.TyperException as exc:
            hint = _resolve_hint_from_ctx(parent, info_name or self.name or "")
            emit_cli_error(
                error_code="INVALID_ARGS",
                message=_format_typer_error(exc),
                usage_hint=hint,
                exit_code=2,
            )


class _SwarmGroup(typer.core.TyperGroup):
    """拦截 Swarm/Mail 子命令组拼错与未知选项，输出统一 JSON 错误与 1 行纠正提示。"""

    def make_context(
        self,
        info_name: str | None,
        args: list[str],
        parent: Any = None,
        **extra: Any,
    ) -> Any:
        try:
            return super().make_context(info_name, args, parent=parent, **extra)
        except typer.Exit:
            raise
        except typer.TyperException as exc:
            hint = _resolve_hint_from_ctx(parent, info_name or self.name or "")
            emit_cli_error(
                error_code="INVALID_ARGS",
                message=_format_typer_error(exc),
                usage_hint=hint,
                exit_code=2,
            )

    def resolve_command(
        self,
        ctx: Any,
        args: list[str],
    ) -> tuple[str | None, Any, list[str]]:
        try:
            return super().resolve_command(ctx, args)
        except typer.Exit:
            raise
        except typer.TyperException as exc:
            hint = _resolve_hint_from_ctx(ctx, self.name or "")
            emit_cli_error(
                error_code="INVALID_ARGS",
                message=_format_typer_error(exc),
                usage_hint=hint,
                exit_code=2,
            )


def _print_result(data: Mapping[str, Any], *, json_output: bool) -> None:
    if json_output:
        typer.echo(json.dumps(dict(data), ensure_ascii=False))
        return
    typer.echo(json.dumps(dict(data), ensure_ascii=False, indent=2))


def _parse_json_dict_option(raw: str | None, *, option_name: str, usage_hint: str) -> dict[str, Any] | None:
    if raw is None:
        return None
    try:
        parsed: object = json.loads(raw)
    except json.JSONDecodeError as exc:
        emit_cli_error(
            error_code="INVALID_ARGS",
            message=f"{option_name} must be valid JSON object: {exc.msg}",
            usage_hint=usage_hint,
            exit_code=2,
        )
    if not isinstance(parsed, dict):
        emit_cli_error(
            error_code="INVALID_ARGS",
            message=f"{option_name} must decode to a JSON object.",
            usage_hint=usage_hint,
            exit_code=2,
        )
    return dict(cast(dict[str, Any], parsed))


def _execute_swarm_bridge_call(
    *,
    path: str,
    model_cls: type[BaseModel],
    raw_payload: Mapping[str, Any],
    usage_hint: str,
    json_output: bool,
    timeout: float | None = None,
) -> None:
    try:
        validated = model_cls.model_validate(dict(raw_payload))
    except ValidationError as exc:
        emit_cli_error(
            error_code="INVALID_ARGS",
            message=_format_validation_error(exc),
            usage_hint=usage_hint,
            exit_code=2,
        )

    client = InternalBridgeClient()
    try:
        result = client.post(
            path,
            validated.model_dump(mode="json", exclude_none=True),
            usage_hint=usage_hint,
            timeout=timeout,
        )
    except AgentCliError as exc:
        emit_cli_error(
            error_code=exc.error_code,
            message=exc.message,
            usage_hint=exc.usage_hint,
            exit_code=exc.exit_code,
            details=exc.details,
        )
    _print_result(result, json_output=json_output)


def _read_stdin_jsonl_items(
    *,
    default_to: str | None,
    default_worktree_id: str | None,
    usage_hint: str,
) -> list[dict[str, Any]]:
    raw_lines = [line.strip() for line in sys.stdin.read().splitlines() if line.strip()]
    if not raw_lines:
        emit_cli_error(
            error_code="INVALID_ARGS",
            message="--stdin-jsonl received no non-empty JSONL lines from stdin.",
            usage_hint=usage_hint,
            exit_code=2,
        )
    items: list[dict[str, Any]] = []
    for idx, line in enumerate(raw_lines, start=1):
        try:
            parsed: object = json.loads(line)
        except json.JSONDecodeError as exc:
            emit_cli_error(
                error_code="INVALID_ARGS",
                message=f"Invalid JSON on stdin line {idx}: {exc.msg}",
                usage_hint=usage_hint,
                exit_code=2,
            )
        if not isinstance(parsed, dict):
            emit_cli_error(
                error_code="INVALID_ARGS",
                message=f"Stdin line {idx} must be a JSON object with 'to' and 'title'.",
                usage_hint=usage_hint,
                exit_code=2,
            )
        entry: dict[str, Any] = dict(cast(dict[str, Any], parsed))
        if "to" not in entry and default_to is not None:
            entry["to"] = default_to
        if "worktree_id" not in entry and default_worktree_id is not None:
            entry["worktree_id"] = default_worktree_id
        items.append(entry)
    return items


def _read_stdin_plain_lines(
    *,
    to: str | None,
    title_template: str,
    base_spec: Mapping[str, Any] | None,
    worktree_id: str | None,
    usage_hint: str,
) -> list[dict[str, Any]]:
    if not to or not to.strip():
        emit_cli_error(
            error_code="INVALID_ARGS",
            message="--stdin-lines requires --to <bot|session>.",
            usage_hint=usage_hint,
            exit_code=2,
        )
    raw_lines = [line.strip() for line in sys.stdin.read().splitlines() if line.strip()]
    if not raw_lines:
        emit_cli_error(
            error_code="INVALID_ARGS",
            message="--stdin-lines received no non-empty lines from stdin.",
            usage_hint=usage_hint,
            exit_code=2,
        )
    items: list[dict[str, Any]] = []
    for line in raw_lines:
        spec_obj: dict[str, Any] = dict(base_spec) if base_spec is not None else {}
        spec_obj["item"] = line
        try:
            rendered_title = title_template.format(item=line)
        except (KeyError, ValueError) as exc:
            emit_cli_error(
                error_code="INVALID_ARGS",
                message=f"Invalid --title-template (use '{{item}}'): {exc}",
                usage_hint=usage_hint,
                exit_code=2,
            )
        entry: dict[str, Any] = {"to": to.strip(), "title": rendered_title, "spec": spec_obj}
        if worktree_id is not None:
            entry["worktree_id"] = worktree_id
        items.append(entry)
    return items


swarm_app = typer.Typer(
    name="swarm",
    help="多 Bot Swarm 协同任务派发、状态查询、改派与 Fencing 完成原语。",
    cls=_SwarmGroup,
    no_args_is_help=True,
)
mail_app = typer.Typer(
    name="mail",
    help="SQLite 持久化 Bot Mailbox 点对点通信与热/冷双路径问答原语。",
    cls=_SwarmGroup,
    no_args_is_help=True,
)


@swarm_app.command("spawn", cls=_SwarmCommand)
def swarm_spawn_cmd(
    to: Annotated[str | None, typer.Option("--to", help="目标 Bot `name`、`bot_id` 或 `session_id`。")] = None,
    title: Annotated[str | None, typer.Option("--title", help="任务标题（单次派发必填）。")] = None,
    swarm_id: Annotated[str | None, typer.Option("--swarm-id", help="可选 Swarm ID（默认沿用当前或新建）。")] = None,
    spec_json: Annotated[str | None, typer.Option("--spec-json", help="可选 JSON 对象格式的任务规格说明。")] = None,
    work_item_id: Annotated[
        str | None,
        typer.Option("--work-item", "--work-item-id", help="可选关联 WorkItem ID（自动绑定任务并移交子项归属）。"),
    ] = None,
    worktree_id: Annotated[str | None, typer.Option("--worktree-id", help="可选关联 Worktree ID。")] = None,
    stdin_jsonl: Annotated[
        bool,
        typer.Option("--stdin-jsonl", help="从 stdin 按行读取 JSONL 规格进行 Unix 管道批量扇出。"),
    ] = False,
    stdin_lines: Annotated[
        bool,
        typer.Option("--stdin-lines", help="从 stdin 按行读取普通文本条目并结合 `--to` 批量扇出。"),
    ] = False,
    title_template: Annotated[
        str,
        typer.Option("--title-template", help="配合 `--stdin-lines` 使用的标题模板（支持 `{item}`）。"),
    ] = "{item}",
    dispatch_run: Annotated[
        bool,
        typer.Option("--dispatch-run/--no-dispatch-run", help="是否立即向 RunScheduler 调度执行。"),
    ] = True,
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """派发单个 Swarm 任务，或经 `--stdin-jsonl` / `--stdin-lines` 从 Unix 管道批量扇出。"""
    hint = SWARM_USAGE_HINTS["swarm spawn"]
    if stdin_jsonl and stdin_lines:
        emit_cli_error(
            error_code="INVALID_ARGS",
            message="Specify at most one of --stdin-jsonl or --stdin-lines.",
            usage_hint=hint,
            exit_code=2,
        )
    parsed_spec = _parse_json_dict_option(spec_json, option_name="--spec-json", usage_hint=hint)
    payload: dict[str, Any] = {"dispatch_run": dispatch_run}
    if swarm_id is not None:
        payload["swarm_id"] = swarm_id

    if stdin_jsonl:
        payload["items"] = _read_stdin_jsonl_items(
            default_to=to,
            default_worktree_id=worktree_id,
            usage_hint=hint,
        )
    elif stdin_lines:
        payload["items"] = _read_stdin_plain_lines(
            to=to,
            title_template=title_template,
            base_spec=parsed_spec,
            worktree_id=worktree_id,
            usage_hint=hint,
        )
    else:
        if to is not None:
            payload["to"] = to
        if title is not None:
            payload["title"] = title
        if parsed_spec is not None:
            payload["spec"] = parsed_spec
        if work_item_id is not None:
            payload["work_item_id"] = work_item_id
        if worktree_id is not None:
            payload["worktree_id"] = worktree_id

    _execute_swarm_bridge_call(
        path="/swarm/spawn",
        model_cls=InternalSwarmSpawnRequest,
        raw_payload=payload,
        usage_hint=hint,
        json_output=json_output,
    )


@swarm_app.command("status", cls=_SwarmCommand)
def swarm_status_cmd(
    swarm_id: Annotated[
        str | None,
        typer.Option("--swarm-id", help="可选 Swarm ID（默认解析当前会话所属 Swarm）。"),
    ] = None,
    status: Annotated[
        str | None,
        typer.Option("--status", help="按状态过滤：pending|running|blocked|completed|failed|cancelled。"),
    ] = None,
    limit: Annotated[int, typer.Option("--limit", help="最大返回条数（1-200）。")] = 100,
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """查询 Swarm 下的任务列表、派发记录与各状态计数。"""
    payload: dict[str, Any] = {"limit": limit}
    if swarm_id is not None:
        payload["swarm_id"] = swarm_id
    if status is not None:
        payload["status"] = status
    _execute_swarm_bridge_call(
        path="/swarm/status",
        model_cls=InternalSwarmStatusRequest,
        raw_payload=payload,
        usage_hint=SWARM_USAGE_HINTS["swarm status"],
        json_output=json_output,
    )


@swarm_app.command("reassign", cls=_SwarmCommand)
def swarm_reassign_cmd(
    task: Annotated[str, typer.Option("--task", help="要改派的任务 ID（`stask_...`）。")],
    to: Annotated[str, typer.Option("--to", help="新接手的目标 Bot `name`、`bot_id` 或 `session_id`。")],
    swarm_id: Annotated[str | None, typer.Option("--swarm-id", help="可选 Swarm ID 校验。")] = None,
    worktree_id: Annotated[str | None, typer.Option("--worktree-id", help="可选覆盖关联 Worktree ID。")] = None,
    reason: Annotated[str | None, typer.Option("--reason", help="改派原因说明。")] = None,
    dispatch_run: Annotated[
        bool,
        typer.Option("--dispatch-run/--no-dispatch-run", help="是否立即调度新 Worker 执行。"),
    ] = True,
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """原子改派任务：使旧 `dispatch_id` 失效并递增 `attempt` 派发给新 Worker。"""
    payload: dict[str, Any] = {
        "task_id": task,
        "to": to,
        "dispatch_run": dispatch_run,
    }
    if swarm_id is not None:
        payload["swarm_id"] = swarm_id
    if worktree_id is not None:
        payload["worktree_id"] = worktree_id
    if reason is not None:
        payload["reason"] = reason
    _execute_swarm_bridge_call(
        path="/swarm/reassign",
        model_cls=InternalSwarmReassignRequest,
        raw_payload=payload,
        usage_hint=SWARM_USAGE_HINTS["swarm reassign"],
        json_output=json_output,
    )


@swarm_app.command("submit", cls=_SwarmCommand)
def swarm_submit_cmd(
    task: Annotated[str, typer.Option("--task", help="目标任务 ID（`stask_...`）。")],
    handoff_file: Annotated[Path, typer.Option("--handoff-file", help="4 KB 以内的 JSON HandoffPayload 文件路径。")],
    dispatch: Annotated[
        str | None,
        typer.Option("--dispatch", help="本次派发的 Fencing Token（`sdsp_...`，缺省读取 `ELLO_DISPATCH_ID`）。"),
    ] = None,
    swarm_id: Annotated[str | None, typer.Option("--swarm-id", help="可选 Swarm ID 校验。")] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """提交结构化 `HandoffPayload` 进入 `awaiting_verification` 并触发控制面确定性验证门禁。"""
    resolved_dispatch = dispatch or os.environ.get("ELLO_DISPATCH_ID") or InternalBridgeClient().dispatch_id
    if not resolved_dispatch:
        emit_cli_error(
            error_code="MISSING_DISPATCH_ID",
            message="Provide --dispatch or set ELLO_DISPATCH_ID.",
            usage_hint=SWARM_USAGE_HINTS["swarm submit"],
            exit_code=2,
        )
    try:
        raw_text = handoff_file.read_text(encoding="utf-8")
        handoff_obj = json.loads(raw_text)
    except (OSError, ValueError) as exc:
        emit_cli_error(
            error_code="INVALID_HANDOFF_FILE",
            message=f"Failed to read handoff JSON file '{handoff_file}': {exc}",
            usage_hint=SWARM_USAGE_HINTS["swarm submit"],
            exit_code=2,
        )
    if not isinstance(handoff_obj, dict):
        emit_cli_error(
            error_code="INVALID_HANDOFF_FILE",
            message="Handoff file must contain a JSON object.",
            usage_hint=SWARM_USAGE_HINTS["swarm submit"],
            exit_code=2,
        )
    payload: dict[str, Any] = {
        "task_id": task,
        "dispatch_id": resolved_dispatch,
        "handoff_payload": handoff_obj,
    }
    if swarm_id is not None:
        payload["swarm_id"] = swarm_id
    _execute_swarm_bridge_call(
        path="/swarm/submit",
        model_cls=InternalSwarmSubmitRequest,
        raw_payload=payload,
        usage_hint=SWARM_USAGE_HINTS["swarm submit"],
        json_output=json_output,
    )


@swarm_app.command("review", cls=_SwarmCommand)
def swarm_review_cmd(
    task: Annotated[str, typer.Option("--task", help="目标任务 ID（`stask_...`）。")],
    receipt: Annotated[str, typer.Option("--receipt", help="验证回执 ID（`vrc_...`）。")],
    verdict: Annotated[str, typer.Option("--verdict", help="审查结论：approved | changes_requested。")],
    notes: Annotated[str | None, typer.Option("--notes", help="审查意见或返工要求。")] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """独立只读 Reviewer 签发审查结论（禁止自审）。"""
    payload: dict[str, Any] = {
        "task_id": task,
        "receipt_id": receipt,
        "verdict": verdict,
    }
    if notes is not None:
        payload["notes"] = notes
    _execute_swarm_bridge_call(
        path="/swarm/review",
        model_cls=InternalSwarmReviewRequest,
        raw_payload=payload,
        usage_hint=SWARM_USAGE_HINTS["swarm review"],
        json_output=json_output,
    )


@swarm_app.command("complete", cls=_SwarmCommand)
def swarm_complete_cmd(
    task: Annotated[str, typer.Option("--task", help="目标任务 ID（`stask_...`）。")],
    dispatch: Annotated[
        str | None,
        typer.Option("--dispatch", help="本次派发的 Fencing Token（`sdsp_...`，缺省读取 `ELLO_DISPATCH_ID`）。"),
    ] = None,
    status: Annotated[
        str,
        typer.Option("--status", help="写回状态：completed | failed | blocked | running。"),
    ] = "completed",
    result_json: Annotated[str | None, typer.Option("--result-json", help="可选 JSON 对象格式的结构化产出。")] = None,
    summary: Annotated[str | None, typer.Option("--summary", help="可选简要文本总结。")] = None,
    swarm_id: Annotated[str | None, typer.Option("--swarm-id", help="可选 Swarm ID 校验。")] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """携带权威 `--dispatch` Fencing Token 原子回报任务进度或终态。"""
    hint = SWARM_USAGE_HINTS["swarm complete"]
    effective_dispatch = (
        dispatch if dispatch is not None else (os.environ.get("ELLO_DISPATCH_ID") or InternalBridgeClient().dispatch_id)
    )
    if not effective_dispatch or not effective_dispatch.strip():
        emit_cli_error(
            error_code="INVALID_ARGS",
            message="Missing --dispatch <dispatch_id> (and ELLO_DISPATCH_ID is not set).",
            usage_hint=hint,
            exit_code=2,
        )
    parsed_result = _parse_json_dict_option(result_json, option_name="--result-json", usage_hint=hint)
    payload: dict[str, Any] = {
        "task_id": task,
        "dispatch_id": effective_dispatch.strip(),
        "status": status,
    }
    if parsed_result is not None:
        payload["result"] = parsed_result
    if summary is not None:
        payload["summary"] = summary
    if swarm_id is not None:
        payload["swarm_id"] = swarm_id

    _execute_swarm_bridge_call(
        path="/swarm/complete",
        model_cls=InternalSwarmCompleteRequest,
        raw_payload=payload,
        usage_hint=hint,
        json_output=json_output,
    )


@mail_app.command("send", cls=_SwarmCommand)
def mail_send_cmd(
    to: Annotated[str, typer.Option("--to", help="目标 Bot `name`、`bot_id` 或 `session_id`。")],
    body: Annotated[str, typer.Option("--body", help="消息正文。")] = "",
    kind: Annotated[
        str,
        typer.Option("--kind", help="消息类型：task | question | reply | broadcast | handoff | status。"),
    ] = "status",
    payload_json: Annotated[str | None, typer.Option("--payload-json", help="可选 JSON 对象扩展载荷。")] = None,
    swarm_id: Annotated[str | None, typer.Option("--swarm-id", help="可选 Swarm ID。")] = None,
    thread_id: Annotated[str | None, typer.Option("--thread-id", help="可选讨论线程 ID。")] = None,
    worktree_id: Annotated[str | None, typer.Option("--worktree-id", help="可选 Worktree 作用域。")] = None,
    wake: Annotated[bool, typer.Option("--wake/--no-wake", help="是否自动调度唤醒目标会话。")] = True,
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """向同 Swarm 作用域内的对等 Bot 发送持久化邮箱消息。"""
    hint = SWARM_USAGE_HINTS["mail send"]
    parsed_payload = _parse_json_dict_option(payload_json, option_name="--payload-json", usage_hint=hint)
    payload: dict[str, Any] = {
        "to": to,
        "body": body,
        "kind": kind,
        "wake_target": wake,
    }
    if parsed_payload is not None:
        payload["payload"] = parsed_payload
    if swarm_id is not None:
        payload["swarm_id"] = swarm_id
    if thread_id is not None:
        payload["thread_id"] = thread_id
    if worktree_id is not None:
        payload["worktree_id"] = worktree_id

    _execute_swarm_bridge_call(
        path="/mail/send",
        model_cls=InternalMailSendRequest,
        raw_payload=payload,
        usage_hint=hint,
        json_output=json_output,
    )


@mail_app.command("ask", cls=_SwarmCommand)
def mail_ask_cmd(
    to: Annotated[str, typer.Option("--to", help="目标 Bot `name`、`bot_id` 或 `session_id`。")],
    question: Annotated[str, typer.Option("--question", help="向对等 Bot 提出的问题。")],
    wait: Annotated[
        bool,
        typer.Option("--wait/--no-wait", help="是否原地挂起等待回复（自动进入 `waiting_for_peer` 释放 LLM 并发槽）。"),
    ] = False,
    timeout: Annotated[float | None, typer.Option("--timeout", help="配合 `--wait` 的热路径等待超时秒数。")] = None,
    payload_json: Annotated[str | None, typer.Option("--payload-json", help="可选 JSON 对象上下文载荷。")] = None,
    swarm_id: Annotated[str | None, typer.Option("--swarm-id", help="可选 Swarm ID。")] = None,
    thread_id: Annotated[str | None, typer.Option("--thread-id", help="可选讨论线程 ID。")] = None,
    worktree_id: Annotated[str | None, typer.Option("--worktree-id", help="可选 Worktree 作用域。")] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """向对等 Bot 发起协作提问；启用 `--wait` 时热路径释放 LLM 槽挂起等待回复。"""
    hint = SWARM_USAGE_HINTS["mail ask"]
    parsed_payload = _parse_json_dict_option(payload_json, option_name="--payload-json", usage_hint=hint)
    payload: dict[str, Any] = {
        "to": to,
        "question": question,
        "wait": wait,
    }
    if timeout is not None:
        payload["timeout_seconds"] = timeout
    if parsed_payload is not None:
        payload["payload"] = parsed_payload
    if swarm_id is not None:
        payload["swarm_id"] = swarm_id
    if thread_id is not None:
        payload["thread_id"] = thread_id
    if worktree_id is not None:
        payload["worktree_id"] = worktree_id

    http_timeout: float | None = None
    if wait:
        wait_window = timeout if timeout is not None else DEFAULT_HOT_WAIT_TIMEOUT_SECONDS
        http_timeout = wait_window + DEFAULT_ASK_WAIT_HTTP_BUFFER_SECONDS

    _execute_swarm_bridge_call(
        path="/mail/ask",
        model_cls=InternalMailAskRequest,
        raw_payload=payload,
        usage_hint=hint,
        json_output=json_output,
        timeout=http_timeout,
    )


@mail_app.command("inbox", cls=_SwarmCommand)
def mail_inbox_cmd(
    swarm_id: Annotated[str | None, typer.Option("--swarm-id", help="可选按 Swarm ID 过滤收件箱。")] = None,
    consume: Annotated[bool, typer.Option("--consume/--no-consume", help="读取后是否原子标记为 `consumed`。")] = False,
    limit: Annotated[int, typer.Option("--limit", help="最大返回条数（1-200）。")] = 50,
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """读取当前会话/Bot 的待消费 Bot Mailbox 收件箱。"""
    payload: dict[str, Any] = {"mark_consumed": consume, "limit": limit}
    if swarm_id is not None:
        payload["swarm_id"] = swarm_id
    _execute_swarm_bridge_call(
        path="/mail/inbox",
        model_cls=InternalMailInboxRequest,
        raw_payload=payload,
        usage_hint=SWARM_USAGE_HINTS["mail inbox"],
        json_output=json_output,
    )


@mail_app.command("reply", cls=_SwarmCommand)
def mail_reply_cmd(
    to_msg: Annotated[str, typer.Option("--to-msg", help="被回复的原始消息 ID（`bmsg_...`）。")],
    body: Annotated[str, typer.Option("--body", help="回复内容。")],
    payload_json: Annotated[str | None, typer.Option("--payload-json", help="可选 JSON 对象扩展载荷。")] = None,
    swarm_id: Annotated[str | None, typer.Option("--swarm-id", help="可选 Swarm ID 校验。")] = None,
    json_output: Annotated[bool, typer.Option("--json/--no-json", help="输出结构化 JSON（默认开启）。")] = True,
) -> None:
    """回复指定邮箱消息，自动触发提问方热路径原地恢复或冷路径 `mailbox_wake` 续跑。"""
    hint = SWARM_USAGE_HINTS["mail reply"]
    parsed_payload = _parse_json_dict_option(payload_json, option_name="--payload-json", usage_hint=hint)
    payload: dict[str, Any] = {"reply_to_msg_id": to_msg, "body": body}
    if parsed_payload is not None:
        payload["payload"] = parsed_payload
    if swarm_id is not None:
        payload["swarm_id"] = swarm_id

    _execute_swarm_bridge_call(
        path="/mail/reply",
        model_cls=InternalMailReplyRequest,
        raw_payload=payload,
        usage_hint=hint,
        json_output=json_output,
    )


def register_swarm_cli(root_app: typer.Typer) -> None:
    """将 `ello swarm` 与 `ello mail` 子命令组注册到主 `ello` Typer 应用。"""
    root_app.add_typer(swarm_app, name="swarm")
    root_app.add_typer(mail_app, name="mail")


__all__ = [
    "SWARM_USAGE_HINTS",
    "mail_app",
    "register_swarm_cli",
    "swarm_app",
]
