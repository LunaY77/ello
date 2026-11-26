"""glob 工具：按 glob 模式查找文件。"""

from pathlib import Path

from pydantic import BaseModel, Field

from ..base import Tool, ToolContext, ToolDisplay
from ._fs import display_arg, display_path
from ._ripgrep import EXCLUDE_VCS, run_rg, search_root, stderr_note

GLOB_LIMIT = 100


class GlobArgs(BaseModel):
    """glob 参数。"""

    pattern: str = Field(description="Glob pattern, e.g. `**/*.py` or `src/**/test_*.ts`")
    path: str | None = Field(default=None, description="Directory to search; defaults to the working directory")


class GlobOutput(BaseModel):
    """匹配的路径，最近修改的在前；`total > len(paths)` 表示已截断。"""

    paths: list[str]
    total: int
    warning: str | None = None


class GlobTool(Tool[GlobArgs, GlobOutput]):
    """按 glob 模式查找文件。"""

    name = "glob"
    description = (
        "Find files by glob pattern, most recently modified first. Respects .gitignore, includes hidden files. "
        "A pattern without `/` matches file names at any depth. Returns at most 100 paths."
    )
    args_type = GlobArgs
    output_type = GlobOutput
    read_only = True
    concurrent_safe = True

    async def call(self, args: GlobArgs, ctx: ToolContext) -> GlobOutput:
        """用 `rg --files` 列出匹配的文件，最多保留 GLOB_LIMIT 条。"""
        env = ctx.env
        root = await search_root(env, args.path, directory=True)
        paths: list[str] = []
        total = 0

        def collect(line: str) -> None:
            nonlocal total
            total += 1
            if len(paths) < GLOB_LIMIT:
                paths.append(display_path(root.absolute(line), env.cwd))

        result = await run_rg(
            env,
            root,
            ["--files", "--hidden", "--no-require-git", "--sortr=modified", "--glob", args.pattern, *EXCLUDE_VCS],
            collect,
        )
        warning = stderr_note(result, bool(total))
        return GlobOutput(paths=paths, total=total, warning=warning)

    def to_content(self, output: GlobOutput) -> str:
        """每行一个路径；截断或部分失败时追加提示。"""
        if not output.total:
            return "No files found"
        lines = list(output.paths)
        if output.warning:
            lines.append(output.warning)
        if output.total > len(output.paths):
            lines.append(f"[Showing {len(output.paths)} of {output.total} files. Use a more specific pattern or path.]")
        return "\n".join(lines)

    def display(self, args: GlobArgs, cwd: Path | None) -> ToolDisplay:
        """模式，以及非默认的搜索目录。"""
        summary = args.pattern if args.path is None else f"{args.pattern} in {display_arg(args.path, cwd)}"
        return ToolDisplay(title="Glob", summary=summary)

    def result_summary(self, output: GlobOutput) -> str:
        """匹配的文件数。"""
        return f"{output.total} files"
