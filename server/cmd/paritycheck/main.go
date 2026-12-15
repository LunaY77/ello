// Command paritycheck enforces Ello's mechanical anti-shortcut gates:
//  1. 100% coverage of docs/openapi.json METHOD+path in server/docs/parity-manifest.json
//  2. Zero stub/placeholder markers in server/ and cli/ production Go files
//  3. Zero server/ or heavy backend dependencies in cli/go.mod
//  4. Zero /internal/ route leakage in server/docs/poc-openapi.json
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type parityManifest struct {
	SchemaVersion string       `json:"schema_version"`
	Items         []parityItem `json:"items"`
}

type parityItem struct {
	ID            string   `json:"id"`
	Category      string   `json:"category"`
	Wave          string   `json:"wave"`
	Method        string   `json:"method,omitempty"`
	Path          string   `json:"path,omitempty"`
	PythonSources []string `json:"python_sources"`
	Status        string   `json:"status"`
	TestRefs      []string `json:"test_refs"`
}

type openAPIDoc struct {
	OpenAPI string                            `json:"openapi"`
	Paths   map[string]map[string]interface{} `json:"paths"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "paritycheck FAILED: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("paritycheck PASSED: OpenAPI coverage, zero-stub scan, cli/go.mod isolation, and poc-openapi leak check all green.")
}

func run() error {
	repoRoot, err := findRepoRoot()
	if err != nil {
		return err
	}
	if err := checkManifestAgainstOpenAPI(repoRoot); err != nil {
		return err
	}
	if err := checkChecklistWording(repoRoot); err != nil {
		return err
	}
	if err := checkNoStubs(repoRoot); err != nil {
		return err
	}
	if err := checkCLIGoModIsolation(repoRoot); err != nil {
		return err
	}
	if err := checkPocOpenAPINoInternalLeak(repoRoot); err != nil {
		return err
	}
	return nil
}

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.work")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("could not locate repository root containing go.work")
		}
		dir = parent
	}
}

func checkManifestAgainstOpenAPI(repoRoot string) error {
	openapiRaw, err := os.ReadFile(filepath.Join(repoRoot, "docs", "openapi.json"))
	if err != nil {
		return fmt.Errorf("read docs/openapi.json: %w", err)
	}
	var spec openAPIDoc
	if err := json.Unmarshal(openapiRaw, &spec); err != nil {
		return fmt.Errorf("parse docs/openapi.json: %w", err)
	}

	httpMethods := map[string]struct{}{
		"get": {}, "post": {}, "put": {}, "patch": {}, "delete": {}, "options": {}, "head": {},
	}
	expectedOps := make(map[string]struct{}, 256)
	for routePath, ops := range spec.Paths {
		for m := range ops {
			lower := strings.ToLower(m)
			if _, ok := httpMethods[lower]; !ok {
				continue
			}
			key := strings.ToUpper(lower) + " " + routePath
			expectedOps[key] = struct{}{}
		}
	}
	if len(expectedOps) == 0 {
		return errors.New("docs/openapi.json contains zero HTTP operations")
	}

	manifestRaw, err := os.ReadFile(filepath.Join(repoRoot, "server", "docs", "parity-manifest.json"))
	if err != nil {
		return fmt.Errorf("read parity-manifest.json: %w", err)
	}
	var manifest parityManifest
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		return fmt.Errorf("parse parity-manifest.json: %w", err)
	}

	seenIDs := make(map[string]struct{}, len(manifest.Items))
	manifestPublicOps := make(map[string]struct{}, len(expectedOps))
	validStatuses := map[string]struct{}{
		"pending": {}, "in-progress": {}, "parity-verified": {},
	}

	for _, it := range manifest.Items {
		if err := validateManifestItem(repoRoot, it, seenIDs, validStatuses, manifestPublicOps); err != nil {
			return err
		}
	}

	var missing []string
	for op := range expectedOps {
		if _, ok := manifestPublicOps[op]; !ok {
			missing = append(missing, op)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("parity-manifest.json is missing %d OpenAPI operations (first: %s)", len(missing), missing[0])
	}
	return nil
}

func validateManifestItem(
	repoRoot string,
	it parityItem,
	seenIDs map[string]struct{},
	validStatuses map[string]struct{},
	manifestPublicOps map[string]struct{},
) error {
	if strings.TrimSpace(it.ID) == "" {
		return errors.New("parity-manifest.json contains an item with empty id")
	}
	if _, dup := seenIDs[it.ID]; dup {
		return fmt.Errorf("duplicate item id in parity-manifest.json: %s", it.ID)
	}
	seenIDs[it.ID] = struct{}{}

	if strings.TrimSpace(it.Category) == "" || strings.TrimSpace(it.Wave) == "" {
		return fmt.Errorf("item %s missing category or wave", it.ID)
	}
	if _, ok := validStatuses[it.Status]; !ok {
		return fmt.Errorf("item %s has invalid status %q", it.ID, it.Status)
	}
	if it.Status == "parity-verified" && len(it.TestRefs) == 0 {
		return fmt.Errorf("item %s is marked parity-verified without test_refs", it.ID)
	}
	if len(it.PythonSources) == 0 {
		return fmt.Errorf("item %s must list at least one python_sources entry", it.ID)
	}
	for _, src := range it.PythonSources {
		if _, err := os.Stat(filepath.Join(repoRoot, filepath.FromSlash(src))); err != nil {
			return fmt.Errorf("item %s references missing python source %q", it.ID, src)
		}
	}
	if it.Category == "http_public" {
		key := strings.ToUpper(it.Method) + " " + it.Path
		if _, dup := manifestPublicOps[key]; dup {
			return fmt.Errorf("duplicate http_public operation in parity-manifest.json: %s", key)
		}
		manifestPublicOps[key] = struct{}{}
	}
	return nil
}

func checkChecklistWording(repoRoot string) error {
	raw, err := os.ReadFile(filepath.Join(repoRoot, "server", "docs", "PARITY_CHECKLIST.md"))
	if err != nil {
		return fmt.Errorf("read PARITY_CHECKLIST.md: %w", err)
	}
	text := string(raw)
	for _, banned := range []string{"台账", "总账", "核账"} {
		if strings.Contains(text, banned) {
			return fmt.Errorf("PARITY_CHECKLIST.md contains disallowed wording %q", banned)
		}
	}
	return nil
}

func checkNoStubs(repoRoot string) error {
	// Split tokens so paritycheck itself does not trigger its own scanner.
	// Use word boundaries for short tags so identifiers like PrefixMessage do not false-positive.
	bannedPatterns := []*regexp.Regexp{
		regexp.MustCompile(`(?i)\b` + "TO" + `DO\b`),
		regexp.MustCompile(`(?i)\b` + "FIX" + `ME\b`),
		regexp.MustCompile(`(?i)not ` + `implemented`),
		regexp.MustCompile(`\bErrNot` + `Implemented\b`),
		regexp.MustCompile(`(?i)panic\("` + `implement`),
	}
	for _, sub := range []string{"server", "cli"} {
		if err := scanDirForStubs(repoRoot, filepath.Join(repoRoot, sub), bannedPatterns); err != nil {
			return err
		}
	}
	return nil
}

func scanDirForStubs(repoRoot, root string, patterns []*regexp.Regexp) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if shouldSkipStubDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		return checkFileForStubs(repoRoot, path, patterns)
	})
}

func shouldSkipStubDir(name string) bool {
	return name == ".git" || name == "vendor" || name == "docs"
}

func checkFileForStubs(repoRoot, path string, patterns []*regexp.Regexp) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	content := string(raw)
	if isGeneratedGoFile(content) {
		return nil
	}
	for _, re := range patterns {
		if match := re.FindString(content); match != "" {
			rel, _ := filepath.Rel(repoRoot, path)
			return fmt.Errorf("forbidden stub/placeholder marker %q found in %s", match, filepath.ToSlash(rel))
		}
	}
	return nil
}

func isGeneratedGoFile(content string) bool {
	head := content
	if len(head) > 256 {
		head = head[:256]
	}
	return strings.Contains(head, "Code generated") && strings.Contains(head, "DO NOT EDIT")
}

func checkCLIGoModIsolation(repoRoot string) error {
	raw, err := os.ReadFile(filepath.Join(repoRoot, "cli", "go.mod"))
	if err != nil {
		return fmt.Errorf("read cli/go.mod: %w", err)
	}
	text := string(raw)
	forbidden := []string{
		"github.com/LunaY77/ello/server",
		"github.com/cloudwego/hertz",
		"github.com/cloudwego/eino",
		"github.com/cloudwego/cwgo",
		"gorm.io/",
		"github.com/ncruces/go-sqlite3",
		"github.com/openai/openai-go",
		"github.com/anthropics/anthropic-sdk-go",
		"google.golang.org/genai",
	}
	for _, dep := range forbidden {
		if strings.Contains(text, dep) {
			return fmt.Errorf("cli/go.mod violates isolation boundary by referencing %q", dep)
		}
	}
	return nil
}

func checkPocOpenAPINoInternalLeak(repoRoot string) error {
	raw, err := os.ReadFile(filepath.Join(repoRoot, "server", "docs", "poc-openapi.json"))
	if err != nil {
		return fmt.Errorf("read server/docs/poc-openapi.json: %w", err)
	}
	var spec openAPIDoc
	if err := json.Unmarshal(raw, &spec); err != nil {
		return fmt.Errorf("parse server/docs/poc-openapi.json: %w", err)
	}
	if !strings.HasPrefix(spec.OpenAPI, "3.") {
		return fmt.Errorf("server/docs/poc-openapi.json has invalid openapi version %q", spec.OpenAPI)
	}
	if len(spec.Paths) == 0 {
		return errors.New("server/docs/poc-openapi.json contains zero paths")
	}
	for p := range spec.Paths {
		if strings.Contains(p, "/internal/") {
			return fmt.Errorf("internal path leaked into server/docs/poc-openapi.json: %s", p)
		}
	}
	return nil
}
