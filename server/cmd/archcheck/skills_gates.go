package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/LunaY77/ello/server/pkg/agent/compaction"
)

const (
	ruleCIPathsCoverage        = "ci-skills-paths"
	ruleGeneratedArtifactsSync = "skills-generated-sync"
	ruleSharedStubInclude      = "skills-shared-stub-include"
	ruleSkillTokenBudget       = "skills-token-budget"
	ruleReleasedDigests        = "skills-released-digests"

	sharedStubIncludeMarker = "<!-- include: _shared/cli-resolution.md -->"
	maxElloStubTokens       = 1000
	maxElloHelpStubTokens   = 800
	maxElloGuideTokens      = 2800
	maxReferenceTokens      = 3200
)

var (
	requiredGoServerCIPaths = []string{
		"skills/**",
		"skills-src/**",
		"resources/skills/**",
	}
	hexSHA256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type goServerWorkflowDoc struct {
	On struct {
		Push struct {
			Paths []string `yaml:"paths"`
		} `yaml:"push"`
		PullRequest struct {
			Paths []string `yaml:"paths"`
		} `yaml:"pull_request"`
	} `yaml:"on"`
}

type releasedDigestsDoc struct {
	SchemaVersion int                 `json:"schema_version"`
	Skills        map[string][]string `json:"skills"`
}

// scanSkillDriftGates enforces repository-level anti-drift gates covering CI
// workflow triggers, generated artifact parity (including openapi.json.gz),
// shared stub include uniqueness, token budgets, and monotonic released
// digest tracking.
func scanSkillDriftGates(repoRoot string) []Finding {
	var findings []Finding
	findings = append(findings, checkGoServerCIPaths(repoRoot)...)
	findings = append(findings, checkOpenAPIGzipSync(repoRoot)...)
	findings = append(findings, checkBundledStubParity(repoRoot)...)
	findings = append(findings, checkSharedStubIncludes(repoRoot)...)
	findings = append(findings, checkSkillTokenBudgets(repoRoot)...)
	findings = append(findings, checkReleasedDigests(repoRoot)...)
	return findings
}

// checkGoServerCIPaths parses .github/workflows/go-server.yml and asserts that
// skills/**, skills-src/**, and resources/skills/** appear in both push and
// pull_request path trigger lists.
func checkGoServerCIPaths(repoRoot string) []Finding {
	rel := ".github/workflows/go-server.yml"
	raw, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(rel)))
	if err != nil {
		return []Finding{{
			Rule:   ruleCIPathsCoverage,
			File:   rel,
			Count:  1,
			Detail: fmt.Sprintf("read %s: %v", rel, err),
		}}
	}
	var wf goServerWorkflowDoc
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		return []Finding{{
			Rule:   ruleCIPathsCoverage,
			File:   rel,
			Count:  1,
			Detail: fmt.Sprintf("parse %s YAML: %v", rel, err),
		}}
	}
	var findings []Finding
	for _, reqPath := range requiredGoServerCIPaths {
		if !slices.Contains(wf.On.Push.Paths, reqPath) {
			findings = append(findings, Finding{
				Rule:   ruleCIPathsCoverage,
				File:   rel,
				Count:  1,
				Detail: fmt.Sprintf("on.push.paths missing required trigger path %q", reqPath),
			})
		}
		if !slices.Contains(wf.On.PullRequest.Paths, reqPath) {
			findings = append(findings, Finding{
				Rule:   ruleCIPathsCoverage,
				File:   rel,
				Count:  1,
				Detail: fmt.Sprintf("on.pull_request.paths missing required trigger path %q", reqPath),
			})
		}
	}
	return findings
}

// checkOpenAPIGzipSync verifies cli/internal/schemadata/openapi.json.gz matches
// deterministic compact gzip of docs/openapi.json byte-for-byte.
func checkOpenAPIGzipSync(repoRoot string) []Finding {
	specPath := filepath.Join(repoRoot, "docs", "openapi.json")
	gzRel := "cli/internal/schemadata/openapi.json.gz"
	gzPath := filepath.Join(repoRoot, filepath.FromSlash(gzRel))

	rawSpec, err := os.ReadFile(specPath)
	if err != nil {
		return nil // checkOpenAPIContract already reports missing docs/openapi.json
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, rawSpec); err != nil {
		return nil // checkOpenAPIContract already reports invalid JSON
	}
	wantGz, err := deterministicBestGzip(compact.Bytes())
	if err != nil {
		return []Finding{{
			Rule:   ruleGeneratedArtifactsSync,
			File:   gzRel,
			Count:  1,
			Detail: fmt.Sprintf("compress docs/openapi.json: %v", err),
		}}
	}
	gotGz, err := os.ReadFile(gzPath)
	if err != nil {
		return []Finding{{
			Rule:   ruleGeneratedArtifactsSync,
			File:   gzRel,
			Count:  1,
			Detail: fmt.Sprintf("read %s: %v", gzRel, err),
		}}
	}
	if !bytes.Equal(gotGz, wantGz) {
		return []Finding{{
			Rule:   ruleGeneratedArtifactsSync,
			File:   gzRel,
			Count:  1,
			Detail: "cli/internal/schemadata/openapi.json.gz drifted from docs/openapi.json (run bash server/script/gen_idl.sh)",
		}}
	}
	return nil
}

// checkBundledStubParity verifies skills/{ello,ello-help}/SKILL.md and
// server/biz/service/session/prompt/bundled/{ello,ello-help}/SKILL.md stay
// byte-identical with zero stray static reference files.
func checkBundledStubParity(repoRoot string) []Finding {
	var findings []Finding
	expected := []string{"ello/SKILL.md", "ello-help/SKILL.md"}
	expectedSet := map[string]bool{
		"ello/SKILL.md":      true,
		"ello-help/SKILL.md": true,
	}

	repoSkillsDir := filepath.Join(repoRoot, "skills")
	bundledDir := filepath.Join(repoRoot, "server", "biz", "service", "session", "prompt", "bundled")

	for _, rel := range expected {
		repoBytes, err1 := os.ReadFile(filepath.Join(repoSkillsDir, filepath.FromSlash(rel)))
		if err1 != nil {
			findings = append(findings, Finding{
				Rule:   ruleGeneratedArtifactsSync,
				File:   "skills/" + rel,
				Count:  1,
				Detail: fmt.Sprintf("missing generated stub skills/%s: %v", rel, err1),
			})
			continue
		}
		bundledBytes, err2 := os.ReadFile(filepath.Join(bundledDir, filepath.FromSlash(rel)))
		if err2 != nil {
			findings = append(findings, Finding{
				Rule:   ruleGeneratedArtifactsSync,
				File:   "server/biz/service/session/prompt/bundled/" + rel,
				Count:  1,
				Detail: fmt.Sprintf("missing server bundled stub %s: %v", rel, err2),
			})
			continue
		}
		if !bytes.Equal(repoBytes, bundledBytes) {
			findings = append(findings, Finding{
				Rule:   ruleGeneratedArtifactsSync,
				File:   "server/biz/service/session/prompt/bundled/" + rel,
				Count:  1,
				Detail: fmt.Sprintf("bundled stub drifted from skills/%s (run 'cd cli && go run ./tools/skillgen --write')", rel),
			})
		}
	}

	for _, checkDir := range []struct {
		dir     string
		display string
	}{
		{repoSkillsDir, "skills"},
		{bundledDir, "server/biz/service/session/prompt/bundled"},
	} {
		_ = filepath.WalkDir(checkDir.dir, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || d.IsDir() {
				return nil
			}
			rel, rErr := filepath.Rel(checkDir.dir, p)
			if rErr != nil {
				return nil
			}
			relSlash := filepath.ToSlash(rel)
			if !expectedSet[relSlash] {
				findings = append(findings, Finding{
					Rule:   ruleGeneratedArtifactsSync,
					File:   checkDir.display + "/" + relSlash,
					Count:  1,
					Detail: "unexpected static skill artifact outside generated minimal stubs (run 'cd cli && go run ./tools/skillgen --write')",
				})
			}
			return nil
		})
	}
	return findings
}

// checkSharedStubIncludes enforces that every skills-src/stubs/*.md file
// references _shared/cli-resolution.md exactly once via the include directive
// instead of hand-inlining duplicate resolution prose.
func checkSharedStubIncludes(repoRoot string) []Finding {
	stubsDir := filepath.Join(repoRoot, "skills-src", "stubs")
	entries, err := os.ReadDir(stubsDir)
	if err != nil {
		return []Finding{{
			Rule:   ruleSharedStubInclude,
			File:   "skills-src/stubs",
			Count:  1,
			Detail: fmt.Sprintf("read skills-src/stubs: %v", err),
		}}
	}
	var findings []Finding
	checked := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		checked++
		rel := "skills-src/stubs/" + entry.Name()
		raw, rErr := os.ReadFile(filepath.Join(stubsDir, entry.Name()))
		if rErr != nil {
			findings = append(findings, Finding{
				Rule:   ruleSharedStubInclude,
				File:   rel,
				Count:  1,
				Detail: fmt.Sprintf("read %s: %v", rel, rErr),
			})
			continue
		}
		text := string(raw)
		count := strings.Count(text, sharedStubIncludeMarker)
		if count != 1 {
			findings = append(findings, Finding{
				Rule:   ruleSharedStubInclude,
				File:   rel,
				Count:  1,
				Detail: fmt.Sprintf("stub must include %q exactly once (found %d)", sharedStubIncludeMarker, count),
			})
		}
		if strings.Contains(text, "## CLI Resolution & Execution Rules") {
			findings = append(findings, Finding{
				Rule:   ruleSharedStubInclude,
				File:   rel,
				Count:  1,
				Detail: "stub hand-inlines shared CLI resolution block instead of using include directive",
			})
		}
	}
	if checked == 0 {
		findings = append(findings, Finding{
			Rule:   ruleSharedStubInclude,
			File:   "skills-src/stubs",
			Count:  1,
			Detail: "no stub markdown sources found under skills-src/stubs",
		})
	}
	return findings
}

// checkSkillTokenBudgets enforces deterministic BPE token upper bounds across
// generated stubs, the main CLI guide, and every on-demand reference manual.
func checkSkillTokenBudgets(repoRoot string) []Finding {
	type budgetCheck struct {
		rel      string
		maxToken int
	}
	checks := []budgetCheck{
		{rel: "skills/ello/SKILL.md", maxToken: maxElloStubTokens},
		{rel: "skills/ello-help/SKILL.md", maxToken: maxElloHelpStubTokens},
		{rel: "skills-src/guides/ello.md", maxToken: maxElloGuideTokens},
	}

	refsDir := filepath.Join(repoRoot, "skills-src", "guides", "ello", "references")
	if entries, err := os.ReadDir(refsDir); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".md") {
				checks = append(checks, budgetCheck{
					rel:      "skills-src/guides/ello/references/" + entry.Name(),
					maxToken: maxReferenceTokens,
				})
			}
		}
	} else {
		return []Finding{{
			Rule:   ruleSkillTokenBudget,
			File:   "skills-src/guides/ello/references",
			Count:  1,
			Detail: fmt.Sprintf("read references directory: %v", err),
		}}
	}

	var findings []Finding
	for _, c := range checks {
		raw, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(c.rel)))
		if err != nil {
			findings = append(findings, Finding{
				Rule:   ruleSkillTokenBudget,
				File:   c.rel,
				Count:  1,
				Detail: fmt.Sprintf("read %s for token budget check: %v", c.rel, err),
			})
			continue
		}
		toks := compaction.EstimateText(string(raw))
		if toks > c.maxToken {
			findings = append(findings, Finding{
				Rule:   ruleSkillTokenBudget,
				File:   c.rel,
				Count:  toks,
				Detail: fmt.Sprintf("token estimate %d exceeds hard budget %d", toks, c.maxToken),
			})
		}
	}
	return findings
}

// checkReleasedDigests verifies resources/skills/released-digests.json is
// valid JSON, includes the current SHA-256 digests for skills/ello/SKILL.md
// and skills/ello-help/SKILL.md, and never drops any digest committed in git HEAD.
func checkReleasedDigests(repoRoot string) []Finding {
	rel := "resources/skills/released-digests.json"
	fullPath := filepath.Join(repoRoot, filepath.FromSlash(rel))
	raw, err := os.ReadFile(fullPath)
	if err != nil {
		return []Finding{{
			Rule:   ruleReleasedDigests,
			File:   rel,
			Count:  1,
			Detail: fmt.Sprintf("read %s: %v", rel, err),
		}}
	}
	var doc releasedDigestsDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return []Finding{{
			Rule:   ruleReleasedDigests,
			File:   rel,
			Count:  1,
			Detail: fmt.Sprintf("invalid JSON in %s: %v", rel, err),
		}}
	}
	var findings []Finding
	if doc.SchemaVersion < 1 || len(doc.Skills) == 0 {
		findings = append(findings, Finding{
			Rule:   ruleReleasedDigests,
			File:   rel,
			Count:  1,
			Detail: "released-digests.json must declare schema_version >= 1 and non-empty skills map",
		})
	}
	for skill, digests := range doc.Skills {
		seen := make(map[string]bool, len(digests))
		for _, d := range digests {
			if !hexSHA256Re.MatchString(d) {
				findings = append(findings, Finding{
					Rule:   ruleReleasedDigests,
					File:   rel,
					Count:  1,
					Detail: fmt.Sprintf("skill %q contains invalid SHA-256 hex digest %q", skill, d),
				})
			}
			if seen[d] {
				findings = append(findings, Finding{
					Rule:   ruleReleasedDigests,
					File:   rel,
					Count:  1,
					Detail: fmt.Sprintf("skill %q contains duplicate digest %q", skill, d),
				})
			}
			seen[d] = true
		}
	}

	for _, topic := range []string{"ello", "ello-help"} {
		stubRel := fmt.Sprintf("skills/%s/SKILL.md", topic)
		stubRaw, rErr := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(stubRel)))
		if rErr != nil {
			continue
		}
		sum := sha256.Sum256(stubRaw)
		wantDigest := hex.EncodeToString(sum[:])
		if !slices.Contains(doc.Skills[topic], wantDigest) {
			findings = append(findings, Finding{
				Rule:   ruleReleasedDigests,
				File:   rel,
				Count:  1,
				Detail: fmt.Sprintf("missing current SHA-256 %s for %s", wantDigest, stubRel),
			})
		}
	}

	// Enforce append-only monotonicity against available git baselines
	// (HEAD, HEAD~1, HEAD^1, and origin/$GITHUB_BASE_REF on pull requests).
	if baseDoc, ok := loadGitBaselineReleasedDigests(repoRoot, rel); ok {
		for skill, baseDigests := range baseDoc.Skills {
			curSet := make(map[string]bool, len(doc.Skills[skill]))
			for _, d := range doc.Skills[skill] {
				curSet[d] = true
			}
			for _, oldDigest := range baseDigests {
				if !curSet[oldDigest] {
					findings = append(findings, Finding{
						Rule:   ruleReleasedDigests,
						File:   rel,
						Count:  1,
						Detail: fmt.Sprintf("append-only violation: previously released digest %s for skill %q was removed", oldDigest, skill),
					})
				}
			}
		}
	}
	return findings
}

func loadGitBaselineReleasedDigests(repoRoot, rel string) (releasedDigestsDoc, bool) {
	if _, err := os.Stat(filepath.Join(repoRoot, ".git")); errors.Is(err, os.ErrNotExist) {
		return releasedDigestsDoc{}, false
	}
	refs := []string{"HEAD", "HEAD~1", "HEAD^1"}
	if baseRef := strings.TrimSpace(os.Getenv("GITHUB_BASE_REF")); baseRef != "" &&
		!strings.HasPrefix(baseRef, "-") &&
		!strings.ContainsAny(baseRef, " \t\r\n") {
		refs = append(refs, "origin/"+baseRef)
	}

	mergedSets := make(map[string]map[string]struct{})
	foundAny := false
	for _, ref := range refs {
		gitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		cmd := exec.CommandContext(gitCtx, "git", "-C", repoRoot, "show", ref+":"+rel)
		out, err := cmd.Output()
		cancel()
		if err != nil || len(bytes.TrimSpace(out)) == 0 {
			continue
		}
		var doc releasedDigestsDoc
		if err := json.Unmarshal(out, &doc); err != nil {
			continue
		}
		foundAny = true
		for skill, digests := range doc.Skills {
			if mergedSets[skill] == nil {
				mergedSets[skill] = make(map[string]struct{}, len(digests))
			}
			for _, d := range digests {
				mergedSets[skill][d] = struct{}{}
			}
		}
	}
	if !foundAny {
		return releasedDigestsDoc{}, false
	}
	merged := releasedDigestsDoc{
		SchemaVersion: 1,
		Skills:        make(map[string][]string, len(mergedSets)),
	}
	for skill, set := range mergedSets {
		list := make([]string, 0, len(set))
		for d := range set {
			list = append(list, d)
		}
		slices.Sort(list)
		merged.Skills[skill] = list
	}
	return merged, true
}

func deterministicBestGzip(raw []byte) ([]byte, error) {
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
