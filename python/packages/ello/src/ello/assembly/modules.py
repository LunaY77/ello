# pyright: strict
"""阶段 3 领域服务装配：将所有业务模块、端口桥接器与本机 Internal Bridge 组合成不可变容器。"""

from __future__ import annotations

from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Literal

from ello.api.internal import (
    InternalBridgeDependencies,
    LocalInternalBridgeServer,
    create_internal_bridge_app,
)
from ello.assembly.bridges import (
    GitServiceCheckpointAdapter,
    HarnessRegistryRunner,
    InboxServiceAskPort,
    MemoryCoordinatorInternalPort,
    SchedulerSlotAdapter,
    SessionManagerConnectorGateway,
)
from ello.assembly.paths import Paths
from ello.assembly.registries import BaseRegistries, RuntimeRegistries, finalize_runtime_registries
from ello.assembly.resources import CoreResources, RuntimeResources, finalize_runtime_resources
from ello.core.lifespan import LifespanCoordinator
from ello.models.enums import ID_PREFIX_RUN_QUEUE, generate_id
from ello.services.bootstrap import BootstrapService
from ello.services.bot_folders import BotFolderService
from ello.services.bots import BotRegistry
from ello.services.browser import BrowserService, BrowserTabView
from ello.services.computer import ComputerService
from ello.services.connectors import ChannelRouter, ConnectorManager, ConnectorOutbox
from ello.services.connectors.adapters.github import bind_github_adapter_runtime
from ello.services.github import GitHubNormalizedEvent, GitHubService
from ello.services.harness import AgyHarness, AgyQuotaSnapshot, NativeHarness
from ello.services.harness.native_control_tools import NativeControlPlanePorts
from ello.services.inbox import InboxService
from ello.services.items import (
    CreateWorkItemCommentInput,
    CreateWorkItemInput,
    UpdateWorkItemInput,
    WorkItemService,
)
from ello.services.memory import MemoryCoordinator, MemoryHotReloader, MemoryLayout
from ello.services.runs import HarnessConcurrencyPolicy, RunInputItem, RunScheduler
from ello.services.sessions import BotOfferService, SessionManager
from ello.services.settings import AppSettingsService
from ello.services.swarm import MailboxService, SwarmService
from ello.services.usage import UsageService
from ello.services.workbench import VisualScratchService, WorkbenchLeaseManager, WorkbenchStageService
from ello.services.workflows import OutboxDeliveryAdapter, SchedulerWorkflowExecutor, WorkflowEngine
from ello.services.workspace.comments import CodeCommentService
from ello.services.workspace.dirs import DirectoryBrowser
from ello.services.workspace.files import FileService
from ello.services.workspace.git import GitService
from ello.services.workspace.ports import PortScanner
from ello.services.workspace.pr import PrService
from ello.services.workspace.pty import PtyManager
from ello.services.workspace.repository import WorktreeRepository
from ello.services.workspace.search import SearchService
from ello.services.workspace.watcher import FsWatcher
from ello_agent.secrets import EnvSecretResolver, SecretResolver


@dataclass(slots=True, frozen=True)
class RuntimeModules:
    """具有应用级状态或后台协调循环的领域业务模块集合。"""

    memory_layout: MemoryLayout
    memory_hot_reloader: MemoryHotReloader
    memory_coordinator: MemoryCoordinator
    bot_registry: BotRegistry
    bot_folder_service: BotFolderService
    inbox_service: InboxService
    directory_browser: DirectoryBrowser
    fs_watcher: FsWatcher
    pty_manager: PtyManager
    git_service: GitService
    pr_service: PrService
    file_service: FileService
    search_service: SearchService
    code_comment_service: CodeCommentService
    port_scanner: PortScanner
    scheduler: RunScheduler
    session_manager: SessionManager
    swarm_service: SwarmService
    mailbox_service: MailboxService
    connector_manager: ConnectorManager
    outbox_service: ConnectorOutbox
    channel_router: ChannelRouter
    workflow_engine: WorkflowEngine
    browser_service: BrowserService
    usage_service: UsageService
    settings_service: AppSettingsService
    work_item_service: WorkItemService
    bootstrap_service: BootstrapService
    workbench_lease_manager: WorkbenchLeaseManager
    workbench_stage_service: WorkbenchStageService
    github_service: GitHubService
    computer_service: ComputerService


def build_modules(
    paths: Paths,
    core: CoreResources,
    base_registries: BaseRegistries,
    lifespan: LifespanCoordinator,
    *,
    environ: Mapping[str, str],
    bridge_url_provider: Callable[[], str | None],
    internal_bridge_host: str | None = "127.0.0.1",
    internal_bridge_port: int = 0,
    internal_bridge_uds_path: Path | None = None,
    allowed_browse_roots: Sequence[str | Path] | None = None,
    allow_full_access: bool = False,
    secret_resolver: SecretResolver | None = None,
) -> tuple[RuntimeResources, RuntimeRegistries, RuntimeModules]:
    """阶段 3：按依赖拓扑装配全部领域业务模块并合流最终资源与注册表容器。"""
    database = core.database
    realtime_hub = core.realtime_hub
    redactor = core.redactor

    memory_layout = MemoryLayout(paths.home)
    memory_hot_reloader = MemoryHotReloader(database, memory_layout, realtime=realtime_hub)
    memory_coordinator = MemoryCoordinator(
        database,
        paths.home,
        realtime=realtime_hub,
        hot_reloader=memory_hot_reloader,
    )
    bot_registry = BotRegistry(
        database,
        paths.home,
        realtime=realtime_hub,
        memory_coordinator=memory_coordinator,
        session_journal=core.session_journal,
    )

    # 通过只读延迟提供者闭包化解 InboxService -> RunScheduler -> HarnessRunner -> InboxService 环形依赖，
    # 使 SchedulerSlotAdapter 构造完成后完全不可变（无可变 bind() 状态）。
    scheduler_ref: RunScheduler | None = None
    slot_adapter = SchedulerSlotAdapter(scheduler_provider=lambda: scheduler_ref)

    inbox_service = InboxService(
        database,
        hub=realtime_hub,
        slot_release=slot_adapter,
        durable_resume=slot_adapter,
        trace_observer=slot_adapter,
    )

    directory_browser = DirectoryBrowser(allowed_browse_roots=allowed_browse_roots, hub=realtime_hub)
    worktree_repo = WorktreeRepository(database)
    fs_watcher = FsWatcher(realtime_hub=realtime_hub)
    pty_manager = PtyManager(
        worktree_repo=worktree_repo,
        realtime_hub=realtime_hub,
        lifespan=lifespan,
    )

    async def _on_worktree_sleep(worktree_id: str) -> None:
        # 休眠 worktree 时先收敛 PTY 子进程再撤销文件监控，避免子进程退出瞬间触发冗余文件系统事件
        await pty_manager.sleep_worktree(worktree_id)
        await fs_watcher.unwatch_worktree(worktree_id)

    git_service = GitService(
        database,
        browser=directory_browser,
        hub=realtime_hub,
        on_worktree_sleep=_on_worktree_sleep,
    )
    file_service = FileService(database, worktree_repo=worktree_repo)
    search_service = SearchService(database, worktree_repo=worktree_repo)
    code_comment_service = CodeCommentService(database, realtime_hub=realtime_hub)
    port_scanner = PortScanner(pid_providers=(pty_manager,), worktree_repo=worktree_repo)
    visual_scratch = VisualScratchService(paths.home)
    workbench_lease_manager = WorkbenchLeaseManager(
        pty_manager=pty_manager,
        realtime_hub=realtime_hub,
        session_journal=core.session_journal,
    )
    workbench_stage_service = WorkbenchStageService(
        db=database,
        ello_home=paths.home,
        pty_manager=pty_manager,
        realtime_hub=realtime_hub,
        lease_manager=workbench_lease_manager,
        visual_scratch=visual_scratch,
        redactor=redactor,
    )

    git_checkpoint_adapter = GitServiceCheckpointAdapter(database, git_service)
    harness_runner = HarnessRegistryRunner(
        db=database,
        home=paths.home,
        harness_registry=base_registries.harness_registry,
        token_registry=base_registries.token_registry,
        permission_engine=base_registries.permission_engine,
        inbox_service=inbox_service,
        memory_coordinator=memory_coordinator,
        bridge_url_provider=bridge_url_provider,
        skill_probe_service=base_registries.skill_probe_service,
        allow_full_access=allow_full_access,
    )
    scheduler = RunScheduler(
        db=database,
        journal=core.session_journal,
        runner=harness_runner,
        realtime=realtime_hub,
        task_registry=lifespan.registry,
        policy=HarnessConcurrencyPolicy(),
        git_checkpoint=git_checkpoint_adapter,
        tracing=core.tracing,
        on_run_lease_reclaim=workbench_lease_manager.reclaim_for_run,
    )
    scheduler_ref = scheduler

    async def _on_session_closed(session_id: str, reason: str) -> None:
        await workbench_lease_manager.reclaim_for_session(session_id, reason=reason)

    session_manager = SessionManager(
        db=database,
        journal=core.session_journal,
        scheduler=scheduler,
        runner=harness_runner,
        git_checkpoint=git_checkpoint_adapter,
        inbox_service=inbox_service,
        realtime=realtime_hub,
        on_session_closed=_on_session_closed,
    )
    bot_offer_service = BotOfferService(
        db=database,
        journal=core.session_journal,
        realtime=realtime_hub,
    )
    swarm_service = SwarmService(db=database, scheduler=scheduler, realtime=realtime_hub, git_service=git_service)
    mailbox_service = MailboxService(db=database, scheduler=scheduler, realtime=realtime_hub)

    connector_manager = ConnectorManager(
        database,
        base_registries.adapter_registry,
        realtime=realtime_hub,
        lifespan=lifespan,
        redactor=redactor,
    )
    outbox_service = ConnectorOutbox(
        database,
        connector_manager,
        redactor=redactor,
        inbox=inbox_service,
        realtime=realtime_hub,
    )
    channel_router = ChannelRouter(
        database,
        session_gateway=SessionManagerConnectorGateway(session_manager),
        outbox=outbox_service,
        inbox=inbox_service,
    )
    connector_manager.set_inbound_sink(channel_router)

    workflow_engine = WorkflowEngine(
        db=database,
        executor=SchedulerWorkflowExecutor(db=database, scheduler=scheduler, journal=core.session_journal),
        realtime=realtime_hub,
        task_registry=lifespan.registry,
        lifespan=lifespan,
        inbox_service=inbox_service,
        delivery_port=OutboxDeliveryAdapter(database),
        redactor=redactor,
        tracing=core.tracing,
        default_workspace_root=paths.home,
    )
    github_service = GitHubService(
        database,
        realtime=realtime_hub,
        once_waits=workflow_engine.once_waits,
    )
    pr_service = PrService(git_service, github_service=github_service)

    async def _dispatch_github_event(event: GitHubNormalizedEvent) -> None:
        await workflow_engine.trigger_event(event.event_type, payload=event.to_workflow_payload())

    async def _lookup_connector_whitelist_ids(connector_id: str) -> tuple[str, ...]:
        members = await connector_manager.list_whitelist(connector_id)
        return tuple(member.peer_id for member in members)

    bind_github_adapter_runtime(
        github_service=github_service,
        idempotency_repo=core.idempotency_repo,
        on_event=_dispatch_github_event,
        whitelist_lookup=_lookup_connector_whitelist_ids,
    )
    lifespan.register_subsystem("github-service", github_service.aclose, order=65)

    async def _on_browser_handoff_resumed(tab: BrowserTabView, action: str, note: str | None) -> None:
        if not tab.session_id or action != "completed":
            return
        note_suffix = f" Note: {note}" if note else ""
        await scheduler.submit_message(
            tab.session_id,
            RunInputItem(
                input_id=generate_id(ID_PREFIX_RUN_QUEUE),
                text=(
                    f"Human completed browser handoff on tab {tab.browser_tab_id} ({tab.url}). "
                    f"Control has returned to the bot.{note_suffix}"
                ),
                source_kind="approval_resume",
            ),
            delivery_mode="queue",
            trigger_kind="approval_resume",
        )

    # 生产态 SecretResolver：默认仅放行显式 `ELLO_SECRET_*` 前缀变量，绝不暴露 API/Run Token 或模型密钥
    resolved_secret_resolver: SecretResolver = secret_resolver or EnvSecretResolver(
        allowed_vars=tuple(
            key for key in environ if key.startswith("ELLO_SECRET_") and key not in {"ELLO_API_TOKEN", "ELLO_RUN_TOKEN"}
        ),
        environ=environ,
    )

    browser_service = BrowserService(
        db=database,
        router=base_registries.host_router,
        driver=base_registries.browser_driver,
        headless_pool=base_registries.headless_browser_pool,
        permission_engine=base_registries.permission_engine,
        inbox_service=inbox_service,
        hub=realtime_hub,
        redactor=redactor,
        secret_resolver=resolved_secret_resolver,
        ledger_persist_path=paths.home / "browser" / "ledger.json",
        on_handoff_resumed=_on_browser_handoff_resumed,
    )
    computer_service = ComputerService(
        ello_home=paths.home,
        router=base_registries.host_router,
        permission_engine=base_registries.permission_engine,
        inbox_service=inbox_service,
        secret_resolver=resolved_secret_resolver,
        redactor=redactor,
        environ=environ,
    )

    def _agy_quota_snapshot() -> AgyQuotaSnapshot | None:
        if "agy" not in base_registries.harness_registry.registered_ids():
            return None
        adapter = base_registries.harness_registry.get("agy")
        return adapter.quota_poller.snapshot() if isinstance(adapter, AgyHarness) else None

    usage_service = UsageService(
        database,
        policy_provider=lambda: scheduler.policy,
        concurrency_provider=scheduler.concurrency_snapshot,
        agy_quota_provider=_agy_quota_snapshot,
    )

    async def _on_item_closed(item_id: str, reason: str) -> None:
        await workbench_lease_manager.reclaim_for_item(item_id, reason=reason)

    settings_service = AppSettingsService(database)
    work_item_service = WorkItemService(database, on_item_closed=_on_item_closed)
    _bind_native_control_ports(
        base_registries,
        swarm_service=swarm_service,
        mailbox_service=mailbox_service,
        work_item_service=work_item_service,
    )
    bot_folder_service = BotFolderService(database)
    bootstrap_service = BootstrapService(database, environ=environ)

    internal_bridge_deps = InternalBridgeDependencies(
        token_registry=base_registries.token_registry,
        memory_port=MemoryCoordinatorInternalPort(memory_coordinator),
        ask_port=InboxServiceAskPort(inbox_service),
        slot_releaser=slot_adapter,
        browser_port=browser_service,
        swarm_port=swarm_service,
        mailbox_port=mailbox_service,
        work_item_service=work_item_service,
        git_service=git_service,
        bot_offer_port=bot_offer_service,
        workbench_stage_service=workbench_stage_service,
        github_service=github_service,
        computer_service=computer_service,
        redactor=redactor,
    )
    internal_bridge_app = create_internal_bridge_app(internal_bridge_deps)
    internal_bridge = LocalInternalBridgeServer(
        internal_bridge_app,
        host=None if internal_bridge_uds_path is not None else internal_bridge_host,
        port=internal_bridge_port,
        uds_path=internal_bridge_uds_path,
    )

    resources = finalize_runtime_resources(
        core,
        headless_browser_pool=base_registries.headless_browser_pool,
        internal_bridge_app=internal_bridge_app,
        internal_bridge=internal_bridge,
    )
    registries = finalize_runtime_registries(
        base_registries,
        harness_runner=harness_runner,
        git_checkpoint_adapter=git_checkpoint_adapter,
        internal_bridge_deps=internal_bridge_deps,
    )
    modules = RuntimeModules(
        memory_layout=memory_layout,
        memory_hot_reloader=memory_hot_reloader,
        memory_coordinator=memory_coordinator,
        bot_registry=bot_registry,
        bot_folder_service=bot_folder_service,
        inbox_service=inbox_service,
        directory_browser=directory_browser,
        fs_watcher=fs_watcher,
        pty_manager=pty_manager,
        git_service=git_service,
        pr_service=pr_service,
        file_service=file_service,
        search_service=search_service,
        code_comment_service=code_comment_service,
        port_scanner=port_scanner,
        scheduler=scheduler,
        session_manager=session_manager,
        swarm_service=swarm_service,
        mailbox_service=mailbox_service,
        connector_manager=connector_manager,
        outbox_service=outbox_service,
        channel_router=channel_router,
        workflow_engine=workflow_engine,
        browser_service=browser_service,
        usage_service=usage_service,
        settings_service=settings_service,
        work_item_service=work_item_service,
        bootstrap_service=bootstrap_service,
        workbench_lease_manager=workbench_lease_manager,
        workbench_stage_service=workbench_stage_service,
        github_service=github_service,
        computer_service=computer_service,
    )
    return resources, registries, modules


def _make_item_control_handlers(
    work_item_service: WorkItemService,
) -> tuple[
    Callable[[dict[str, Any], Any], Any],
    Callable[[dict[str, Any], Any], Any],
    Callable[[dict[str, Any], Any], Any],
    Callable[[dict[str, Any], Any], Any],
]:
    """构建 NativeHarness 进程内 WorkItem 控制面直调回调（read/create/update/comment）。"""

    async def _item_read(payload: dict[str, Any], ctx: Any) -> dict[str, Any]:
        detail = await work_item_service.internal_get_item(
            str(payload["item_id"]),
            caller_bot_id=str(getattr(ctx, "agent_id", "") or ""),
            caller_session_id=str(getattr(ctx, "session_id", "") or ""),
            token_swarm_id=None,
        )
        dumped = detail.model_dump(mode="json")
        return {"item_id": detail.id, "title": detail.title, "status": detail.status, **dumped}

    async def _item_create(payload: dict[str, Any], ctx: Any) -> dict[str, Any]:
        caller_bot_id = str(getattr(ctx, "agent_id", "") or "")
        caller_session_id = str(getattr(ctx, "session_id", "") or "")
        raw_owner = payload.get("owner")
        resolved_owner_id = (
            await work_item_service.resolve_owner_bot_id(str(raw_owner))
            if isinstance(raw_owner, str) and raw_owner.strip()
            else caller_bot_id
        )
        create_input = CreateWorkItemInput.model_validate(
            {
                "owner_bot_id": resolved_owner_id,
                "origin_bot_id": caller_bot_id,
                "parent_item_id": payload.get("parent_item_id"),
                "worktree_id": payload.get("worktree_id"),
                "session_id": caller_session_id or None,
                "swarm_task_id": payload.get("swarm_task_id"),
                "title": str(payload["title"]),
                "description": str(payload.get("description") or ""),
                "done_means": str(payload.get("done_means") or ""),
                "status": str(payload.get("status") or "planned"),
                "priority": str(payload.get("priority") or "p2"),
            }
        )
        created = await work_item_service.internal_create_item(
            create_input,
            caller_bot_id=caller_bot_id,
            caller_session_id=caller_session_id,
            token_swarm_id=None,
        )
        dumped = created.model_dump(mode="json")
        return {
            "item_id": created.id,
            "title": created.title,
            "status": created.status,
            "owner_bot_id": created.owner_bot_id,
            "revision": created.revision,
            **dumped,
        }

    async def _item_update(payload: dict[str, Any], ctx: Any) -> dict[str, Any]:
        caller_bot_id = str(getattr(ctx, "agent_id", "") or "")
        caller_session_id = str(getattr(ctx, "session_id", "") or "")
        item_id = str(payload["item_id"])
        expected_revision = payload.get("expected_revision")
        if expected_revision is None:
            current = await work_item_service.internal_get_item(
                item_id,
                caller_bot_id=caller_bot_id,
                caller_session_id=caller_session_id,
                token_swarm_id=None,
            )
            expected_revision = current.revision
        update_fields: dict[str, Any] = {"expected_revision": int(expected_revision)}
        for key in ("status", "title", "description", "waiting_note", "priority"):
            if key in payload and payload[key] is not None:
                update_fields[key] = payload[key]
        raw_owner = payload.get("owner")
        if isinstance(raw_owner, str) and raw_owner.strip():
            update_fields["owner_bot_id"] = await work_item_service.resolve_owner_bot_id(raw_owner)
        updated = await work_item_service.internal_update_item(
            item_id,
            UpdateWorkItemInput.model_validate(update_fields),
            caller_bot_id=caller_bot_id,
            caller_session_id=caller_session_id,
            token_swarm_id=None,
            force=False,
            force_reason=None,
        )
        dumped = updated.model_dump(mode="json")
        return {
            "item_id": updated.id,
            "title": updated.title,
            "status": updated.status,
            "owner_bot_id": updated.owner_bot_id,
            "revision": updated.revision,
            **dumped,
        }

    async def _item_comment(payload: dict[str, Any], ctx: Any) -> dict[str, Any]:
        comment = await work_item_service.internal_add_comment(
            str(payload["item_id"]),
            CreateWorkItemCommentInput(body=str(payload["text"])),
            caller_bot_id=str(getattr(ctx, "agent_id", "") or ""),
            caller_session_id=str(getattr(ctx, "session_id", "") or ""),
            token_swarm_id=None,
        )
        return {"item_id": comment.item_id, "comment_id": comment.id, "status": "commented"}

    return _item_read, _item_create, _item_update, _item_comment


def _bind_native_control_ports(
    base_registries: BaseRegistries,
    *,
    swarm_service: SwarmService,
    mailbox_service: MailboxService,
    work_item_service: WorkItemService,
) -> None:
    """将 Swarm、Mailbox 与 WorkItem 进程内控制面回调绑定到 NativeHarness。"""
    if "native" not in base_registries.harness_registry.registered_ids():
        return
    adapter = base_registries.harness_registry.get("native")
    if not isinstance(adapter, NativeHarness):
        return

    async def _swarm_dispatch(payload: dict[str, Any], ctx: Any) -> dict[str, Any]:
        mode_raw = str(payload.get("worktree_mode") or "new_child").replace("-", "_")
        wt_mode: Literal["new_child", "existing_shared_readonly", "existing_exclusive"] = (
            "existing_shared_readonly"
            if mode_raw == "existing_shared_readonly"
            else ("existing_exclusive" if mode_raw in {"inherit", "existing_exclusive"} else "new_child")
        )
        spawned = await swarm_service.spawn_task(
            coordinator_session_id=str(getattr(ctx, "session_id", "") or ""),
            coordinator_bot_id=str(getattr(ctx, "agent_id", "") or ""),
            to=str(payload["target_bot"]),
            title=str(payload["title"]),
            spec={"prompt": str(payload["prompt"])},
            worktree_mode=wt_mode,
            work_item_id=str(payload["item_id"]) if payload.get("item_id") else None,
        )
        return {
            "dispatch_id": spawned.dispatch.id,
            "task_id": spawned.task.id,
            "status": spawned.task.status,
            "summary": spawned.task.title,
        }

    async def _swarm_status(payload: dict[str, Any], ctx: Any) -> dict[str, Any]:
        snap = await swarm_service.get_status(
            swarm_id=None,
            caller_session_id=str(getattr(ctx, "session_id", "") or "") or None,
        )
        return snap.model_dump(mode="json")

    async def _mail_ask(payload: dict[str, Any], ctx: Any) -> dict[str, Any]:
        kind_raw = str(payload.get("kind") or "question").strip().lower()
        kind: Literal["question", "handoff", "status"] = (
            "handoff" if kind_raw == "handoff" else ("status" if kind_raw == "status" else "question")
        )
        sent = await mailbox_service.send_message(
            from_bot_id=str(getattr(ctx, "agent_id", "") or ""),
            from_session_id=str(getattr(ctx, "session_id", "") or ""),
            to=str(payload["to"]),
            kind=kind,
            payload={"subject": str(payload["subject"]), "body": str(payload["body"])},
        )
        return {"message_id": sent.message.id, "status": sent.delivery_disposition}

    item_read, item_create, item_update, item_comment = _make_item_control_handlers(work_item_service)
    adapter.bind_control_ports(
        NativeControlPlanePorts(
            swarm_dispatch=_swarm_dispatch,
            swarm_status=_swarm_status,
            mail_ask=_mail_ask,
            item_read=item_read,
            item_create=item_create,
            item_update=item_update,
            item_comment=item_comment,
        )
    )


__all__ = ["RuntimeModules", "build_modules"]
