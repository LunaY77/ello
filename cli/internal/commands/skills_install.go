package commands

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/output"
	"github.com/LunaY77/ello/cli/internal/skillsdata"
)

const managedSkillsManifestName = ".ello-managed-files.json"

type skillInstallFlags struct {
	skills []string
	all    bool
	agent  string
	dir    string
	local  bool
	force  bool
}

type managedSkillEntry struct {
	Skill     string `json:"skill"`
	SHA256    string `json:"sha256"`
	UpdatedAt string `json:"updated_at"`
}

type managedSkillsManifest struct {
	SchemaVersion int                          `json:"schema_version"`
	CLIVersion    string                       `json:"cli_version"`
	Files         map[string]managedSkillEntry `json:"files"`
}

type skillActionPlan struct {
	Skill          string `json:"skill"`
	RelPath        string `json:"rel_path"`
	TargetPath     string `json:"target_path"`
	Action         string `json:"action"`
	ExistingSHA256 string `json:"existing_sha256,omitempty"`
	TargetSHA256   string `json:"target_sha256"`
	BackupPath     string `json:"backup_path,omitempty"`
	Reason         string `json:"reason,omitempty"`
}

type skillExecutionSummary struct {
	Installed int `json:"installed"`
	Updated   int `json:"updated"`
	UpToDate  int `json:"up_to_date"`
	Skipped   int `json:"skipped"`
	BackedUp  int `json:"backed_up"`
}

func newSkillsInstallCmd(rt *cliRuntime) *cobra.Command {
	opts := &skillInstallFlags{agent: "universal"}
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Install minimal Ello skill stubs into an agent skills directory",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSkillSync(cmd, rt, "install", opts)
		},
	}
	bindSkillSyncFlags(cmd, opts)
	return cmd
}

func newSkillsUpdateCmd(rt *cliRuntime) *cobra.Command {
	opts := &skillInstallFlags{agent: "universal"}
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Update previously installed official Ello skill stubs safely",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runSkillSync(cmd, rt, "update", opts)
		},
	}
	bindSkillSyncFlags(cmd, opts)
	return cmd
}

func bindSkillSyncFlags(cmd *cobra.Command, opts *skillInstallFlags) {
	cmd.Flags().StringArrayVar(&opts.skills, "skill", nil, "Specific built-in skill to sync (repeatable: ello, ello-help)")
	cmd.Flags().BoolVar(&opts.all, "all", false, "Sync all built-in official skills")
	cmd.Flags().StringVar(&opts.agent, "agent", opts.agent, "Target agent preset: universal|claude|codex|gemini|ello")
	cmd.Flags().StringVar(&opts.dir, "dir", "", "Explicit target skills directory path")
	cmd.Flags().BoolVar(&opts.local, "local", false, "Install into the current project directory instead of user home")
	cmd.Flags().BoolVar(&opts.force, "force", false, "Back up modified or unmanaged skill folders to ~/.ello/skill-backups/ before replacing")
}

func runSkillSync(cmd *cobra.Command, rt *cliRuntime, operation string, opts *skillInstallFlags) error {
	hint := fmt.Sprintf("ello skills %s [--skill <name>...] [--all] [--agent universal|claude|codex|gemini|ello] [--dir <path>] [--local] [--dry-run] [--force]", operation)
	if opts.all && len(opts.skills) > 0 {
		return rt.failValidation("--all and --skill are mutually exclusive.", hint)
	}
	if cmd.Flags().Changed("dir") && (cmd.Flags().Changed("agent") || opts.local) {
		return rt.failValidation("--dir cannot be combined with --agent or --local.", hint)
	}

	bundle, err := skillsdata.Load()
	if err != nil {
		return rt.fail("SKILLS_LOAD_FAILED", err.Error(), "Rebuild the ello binary via 'make build'.", output.ExitRuntime, nil)
	}

	selectedTopics, err := selectSkillTopics(rt, bundle, opts, hint)
	if err != nil {
		return err
	}

	targetDir, err := resolveSkillTargetDir(rt, opts, cmd.Flags().Changed("dir"))
	if err != nil {
		return rt.failValidation(err.Error(), hint)
	}

	manifestPath := filepath.Join(targetDir, managedSkillsManifestName)
	manifest, err := loadManagedSkillsManifest(manifestPath)
	if err != nil {
		return rt.failValidation(fmt.Sprintf("unsafe or corrupt managed manifest %s: %v", manifestPath, err), hint)
	}

	plans, err := buildSkillPlans(operation, targetDir, selectedTopics, bundle, manifest, opts.force)
	if err != nil {
		return rt.failValidation(err.Error(), hint)
	}

	planDigest := computeSkillPlanDigest(operation, targetDir, opts.force, plans)
	if rt.isDryRun() {
		return rt.writeResult(cmd, map[string]any{
			"ok":          true,
			"dry_run":     true,
			"operation":   operation,
			"target_dir":  targetDir,
			"plan_digest": planDigest,
			"actions":     plans,
		})
	}

	return applySkillPlans(cmd, rt, operation, targetDir, manifestPath, planDigest, selectedTopics, plans, manifest)
}

func selectSkillTopics(rt *cliRuntime, bundle skillsdata.Bundle, opts *skillInstallFlags, hint string) ([]skillsdata.Topic, error) {
	if len(opts.skills) == 0 {
		return bundle.Topics, nil
	}
	seen := make(map[string]bool, len(opts.skills))
	selected := make([]skillsdata.Topic, 0, len(opts.skills))
	for _, raw := range opts.skills {
		if err := validateNoControlChars(raw, "--skill"); err != nil {
			return nil, rt.failValidation(err.Error(), hint)
		}
		for _, part := range strings.Split(raw, ",") {
			name := strings.TrimSpace(part)
			if name == "" {
				continue
			}
			if strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
				return nil, rt.failValidation(fmt.Sprintf("invalid --skill name %q", part), hint)
			}
			if seen[name] {
				continue
			}
			seen[name] = true
			topic, ok := bundle.TopicByName(name)
			if !ok {
				avail := bundle.TopicNames()
				return nil, rt.failNotFound(
					"SKILL_NOT_FOUND",
					fmt.Sprintf("Unknown built-in skill %q.", name),
					fmt.Sprintf("Available skills: %s.", strings.Join(avail, ", ")),
					map[string]any{"skill": name, "available_skills": avail},
				)
			}
			selected = append(selected, topic)
		}
	}
	if len(selected) == 0 {
		return nil, rt.failValidation("--skill must specify at least one skill name.", hint)
	}
	return selected, nil
}

func resolveSkillTargetDir(rt *cliRuntime, opts *skillInstallFlags, dirFlagChanged bool) (string, error) {
	if dirFlagChanged || opts.dir != "" {
		if err := validateNoControlChars(opts.dir, "--dir"); err != nil {
			return "", err
		}
		if strings.TrimSpace(opts.dir) == "" {
			return "", errors.New("--dir must not be empty or whitespace-only")
		}
		return assertSafeLocalDir(opts.dir, false)
	}

	if err := validateNoControlChars(opts.agent, "--agent"); err != nil {
		return "", err
	}
	agent := strings.ToLower(strings.TrimSpace(opts.agent))
	if agent == "" {
		agent = "universal"
	}
	var relSubdir string
	switch agent {
	case "universal":
		relSubdir = filepath.Join(".agents", "skills")
	case "claude":
		relSubdir = filepath.Join(".claude", "skills")
	case "codex":
		relSubdir = filepath.Join(".codex", "skills")
	case "gemini":
		relSubdir = filepath.Join(".gemini", "skills")
	case "ello":
		if opts.local {
			relSubdir = filepath.Join(".ello", "skills")
		} else {
			return assertSafeLocalDir(filepath.Join(rt.dataDir(), "skills"), false)
		}
	default:
		return "", fmt.Errorf("invalid --agent %q (allowed: universal, claude, codex, gemini, ello)", opts.agent)
	}

	var base string
	if opts.local {
		cwd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("resolve working directory: %w", err)
		}
		base = cwd
	} else {
		home, err := os.UserHomeDir()
		if err != nil || strings.TrimSpace(home) == "" {
			return "", errors.New("could not resolve user home directory; pass --dir explicitly")
		}
		base = home
	}
	return assertSafeLocalDir(filepath.Join(base, relSubdir), false)
}

func loadManagedSkillsManifest(manifestPath string) (managedSkillsManifest, error) {
	empty := managedSkillsManifest{
		SchemaVersion: 1,
		CLIVersion:    Version,
		Files:         map[string]managedSkillEntry{},
	}
	if _, err := os.Lstat(manifestPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return empty, nil
		}
		return empty, err
	}
	raw, err := readSafeRegularFile(manifestPath, maxLocalFileBytes)
	if err != nil {
		return empty, err
	}
	var m managedSkillsManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return empty, fmt.Errorf("parse JSON: %w", err)
	}
	if m.Files == nil {
		m.Files = map[string]managedSkillEntry{}
	}
	m.SchemaVersion = 1
	return m, nil
}

func buildSkillPlans(
	operation, targetDir string,
	topics []skillsdata.Topic,
	bundle skillsdata.Bundle,
	manifest managedSkillsManifest,
	force bool,
) ([]skillActionPlan, error) {
	plans := make([]skillActionPlan, 0, len(topics))
	for _, topic := range topics {
		skillDir := filepath.Join(targetDir, topic.Name)
		if _, err := assertSafeLocalDir(skillDir, false); err != nil {
			return nil, fmt.Errorf("unsafe skill directory %s: %w", skillDir, err)
		}
		relPath := topic.Name + "/SKILL.md"
		destFile := filepath.Join(skillDir, "SKILL.md")
		plan := skillActionPlan{
			Skill:        topic.Name,
			RelPath:      relPath,
			TargetPath:   destFile,
			TargetSHA256: topic.StubSHA256,
		}

		fi, statErr := os.Lstat(destFile)
		if statErr != nil {
			if !errors.Is(statErr, os.ErrNotExist) {
				return nil, fmt.Errorf("inspect %s: %w", destFile, statErr)
			}
			if operation == "update" {
				plan.Action = "skip_not_installed"
				plan.Reason = "skill is not installed in target directory"
			} else {
				plan.Action = "install"
			}
			plans = append(plans, plan)
			continue
		}

		if err := assertNotReparseOrSymlink(destFile, fi); err != nil {
			return nil, fmt.Errorf("unsafe skill target %s: %w", destFile, err)
		}
		if !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("skill target %s is not a regular file", destFile)
		}
		existingBytes, err := readSafeRegularFile(destFile, maxLocalFileBytes)
		if err != nil {
			return nil, fmt.Errorf("read existing %s: %w", destFile, err)
		}
		existingHash := sha256HexString(existingBytes)
		plan.ExistingSHA256 = existingHash

		if strings.EqualFold(existingHash, topic.StubSHA256) {
			plan.Action = "up_to_date"
			plans = append(plans, plan)
			continue
		}

		managedEntry, hasEntry := manifest.Files[relPath]
		isManagedMatch := hasEntry && strings.EqualFold(strings.TrimSpace(managedEntry.SHA256), existingHash)
		isOfficialReleased := bundle.IsReleasedDigest(topic.Name, existingHash)

		if isManagedMatch || isOfficialReleased {
			plan.Action = "update"
			plans = append(plans, plan)
			continue
		}

		if force {
			plan.Action = "backup_and_overwrite"
			plan.Reason = "existing file differs from managed or official digests; will back up prior directory before overwriting"
		} else {
			plan.Action = "skip_conflict"
			plan.Reason = "existing file was modified locally or is unmanaged; re-run with --force to back up and replace"
		}
		plans = append(plans, plan)
	}
	return plans, nil
}

func applySkillPlans(
	cmd *cobra.Command,
	rt *cliRuntime,
	operation, targetDir, manifestPath, planDigest string,
	topics []skillsdata.Topic,
	plans []skillActionPlan,
	manifest managedSkillsManifest,
) error {
	topicMap := make(map[string]skillsdata.Topic, len(topics))
	for _, t := range topics {
		topicMap[t.Name] = t
	}

	var (
		summary      skillExecutionSummary
		conflicts    []map[string]any
		backupRoot   string
		wroteAny     bool
		manifestNeed bool
	)
	nowISO := time.Now().UTC().Format(time.RFC3339)

	for i := range plans {
		p := &plans[i]
		topic := topicMap[p.Skill]

		switch p.Action {
		case "skip_not_installed":
			summary.Skipped++
			continue
		case "skip_conflict":
			summary.Skipped++
			conflicts = append(conflicts, map[string]any{
				"skill":           p.Skill,
				"path":            p.TargetPath,
				"existing_sha256": p.ExistingSHA256,
				"target_sha256":   p.TargetSHA256,
				"reason":          p.Reason,
			})
			continue
		case "up_to_date":
			summary.UpToDate++
			if _, ok := manifest.Files[p.RelPath]; !ok {
				manifest.Files[p.RelPath] = managedSkillEntry{
					Skill:     p.Skill,
					SHA256:    topic.StubSHA256,
					UpdatedAt: nowISO,
				}
				manifestNeed = true
			}
			continue
		case "backup_and_overwrite":
			if backupRoot == "" {
				var err error
				backupRoot, err = prepareSkillBackupDir(rt)
				if err != nil {
					return rt.fail("SKILL_BACKUP_FAILED", err.Error(), "Ensure ~/.ello/skill-backups is a safe writable directory.", output.ExitRuntime, nil)
				}
			}
			skillDir := filepath.Dir(p.TargetPath)
			backupDest := filepath.Join(backupRoot, p.Skill)
			if err := moveDirSafely(skillDir, backupDest); err != nil {
				return rt.fail("SKILL_BACKUP_FAILED", err.Error(), "Check file permissions on target and backup directories.", output.ExitRuntime, nil)
			}
			p.BackupPath = backupDest
			summary.BackedUp++
			if _, err := writeSafeLocalFile(p.TargetPath, []byte(topic.Stub)); err != nil {
				return rt.fail("SKILL_WRITE_FAILED", err.Error(), "Check directory permissions.", output.ExitRuntime, nil)
			}
			manifest.Files[p.RelPath] = managedSkillEntry{
				Skill:     p.Skill,
				SHA256:    topic.StubSHA256,
				UpdatedAt: nowISO,
			}
			summary.Updated++
			wroteAny = true
			manifestNeed = true
		case "install", "update":
			if _, err := writeSafeLocalFile(p.TargetPath, []byte(topic.Stub)); err != nil {
				return rt.fail("SKILL_WRITE_FAILED", err.Error(), "Check directory permissions.", output.ExitRuntime, nil)
			}
			manifest.Files[p.RelPath] = managedSkillEntry{
				Skill:     p.Skill,
				SHA256:    topic.StubSHA256,
				UpdatedAt: nowISO,
			}
			if p.Action == "install" {
				summary.Installed++
			} else {
				summary.Updated++
			}
			wroteAny = true
			manifestNeed = true
		}
	}

	if manifestNeed {
		manifest.SchemaVersion = 1
		manifest.CLIVersion = Version
		rawManifest, err := json.MarshalIndent(manifest, "", "  ")
		if err != nil {
			return rt.fail("SKILL_MANIFEST_FAILED", err.Error(), "Retry skill sync.", output.ExitRuntime, nil)
		}
		rawManifest = append(rawManifest, '\n')
		if _, err := writeSafeLocalFile(manifestPath, rawManifest); err != nil {
			return rt.fail("SKILL_MANIFEST_FAILED", err.Error(), "Check directory permissions on target dir.", output.ExitRuntime, nil)
		}
	}

	if conflicts == nil {
		conflicts = []map[string]any{}
	}
	var guidance string
	if len(conflicts) > 0 {
		guidance = "Skipped locally modified or unmanaged SKILL.md files to preserve edits. Review changes or re-run with --force to back up into ~/.ello/skill-backups/ before replacing."
	} else if !wroteAny && operation == "update" && summary.Skipped > 0 && summary.UpToDate == 0 {
		guidance = "No previously installed Ello skills were found in the target directory. Run 'ello skills install' to install them."
	}

	resp := map[string]any{
		"ok":            true,
		"dry_run":       false,
		"operation":     operation,
		"target_dir":    targetDir,
		"plan_digest":   planDigest,
		"manifest_path": manifestPath,
		"backup_dir":    backupRoot,
		"actions":       plans,
		"conflicts":     conflicts,
		"summary":       summary,
	}
	return rt.writeResult(cmd, resp, resultOptions{Guidance: guidance})
}

func prepareSkillBackupDir(rt *cliRuntime) (string, error) {
	base := filepath.Join(rt.dataDir(), "skill-backups")
	safeBase, err := assertSafeLocalDir(base, false)
	if err != nil {
		return "", fmt.Errorf("unsafe backup directory %s: %w", base, err)
	}
	if err := os.MkdirAll(safeBase, 0o755); err != nil {
		return "", fmt.Errorf("create skill backup root: %w", err)
	}
	stamp := time.Now().UTC().Format("20060102T150405.000000000Z")
	dest, err := os.MkdirTemp(safeBase, stamp+"-*")
	if err != nil {
		return "", fmt.Errorf("create unique backup dir: %w", err)
	}
	return dest, nil
}

// moveDirSafely moves srcDir to dstDir atomically via os.Rename when on the
// same filesystem, falling back to a safe non-symlink copy + removal across
// filesystems. It refuses to overwrite an existing dstDir.
func moveDirSafely(srcDir, dstDir string) error {
	if _, err := assertSafeLocalDir(srcDir, true); err != nil {
		return err
	}
	if err := assertSafeParentDirs(filepath.Dir(dstDir)); err != nil {
		return err
	}
	if _, statErr := os.Lstat(dstDir); statErr == nil {
		return fmt.Errorf("backup destination already exists: %s", dstDir)
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("inspect backup destination %s: %w", dstDir, statErr)
	}
	if err := os.Rename(srcDir, dstDir); err == nil {
		return nil
	}
	if _, statErr := os.Lstat(dstDir); statErr == nil {
		return fmt.Errorf("backup destination already exists before fallback copy: %s", dstDir)
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("inspect backup destination before fallback copy %s: %w", dstDir, statErr)
	}
	if err := copyDirNoSymlinks(srcDir, dstDir); err != nil {
		return fmt.Errorf("copy skill dir for backup: %w", err)
	}
	if err := os.RemoveAll(srcDir); err != nil {
		return fmt.Errorf("remove backed-up skill dir: %w", err)
	}
	return nil
}

func copyDirNoSymlinks(srcDir, dstDir string) error {
	return filepath.WalkDir(srcDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if err := assertNotReparseOrSymlink(p, fi); err != nil {
			return err
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		dst := filepath.Join(dstDir, rel)
		if fi.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("refusing to back up non-regular file %s", p)
		}
		data, err := readSafeRegularFile(p, 4*1024*1024)
		if err != nil {
			return err
		}
		_, err = writeSafeLocalFile(dst, data)
		return err
	})
}

func computeSkillPlanDigest(operation, targetDir string, force bool, plans []skillActionPlan) string {
	type digestItem struct {
		Skill          string `json:"skill"`
		Action         string `json:"action"`
		ExistingSHA256 string `json:"existing_sha256,omitempty"`
		TargetSHA256   string `json:"target_sha256"`
	}
	items := make([]digestItem, 0, len(plans))
	for _, p := range plans {
		items = append(items, digestItem{
			Skill:          p.Skill,
			Action:         p.Action,
			ExistingSHA256: p.ExistingSHA256,
			TargetSHA256:   p.TargetSHA256,
		})
	}
	slices.SortFunc(items, func(a, b digestItem) int {
		return strings.Compare(a.Skill, b.Skill)
	})
	raw, _ := json.Marshal(struct {
		Operation string       `json:"operation"`
		TargetDir string       `json:"target_dir"`
		Force     bool         `json:"force"`
		Items     []digestItem `json:"items"`
	}{
		Operation: operation,
		TargetDir: filepath.ToSlash(targetDir),
		Force:     force,
		Items:     items,
	})
	return sha256HexString(raw)
}

func sha256HexString(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
