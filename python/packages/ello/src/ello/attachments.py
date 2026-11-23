"""按本地时间和安全文件名把附件写入收件目录。"""

import re
from pathlib import Path


def save_attachment(home: Path, stamp: str, name: str, raw: bytes) -> tuple[str, str]:
    name = re.sub(r"[/\\\x00-\x1f\x7f]", "", name)[:100] or "file"
    while len(name.encode()) > 220:
        name = name[:-1]
    directory = home / "workspace/inbox"
    candidate = directory / f"{stamp}-{name}"
    n = 0
    while True:
        try:
            with candidate.open("xb") as f:
                f.write(raw)
            return str(candidate.relative_to(home)), name
        except FileExistsError:
            n += 1
            candidate = directory / f"{stamp}-{Path(name).stem}-{n}{Path(name).suffix}"
