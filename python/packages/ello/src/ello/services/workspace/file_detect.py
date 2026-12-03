# pyright: strict
"""工作区文件语言推断、二进制嗅探与强 ETag 哈希原语。"""

from __future__ import annotations

import codecs
import hashlib
from pathlib import Path

BINARY_SNIFF_BYTES = 8192
_BINARY_CONTROL_RATIO_THRESHOLD = 0.30
_HASH_CHUNK_BYTES = 64 * 1024
_ALLOWED_CONTROL_BYTES: frozenset[int] = frozenset({8, 9, 10, 12, 13, 27})

_FILENAME_LANGUAGE_MAP: dict[str, str] = {
    "dockerfile": "dockerfile",
    "makefile": "makefile",
    "gnumakefile": "makefile",
    "cmakelists.txt": "cmake",
    "justfile": "just",
    "gemfile": "ruby",
    "rakefile": "ruby",
    "podfile": "ruby",
    "vagrantfile": "ruby",
    "jenkinsfile": "groovy",
    "procfile": "procfile",
    ".gitignore": "gitignore",
    ".dockerignore": "dockerignore",
    ".editorconfig": "ini",
    ".env": "dotenv",
    ".bashrc": "shell",
    ".zshrc": "shell",
    ".profile": "shell",
    "cargo.lock": "toml",
    "uv.lock": "toml",
}

_EXTENSION_LANGUAGE_MAP: dict[str, str] = {
    ".py": "python",
    ".pyi": "python",
    ".pyw": "python",
    ".ts": "typescript",
    ".mts": "typescript",
    ".cts": "typescript",
    ".tsx": "tsx",
    ".js": "javascript",
    ".mjs": "javascript",
    ".cjs": "javascript",
    ".jsx": "jsx",
    ".rs": "rust",
    ".go": "go",
    ".java": "java",
    ".kt": "kotlin",
    ".kts": "kotlin",
    ".swift": "swift",
    ".c": "c",
    ".h": "c",
    ".cc": "cpp",
    ".cpp": "cpp",
    ".cxx": "cpp",
    ".hpp": "cpp",
    ".hh": "cpp",
    ".cs": "csharp",
    ".rb": "ruby",
    ".php": "php",
    ".html": "html",
    ".htm": "html",
    ".css": "css",
    ".scss": "scss",
    ".sass": "sass",
    ".less": "less",
    ".json": "json",
    ".jsonc": "jsonc",
    ".jsonl": "jsonl",
    ".yaml": "yaml",
    ".yml": "yaml",
    ".toml": "toml",
    ".xml": "xml",
    ".svg": "xml",
    ".sql": "sql",
    ".graphql": "graphql",
    ".gql": "graphql",
    ".md": "markdown",
    ".mdx": "mdx",
    ".rst": "rst",
    ".txt": "plaintext",
    ".sh": "shell",
    ".bash": "shell",
    ".zsh": "shell",
    ".fish": "fish",
    ".ps1": "powershell",
    ".bat": "batch",
    ".cmd": "batch",
    ".ini": "ini",
    ".cfg": "ini",
    ".conf": "ini",
    ".env": "dotenv",
    ".proto": "protobuf",
    ".tf": "terraform",
    ".tfvars": "terraform",
    ".hcl": "hcl",
    ".vue": "vue",
    ".svelte": "svelte",
    ".astro": "astro",
    ".zig": "zig",
    ".ex": "elixir",
    ".exs": "elixir",
    ".erl": "erlang",
    ".hs": "haskell",
    ".lua": "lua",
    ".r": "r",
    ".scala": "scala",
    ".dart": "dart",
    ".pl": "perl",
    ".pm": "perl",
    ".clj": "clojure",
    ".cljs": "clojure",
    ".ml": "ocaml",
    ".mli": "ocaml",
    ".nim": "nim",
    ".nix": "nix",
    ".csv": "csv",
    ".tsv": "tsv",
    ".diff": "diff",
    ".patch": "diff",
}


def compute_etag(raw_bytes: bytes) -> str:
    """计算文件强 ETag：`sha256(bytes)[:16]`。"""
    return hashlib.sha256(raw_bytes).hexdigest()[:16]


def hash_file_streaming(path: Path) -> str:
    """分块流式计算文件强 ETag。"""
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        while chunk := handle.read(_HASH_CHUNK_BYTES):
            digest.update(chunk)
    return digest.hexdigest()[:16]


def is_binary_sample(sample: bytes, *, is_partial: bool = False) -> bool:
    """基于 NUL 字节、UTF-8 合法性与控制字节比例判断内容是否为二进制。"""
    if not sample:
        return False
    if b"\x00" in sample:
        return True
    decoder = codecs.getincrementaldecoder("utf-8")()
    try:
        decoder.decode(sample, final=not is_partial)
    except UnicodeDecodeError:
        return True

    control_count = sum(1 for byte in sample if (byte < 32 and byte not in _ALLOWED_CONTROL_BYTES) or byte == 127)
    return (control_count / len(sample)) > _BINARY_CONTROL_RATIO_THRESHOLD


def detect_language(rel_path: str, *, is_binary: bool = False) -> str:
    """根据文件名与扩展名推断开放语言标识符（纯 string，不限制为窄枚举）。"""
    if is_binary:
        return "binary"
    basename = rel_path.rsplit("/", 1)[-1]
    lower_name = basename.lower()
    if lower_name in _FILENAME_LANGUAGE_MAP:
        return _FILENAME_LANGUAGE_MAP[lower_name]
    if lower_name.startswith(".env."):
        return "dotenv"
    if lower_name.startswith("dockerfile."):
        return "dockerfile"

    suffix = Path(lower_name).suffix
    if suffix in _EXTENSION_LANGUAGE_MAP:
        return _EXTENSION_LANGUAGE_MAP[suffix]
    if suffix and len(suffix) <= 12 and suffix[1:].isalnum():
        return suffix[1:]
    return "plaintext"


__all__ = [
    "BINARY_SNIFF_BYTES",
    "compute_etag",
    "detect_language",
    "hash_file_streaming",
    "is_binary_sample",
]
