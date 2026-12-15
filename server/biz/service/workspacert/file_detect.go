package workspacert

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"path"
	"strings"
	"unicode/utf8"
)

const binaryControlRatioThreshold = 0.30

var filenameLanguageMap = map[string]string{
	"dockerfile":     "dockerfile",
	"makefile":       "makefile",
	"gnumakefile":    "makefile",
	"cmakelists.txt": "cmake",
	"justfile":       "just",
	"gemfile":        "ruby",
	"rakefile":       "ruby",
	"podfile":        "ruby",
	"vagrantfile":    "ruby",
	"jenkinsfile":    "groovy",
	"procfile":       "procfile",
	".gitignore":     "gitignore",
	".dockerignore":  "dockerignore",
	".editorconfig":  "ini",
	".env":           "dotenv",
	".bashrc":        "shell",
	".zshrc":         "shell",
	".profile":       "shell",
	"cargo.lock":     "toml",
	"uv.lock":        "toml",
}

var extensionLanguageMap = map[string]string{
	".py":      "python",
	".pyi":     "python",
	".pyw":     "python",
	".ts":      "typescript",
	".mts":     "typescript",
	".cts":     "typescript",
	".tsx":     "tsx",
	".js":      "javascript",
	".mjs":     "javascript",
	".cjs":     "javascript",
	".jsx":     "jsx",
	".rs":      "rust",
	".go":      "go",
	".java":    "java",
	".kt":      "kotlin",
	".kts":     "kotlin",
	".swift":   "swift",
	".c":       "c",
	".h":       "c",
	".cc":      "cpp",
	".cpp":     "cpp",
	".cxx":     "cpp",
	".hpp":     "cpp",
	".hh":      "cpp",
	".cs":      "csharp",
	".rb":      "ruby",
	".php":     "php",
	".html":    "html",
	".htm":     "html",
	".css":     "css",
	".scss":    "scss",
	".sass":    "sass",
	".less":    "less",
	".json":    "json",
	".jsonc":   "jsonc",
	".jsonl":   "jsonl",
	".yaml":    "yaml",
	".yml":     "yaml",
	".toml":    "toml",
	".xml":     "xml",
	".svg":     "xml",
	".sql":     "sql",
	".graphql": "graphql",
	".gql":     "graphql",
	".md":      "markdown",
	".mdx":     "mdx",
	".rst":     "rst",
	".txt":     "plaintext",
	".sh":      "shell",
	".bash":    "shell",
	".zsh":     "shell",
	".fish":    "fish",
	".ps1":     "powershell",
	".bat":     "batch",
	".cmd":     "batch",
	".ini":     "ini",
	".cfg":     "ini",
	".conf":    "ini",
	".env":     "dotenv",
	".proto":   "protobuf",
	".tf":      "terraform",
	".tfvars":  "terraform",
	".hcl":     "hcl",
	".vue":     "vue",
	".svelte":  "svelte",
	".astro":   "astro",
	".zig":     "zig",
	".ex":      "elixir",
	".exs":     "elixir",
	".erl":     "erlang",
	".hs":      "haskell",
	".lua":     "lua",
	".r":       "r",
	".scala":   "scala",
	".dart":    "dart",
	".pl":      "perl",
	".pm":      "perl",
	".clj":     "clojure",
	".cljs":    "clojure",
	".ml":      "ocaml",
	".mli":     "ocaml",
	".nim":     "nim",
	".nix":     "nix",
	".csv":     "csv",
	".tsv":     "tsv",
	".diff":    "diff",
	".patch":   "diff",
}

// ComputeETag computes Ello's strong file ETag: first 16 hex chars of SHA-256.
func ComputeETag(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

// HashReaderETag streams r into SHA-256 and returns the 16-char strong ETag.
func HashReaderETag(r io.Reader) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)[:8]), nil
}

// IsBinarySample sniffs whether sample represents binary data based on NUL
// bytes, incremental UTF-8 validity, and disallowed ASCII control byte ratio.
func IsBinarySample(sample []byte, isPartial bool) bool {
	if len(sample) == 0 {
		return false
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return true
	}
	if !isValidUTF8Sample(sample, isPartial) {
		return true
	}
	controlCount := 0
	for _, b := range sample {
		if (b < 32 && !isAllowedControlByte(b)) || b == 127 {
			controlCount++
		}
	}
	return float64(controlCount)/float64(len(sample)) > binaryControlRatioThreshold
}

func isAllowedControlByte(b byte) bool {
	switch b {
	case 8, 9, 10, 12, 13, 27:
		return true
	default:
		return false
	}
}

func isValidUTF8Sample(sample []byte, isPartial bool) bool {
	if utf8.Valid(sample) {
		return true
	}
	if !isPartial {
		return false
	}
	// A truncated 8KB prefix may split a multi-byte UTF-8 rune at the tail
	// (at most 3 trailing bytes of an incomplete rune).
	trimMax := min(3, len(sample))
	for trim := 1; trim <= trimMax; trim++ {
		prefix := sample[:len(sample)-trim]
		tail := sample[len(sample)-trim:]
		if utf8.Valid(prefix) && !utf8.FullRune(tail) && isValidUTF8RunePrefix(tail) {
			return true
		}
	}
	return false
}

func isValidUTF8RunePrefix(tail []byte) bool {
	if len(tail) == 0 {
		return false
	}
	lead := tail[0]
	var expected int
	switch {
	case lead >= 0xC2 && lead <= 0xDF:
		expected = 2
	case lead >= 0xE0 && lead <= 0xEF:
		expected = 3
	case lead >= 0xF0 && lead <= 0xF4:
		expected = 4
	default:
		return false
	}
	if len(tail) >= expected {
		return false
	}
	for _, b := range tail[1:] {
		if b < 0x80 || b > 0xBF {
			return false
		}
	}
	return true
}

// DetectLanguage infers an open language identifier from relPath (aligned 1:1
// with legacy file_detect.py).
func DetectLanguage(relPath string, isBinary bool) string {
	if isBinary {
		return "binary"
	}
	base := path.Base(strings.ReplaceAll(relPath, `\`, "/"))
	lower := strings.ToLower(base)
	if lang, ok := filenameLanguageMap[lower]; ok {
		return lang
	}
	if strings.HasPrefix(lower, ".env.") {
		return "dotenv"
	}
	if strings.HasPrefix(lower, "dockerfile.") {
		return "dockerfile"
	}
	ext := path.Ext(lower)
	if lang, ok := extensionLanguageMap[ext]; ok {
		return lang
	}
	if len(ext) > 1 && len(ext) <= 12 && isASCIIAlnum(ext[1:]) {
		return ext[1:]
	}
	return "plaintext"
}

func isASCIIAlnum(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if !ok {
			return false
		}
	}
	return len(s) > 0
}
