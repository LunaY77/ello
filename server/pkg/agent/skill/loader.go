package skill

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/LunaY77/ello/server/pkg/agent/internal/pathguard"
)

const (
	// SkillFileName is the canonical filename inside each skill directory.
	SkillFileName = "SKILL.md"
	// MaxSkillBytes caps SKILL.md size at 64 KiB.
	MaxSkillBytes = 64 * 1024
	// MaxNameChars caps skill identifiers at 64 characters.
	MaxNameChars = 64
	// MaxDescriptionChars caps normalized descriptions at 1024 characters.
	MaxDescriptionChars = 1024
)

var (
	skillNameRe  = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	whitespaceRe = regexp.MustCompile(`\s+`)
)

// Level identifies the source precedence tier of a discovered skill.
type Level string

// Supported skill source tiers (Project overrides User on name collisions).
const (
	LevelUser    Level = "user"
	LevelProject Level = "project"
)

// SourceDir pairs a filesystem root directory with its precedence Level.
type SourceDir struct {
	Level Level
	Dir   string
}

// Skill describes valid frontmatter metadata without holding the full body.
type Skill struct {
	Name           string `json:"name"`
	Description    string `json:"description"`
	Path           string `json:"path"`
	Dir            string `json:"dir"`
	Level          Level  `json:"level"`
	ModelInvocable bool   `json:"model_invocable"`
}

// Problem records an invalid or unreadable skill entry skipped during discovery.
type Problem struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// ListResult holds merged, name-sorted Skills and path-sorted Problems.
type ListResult struct {
	Skills   []Skill   `json:"skills"`
	Problems []Problem `json:"problems"`
}

// LoadedSkill bundles validated Skill metadata with its Markdown body.
type LoadedSkill struct {
	Skill Skill  `json:"skill"`
	Body  string `json:"body"`
}

// Loader discovers and dynamically loads SKILL.md files from one or more
// os.OpenRoot-confined directories with optional name allowlist enforcement.
type Loader struct {
	sources []SourceDir
	allowed map[string]struct{}
	hasList bool
}

// NewLoader constructs a Loader scanning sources in order (later entries
// override earlier ones with the same skill name; e.g., User then Project).
// A nil allowed slice permits all skills; a non-nil empty slice denies all.
func NewLoader(sources []SourceDir, allowed []string) *Loader {
	l := &Loader{
		sources: slices.Clone(sources),
		hasList: allowed != nil,
	}
	if allowed != nil {
		l.allowed = make(map[string]struct{}, len(allowed))
		for _, name := range allowed {
			l.allowed[name] = struct{}{}
		}
	}
	return l
}

// ValidName reports whether name conforms to Ello's skill naming rules.
func ValidName(name string) bool {
	return len(name) > 0 && len(name) <= MaxNameChars && skillNameRe.MatchString(name)
}

// IsAllowed reports whether name is permitted by the Loader's allowlist.
func (l *Loader) IsAllowed(name string) bool {
	if !l.hasList {
		return true
	}
	_, ok := l.allowed[name]
	return ok
}

// List scans all configured source directories, merges skills by precedence,
// and returns sorted valid skills plus any skipped Problems.
func (l *Loader) List(ctx context.Context) (ListResult, error) {
	if l.hasList && len(l.allowed) == 0 {
		return ListResult{}, nil
	}
	merged := make(map[string]Skill, 16)
	seenPaths := make(map[string]struct{}, 32)
	var problems []Problem

	for _, src := range l.sources {
		if err := ctx.Err(); err != nil {
			return ListResult{}, err
		}
		l.mergeSourceDir(src, merged, seenPaths, &problems)
	}

	skills := make([]Skill, 0, len(merged))
	for _, s := range merged {
		skills = append(skills, s)
	}
	slices.SortFunc(skills, func(a, b Skill) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(problems, func(a, b Problem) int { return strings.Compare(a.Path, b.Path) })
	return ListResult{Skills: skills, Problems: problems}, nil
}

func (l *Loader) mergeSourceDir(
	src SourceDir,
	merged map[string]Skill,
	seenPaths map[string]struct{},
	problems *[]Problem,
) {
	loaded, srcProblems := scanSourceDir(src)
	for _, item := range loaded {
		if _, dup := seenPaths[item.Skill.Path]; dup {
			continue
		}
		seenPaths[item.Skill.Path] = struct{}{}
		if l.IsAllowed(item.Skill.Name) {
			merged[item.Skill.Name] = item.Skill
		}
	}
	for _, prob := range srcProblems {
		if _, dup := seenPaths[prob.Path]; dup {
			continue
		}
		seenPaths[prob.Path] = struct{}{}
		if l.problemVisible(prob) {
			*problems = append(*problems, prob)
		}
	}
}

// Load finds and reads the named skill using reverse-source precedence (highest
// priority directory first). Returns (nil, nil, nil) when not found or blocked.
func (l *Loader) Load(ctx context.Context, rawName string) (*LoadedSkill, *Problem, error) {
	name := strings.TrimSpace(rawName)
	name = strings.TrimPrefix(name, "/")
	name = strings.TrimPrefix(name, "$")
	if !ValidName(name) || !l.IsAllowed(name) {
		return nil, nil, nil
	}
	var firstProblem *Problem
	for i := len(l.sources) - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		loaded, prob := loadSingleFromSource(l.sources[i], name)
		if loaded != nil {
			return loaded, nil, nil
		}
		if prob != nil && firstProblem == nil {
			firstProblem = prob
		}
	}
	return nil, firstProblem, nil
}

func (l *Loader) problemVisible(p Problem) bool {
	if !l.hasList {
		return true
	}
	if filepath.Base(p.Path) != SkillFileName {
		return true
	}
	return l.IsAllowed(filepath.Base(filepath.Dir(p.Path)))
}

func scanSourceDir(src SourceDir) ([]LoadedSkill, []Problem) {
	if strings.TrimSpace(src.Dir) == "" {
		return nil, nil
	}
	if _, err := os.Lstat(src.Dir); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	isLink, linkErr := hasLinkInSourceAncestors(src.Dir)
	if linkErr != nil || isLink {
		return nil, []Problem{{Path: src.Dir, Message: "skills root directory or ancestor is a symlink, junction, or unreadable"}}
	}
	sb, err := pathguard.Open(src.Dir)
	if err != nil {
		return nil, []Problem{{Path: src.Dir, Message: err.Error()}}
	}
	defer func() { _ = sb.Close() }()

	rootDir, err := sb.OSRoot().Open(".")
	if err != nil {
		return nil, []Problem{{Path: src.Dir, Message: err.Error()}}
	}
	entries, readErr := rootDir.ReadDir(-1)
	_ = rootDir.Close()
	if readErr != nil {
		return nil, []Problem{{Path: src.Dir, Message: readErr.Error()}}
	}

	var loaded []LoadedSkill
	var problems []Problem
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		item, prob := loadInsideSandbox(sb, src.Level, name)
		if item != nil {
			loaded = append(loaded, *item)
		} else if prob != nil {
			problems = append(problems, *prob)
		}
	}
	return loaded, problems
}

func loadSingleFromSource(src SourceDir, name string) (*LoadedSkill, *Problem) {
	if strings.TrimSpace(src.Dir) == "" {
		return nil, nil
	}
	if _, err := os.Lstat(src.Dir); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	isLink, linkErr := hasLinkInSourceAncestors(src.Dir)
	if linkErr != nil || isLink {
		return nil, &Problem{Path: src.Dir, Message: "skills root directory or ancestor is a symlink, junction, or unreadable"}
	}
	sb, err := pathguard.Open(src.Dir)
	if err != nil {
		return nil, &Problem{Path: src.Dir, Message: err.Error()}
	}
	defer func() { _ = sb.Close() }()
	return loadInsideSandbox(sb, src.Level, name)
}

// hasLinkInSourceAncestors inspects rawDir and every ancestor directory up to
// the filesystem root so symlinked or NTFS-junctioned ancestor paths cannot
// smuggle an external directory into skill discovery via EvalSymlinks.
func hasLinkInSourceAncestors(rawDir string) (bool, error) {
	abs, err := filepath.Abs(strings.TrimSpace(rawDir))
	if err != nil {
		return false, err
	}
	cur := filepath.Clean(abs)
	for !isDarwinSystemLinkRoot(cur) {
		isLink, lErr := pathguard.IsLinkOrReparse(cur)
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

func isDarwinSystemLinkRoot(p string) bool {
	return runtime.GOOS == "darwin" && (p == "/var" || p == "/tmp" || p == "/etc")
}

func loadInsideSandbox(sb *pathguard.Sandbox, level Level, dirName string) (*LoadedSkill, *Problem) {
	dirAbs := filepath.Join(sb.RootDir(), dirName)
	skillRel := dirName + "/" + SkillFileName
	skillAbs := filepath.Join(dirAbs, SkillFileName)

	// Fail closed if the skill subdirectory itself is a symlink or NTFS Junction (including dangling).
	isDirLink, linkErr := pathguard.IsLinkOrReparse(dirAbs)
	if linkErr != nil {
		if errors.Is(linkErr, os.ErrNotExist) {
			return nil, nil
		}
		return nil, &Problem{Path: dirAbs, Message: fmt.Sprintf("cannot inspect skill directory: %v", linkErr)}
	}
	if isDirLink {
		return nil, &Problem{Path: dirAbs, Message: "symlink or NTFS junction skill directory is forbidden"}
	}

	fi, statErr := sb.OSRoot().Stat(dirName)
	if statErr != nil || !fi.IsDir() {
		return nil, nil
	}

	// Reject symlink/junction SKILL.md or missing SKILL.md cleanly.
	if _, lstatErr := os.Lstat(skillAbs); errors.Is(lstatErr, os.ErrNotExist) {
		if isFileLink, rErr := pathguard.IsLinkOrReparse(skillAbs); rErr == nil && isFileLink {
			return nil, &Problem{Path: skillAbs, Message: "dangling symlink or junction SKILL.md is forbidden"}
		}
		return nil, nil
	}

	data, prob := readBoundedSkillFile(sb, skillRel, skillAbs)
	if prob != nil {
		return nil, prob
	}
	if data == nil {
		return nil, nil
	}
	return parseSkillFile(string(data), dirName, dirAbs, skillAbs, level)
}

func readBoundedSkillFile(sb *pathguard.Sandbox, skillRel, skillAbs string) ([]byte, *Problem) {
	if _, _, err := sb.Resolve(skillRel, false); err != nil {
		return nil, &Problem{Path: skillAbs, Message: err.Error()}
	}
	f, err := sb.OSRoot().Open(skillRel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, &Problem{Path: skillAbs, Message: err.Error()}
	}
	defer func() { _ = f.Close() }()

	fileInfo, err := f.Stat()
	if err != nil {
		return nil, &Problem{Path: skillAbs, Message: err.Error()}
	}
	if fileInfo.IsDir() {
		return nil, &Problem{Path: skillAbs, Message: "SKILL.md is a directory"}
	}
	if fileInfo.Size() > MaxSkillBytes {
		return nil, &Problem{Path: skillAbs, Message: "SKILL.md exceeds 64 KiB"}
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxSkillBytes+1))
	if err != nil {
		return nil, &Problem{Path: skillAbs, Message: err.Error()}
	}
	if len(data) > MaxSkillBytes {
		return nil, &Problem{Path: skillAbs, Message: "SKILL.md exceeds 64 KiB"}
	}
	return data, nil
}

func parseSkillFile(raw, dirName, dirAbs, skillAbs string, level Level) (*LoadedSkill, *Problem) {
	fields, body, err := SplitFrontmatter(raw)
	if err != nil {
		return nil, &Problem{Path: skillAbs, Message: err.Error()}
	}
	desc, invocable, err := validateSkillFields(fields, body, dirName)
	if err != nil {
		return nil, &Problem{Path: skillAbs, Message: err.Error()}
	}
	return &LoadedSkill{
		Skill: Skill{
			Name:           dirName,
			Description:    desc,
			Path:           skillAbs,
			Dir:            dirAbs,
			Level:          level,
			ModelInvocable: invocable,
		},
		Body: body,
	}, nil
}

func validateSkillFields(fields map[string]any, body, dirName string) (string, bool, error) {
	name, err := requiredString(fields, "name")
	if err != nil {
		return "", false, err
	}
	if name != dirName {
		return "", false, fmt.Errorf("name %q does not match directory %q", name, dirName)
	}
	if !ValidName(name) {
		return "", false, fmt.Errorf("name must be lowercase letters, digits and single hyphens, at most %d characters", MaxNameChars)
	}
	descRaw, err := requiredString(fields, "description")
	if err != nil {
		return "", false, err
	}
	desc := strings.TrimSpace(whitespaceRe.ReplaceAllString(descRaw, " "))
	if desc == "" {
		return "", false, fmt.Errorf("description is empty")
	}
	if len([]rune(desc)) > MaxDescriptionChars {
		return "", false, fmt.Errorf("description exceeds %d characters", MaxDescriptionChars)
	}
	disabled := false
	if rawDisabled, exists := fields["disable-model-invocation"]; exists && rawDisabled != nil {
		b, ok := rawDisabled.(bool)
		if !ok {
			return "", false, fmt.Errorf("disable-model-invocation must be true or false")
		}
		disabled = b
	}
	if strings.TrimSpace(body) == "" {
		return "", false, fmt.Errorf("body is empty")
	}
	return desc, !disabled, nil
}

func requiredString(fields map[string]any, key string) (string, error) {
	val, exists := fields[key]
	if !exists || val == nil {
		return "", fmt.Errorf("missing required field %q", key)
	}
	s, ok := val.(string)
	if !ok {
		return "", fmt.Errorf("field %q must be a string", key)
	}
	return s, nil
}
