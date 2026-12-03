# pyright: strict
"""数据库引擎导出入口：从 ``ello.core.database`` 重导出统一实现。"""

from __future__ import annotations

from ello.core.database import (
    ChangeEvent as V2ChangeEvent,
)
from ello.core.database import (
    Database as V2Database,
)
from ello.core.database import (
    EventBus as V2EventBus,
)
from ello.core.database import (
    SlowTransactionError,
)
from ello.core.database import (
    UnitOfWork as V2UnitOfWork,
)
from ello.core.database import (
    run_alembic_upgrade as _run_v2_alembic_upgrade,
)

__all__ = [
    "SlowTransactionError",
    "V2ChangeEvent",
    "V2Database",
    "V2EventBus",
    "V2UnitOfWork",
    "_run_v2_alembic_upgrade",
]
