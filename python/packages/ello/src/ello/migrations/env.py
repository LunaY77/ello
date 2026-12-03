# pyright: strict
"""Ello 控制面 Alembic 异步迁移环境脚本。"""

from __future__ import annotations

import asyncio
from typing import Any

from alembic import context
from sqlalchemy import pool
from sqlalchemy.engine import Connection
from sqlalchemy.ext.asyncio import async_engine_from_config

from ello.models import Base

config = context.config
target_metadata = Base.metadata


def run_migrations_offline() -> None:
    """以离线模式生成 SQL 迁移脚本。"""
    url = config.get_main_option("sqlalchemy.url")
    context.configure(
        url=url,
        target_metadata=target_metadata,
        literal_binds=True,
        dialect_opts={"paramstyle": "named"},
    )
    with context.begin_transaction():
        context.run_migrations()


def do_run_migrations(connection: Connection) -> None:
    """在同步连接上下文中执行数据库迁移。"""
    context.configure(connection=connection, target_metadata=target_metadata)
    with context.begin_transaction():
        context.run_migrations()


async def run_async_migrations() -> None:
    """使用 AsyncEngine 执行异步数据库迁移。"""
    section: dict[str, Any] = dict(config.get_section(config.config_ini_section) or {})
    connectable = async_engine_from_config(
        section,
        prefix="sqlalchemy.",
        poolclass=pool.NullPool,
    )
    async with connectable.connect() as connection:
        await connection.run_sync(do_run_migrations)
    await connectable.dispose()


def run_migrations_online() -> None:
    """以在线模式执行数据库迁移，优先复用调用方注入的连接。"""
    provided = config.attributes.get("connection")
    if isinstance(provided, Connection):
        do_run_migrations(provided)
        return
    asyncio.run(run_async_migrations())


if context.is_offline_mode():
    run_migrations_offline()
else:
    run_migrations_online()
