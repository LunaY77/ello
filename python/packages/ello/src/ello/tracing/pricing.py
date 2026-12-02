# pyright: strict
"""LLM 用量指标、Prompt Cache 命中率与成本/节省金额估算。

本模块不导入 opentelemetry.sdk，供 tracing 与 FinOps 核算共享。
"""

from __future__ import annotations

from collections.abc import Mapping
from dataclasses import dataclass

_TOKENS_PER_MILLION = 1_000_000.0
_USD_ROUND_DIGITS = 8
_RATIO_ROUND_DIGITS = 6


@dataclass(frozen=True, slots=True)
class ModelPricing:
    """单模型按每百万 Token 计价的美元单价配置。"""

    input_per_mtok: float
    output_per_mtok: float
    cache_read_per_mtok: float = 0.0
    cache_write_per_mtok: float = 0.0

    def __post_init__(self) -> None:
        for field_name, value in (
            ("input_per_mtok", self.input_per_mtok),
            ("output_per_mtok", self.output_per_mtok),
            ("cache_read_per_mtok", self.cache_read_per_mtok),
            ("cache_write_per_mtok", self.cache_write_per_mtok),
        ):
            if value < 0.0:
                raise ValueError(f"{field_name} must be >= 0.0")

    @classmethod
    def from_mapping(cls, mapping: Mapping[str, float]) -> ModelPricing:
        """从 `pricing_per_mtok_usd` 字典（`input`/`output`/`cache_read`/`cache_write`）构造计价对象。"""
        input_rate = float(mapping.get("input", 0.0))
        output_rate = float(mapping.get("output", 0.0))
        cache_read_rate = float(mapping.get("cache_read", input_rate))
        cache_write_rate = float(mapping.get("cache_write", input_rate))
        return cls(
            input_per_mtok=input_rate,
            output_per_mtok=output_rate,
            cache_read_per_mtok=cache_read_rate,
            cache_write_per_mtok=cache_write_rate,
        )


DEFAULT_MODEL_PRICING: dict[str, ModelPricing] = {
    "claude-opus-4": ModelPricing(
        input_per_mtok=15.0, output_per_mtok=75.0, cache_read_per_mtok=1.5, cache_write_per_mtok=18.75
    ),
    "claude-sonnet-4": ModelPricing(
        input_per_mtok=3.0, output_per_mtok=15.0, cache_read_per_mtok=0.3, cache_write_per_mtok=3.75
    ),
    "claude-haiku-4": ModelPricing(
        input_per_mtok=0.8, output_per_mtok=4.0, cache_read_per_mtok=0.08, cache_write_per_mtok=1.0
    ),
    "gpt-5-codex-mini": ModelPricing(input_per_mtok=1.5, output_per_mtok=6.0, cache_read_per_mtok=0.375),
    "gpt-5-codex": ModelPricing(input_per_mtok=2.0, output_per_mtok=8.0, cache_read_per_mtok=0.5),
    "gpt-5": ModelPricing(input_per_mtok=2.0, output_per_mtok=8.0, cache_read_per_mtok=0.5),
    "gpt-4.1": ModelPricing(input_per_mtok=2.0, output_per_mtok=8.0, cache_read_per_mtok=0.5),
    "gpt-4o-mini": ModelPricing(input_per_mtok=0.15, output_per_mtok=0.6, cache_read_per_mtok=0.075),
    "gpt-4o": ModelPricing(input_per_mtok=2.5, output_per_mtok=10.0, cache_read_per_mtok=1.25),
    "o3": ModelPricing(input_per_mtok=2.0, output_per_mtok=8.0, cache_read_per_mtok=0.5),
    "o4-mini": ModelPricing(input_per_mtok=1.1, output_per_mtok=4.4, cache_read_per_mtok=0.275),
    "gemini-2.5-pro": ModelPricing(input_per_mtok=1.25, output_per_mtok=10.0, cache_read_per_mtok=0.3125),
    "gemini-2.5-flash": ModelPricing(input_per_mtok=0.3, output_per_mtok=2.5, cache_read_per_mtok=0.075),
}


@dataclass(frozen=True, slots=True)
class LlmUsageMetrics:
    """单次 LLM 请求的规范化 Token、缓存命中率与估算费用摘要。"""

    input_tokens: int
    output_tokens: int
    cached_tokens: int
    cache_write_tokens: int
    reasoning_tokens: int
    cache_hit_ratio: float
    cost_usd_est: float
    cache_savings_usd_est: float
    uncached_input_tokens: int = 0
    total_input_tokens: int = 0
    input_cost_usd_est: float = 0.0
    output_cost_usd_est: float = 0.0
    cache_read_cost_usd_est: float = 0.0
    cache_write_cost_usd_est: float = 0.0

    def to_usage_details(self) -> dict[str, int]:
        """构造 Langfuse v4 `langfuse.observation.usage_details` Token 拆解字典。"""
        effective_total_input = (
            self.total_input_tokens if self.total_input_tokens > 0 else max(self.input_tokens, self.cached_tokens)
        )
        effective_uncached = (
            self.uncached_input_tokens
            if self.total_input_tokens > 0
            else max(0, effective_total_input - self.cached_tokens)
        )
        return {
            "input": effective_uncached,
            "output": self.output_tokens,
            "cached": self.cached_tokens,
            "cache_creation": self.cache_write_tokens,
            "reasoning": self.reasoning_tokens,
            "total": effective_total_input + self.output_tokens,
        }

    def to_cost_details(self) -> dict[str, float]:
        """构造 Langfuse v4 `langfuse.observation.cost_details` 美元成本拆解字典。"""
        return {
            "input": self.input_cost_usd_est,
            "output": self.output_cost_usd_est,
            "cached": self.cache_read_cost_usd_est,
            "cache_creation": self.cache_write_cost_usd_est,
            "total": self.cost_usd_est,
        }


def _coerce_pricing(raw: ModelPricing | Mapping[str, float]) -> ModelPricing:
    return raw if isinstance(raw, ModelPricing) else ModelPricing.from_mapping(raw)


def _normalize_model_name(model: str) -> str:
    cleaned = model.strip().lower()
    if "/" in cleaned:
        cleaned = cleaned.rsplit("/", 1)[-1]
    return cleaned


def resolve_model_pricing(
    model: str | None,
    *,
    override: ModelPricing | Mapping[str, float] | None = None,
    catalog: Mapping[str, ModelPricing | Mapping[str, float]] | None = None,
) -> ModelPricing | None:
    """按显式覆盖 → 自定义价目表 → 内置前缀表的顺序解析模型单价。"""
    if override is not None:
        return _coerce_pricing(override)
    if not model:
        return None
    normalized = _normalize_model_name(model)
    if not normalized:
        return None
    if catalog:
        matched = _match_pricing_table(normalized, catalog)
        if matched is not None:
            return matched
    return _match_pricing_table(normalized, DEFAULT_MODEL_PRICING)


def _match_pricing_table(
    normalized_model: str,
    table: Mapping[str, ModelPricing | Mapping[str, float]],
) -> ModelPricing | None:
    best_prefix_len = -1
    best_match: ModelPricing | None = None
    for key, raw_pricing in table.items():
        candidate = _normalize_model_name(key)
        if not candidate:
            continue
        if normalized_model == candidate:
            return _coerce_pricing(raw_pricing)
        if normalized_model.startswith(candidate) and len(candidate) > best_prefix_len:
            best_prefix_len = len(candidate)
            best_match = _coerce_pricing(raw_pricing)
    return best_match


def compute_llm_metrics(
    *,
    input_tokens: int,
    output_tokens: int,
    cached_tokens: int = 0,
    cache_write_tokens: int = 0,
    reasoning_tokens: int = 0,
    model: str | None = None,
    pricing: ModelPricing | Mapping[str, float] | None = None,
    catalog: Mapping[str, ModelPricing | Mapping[str, float]] | None = None,
    input_includes_cached: bool = True,
) -> LlmUsageMetrics:
    """计算单次 LLM 请求的缓存命中率、估算费用及 Prompt Cache 节省金额。"""
    safe_input = max(0, input_tokens)
    safe_output = max(0, output_tokens)
    safe_cached = max(0, cached_tokens)
    safe_cache_write = max(0, cache_write_tokens)
    safe_reasoning = max(0, reasoning_tokens)

    if input_includes_cached:
        total_input = max(safe_input, safe_cached)
        uncached_input = max(0, safe_input - safe_cached)
    else:
        total_input = safe_input + safe_cached + safe_cache_write
        uncached_input = safe_input

    ratio = min(1.0, safe_cached / total_input) if total_input > 0 else 0.0
    resolved = resolve_model_pricing(model, override=pricing, catalog=catalog)

    if resolved is None:
        input_cost = 0.0
        cache_read_cost = 0.0
        cache_write_cost = 0.0
        output_cost = 0.0
        cost_usd = 0.0
        savings_usd = 0.0
    else:
        input_cost = uncached_input * resolved.input_per_mtok / _TOKENS_PER_MILLION
        cache_read_cost = safe_cached * resolved.cache_read_per_mtok / _TOKENS_PER_MILLION
        cache_write_cost = safe_cache_write * resolved.cache_write_per_mtok / _TOKENS_PER_MILLION
        output_cost = safe_output * resolved.output_per_mtok / _TOKENS_PER_MILLION
        cost_usd = input_cost + cache_read_cost + cache_write_cost + output_cost
        savings_usd = max(
            0.0,
            safe_cached * (resolved.input_per_mtok - resolved.cache_read_per_mtok) / _TOKENS_PER_MILLION,
        )

    return LlmUsageMetrics(
        input_tokens=safe_input,
        output_tokens=safe_output,
        cached_tokens=safe_cached,
        cache_write_tokens=safe_cache_write,
        reasoning_tokens=safe_reasoning,
        cache_hit_ratio=round(ratio, _RATIO_ROUND_DIGITS),
        cost_usd_est=round(max(0.0, cost_usd), _USD_ROUND_DIGITS),
        cache_savings_usd_est=round(savings_usd, _USD_ROUND_DIGITS),
        uncached_input_tokens=uncached_input,
        total_input_tokens=total_input,
        input_cost_usd_est=round(max(0.0, input_cost), _USD_ROUND_DIGITS),
        output_cost_usd_est=round(max(0.0, output_cost), _USD_ROUND_DIGITS),
        cache_read_cost_usd_est=round(max(0.0, cache_read_cost), _USD_ROUND_DIGITS),
        cache_write_cost_usd_est=round(max(0.0, cache_write_cost), _USD_ROUND_DIGITS),
    )


__all__ = [
    "DEFAULT_MODEL_PRICING",
    "LlmUsageMetrics",
    "ModelPricing",
    "compute_llm_metrics",
    "resolve_model_pricing",
]
