"""Compaction checkpoint：摘要、保留原文的起点和文件清单，以及它在请求视图中的文本。"""

from dataclasses import dataclass, field

from ello_agent.messages import UsageTotals

SUMMARY_PREAMBLE = (
    "This session continues from an earlier conversation. The earlier history was compacted into the summary "
    "below; the messages after it are the recent history, verbatim."
)


@dataclass(frozen=True)
class Checkpoint:
    """一次 compaction 的结果；`history[:first_kept]` 由摘要代替。

    `summary` 是模型摘要，不含文件清单；文件清单由代码生成，逐次继承。
    """

    summary: str
    first_kept: int
    read_files: tuple[str, ...]
    modified_files: tuple[str, ...]
    tokens_before: int
    usage: UsageTotals = field(default_factory=UsageTotals)  # 生成本 checkpoint 的摘要请求的用量
    first_kept_node_id: str | None = None  # DAG v4 节点锚点，用于跨 Rewind/Fork 精确重建水位
    git_head_sha: str | None = None  # 压缩时刻的 git HEAD 短哈希，供可回滚锚定
    ledger_snapshot: str | None = None  # 压缩时刻确定性 WorkingLedger 渲染快照

    def render(self) -> str:
        """视图中代替早期历史的文本：前言、摘要、确定性 WorkingLedger（或 `## Files` 清单）。"""
        sections = [SUMMARY_PREAMBLE, self.summary]
        if self.ledger_snapshot:
            sections.append(self.ledger_snapshot)
        elif self.read_files or self.modified_files:
            lines = ["## Files"]
            if self.read_files:
                lines += ["Read:", *(f"- {path}" for path in self.read_files)]
            if self.modified_files:
                lines += ["Modified:", *(f"- {path}" for path in self.modified_files)]
            sections.append("\n".join(lines))
        return "\n\n".join(sections)
