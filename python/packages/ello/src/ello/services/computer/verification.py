# pyright: strict
"""Computer Use 诚实三态执行后校验归一化器（`verified` / `unverified` / `contradicted`）。

核心原则（彻底杜绝 GUI 假点击幻觉）：
1. 若驱动回传读回值与预期值矛盾、或返回 `contradicted` / `value_mismatch` / `text_mismatch`，
   一律归类为 `VerificationState.CONTRADICTED`，上层必须返回 `VERIFICATION_FAILED`（严禁 `ok: true`）；
2. 仅当动作获得明确 `confirmed` 效果且具备独立状态确认（AX/SystemAPI 确认、`committed == "committed"`、
   或包含 `value_readback` / `window_change` 证据）时才归类为 `VerificationState.VERIFIED`；
3. 通过 `synthetic_events` / `global_input` / `clipboard_paste` 发送且无独立回读证据、或驱动返回
   `suspected_noop` / `unverifiable` / `partial` / `unproven` 时，诚实归类为 `VerificationState.UNVERIFIED`，
   附明确原因并要求 Agent 重新执行 `ello computer snapshot` 核实。
"""

from __future__ import annotations

from collections.abc import Mapping

from pydantic import JsonValue

from .models import ActionVerification, VerificationState

_SNAPSHOT_RECHECK_HINT = (
    "Action outcome could not be independently verified; run `ello computer snapshot` to inspect the window state."
)
_CONTRADICTED_ERROR_CODES: frozenset[str] = frozenset(
    {"contradicted", "value_mismatch", "text_mismatch", "verification_failed"}
)
_UNVERIFIED_ROUTES: frozenset[str] = frozenset({"synthetic_events", "global_input", "clipboard_paste", "unknown"})
_CONFIRMED_EVIDENCE_KINDS: frozenset[str] = frozenset({"value_readback", "window_change"})


def _as_str(value: JsonValue | None) -> str | None:
    if isinstance(value, str):
        cleaned = value.strip()
        return cleaned if cleaned else None
    return None


def _has_independent_evidence(raw_evidence: JsonValue | None) -> bool:
    if not isinstance(raw_evidence, list):
        return False
    for entry in raw_evidence:
        if isinstance(entry, Mapping):
            kind = _as_str(entry.get("kind"))
            if kind and kind.lower() in _CONFIRMED_EVIDENCE_KINDS:
                return True
    return False


def _mask_optional(value: str | None, *, mask_sensitive: bool) -> str | None:
    if value is None:
        return None
    return "••••••••" if mask_sensitive else value


def normalize_action_verification(
    raw_rpc: Mapping[str, JsonValue],
    *,
    action: str,
    expected_value: str | None = None,
    mask_sensitive: bool = False,
) -> ActionVerification:
    """将底层 MIT `cua-driver` 的原始执行回执诚实归一化为三态 `ActionVerification`。

    当 `mask_sensitive=True`（输入来自 `--secret-ref` 或 `--text-stdin`）时，
    先用真实读回值做矛盾校验，再对返回字段中的 `observed_value` / `expected_value` 强制打码，绝不回显明文。
    """
    effect = (_as_str(raw_rpc.get("effect")) or "unverifiable").lower()
    route = (_as_str(raw_rpc.get("route")) or "unknown").lower()
    delivery_mode = (_as_str(raw_rpc.get("delivery_mode")) or "unknown").lower()
    committed = (_as_str(raw_rpc.get("committed")) or "").lower() or None
    error_code = (_as_str(raw_rpc.get("error_code")) or "").lower()
    raw_obs = raw_rpc.get("observed_value")
    observed_value: str | None = raw_obs if isinstance(raw_obs, str) else None
    has_evidence = _has_independent_evidence(raw_rpc.get("evidence"))
    safe_obs = _mask_optional(observed_value, mask_sensitive=mask_sensitive)
    safe_exp = _mask_optional(expected_value, mask_sensitive=mask_sensitive)

    # 1. 读回矛盾检测（最高优先级：严禁伪造成功）
    if error_code in _CONTRADICTED_ERROR_CODES or effect == "contradicted":
        return ActionVerification(
            state=VerificationState.CONTRADICTED,
            reason=f"Driver reported contradicted state for '{action}' ({error_code or effect}).",
            effect=effect,
            route=route,
            delivery_mode=delivery_mode,
            committed=committed,
            observed_value=safe_obs,
            expected_value=safe_exp,
            follow_up_hint="Re-read `ello computer snapshot` to inspect actual control value before retrying.",
        )

    if expected_value is not None and observed_value is not None and observed_value != expected_value:
        return ActionVerification(
            state=VerificationState.CONTRADICTED,
            reason=(
                f"Post-action readback contradicted expected value for '{action}': "
                f"observed length={len(observed_value)} vs expected length={len(expected_value)}."
            ),
            effect=effect,
            route=route,
            delivery_mode=delivery_mode,
            committed=committed,
            observed_value=safe_obs,
            expected_value=safe_exp,
            follow_up_hint="Control value did not match target; inspect with `ello computer snapshot`.",
        )

    # 2. 驱动明确拒绝 / 疑似空操作 / 无法验证 / 未提交
    if effect == "refused":
        return ActionVerification(
            state=VerificationState.UNVERIFIED,
            reason=f"Action '{action}' was refused by driver ({error_code or 'refused'}).",
            effect=effect,
            route=route,
            delivery_mode=delivery_mode,
            committed=committed,
            observed_value=safe_obs,
            expected_value=safe_exp,
            follow_up_hint=_SNAPSHOT_RECHECK_HINT,
        )

    if effect in {"suspected_noop", "unverifiable", "partial"}:
        return ActionVerification(
            state=VerificationState.UNVERIFIED,
            reason=f"Driver reported '{effect}' via route '{route}' for '{action}'.",
            effect=effect,
            route=route,
            delivery_mode=delivery_mode,
            committed=committed,
            observed_value=safe_obs,
            expected_value=safe_exp,
            follow_up_hint=_SNAPSHOT_RECHECK_HINT,
        )

    if committed in {"not_committed", "unproven"}:
        return ActionVerification(
            state=VerificationState.UNVERIFIED,
            reason=f"Target application edit commit state is '{committed}' for '{action}'.",
            effect=effect,
            route=route,
            delivery_mode=delivery_mode,
            committed=committed,
            observed_value=safe_obs,
            expected_value=safe_exp,
            follow_up_hint=_SNAPSHOT_RECHECK_HINT,
        )

    # 3. 合成键鼠或剪贴板通道若缺乏独立读回/窗口变化证据，不得宣称 verified
    if route in _UNVERIFIED_ROUTES and not has_evidence and committed != "committed":
        return ActionVerification(
            state=VerificationState.UNVERIFIED,
            reason=f"Action '{action}' dispatched via '{route}' without independent post-action readback.",
            effect=effect,
            route=route,
            delivery_mode=delivery_mode,
            committed=committed,
            observed_value=safe_obs,
            expected_value=safe_exp,
            follow_up_hint=_SNAPSHOT_RECHECK_HINT,
        )

    # 4. 满足独立确认条件：返回 verified
    if effect == "confirmed" or committed == "committed" or has_evidence:
        return ActionVerification(
            state=VerificationState.VERIFIED,
            reason=f"Verified '{action}' via '{route}' (effect={effect}, committed={committed or 'n/a'}).",
            effect=effect,
            route=route,
            delivery_mode=delivery_mode,
            committed=committed,
            observed_value=safe_obs,
            expected_value=safe_exp,
            follow_up_hint=None,
        )

    return ActionVerification(
        state=VerificationState.UNVERIFIED,
        reason=f"Unverified '{action}' outcome (effect={effect}, route={route}).",
        effect=effect,
        route=route,
        delivery_mode=delivery_mode,
        committed=committed,
        observed_value=safe_obs,
        expected_value=safe_exp,
        follow_up_hint=_SNAPSHOT_RECHECK_HINT,
    )


__all__ = ["normalize_action_verification"]
