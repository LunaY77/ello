// Command skillgen compiles Ello's single hand-authored skill source tree
// (`skills-src/**`) into deterministic generated artifacts and verifies zero
// drift across repository stubs, embedded CLI skill data, server bundled
// stubs, released digest manifests, and the embedded OpenAPI archive.
//
// Usage:
//
//	go run ./tools/skillgen --check   # default: exit non-zero on any drift
//	go run ./tools/skillgen --write   # regenerate all derived artifacts
package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	sharedIncludeDirective = "<!-- include: _shared/cli-resolution.md -->"
	sharedBlockRelPath     = "skills-src/stubs/_shared/cli-resolution.md"
	releasedDigestsRelPath = "resources/skills/released-digests.json"
	bundleArchiveRelPath   = "cli/internal/skillsdata/bundle.json.gz"
	openAPIRelPath         = "docs/openapi.json"
	openAPIGzRelPath       = "cli/internal/schemadata/openapi.json.gz"
)

var canonicalTopics = []string{"ello", "ello-help"}

// releasedDigestsManifest matches resources/skills/released-digests.json.
type releasedDigestsManifest struct {
	SchemaVersion int                 `json:"schema_version"`
	Skills        map[string][]string `json:"skills"`
}

// bundleReference stores one on-demand reference manual inside bundle.json.gz.
type bundleReference struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Content string `json:"content"`
}

// bundleTopic stores one offline skill topic inside bundle.json.gz.
type bundleTopic struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Stub        string            `json:"stub"`
	StubSHA256  string            `json:"stub_sha256"`
	Guide       string            `json:"guide"`
	References  []bundleReference `json:"references"`
}

// skillBundle is the deterministic JSON payload stored in bundle.json.gz.
type skillBundle struct {
	SchemaVersion   int                 `json:"schema_version"`
	Topics          []bundleTopic       `json:"topics"`
	ReleasedDigests map[string][]string `json:"released_digests"`
}

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "skillgen FAILED:\n%v\n", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, _ io.Writer) error {
	fsFlags := flag.NewFlagSet("skillgen", flag.ContinueOnError)
	writeMode := fsFlags.Bool("write", false, "Regenerate derived skill artifacts in place")
	checkMode := fsFlags.Bool("check", false, "Verify all derived skill artifacts match skills-src with zero drift (default)")
	repoRootFlag := fsFlags.String("repo-root", "", "Repository root containing go.work (auto-detected if empty)")
	if err := fsFlags.Parse(args); err != nil {
		return err
	}
	if *writeMode && *checkMode {
		return errors.New("--write and --check are mutually exclusive")
	}

	repoRoot, err := resolveRepoRoot(*repoRootFlag)
	if err != nil {
		return err
	}

	if *writeMode {
		if err := generateAll(repoRoot); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(stdout, "skillgen --write completed successfully.")
		return nil
	}

	diffs, err := checkAll(repoRoot)
	if err != nil {
		return err
	}
	if len(diffs) > 0 {
		var sb strings.Builder
		for _, d := range diffs {
			_, _ = fmt.Fprintf(&sb, "  - %s\n", d)
		}
		return fmt.Errorf("%d artifact drift issue(s) detected (run 'cd cli && go run ./tools/skillgen --write'):\n%s", len(diffs), sb.String())
	}
	_, _ = fmt.Fprintln(stdout, "skillgen --check PASSED: all skill stubs, embedded bundle, server bundled stubs, released digests, and OpenAPI archive are in sync.")
	return nil
}

func resolveRepoRoot(explicit string) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		abs, err := filepath.Abs(explicit)
		if err != nil {
			return "", fmt.Errorf("resolve --repo-root: %w", err)
		}
		return abs, nil
	}
	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("getwd: %w", err)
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

type builtArtifacts struct {
	topics          []bundleTopic
	stubs           map[string][]byte // topic -> rendered SKILL.md bytes
	releasedJSON    []byte
	bundleGzipBytes []byte
}

func buildArtifacts(repoRoot string) (*builtArtifacts, error) {
	sharedBytes, err := readNormalizedLF(filepath.Join(repoRoot, filepath.FromSlash(sharedBlockRelPath)))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", sharedBlockRelPath, err)
	}
	sharedText := strings.TrimSpace(string(sharedBytes))
	if sharedText == "" {
		return nil, fmt.Errorf("%s must not be empty", sharedBlockRelPath)
	}

	existingManifest, err := loadExistingReleasedDigests(filepath.Join(repoRoot, filepath.FromSlash(releasedDigestsRelPath)))
	if err != nil {
		return nil, err
	}

	topics := make([]bundleTopic, 0, len(canonicalTopics))
	stubs := make(map[string][]byte, len(canonicalTopics))
	digestSets := make(map[string]map[string]struct{}, len(canonicalTopics))
	for skill, list := range existingManifest.Skills {
		set := make(map[string]struct{}, len(list)+1)
		for _, d := range list {
			clean := strings.ToLower(strings.TrimSpace(d))
			if clean != "" {
				set[clean] = struct{}{}
			}
		}
		digestSets[skill] = set
	}

	for _, topic := range canonicalTopics {
		stubSrcRel := fmt.Sprintf("skills-src/stubs/%s.md", topic)
		stubRaw, err := readNormalizedLF(filepath.Join(repoRoot, filepath.FromSlash(stubSrcRel)))
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", stubSrcRel, err)
		}
		renderedStub, err := renderStub(stubSrcRel, string(stubRaw), sharedText)
		if err != nil {
			return nil, err
		}
		stubBytes := []byte(renderedStub)
		stubDigest := sha256Hex(stubBytes)
		stubs[topic] = stubBytes

		if digestSets[topic] == nil {
			digestSets[topic] = make(map[string]struct{}, 1)
		}
		digestSets[topic][stubDigest] = struct{}{}

		guideRel := fmt.Sprintf("skills-src/guides/%s.md", topic)
		guideBytes, err := readNormalizedLF(filepath.Join(repoRoot, filepath.FromSlash(guideRel)))
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", guideRel, err)
		}

		refs, err := loadTopicReferences(repoRoot, topic)
		if err != nil {
			return nil, err
		}

		topics = append(topics, bundleTopic{
			Name:        topic,
			Description: parseFrontmatterDescription(renderedStub),
			Stub:        renderedStub,
			StubSHA256:  stubDigest,
			Guide:       string(guideBytes),
			References:  refs,
		})
	}

	finalSkills := make(map[string][]string, len(digestSets))
	for skill, set := range digestSets {
		list := make([]string, 0, len(set))
		for d := range set {
			list = append(list, d)
		}
		slices.Sort(list)
		finalSkills[skill] = list
	}
	manifest := releasedDigestsManifest{
		SchemaVersion: 1,
		Skills:        finalSkills,
	}
	releasedJSON, err := marshalPrettyJSON(manifest)
	if err != nil {
		return nil, fmt.Errorf("marshal released digests: %w", err)
	}

	bundle := skillBundle{
		SchemaVersion:   1,
		Topics:          topics,
		ReleasedDigests: finalSkills,
	}
	bundleJSON, err := marshalCompactJSON(bundle)
	if err != nil {
		return nil, fmt.Errorf("marshal skill bundle: %w", err)
	}
	bundleGz, err := deterministicGzip(bundleJSON)
	if err != nil {
		return nil, fmt.Errorf("gzip skill bundle: %w", err)
	}

	return &builtArtifacts{
		topics:          topics,
		stubs:           stubs,
		releasedJSON:    releasedJSON,
		bundleGzipBytes: bundleGz,
	}, nil
}

func renderStub(srcRel, stubTemplate, sharedText string) (string, error) {
	count := strings.Count(stubTemplate, sharedIncludeDirective)
	if count != 1 {
		return "", fmt.Errorf("%s must include %q exactly once (found %d)", srcRel, sharedIncludeDirective, count)
	}
	out := strings.Replace(stubTemplate, sharedIncludeDirective, sharedText, 1)
	out = strings.TrimRight(out, "\n") + "\n"
	return out, nil
}

func loadTopicReferences(repoRoot, topic string) ([]bundleReference, error) {
	refsDir := filepath.Join(repoRoot, "skills-src", "guides", topic, "references")
	entries, err := os.ReadDir(refsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []bundleReference{}, nil
		}
		return nil, fmt.Errorf("read references dir for %s: %w", topic, err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		names = append(names, e.Name())
	}
	slices.Sort(names)

	refs := make([]bundleReference, 0, len(names))
	for _, fileName := range names {
		data, err := readNormalizedLF(filepath.Join(refsDir, fileName))
		if err != nil {
			return nil, fmt.Errorf("read reference %s/%s: %w", topic, fileName, err)
		}
		refName := strings.TrimSuffix(fileName, ".md")
		refs = append(refs, bundleReference{
			Name:    refName,
			Path:    "references/" + fileName,
			Content: string(data),
		})
	}
	return refs, nil
}

func generateAll(repoRoot string) error {
	built, err := buildArtifacts(repoRoot)
	if err != nil {
		return err
	}

	// 1. Remove any stray static reference directories under skills/ and server bundled/.
	for _, staleDir := range []string{
		filepath.Join(repoRoot, "skills", "ello", "references"),
		filepath.Join(repoRoot, "server", "biz", "service", "session", "prompt", "bundled", "ello", "references"),
	} {
		if err := os.RemoveAll(staleDir); err != nil {
			return fmt.Errorf("remove stale references dir %s: %w", staleDir, err)
		}
	}

	// 2. Write generated stubs to skills/<topic>/SKILL.md and server/.../bundled/<topic>/SKILL.md.
	for _, topic := range canonicalTopics {
		stubBytes := built.stubs[topic]
		targets := []string{
			filepath.Join(repoRoot, "skills", topic, "SKILL.md"),
			filepath.Join(repoRoot, "server", "biz", "service", "session", "prompt", "bundled", topic, "SKILL.md"),
		}
		for _, target := range targets {
			if err := writeFileClean(target, stubBytes); err != nil {
				return err
			}
		}
	}

	// 3. Write embedded CLI bundle archive.
	if err := writeFileClean(filepath.Join(repoRoot, filepath.FromSlash(bundleArchiveRelPath)), built.bundleGzipBytes); err != nil {
		return err
	}

	// 4. Write append-only released digests manifest.
	if err := writeFileClean(filepath.Join(repoRoot, filepath.FromSlash(releasedDigestsRelPath)), built.releasedJSON); err != nil {
		return err
	}
	return nil
}

func checkAll(repoRoot string) ([]string, error) {
	built, err := buildArtifacts(repoRoot)
	if err != nil {
		return nil, err
	}

	var diffs []string

	// Expected exact file maps for skills/ and server/.../bundled/.
	expectedSkillsFiles := make(map[string][]byte, len(canonicalTopics))
	expectedBundledFiles := make(map[string][]byte, len(canonicalTopics))
	for _, topic := range canonicalTopics {
		expectedSkillsFiles[topic+"/SKILL.md"] = built.stubs[topic]
		expectedBundledFiles[topic+"/SKILL.md"] = built.stubs[topic]
	}

	diffs = append(diffs, compareDirExact(filepath.Join(repoRoot, "skills"), "skills", expectedSkillsFiles)...)
	diffs = append(diffs, compareDirExact(
		filepath.Join(repoRoot, "server", "biz", "service", "session", "prompt", "bundled"),
		"server/biz/service/session/prompt/bundled",
		expectedBundledFiles,
	)...)

	// Compare embedded CLI skillsdata bundle.
	if diff := compareFileExact(filepath.Join(repoRoot, filepath.FromSlash(bundleArchiveRelPath)), bundleArchiveRelPath, built.bundleGzipBytes); diff != "" {
		diffs = append(diffs, diff)
	}

	// Compare released-digests.json.
	if diff := compareFileExact(filepath.Join(repoRoot, filepath.FromSlash(releasedDigestsRelPath)), releasedDigestsRelPath, built.releasedJSON); diff != "" {
		diffs = append(diffs, diff)
	}

	// Verify cli/internal/schemadata/openapi.json.gz matches docs/openapi.json.
	if diff := checkEmbeddedOpenAPISync(repoRoot); diff != "" {
		diffs = append(diffs, diff)
	}

	slices.Sort(diffs)
	return diffs, nil
}

func checkEmbeddedOpenAPISync(repoRoot string) string {
	rawPath := filepath.Join(repoRoot, filepath.FromSlash(openAPIRelPath))
	gzPath := filepath.Join(repoRoot, filepath.FromSlash(openAPIGzRelPath))
	rawJSON, err := os.ReadFile(rawPath)
	if err != nil {
		return fmt.Sprintf("%s: unable to read (%v)", openAPIRelPath, err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, rawJSON); err != nil {
		return fmt.Sprintf("%s: invalid JSON (%v)", openAPIRelPath, err)
	}
	wantGz, err := deterministicGzip(compact.Bytes())
	if err != nil {
		return fmt.Sprintf("%s: gzip error (%v)", openAPIGzRelPath, err)
	}
	gotGz, err := os.ReadFile(gzPath)
	if err != nil {
		return fmt.Sprintf("%s: missing or unreadable (%v)", openAPIGzRelPath, err)
	}
	if !bytes.Equal(gotGz, wantGz) {
		return fmt.Sprintf("%s: drifted from %s (re-run bash server/script/gen_idl.sh)", openAPIGzRelPath, openAPIRelPath)
	}
	return ""
}

func compareDirExact(dirPath, displayRoot string, want map[string][]byte) []string {
	var diffs []string
	seen := make(map[string]bool, len(want))

	walkErr := filepath.WalkDir(dirPath, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, rErr := filepath.Rel(dirPath, p)
		if rErr != nil {
			return rErr
		}
		relSlash := filepath.ToSlash(rel)
		seen[relSlash] = true
		wantBytes, ok := want[relSlash]
		if !ok {
			diffs = append(diffs, fmt.Sprintf("%s/%s: unexpected stale artifact (must be removed)", displayRoot, relSlash))
			return nil
		}
		gotBytes, readErr := os.ReadFile(p)
		if readErr != nil {
			diffs = append(diffs, fmt.Sprintf("%s/%s: read error (%v)", displayRoot, relSlash, readErr))
			return nil
		}
		if !bytes.Equal(gotBytes, wantBytes) {
			diffs = append(diffs, fmt.Sprintf("%s/%s: content mismatch (got %d bytes, want %d bytes)", displayRoot, relSlash, len(gotBytes), len(wantBytes)))
		}
		return nil
	})
	if walkErr != nil {
		if errors.Is(walkErr, os.ErrNotExist) {
			for relSlash := range want {
				diffs = append(diffs, fmt.Sprintf("%s/%s: missing generated artifact", displayRoot, relSlash))
			}
			return diffs
		}
		return append(diffs, fmt.Sprintf("%s: walk error (%v)", displayRoot, walkErr))
	}

	for relSlash := range want {
		if !seen[relSlash] {
			diffs = append(diffs, fmt.Sprintf("%s/%s: missing generated artifact", displayRoot, relSlash))
		}
	}
	return diffs
}

func compareFileExact(absPath, displayPath string, want []byte) string {
	got, err := os.ReadFile(absPath)
	if err != nil {
		return fmt.Sprintf("%s: missing or unreadable (%v)", displayPath, err)
	}
	if !bytes.Equal(got, want) {
		return fmt.Sprintf("%s: content mismatch (got %d bytes, want %d bytes)", displayPath, len(got), len(want))
	}
	return ""
}

func loadExistingReleasedDigests(path string) (releasedDigestsManifest, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return releasedDigestsManifest{
				SchemaVersion: 1,
				Skills:        map[string][]string{},
			}, nil
		}
		return releasedDigestsManifest{}, fmt.Errorf("read %s: %w", releasedDigestsRelPath, err)
	}
	var m releasedDigestsManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return releasedDigestsManifest{}, fmt.Errorf("parse %s: %w", releasedDigestsRelPath, err)
	}
	if m.Skills == nil {
		m.Skills = map[string][]string{}
	}
	return m, nil
}

func readNormalizedLF(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	norm := strings.ReplaceAll(string(raw), "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	return []byte(norm), nil
}

func writeFileClean(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", filepath.Dir(path), err)
	}
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, data) {
		return nil
	}
	return os.WriteFile(path, data, 0o644)
}

func deterministicGzip(raw []byte) ([]byte, error) {
	var buf bytes.Buffer
	gzw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	gzw.Header = gzip.Header{
		ModTime: time.Time{},
		OS:      255,
	}
	if _, err := gzw.Write(raw); err != nil {
		_ = gzw.Close()
		return nil, err
	}
	if err := gzw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func marshalPrettyJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func marshalCompactJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func parseFrontmatterDescription(markdown string) string {
	lines := strings.Split(markdown, "\n")
	if len(lines) < 3 || strings.TrimSpace(lines[0]) != "---" {
		return ""
	}
	for _, line := range lines[1:] {
		trimmed := strings.TrimSpace(line)
		if trimmed == "---" {
			break
		}
		if rest, ok := strings.CutPrefix(trimmed, "description:"); ok {
			val := strings.TrimSpace(rest)
			val = strings.Trim(val, `"'`)
			return val
		}
	}
	return ""
}
