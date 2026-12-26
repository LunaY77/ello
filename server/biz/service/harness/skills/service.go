// Package skills implements cross-harness SKILL.md discovery across Project,
// Bot, Personal, Plugin, and Builtin root directories with os.OpenRoot
// confinement, ancestor symlink/NTFS Junction rejection via pkg/safefs, and
// deterministic source-precedence merging.
package skills

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// SkillSource identifies the origin tier of a discovered skill.
type SkillSource string

// Canonical skill source tiers in ascending merge precedence.
const (
	SkillSourceBuiltin  SkillSource = "builtin"
	SkillSourcePlugin   SkillSource = "plugin"
	SkillSourcePersonal SkillSource = "personal"
	SkillSourceBot      SkillSource = "bot"
	SkillSourceProject  SkillSource = "project"
)

var skillSourcePriority = map[SkillSource]int{
	SkillSourceBuiltin:  0,
	SkillSourcePlugin:   1,
	SkillSourcePersonal: 2,
	SkillSourceBot:      3,
	SkillSourceProject:  4,
}

var defaultSkillHarnessIDs = []sse.HarnessID{sse.HarnessNative, sse.HarnessClaude, sse.HarnessCodex, sse.HarnessAgy}

// SkillDescriptor describes a discovered skill and its `/skill:<name>` slash mirror.
type SkillDescriptor struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	Description    string          `json:"description"`
	Summary        string          `json:"summary"`
	Source         SkillSource     `json:"source"`
	SlashCommand   string          `json:"slash_command"`
	Path           string          `json:"path"`
	ModelInvocable bool            `json:"model_invocable"`
	HarnessIDs     []sse.HarnessID `json:"harness_ids"`
}

// SkillScanProblem records a non-fatal validation or filesystem error encountered during discovery.
type SkillScanProblem struct {
	Path    string      `json:"path"`
	Source  SkillSource `json:"source"`
	Message string      `json:"message"`
}

// SkillListResponse is the response payload for GET /v1/skills.
type SkillListResponse struct {
	Items        []SkillDescriptor  `json:"items"`
	Problems     []SkillScanProblem `json:"problems"`
	RootsScanned []string           `json:"roots_scanned"`
}

// SkillRootSpec declares a single filesystem directory scanned for SKILL.md entries.
type SkillRootSpec struct {
	Path       string
	Source     SkillSource
	HarnessIDs []sse.HarnessID
}

// SkillListQuery captures optional query filters for GET /v1/skills.
type SkillListQuery struct {
	HarnessID   string
	Source      string
	ProjectRoot string
	BotRoot     string
	Query       string
}

// SkillServiceOptions configures SkillService root directories.
// When PersonalRoots is nil, DataDir selects "<DataDir>/skills" as the primary
// Ello personal skill root before falling back to "~/.ello/skills".
type SkillServiceOptions struct {
	DataDir       string
	PersonalRoots []string
	PluginRoots   []string
	BuiltinRoots  []string
	ExtraRoots    []SkillRootSpec
}

// SkillService dynamically scans Project, Personal, Bot, Plugin, and Builtin
// skill directories with os.OpenRoot sandboxing and symlink/junction rejection.
type SkillService struct {
	baseRoots []SkillRootSpec
}

// NewSkillService constructs a SkillService with default or explicit skill roots.
// Default personal roots prioritize "<DataDir>/skills" when DataDir is set
// (falling back to "~/.ello/skills" when unset) alongside Agents, Gemini,
// Claude, and Codex personal skill directories.
func NewSkillService(opts SkillServiceOptions) *SkillService {
	personal := opts.PersonalRoots
	if personal == nil {
		personal = defaultPersonalSkillRoots(opts.DataDir)
	}
	roots := make([]SkillRootSpec, 0, len(opts.BuiltinRoots)+len(opts.PluginRoots)+len(personal)+len(opts.ExtraRoots))
	for _, p := range opts.BuiltinRoots {
		roots = append(roots, SkillRootSpec{Path: p, Source: SkillSourceBuiltin, HarnessIDs: defaultSkillHarnessIDs})
	}
	for _, p := range opts.PluginRoots {
		roots = append(roots, SkillRootSpec{Path: p, Source: SkillSourcePlugin, HarnessIDs: defaultSkillHarnessIDs})
	}
	for _, p := range personal {
		roots = append(roots, SkillRootSpec{Path: p, Source: SkillSourcePersonal, HarnessIDs: defaultSkillHarnessIDs})
	}
	for _, spec := range opts.ExtraRoots {
		if len(spec.HarnessIDs) == 0 {
			spec.HarnessIDs = defaultSkillHarnessIDs
		}
		roots = append(roots, spec)
	}
	return &SkillService{baseRoots: roots}
}

func defaultPersonalSkillRoots(dataDir string) []string {
	roots := make([]string, 0, 5)
	trimmedDataDir := strings.TrimSpace(dataDir)
	if trimmedDataDir != "" {
		roots = append(roots, filepath.Join(filepath.Clean(trimmedDataDir), "skills"))
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		if trimmedDataDir == "" {
			roots = append(roots, filepath.Join(home, ".ello", "skills"))
		}
		roots = append(roots,
			filepath.Join(home, ".agents", "skills"),
			filepath.Join(home, ".gemini", "config", "skills"),
			filepath.Join(home, ".claude", "skills"),
			filepath.Join(home, ".codex", "skills"),
		)
	}
	return roots
}

// ListSkills validates query filters, scans applicable skill roots, merges by
// source precedence (project > bot > personal > plugin > builtin), and returns
// deterministic name-sorted items and path-sorted scan diagnostics.
func (s *SkillService) ListSkills(ctx context.Context, q SkillListQuery) (SkillListResponse, error) {
	harnessFilter, sourceFilter, projectRoot, botRoot, needle, err := validateSkillQuery(q)
	if err != nil {
		return SkillListResponse{}, err
	}
	roots := s.effectiveRoots(harnessFilter, sourceFilter, projectRoot, botRoot)
	rootsScanned := make([]string, 0, len(roots))
	merged := make(map[string]SkillDescriptor, 16)
	problems := make([]SkillScanProblem, 0)

	for _, spec := range roots {
		if err := ctx.Err(); err != nil {
			return SkillListResponse{}, err
		}
		rootsScanned = append(rootsScanned, spec.Path)
		found, rootProblems := scanSkillRoot(spec)
		problems = append(problems, rootProblems...)
		for _, item := range found {
			existing, exists := merged[item.Name]
			if !exists || skillSourcePriority[item.Source] > skillSourcePriority[existing.Source] {
				merged[item.Name] = item
			}
		}
	}

	items := make([]SkillDescriptor, 0, len(merged))
	for _, item := range merged {
		if matchesSkillNeedle(item, needle) {
			items = append(items, item)
		}
	}
	slices.SortFunc(items, func(a, b SkillDescriptor) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(problems, func(a, b SkillScanProblem) int { return strings.Compare(a.Path, b.Path) })
	return SkillListResponse{
		Items:        items,
		Problems:     problems,
		RootsScanned: rootsScanned,
	}, nil
}

// RootPaths returns the configured base skill root paths for harness probe
// metadata and NativeAdapter skill loading.
func (s *SkillService) RootPaths() []string {
	if s == nil {
		return []string{}
	}
	out := make([]string, 0, len(s.baseRoots))
	seen := make(map[string]struct{}, len(s.baseRoots))
	for _, spec := range s.baseRoots {
		if _, dup := seen[spec.Path]; dup || strings.TrimSpace(spec.Path) == "" {
			continue
		}
		seen[spec.Path] = struct{}{}
		out = append(out, spec.Path)
	}
	return out
}

func validateSkillQuery(q SkillListQuery) (
	harnessFilter sse.HarnessID,
	sourceFilter SkillSource,
	projectRoot string,
	botRoot string,
	needle string,
	err error,
) {
	if rawH := strings.TrimSpace(q.HarnessID); rawH != "" {
		if !sse.IsValidHarnessID(rawH) {
			return "", "", "", "", "", errno.ValidationError.WithMessage(fmt.Sprintf("Invalid harness_id %q.", rawH))
		}
		harnessFilter = sse.HarnessID(rawH)
	}
	if rawS := strings.TrimSpace(q.Source); rawS != "" {
		src := SkillSource(rawS)
		if _, ok := skillSourcePriority[src]; !ok {
			return "", "", "", "", "", errno.ValidationError.WithMessage(fmt.Sprintf("Invalid skill source %q.", rawS))
		}
		sourceFilter = src
	}
	if utf8.RuneCountInString(q.Query) > 120 {
		return "", "", "", "", "", errno.ValidationError.WithMessage("Query parameter q must be at most 120 characters.")
	}
	projectRoot, err = parseOptionalAbsDir(q.ProjectRoot, "project_root")
	if err != nil {
		return "", "", "", "", "", err
	}
	botRoot, err = parseOptionalAbsDir(q.BotRoot, "bot_root")
	if err != nil {
		return "", "", "", "", "", err
	}
	needle = strings.ToLower(strings.TrimSpace(q.Query))
	return harnessFilter, sourceFilter, projectRoot, botRoot, needle, nil
}

func parseOptionalAbsDir(raw, label string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if strings.TrimSpace(raw) != raw {
		return "", errno.InvalidRequest.WithMessage(fmt.Sprintf("Invalid %s: leading or trailing whitespace is not allowed.", label))
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return "", errno.InvalidRequest.WithMessage(fmt.Sprintf("Invalid %s: contains control character.", label))
		}
	}
	if err := rejectForbiddenRootPrefix(raw, label); err != nil {
		return "", err
	}
	cleaned := raw
	if strings.HasPrefix(cleaned, "~/") || strings.HasPrefix(cleaned, `~\`) || cleaned == "~" {
		home, err := os.UserHomeDir()
		if err != nil || strings.TrimSpace(home) == "" {
			return "", errno.InvalidRequest.WithMessage(fmt.Sprintf("Invalid %s: cannot expand home directory.", label))
		}
		if cleaned == "~" {
			cleaned = home
		} else {
			cleaned = filepath.Join(home, cleaned[2:])
		}
		if err := rejectForbiddenRootPrefix(cleaned, label); err != nil {
			return "", err
		}
	}
	if !filepath.IsAbs(cleaned) {
		return "", errno.InvalidRequest.WithMessage(fmt.Sprintf("Invalid %s: must be an absolute path.", label))
	}
	return filepath.Clean(cleaned), nil
}

func rejectForbiddenRootPrefix(candidate, label string) error {
	slashed := strings.ReplaceAll(candidate, `\`, "/")
	if strings.HasPrefix(slashed, "//") || strings.HasPrefix(slashed, "/??/") {
		return errno.InvalidRequest.WithMessage(fmt.Sprintf("Invalid %s: UNC or extended device prefix is not allowed.", label))
	}
	return nil
}

func (s *SkillService) effectiveRoots(
	harnessFilter sse.HarnessID,
	sourceFilter SkillSource,
	projectRoot, botRoot string,
) []SkillRootSpec {
	candidates := make([]SkillRootSpec, 0, len(s.baseRoots)+6)
	candidates = append(candidates, s.baseRoots...)
	if botRoot != "" {
		candidates = append(candidates,
			SkillRootSpec{Path: filepath.Join(botRoot, "skills"), Source: SkillSourceBot, HarnessIDs: defaultSkillHarnessIDs},
			SkillRootSpec{Path: botRoot, Source: SkillSourceBot, HarnessIDs: defaultSkillHarnessIDs},
		)
	}
	if projectRoot != "" {
		candidates = append(candidates,
			SkillRootSpec{Path: filepath.Join(projectRoot, ".ello", "skills"), Source: SkillSourceProject, HarnessIDs: defaultSkillHarnessIDs},
			SkillRootSpec{Path: filepath.Join(projectRoot, ".agents", "skills"), Source: SkillSourceProject, HarnessIDs: defaultSkillHarnessIDs},
			SkillRootSpec{Path: filepath.Join(projectRoot, ".claude", "skills"), Source: SkillSourceProject, HarnessIDs: defaultSkillHarnessIDs},
			SkillRootSpec{Path: filepath.Join(projectRoot, ".codex", "skills"), Source: SkillSourceProject, HarnessIDs: defaultSkillHarnessIDs},
		)
	}
	type rootKey struct {
		path   string
		source SkillSource
	}
	seen := make(map[rootKey]struct{}, len(candidates))
	out := make([]SkillRootSpec, 0, len(candidates))
	for _, spec := range candidates {
		if harnessFilter != "" && !slices.Contains(spec.HarnessIDs, harnessFilter) {
			continue
		}
		if sourceFilter != "" && spec.Source != sourceFilter {
			continue
		}
		cleaned := filepath.Clean(strings.TrimSpace(spec.Path))
		if cleaned == "" || cleaned == "." {
			continue
		}
		k := rootKey{path: cleaned, source: spec.Source}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		spec.Path = cleaned
		out = append(out, spec)
	}
	return out
}

func matchesSkillNeedle(item SkillDescriptor, needle string) bool {
	if needle == "" {
		return true
	}
	return strings.Contains(strings.ToLower(item.Name), needle) ||
		strings.Contains(strings.ToLower(item.Description), needle) ||
		strings.Contains(strings.ToLower(item.SlashCommand), needle)
}
