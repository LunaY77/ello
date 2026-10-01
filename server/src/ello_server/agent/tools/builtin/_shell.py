"""后台 bash 输出的模型文本：bash 的完成内容与 bash_output 共用。"""

from ello_server.environment import ProcessOutput

MAX_OUTPUT_CHARS = 30_000


def new_output(output: ProcessOutput) -> str:
    """新输出的最后 MAX_OUTPUT_CHARS 个字符；有省略时以一行省略标记开头，省略数含缓冲已丢弃的部分。"""
    kept = output.text[-MAX_OUTPUT_CHARS:]
    omitted = output.dropped + len(output.text) - len(kept)
    return f"[... {omitted} characters omitted ...]\n{kept}" if omitted else kept


def shell_content(text: str, exit_code: int | None) -> str:
    """bash_output 的文本：新输出（为空时为 `(no new output)`）加状态行 `[running]` 或 `[exit code: N]`。"""
    status = "[running]" if exit_code is None else _exit_line(exit_code)
    body = text.rstrip("\n") or "(no new output)"
    return f"{body}\n{status}"


def completion_content(output: ProcessOutput, exit_code: int) -> str:
    """bash 任务的完成内容：未读输出加 `[exit code: N]`；输出已被 bash_output 读完时只有退出码行。"""
    text = new_output(output).rstrip("\n")
    return f"{text}\n{_exit_line(exit_code)}" if text else _exit_line(exit_code)


def _exit_line(exit_code: int) -> str:
    return f"[exit code: {exit_code}]"
