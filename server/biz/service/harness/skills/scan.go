package skills

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/LunaY77/ello/server/pkg/agent/skill"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

func scanSkillRoot(spec SkillRootSpec) ([]SkillDescriptor, []SkillScanProblem) {
	if _, err := os.Lstat(spec.Path); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if isLink, err := hasLinkInSkillAncestors(spec.Path); err != nil || isLink {
		return nil, []SkillScanProblem{{
			Path:    spec.Path,
			Source:  spec.Source,
			Message: "skills root directory or ancestor is a symlink, junction, or unreadable",
		}}
	}
	root, err := os.OpenRoot(spec.Path)
	if err != nil {
		return nil, []SkillScanProblem{{Path: spec.Path, Source: spec.Source, Message: err.Error()}}
	}
	defer func() { _ = root.Close() }()

	dirFile, err := root.Open(".")
	if err != nil {
		return nil, []SkillScanProblem{{Path: spec.Path, Source: spec.Source, Message: err.Error()}}
	}
	entries, readErr := dirFile.ReadDir(-1)
	_ = dirFile.Close()
	if readErr != nil {
		return nil, []SkillScanProblem{{Path: spec.Path, Source: spec.Source, Message: readErr.Error()}}
	}

	var items []SkillDescriptor
	var problems []SkillScanProblem
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		desc, prob := parseSkillEntry(root, spec, name)
		if desc != nil {
			items = append(items, *desc)
		} else if prob != nil {
			problems = append(problems, *prob)
		}
	}
	return items, problems
}

func parseSkillEntry(root *os.Root, spec SkillRootSpec, dirName string) (*SkillDescriptor, *SkillScanProblem) {
	dirAbs := filepath.Join(spec.Path, dirName)
	isLink, linkErr := safefs.IsSymlinkOrReparsePoint(dirAbs)
	if linkErr != nil {
		if errors.Is(linkErr, os.ErrNotExist) {
			return nil, nil
		}
		return nil, &SkillScanProblem{Path: dirAbs, Source: spec.Source, Message: linkErr.Error()}
	}
	if isLink {
		return nil, &SkillScanProblem{Path: dirAbs, Source: spec.Source, Message: "symlink or NTFS junction skill directory is forbidden"}
	}
	fi, statErr := root.Stat(dirName)
	if statErr != nil || !fi.IsDir() {
		return nil, nil
	}
	skillRel := dirName + "/" + skill.SkillFileName
	skillAbs := filepath.Join(dirAbs, skill.SkillFileName)
	if _, lErr := os.Lstat(skillAbs); errors.Is(lErr, os.ErrNotExist) {
		return nil, nil
	}
	if fileLink, fErr := safefs.IsSymlinkOrReparsePoint(skillAbs); fErr != nil || fileLink {
		return nil, &SkillScanProblem{Path: skillAbs, Source: spec.Source, Message: "symlink or junction SKILL.md is forbidden"}
	}
	data, prob := readBoundedSkillBytes(root, skillRel, skillAbs, spec.Source)
	if prob != nil || data == nil {
		return nil, prob
	}
	name, desc, modelInvocable, err := validateSkillDoc(string(data), dirName)
	if err != nil {
		return nil, &SkillScanProblem{Path: skillAbs, Source: spec.Source, Message: err.Error()}
	}
	return &SkillDescriptor{
		ID:             string(spec.Source) + ":" + name,
		Name:           name,
		Description:    desc,
		Summary:        firstNonEmptyLine(desc),
		Source:         spec.Source,
		SlashCommand:   "/skill:" + name,
		Path:           skillAbs,
		ModelInvocable: modelInvocable,
		HarnessIDs:     slices.Clone(spec.HarnessIDs),
	}, nil
}

func readBoundedSkillBytes(root *os.Root, rel, abs string, src SkillSource) ([]byte, *SkillScanProblem) {
	f, err := root.Open(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, &SkillScanProblem{Path: abs, Source: src, Message: err.Error()}
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, &SkillScanProblem{Path: abs, Source: src, Message: err.Error()}
	}
	if info.IsDir() {
		return nil, &SkillScanProblem{Path: abs, Source: src, Message: "SKILL.md is a directory"}
	}
	if info.Size() > skill.MaxSkillBytes {
		return nil, &SkillScanProblem{Path: abs, Source: src, Message: "SKILL.md exceeds 64 KiB"}
	}
	data, err := io.ReadAll(io.LimitReader(f, skill.MaxSkillBytes+1))
	if err != nil {
		return nil, &SkillScanProblem{Path: abs, Source: src, Message: err.Error()}
	}
	if len(data) > skill.MaxSkillBytes {
		return nil, &SkillScanProblem{Path: abs, Source: src, Message: "SKILL.md exceeds 64 KiB"}
	}
	return data, nil
}

func validateSkillDoc(raw, dirName string) (name, desc string, modelInvocable bool, err error) {
	fields, body, err := skill.SplitFrontmatter(raw)
	if err != nil {
		return "", "", false, err
	}
	rawName, ok := fields["name"].(string)
	if !ok || strings.TrimSpace(rawName) == "" {
		return "", "", false, errors.New("missing required field 'name'")
	}
	name = strings.TrimSpace(rawName)
	if name != dirName {
		return "", "", false, fmt.Errorf("name %q does not match directory %q", name, dirName)
	}
	if !skill.ValidName(name) {
		return "", "", false, fmt.Errorf("invalid skill name %q", name)
	}
	disabled := false
	if rawDisabled, exists := fields["disable-model-invocation"]; exists && rawDisabled != nil {
		b, bOK := rawDisabled.(bool)
		if !bOK {
			return "", "", false, errors.New("disable-model-invocation must be boolean")
		}
		disabled = b
	}
	rawDesc, ok := fields["description"].(string)
	if !ok || strings.TrimSpace(rawDesc) == "" {
		return "", "", false, errors.New("missing or empty 'description' field")
	}
	if strings.TrimSpace(body) == "" {
		return "", "", false, errors.New("body is empty")
	}
	desc = buildMultilineSkillDescription(rawDesc, fields["details"], body)
	return name, desc, !disabled, nil
}

func buildMultilineSkillDescription(rawDesc string, extraDetail any, body string) string {
	rawLines := strings.Split(strings.TrimSpace(rawDesc), "\n")
	trimmed := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		trimmed = append(trimmed, strings.TrimRight(line, " \t\r"))
	}
	normalized := strings.TrimSpace(strings.Join(trimmed, "\n"))
	if detailStr, ok := extraDetail.(string); ok && strings.TrimSpace(detailStr) != "" {
		return normalized + "\n\n" + strings.TrimSpace(detailStr)
	}
	if !strings.Contains(normalized, "\n") {
		if snippet := extractSkillBodySnippet(body); snippet != "" && snippet != normalized {
			return normalized + "\n" + snippet
		}
	}
	return normalized
}

func extractSkillBodySnippet(body string) string {
	var lines []string
	for _, rawLine := range strings.Split(body, "\n") {
		s := strings.TrimSpace(rawLine)
		if s == "" {
			if len(lines) > 0 {
				break
			}
			continue
		}
		if strings.HasPrefix(s, "#") {
			continue
		}
		lines = append(lines, s)
		if len(lines) >= 3 {
			break
		}
	}
	return strings.Join(lines, "\n")
}

func firstNonEmptyLine(desc string) string {
	for _, line := range strings.Split(desc, "\n") {
		if s := strings.TrimSpace(line); s != "" {
			return s
		}
	}
	return strings.TrimSpace(desc)
}

func hasLinkInSkillAncestors(rawDir string) (bool, error) {
	abs, err := filepath.Abs(strings.TrimSpace(rawDir))
	if err != nil {
		return false, err
	}
	cur := filepath.Clean(abs)
	for !isDarwinSkillSystemRoot(cur) {
		isLink, lErr := safefs.IsSymlinkOrReparsePoint(cur)
		if lErr != nil {
			return false, lErr
		}
		if isLink {
			return true, nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return false, nil
}

func isDarwinSkillSystemRoot(p string) bool {
	return runtime.GOOS == "darwin" && (p == "/var" || p == "/tmp" || p == "/etc")
}
