"""数据库的当前结构：唯一的 MetaData 与全部表定义。迁移脚本描述历史，不导入本模块。"""

from sqlalchemy import (
    BigInteger,
    Boolean,
    Column,
    ForeignKey,
    Index,
    Integer,
    MetaData,
    String,
    Table,
    Text,
    UniqueConstraint,
    false,
)

metadata = MetaData(
    naming_convention={
        "ix": "ix_%(table_name)s_%(column_0_N_name)s",
        "uq": "uq_%(table_name)s_%(column_0_N_name)s",
        "fk": "fk_%(table_name)s_%(column_0_name)s_%(referred_table_name)s",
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
    Column("projected_seq", Integer, nullable=False),
    Column("writer_open", Boolean, nullable=False, server_default=false()),
)
Index("ix_sessions_updated", sessions.c.updated_at.desc(), sessions.c.id.desc())
Index("ix_sessions_cwd_updated", sessions.c.cwd, sessions.c.updated_at.desc(), sessions.c.id.desc())

session_queue = Table(
    "session_queue",
    metadata,
    Column("id", Integer, primary_key=True, autoincrement=True),
    Column("session_id", String(32), ForeignKey("sessions.id", ondelete="CASCADE"), nullable=False),
    Column("input_id", String(128), nullable=False),
    Column("digest", String(64), nullable=False),
    Column("item", Text),
    Column("delivered_seq", Integer),
    UniqueConstraint("session_id", "input_id"),
)
Index(
    "ix_session_queue_pending",
    session_queue.c.session_id,
    session_queue.c.id,
    sqlite_where=session_queue.c.delivered_seq.is_(None),
)
