"""后台 bash 输出的模型文本：bash 的完成内容与 bash_output 共用。"""

from ello_agent.environment import ProcessOutput

MAX_OUTPUT_CHARS = 30_000


def new_output(output: ProcessOutput) -> str:
    """新输出的最后 MAX_OUTPUT_CHARS 个字符；有省略时以一行省略标记开头，省略数含缓冲已丢弃的部分。"""
    kept = output.text[-MAX_OUTPUT_CHARS:]
    omitted = output.dropped + len(output.text) - len(kept)
    return f"[... {omitted} characters omitted ...]\n{kept}" if omitted else kept


def shell_content(text: str, exit_code: int | None) -> str:
    """bash_output 的文本：新输出（为空时为 `(no new output)`）加状态行 `[running]` 或 `[exit code: N]`。"""
    status = "[running]" if exit_code is None else _exit_line(exit_code)
    body = text.rstrip("\r\n") or "(no new output)"
    return f"{body}\n{status}"


def completion_content(output: ProcessOutput) -> str:
    """bash 任务的完成内容：进程结束后读到的未读输出加 `[exit code: N]`；输出已被 bash_output 读完时只有退出码行。"""
    if output.exit_code is None:
        raise RuntimeError("Process output missing exit code on completion")
    text, status = new_output(output).rstrip("\r\n"), _exit_line(output.exit_code)
    return f"{text}\n{status}" if text else status


def _exit_line(exit_code: int) -> str:
    return f"[exit code: {exit_code}]"
