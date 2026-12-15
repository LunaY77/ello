package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
)

// BaselineEntry locks one remaining Stage 2 legacy violation count in the
// ratchet baseline file so debt can only decrease, never grow.
type BaselineEntry struct {
	Rule  string `json:"rule"`
	File  string `json:"file"`
	Count int    `json:"count"`
}

// Baseline is the serialized schema of server/docs/archcheck-baseline.json.
type Baseline struct {
	Entries []BaselineEntry `json:"entries"`
}

var neverBaselineableRules = map[string]bool{
	ruleDIMissingBind:    true,
	ruleDIPrivateBody:    true,
	ruleMaxMainLines:     true,
	ruleNoNewDALAdapters: true,
}

// IsStage1ZeroExemptionPath reports whether rel belongs to a Stage 1 package
// that must maintain zero architectural violations and zero baseline entries.
func IsStage1ZeroExemptionPath(rel string) bool {
	if rel == "cmd/ello-server/main.go" {
		return true
	}
	for _, prefix := range []string{
		"biz/pack/",
		"biz/app/",
		"cmd/ello-server/",
		"biz/handler/auth/",
		"biz/service/auth/",
		"cmd/archcheck/",
	} {
		if strings.HasPrefix(rel, prefix) || rel == strings.TrimSuffix(prefix, "/") {
			return true
		}
	}
	return strings.HasPrefix(rel, "biz/dal/") &&
		!strings.HasPrefix(rel, "biz/dal/adapters/") &&
		!strings.HasPrefix(rel, "biz/dal/query/")
}

// LoadBaseline reads and parses a ratchet baseline JSON file.
func LoadBaseline(path string) (Baseline, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Baseline{}, fmt.Errorf("read baseline %s: %w", path, err)
	}
	var b Baseline
	if err := json.Unmarshal(raw, &b); err != nil {
		return Baseline{}, fmt.Errorf("parse baseline %s: %w", path, err)
	}
	return b, nil
}

// WriteBaseline writes a deterministically sorted ratchet baseline JSON file,
// refusing to record any Stage 1 package or never-baselineable rule.
func WriteBaseline(path string, findings []Finding) error {
	entries := make([]BaselineEntry, 0, len(findings))
	for _, f := range findings {
		if neverBaselineableRules[f.Rule] {
			return fmt.Errorf("cannot baseline rule %s on %s: %s", f.Rule, f.File, f.Detail)
		}
		if IsStage1ZeroExemptionPath(f.File) {
			return fmt.Errorf("stage 1 path %s must have 0 exemptions (rule=%s count=%d: %s)", f.File, f.Rule, f.Count, f.Detail)
		}
		entries = append(entries, BaselineEntry{
			Rule:  f.Rule,
			File:  f.File,
			Count: f.Count,
		})
	}
	slices.SortFunc(entries, func(a, b BaselineEntry) int {
		if c := strings.Compare(a.Rule, b.Rule); c != 0 {
			return c
		}
		return strings.Compare(a.File, b.File)
	})
	raw, err := json.MarshalIndent(Baseline{Entries: entries}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}

func indexBaseline(entries []BaselineEntry) (map[string]BaselineEntry, []string) {
	baseMap := make(map[string]BaselineEntry, len(entries))
	var errs []string
	for _, entry := range entries {
		key := entry.Rule + "::" + entry.File
		if _, dup := baseMap[key]; dup {
			errs = append(errs, fmt.Sprintf("duplicate baseline entry %s (%s)", entry.Rule, entry.File))
			continue
		}
		if entry.Count <= 0 {
			errs = append(errs, fmt.Sprintf("invalid baseline count %d for %s (%s)", entry.Count, entry.Rule, entry.File))
			continue
		}
		if neverBaselineableRules[entry.Rule] {
			errs = append(errs, fmt.Sprintf("rule %s cannot be exempted in baseline (%s)", entry.Rule, entry.File))
			continue
		}
		if IsStage1ZeroExemptionPath(entry.File) {
			errs = append(errs, fmt.Sprintf("Stage 1 path %s must have 0 baseline exemptions (found %s)", entry.File, entry.Rule))
			continue
		}
		baseMap[key] = entry
	}
	return baseMap, errs
}

func evaluateFinding(f Finding, baseMap map[string]BaselineEntry) string {
	if neverBaselineableRules[f.Rule] || IsStage1ZeroExemptionPath(f.File) {
		return fmt.Sprintf("[%s] %s: %s", f.Rule, f.File, f.Detail)
	}
	entry, ok := baseMap[f.Key()]
	if !ok {
		return fmt.Sprintf("[%s] %s: new violation (count=%d): %s", f.Rule, f.File, f.Count, f.Detail)
	}
	if f.Count > entry.Count {
		return fmt.Sprintf("[%s] %s: regressed from baseline %d to %d (%s)", f.Rule, f.File, entry.Count, f.Count, f.Detail)
	}
	if f.Count < entry.Count {
		return fmt.Sprintf("[%s] %s: stale baseline count %d exceeds actual %d; tighten archcheck-baseline.json", f.Rule, f.File, entry.Count, f.Count)
	}
	return ""
}

// Evaluate compares scanned findings against the ratchet baseline and returns
// all hard errors (new violations, regressions, forbidden Stage 1 exemptions,
// and stale/loose baseline entries).
func Evaluate(findings []Finding, baseline Baseline) []string {
	baseMap, errs := indexBaseline(baseline.Entries)
	seen := make(map[string]bool, len(findings))
	for _, f := range findings {
		seen[f.Key()] = true
		if msg := evaluateFinding(f, baseMap); msg != "" {
			errs = append(errs, msg)
		}
	}
	for _, entry := range baseline.Entries {
		if !seen[entry.Rule+"::"+entry.File] {
			errs = append(errs, fmt.Sprintf("[%s] %s: stale baseline entry (count=%d) has 0 violations; remove it from archcheck-baseline.json", entry.Rule, entry.File, entry.Count))
		}
	}
	slices.Sort(errs)
	return errs
}
