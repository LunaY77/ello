"""敏感凭据引用（SecretRef）与执行期解引用边界。

`SecretRef` 只承载可审计的凭据句柄（如 `keyring:cred_123`、`env:API_TOKEN`），不包含明文；
`ResolvedSecret` 仅在最终执行点通过 `reveal()` 读取明文，任何字符串化与序列化都不会泄露明文。
"""

import os
from collections.abc import Collection, Mapping, Sequence
from typing import Any, Protocol, Self, cast

from pydantic import BaseModel, ConfigDict, Field, GetCoreSchemaHandler, SecretStr
from pydantic_core import CoreSchema, core_schema

_REF_PATTERN = r"^[a-z][a-z0-9_-]*:[A-Za-z0-9._:/-]+$"
_MASK = "***"


class SecretRef(BaseModel):
    """指向外部凭据库的不可变句柄；永不保存或序列化明文。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    secret_ref: str = Field(min_length=3, pattern=_REF_PATTERN)

    @classmethod
    def parse(cls, reference: str) -> Self:
        """从 `<scheme>:<key>` 字符串构造 SecretRef。"""
        return cls(secret_ref=reference)

    @property
    def scheme(self) -> str:
        """凭据存储方案前缀（如 `keyring`、`env`）。"""
        return self.secret_ref.partition(":")[0]

    @property
    def key(self) -> str:
        """凭据在对应存储方案中的键名。"""
        return self.secret_ref.partition(":")[2]

    def __str__(self) -> str:
        return f"SecretRef({self.secret_ref})"


class ResolvedSecret:
    """仅限最终执行点使用的临时凭据包装；禁止以明文形式打印或序列化。"""

    __slots__ = ("_ref", "_value")

    def __init__(self, ref: SecretRef, plaintext: str) -> None:
        self._ref = ref
        self._value = SecretStr(plaintext)

    @property
    def ref(self) -> SecretRef:
        """关联的 SecretRef 句柄。"""
        return self._ref

    def reveal(self) -> str:
        """返回凭据明文；仅允许在最终 I/O 执行边界调用，严禁写入日志、历史或审计表。"""
        return self._value.get_secret_value()

    def to_ref_dict(self) -> dict[str, str]:
        """以句柄形式安全导出，永不包含明文。"""
        return self._ref.model_dump(mode="json")

    def __str__(self) -> str:
        return _MASK

    def __repr__(self) -> str:
        return f"ResolvedSecret(ref={self._ref.secret_ref!r}, value='{_MASK}')"

    def __eq__(self, other: object) -> bool:
        if not isinstance(other, ResolvedSecret):
            return NotImplemented
        return self._ref == other._ref and self._value == other._value

    def __hash__(self) -> int:
        return hash((self._ref, self._value))

    @classmethod
    def __get_pydantic_core_schema__(cls, _source: Any, _handler: GetCoreSchemaHandler) -> CoreSchema:
        """接入 Pydantic 校验与脱敏序列化：序列化永远输出 SecretRef 句柄。"""
        return core_schema.is_instance_schema(
            cls,
            serialization=core_schema.plain_serializer_function_ser_schema(
                lambda secret: secret.to_ref_dict(),
                return_schema=core_schema.dict_schema(core_schema.str_schema(), core_schema.str_schema()),
            ),
        )


class SecretResolver(Protocol):
    """按 SecretRef 在最终执行点异步解引用凭据的端口。"""

    async def resolve(self, ref: SecretRef) -> ResolvedSecret:
        """根据句柄解析出临时凭据包装。

        Raises:
            KeyError: 凭据不存在或不在允许访问范围内。
        """
        ...


class MappingSecretResolver:
    """基于进程内映射的凭据解析器，用于测试与嵌入式运行。"""

    def __init__(self, secrets: Mapping[str, str]) -> None:
        self._secrets: dict[str, SecretStr] = {ref: SecretStr(value) for ref, value in secrets.items()}

    async def resolve(self, ref: SecretRef) -> ResolvedSecret:
        """按完整 `secret_ref` 字符串查找凭据。"""
        stored = self._secrets.get(ref.secret_ref)
        if stored is None:
            raise KeyError(f"Secret reference {ref.secret_ref!r} not found")
        return ResolvedSecret(ref, stored.get_secret_value())


class EnvSecretResolver:
    """受白名单约束的环境变量凭据解析器，仅解析 `env:<VAR>` 句柄。"""

    def __init__(self, allowed_vars: Collection[str], *, environ: Mapping[str, str] | None = None) -> None:
        self._allowed = frozenset(allowed_vars)
        self._environ = os.environ if environ is None else environ

    async def resolve(self, ref: SecretRef) -> ResolvedSecret:
        """解析白名单内的 `env:<VAR>` 凭据；未授权或缺失时抛出 KeyError。"""
        if ref.scheme != "env":
            raise KeyError(f"Unsupported secret scheme {ref.scheme!r} for EnvSecretResolver")
        if ref.key not in self._allowed:
            raise KeyError(f"Environment secret {ref.key!r} is not allowed")
        value = self._environ.get(ref.key)
        if value is None:
            raise KeyError(f"Environment secret {ref.key!r} is not set")
        return ResolvedSecret(ref, value)


def parse_secret_ref(value: object) -> SecretRef | None:
    """尝试把对象解析为 SecretRef；非句柄结构时返回 None。"""
    if isinstance(value, SecretRef):
        return value
    if isinstance(value, ResolvedSecret):
        return value.ref
    if isinstance(value, Mapping):
        mapping = cast(Mapping[object, object], value)
        if set(mapping.keys()) == {"secret_ref"}:
            try:
                return SecretRef.model_validate(mapping)
            except ValueError:
                return None
    return None


def contains_secret_ref(value: object) -> bool:
    """递归检查嵌套结构中是否包含 SecretRef 句柄。"""
    if parse_secret_ref(value) is not None:
        return True
    if isinstance(value, Mapping):
        mapping = cast(Mapping[object, object], value)
        return any(contains_secret_ref(item) for item in mapping.values())
    if isinstance(value, (list, tuple)):
        seq = cast(Sequence[object], value)
        return any(contains_secret_ref(item) for item in seq)
    return False


__all__ = [
    "EnvSecretResolver",
    "MappingSecretResolver",
    "ResolvedSecret",
    "SecretRef",
    "SecretResolver",
    "contains_secret_ref",
    "parse_secret_ref",
]
