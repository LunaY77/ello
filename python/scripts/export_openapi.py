"""导出控制面 FastAPI OpenAPI 3.1 Schema 到 docs/openapi.json。"""

import json
from pathlib import Path

from ello.main import create_openapi_app

ROOT = Path(__file__).resolve().parents[2]
OUTPUT = ROOT / "docs" / "openapi.json"


def main() -> None:
    """生成并写入确定性格式的 OpenAPI 3.1 JSON 文档。"""
    app = create_openapi_app()
    schema = app.openapi()
    OUTPUT.parent.mkdir(parents=True, exist_ok=True)
    OUTPUT.write_text(
        json.dumps(schema, indent=2, sort_keys=True, ensure_ascii=False) + "\n",
        encoding="utf-8",
        newline="\n",
    )
    print(f"Exported OpenAPI {schema.get('openapi', '')} schema to {OUTPUT}")


if __name__ == "__main__":
    main()
