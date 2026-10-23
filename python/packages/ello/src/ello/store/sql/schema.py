"""SQL 存储的当前结构：唯一的 MetaData 与全部表定义。迁移脚本描述历史，不导入本模块。"""

from sqlalchemy import BigInteger, Column, Index, Integer, MetaData, PrimaryKeyConstraint, String, Table, Text

metadata = MetaData(
    naming_convention={
        "ix": "ix_%(table_name)s_%(column_0_N_name)s",
        "uq": "uq_%(table_name)s_%(column_0_N_name)s",
        "pk": "pk_%(table_name)s",
    }
)

sessions = Table(
    "sessions",
    metadata,
    Column("id", String(32), primary_key=True),
    Column("cwd", Text, nullable=False),
    Column("agent", Text, nullable=False),
    Column("title", Text),
    Column("run_status", String(16)),
    Column("usage", Text, nullable=False),
    Column("updated_at", BigInteger, nullable=False),
)
"""会话摘要：与它的最后一条记录在同一事务中更新；`run_status` 存折叠值，读取时按 writer 推导 interrupted。"""
Index("ix_sessions_updated", sessions.c.updated_at.desc(), sessions.c.id.desc())
Index("ix_sessions_cwd_updated", sessions.c.cwd, sessions.c.updated_at.desc(), sessions.c.id.desc())

session_records = Table(
    "session_records",
    metadata,
    Column("session_id", String(32), nullable=False),
    Column("seq", Integer, nullable=False),
    Column("kind", String(32), nullable=False),
    Column("data", Text, nullable=False),
    PrimaryKeyConstraint("session_id", "seq"),
)
"""会话记录：每行一条，`data` 是整条记录（与 JSONL 的一行相同）。"""

session_queue = Table(
    "session_queue",
    metadata,
    Column("id", Integer, primary_key=True, autoincrement=True),
    Column("session_id", String(32), nullable=False),
    Column("input_id", String(128), nullable=False),
    Column("item", Text, nullable=False),
)
"""未交付的输入；`id` 是接收顺序。不对 sessions 建外键：队列与会话可以在不同的库中。"""
Index("uq_session_queue_session_id_input_id", session_queue.c.session_id, session_queue.c.input_id, unique=True)
