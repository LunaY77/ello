"""后台 bash 输出的模型文本：bash 的完成内容与 bash_output 共用。"""

from ello_server.environment import ProcessOutput

MAX_OUTPUT_CHARS = 30_000


def new_output(output: ProcessOutput) -> str:
    """新输出的最后 MAX_OUTPUT_CHARS 个字符；有省略时以一行省略标记开头，省略数含缓冲已丢弃的部分。"""
    kept = output.text[-MAX_OUTPUT_CHARS:]
    omitted = output.dropped + len(output.text) - len(kept)
    return f"[... {omitted} characters omitted ...]\n{kept}" if omitted else kept


def shell_content(text: str, exit_code: int | None) -> str:
    """新输出（为空时为 `(no new output)`）加状态行 `[running]` 或 `[exit code: N]`。"""
    status = "[running]" if exit_code is None else f"[exit code: {exit_code}]"
    body = text.rstrip("\n") or "(no new output)"
    return f"{body}\n{status}"
