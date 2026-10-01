"""Alembic 环境：只支持在线模式，使用 migrate 传入的同步连接。"""

from alembic import context

from ello_server.storage.schema import metadata

context.configure(
    connection=context.config.attributes["connection"],
    target_metadata=metadata,
    render_as_batch=True,
)
with context.begin_transaction():
    context.run_migrations()
