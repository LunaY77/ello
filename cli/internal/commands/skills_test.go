package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LunaY77/ello/cli/internal/commands/system"
	"github.com/LunaY77/ello/cli/internal/output"
	"github.com/LunaY77/ello/cli/internal/skillsdata"
)

func TestSkillsListAndGetOfflineRawMarkdownAndJSON(t *testing.T) {
	tmp := t.TempDir()
	clearAllElloEnv(t, tmp)
	t.Setenv("ELLO_URL", "http://127.0.0.1:1") // unreachable proves offline safety

	// 1. `ello skills list` returns both built-in topics offline.
	listOut, listErr, err := runCLI([]string{"skills", "list"}, nil)
	if err != nil || listErr != "" {
		t.Fatalf("skills list failed: err=%v stderr=%q", err, listErr)
	}
	var listResp struct {
		OK      bool   `json:"ok"`
		Version string `json:"version"`
		Items   []struct {
			Name       string   `json:"name"`
			References []string `json:"references"`
		} `json:"items"`
	}
	if uErr := json.Unmarshal([]byte(listOut), &listResp); uErr != nil || !listResp.OK || len(listResp.Items) != 2 {
		t.Fatalf("unexpected skills list payload: %+v err=%v raw=%s", listResp, uErr, listOut)
	}
	if listResp.Items[0].Name != "ello" || len(listResp.Items[0].References) != 6 || listResp.Items[1].Name != "ello-help" {
		t.Fatalf("unexpected built-in topics/references: %+v", listResp.Items)
	}

	// 2. Default `ello skills get ello` returns raw Markdown (NOT JSON) and hides desktop-ui when offline.
	rawOut, rawErr, err := runCLI([]string{"skills", "get", "ello"}, nil)
	if err != nil || rawErr != "" {
		t.Fatalf("skills get ello failed: err=%v stderr=%q", err, rawErr)
	}
	if strings.HasPrefix(strings.TrimSpace(rawOut), "{") {
		t.Fatalf("expected raw Markdown by default, got JSON:\n%s", rawOut)
	}
	if !strings.Contains(rawOut, "# Ello CLI Live Guide") {
		t.Fatalf("missing guide title:\n%s", rawOut)
	}
	if strings.Contains(rawOut, "<!-- capability:") || strings.Contains(rawOut, "<!-- /capability -->") {
		t.Fatalf("raw capability markers leaked into rendered Markdown:\n%s", rawOut)
	}
	if strings.Contains(rawOut, "ello open file") {
		t.Fatalf("desktop-ui section should be hidden when offline:\n%s", rawOut)
	}

	// 3. Explicit `--json` wraps into {ok, topic, reference, capabilities, content}.
	jsonOut, jsonErr, err := runCLI([]string{"skills", "get", "ello", "--json"}, nil)
	if err != nil || jsonErr != "" {
		t.Fatalf("skills get ello --json failed: err=%v stderr=%q", err, jsonErr)
	}
	var getEnv struct {
		OK           bool                     `json:"ok"`
		Topic        string                   `json:"topic"`
		Reference    string                   `json:"reference"`
		Capabilities system.SkillCapabilities `json:"capabilities"`
		Content      string                   `json:"content"`
	}
	if uErr := json.Unmarshal([]byte(jsonOut), &getEnv); uErr != nil || !getEnv.OK || getEnv.Topic != "ello" || getEnv.Capabilities.DesktopUI || !getEnv.Capabilities.HostAdmin || getEnv.Capabilities.BotSession {
		t.Fatalf("unexpected skills get --json payload: %+v err=%v raw=%s", getEnv, uErr, jsonOut)
	}

	// 4. `--reference` accepts both bare name and canonical path.
	ref1, err1, err := runCLI([]string{"skills", "get", "ello", "--reference", "mail-and-delegate"}, nil)
	if err != nil || err1 != "" || !strings.Contains(ref1, "ello mail send") {
		t.Fatalf("skills get --reference mail-and-delegate failed: err=%v stderr=%q out=%s", err, err1, ref1)
	}
	ref2, err2, err := runCLI([]string{"skills", "get", "ello", "--reference", "references/mail-and-delegate.md"}, nil)
	if err != nil || err2 != "" || ref1 != ref2 {
		t.Fatalf("expected identical output for bare vs path reference: err=%v stderr=%q", err, err2)
	}

	// 5. `--references` and `--full` work offline.
	refsOut, refsErr, err := runCLI([]string{"skills", "get", "ello", "--references"}, nil)
	if err != nil || refsErr != "" || !strings.Contains(refsOut, "bots-and-sessions") || !strings.Contains(refsOut, "automations-and-events") {
		t.Fatalf("skills get --references failed: err=%v stderr=%q out=%s", err, refsErr, refsOut)
	}
	fullOut, fullErr, err := runCLI([]string{"skills", "get", "ello", "--full"}, nil)
	if err != nil || fullErr != "" || !strings.Contains(fullOut, "# Ello CLI Live Guide") || !strings.Contains(fullOut, "# Cross-Bot Mail & Delegation Reference") {
		t.Fatalf("skills get --full failed: err=%v stderr=%q", err, fullErr)
	}

	// 6. Mutual exclusion -> exit 2; unknown topic or reference -> exit 4.
	for _, argv := range [][]string{
		{"skills", "get", "ello", "--reference", "mail-and-delegate", "--full"},
		{"skills", "get", "ello", "--references", "--full"},
		{"skills", "get", "ello", "--reference", "../escape"},
		{"skills", "get", "ello", "--fields", "topic"},
	} {
		_, errOut, runErr := runCLI(argv, nil)
		var exitErr *ExitError
		if !errors.As(runErr, &exitErr) || exitErr.Code != output.ExitValidation {
			t.Fatalf("%v: expected exit 2, got err=%v stderr=%q", argv, runErr, errOut)
		}
	}
	for _, argv := range [][]string{
		{"skills", "get", "unknown-topic"},
		{"skills", "get", "ello", "--reference", "nonexistent-ref"},
	} {
		_, errOut, runErr := runCLI(argv, nil)
		var exitErr *ExitError
		if !errors.As(runErr, &exitErr) || exitErr.Code != output.ExitNotFound {
			t.Fatalf("%v: expected exit 4, got err=%v stderr=%q", argv, runErr, errOut)
		}
	}
}

func TestSkillsCapabilityGateProbeTimeoutAndEnvOverrides(t *testing.T) {
	var hits atomic.Int32
	var desktopOnline atomic.Bool
	var slowMode atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if slowMode.Load() {
			select {
			case <-time.After(1500 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if desktopOnline.Load() {
			_, _ = w.Write([]byte(`{"ok":true,"version":"1.0.0","desktop_online":true}`))
		} else {
			_, _ = w.Write([]byte(`{"ok":true,"version":"1.0.0","desktop_online":false}`))
		}
	}))
	defer srv.Close()

	// 1. Desktop online -> probe runs once and exposes desktop-ui section.
	setupHostEnv(t, srv.URL)
	desktopOnline.Store(true)
	hits.Store(0)
	outOn, errOn, err := runCLI([]string{"skills", "get", "ello"}, nil)
	if err != nil || errOn != "" || !strings.Contains(outOn, "ello open file") {
		t.Fatalf("expected desktop-ui section when desktop_online=true: err=%v stderr=%q", err, errOn)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected exactly 1 healthz probe, got %d", hits.Load())
	}

	// 2. Document without desktop-ui marker (mail-and-delegate) triggers ZERO HTTP probes.
	hits.Store(0)
	if _, errB, bErr := runCLI([]string{"skills", "get", "ello", "--reference", "mail-and-delegate"}, nil); bErr != nil || errB != "" {
		t.Fatalf("skills get mail-and-delegate failed: err=%v stderr=%q", bErr, errB)
	}
	if hits.Load() != 0 {
		t.Fatalf("expected 0 probes for document without desktop-ui marker, got %d", hits.Load())
	}

	// 3. ELLO_DESKTOP_AVAILABLE=1|0 short-circuits with ZERO HTTP probes.
	hits.Store(0)
	t.Setenv("ELLO_DESKTOP_AVAILABLE", "0")
	outOff, _, err := runCLI([]string{"skills", "get", "ello"}, nil)
	if err != nil || strings.Contains(outOff, "ello open file") || hits.Load() != 0 {
		t.Fatalf("ELLO_DESKTOP_AVAILABLE=0 failed: err=%v hits=%d", err, hits.Load())
	}
	t.Setenv("ELLO_DESKTOP_AVAILABLE", "1")
	outForced, _, err := runCLI([]string{"skills", "get", "ello"}, nil)
	if err != nil || !strings.Contains(outForced, "ello open file") || hits.Load() != 0 {
		t.Fatalf("ELLO_DESKTOP_AVAILABLE=1 failed: err=%v hits=%d", err, hits.Load())
	}
	t.Setenv("ELLO_DESKTOP_AVAILABLE", "")
	_ = os.Unsetenv("ELLO_DESKTOP_AVAILABLE")

	// 4. Slow server exceeding 300ms falls back safely to desktop_ui=false without error.
	slowMode.Store(true)
	start := time.Now()
	outSlow, errSlow, err := runCLI([]string{"skills", "get", "ello"}, nil)
	elapsed := time.Since(start)
	if err != nil || errSlow != "" || strings.Contains(outSlow, "ello open file") {
		t.Fatalf("slow probe should fail open to desktop_ui=false: err=%v stderr=%q", err, errSlow)
	}
	if elapsed > 1200*time.Millisecond {
		t.Fatalf("desktop probe exceeded bounded timeout budget: %s", elapsed)
	}
	slowMode.Store(false)

	// 5. Agent Run context: bot-session=true, host-admin=false.
	setupBridgeEnv(t, srv.URL)
	t.Setenv("ELLO_DESKTOP_AVAILABLE", "0")
	agentRef, agentErr, err := runCLI([]string{"skills", "get", "ello", "--reference", "bots-and-sessions"}, nil)
	if err != nil || agentErr != "" {
		t.Fatalf("Agent Run bots-and-sessions failed: err=%v stderr=%q", err, agentErr)
	}
	if !strings.Contains(agentRef, "ello bot create --offer") {
		t.Fatalf("expected bot-session section preserved in Agent Run:\n%s", agentRef)
	}
	if strings.Contains(agentRef, "Host Session Lifecycle") || strings.Contains(agentRef, "ello bot delete") {
		t.Fatalf("expected host-admin section stripped in Agent Run:\n%s", agentRef)
	}
}

func TestSkillsInstallUpdateDryRunBackupAndSymlinkGuard(t *testing.T) {
	home := t.TempDir()
	clearAllElloEnv(t, home)
	targetDir := filepath.Join(t.TempDir(), "agent-skills")

	// 1. `--dry-run` performs zero writes and yields deterministic plan_digest.
	dry1, err1, err := runCLI([]string{"skills", "install", "--dir", targetDir, "--dry-run"}, nil)
	if err != nil || err1 != "" {
		t.Fatalf("install --dry-run #1 failed: err=%v stderr=%q", err, err1)
	}
	dry2, err2, err := runCLI([]string{"skills", "install", "--dir", targetDir, "--dry-run"}, nil)
	if err != nil || err2 != "" {
		t.Fatalf("install --dry-run #2 failed: err=%v stderr=%q", err, err2)
	}
	var p1, p2 struct {
		OK         bool   `json:"ok"`
		DryRun     bool   `json:"dry_run"`
		PlanDigest string `json:"plan_digest"`
	}
	if err := json.Unmarshal([]byte(dry1), &p1); err != nil || !p1.OK || !p1.DryRun || p1.PlanDigest == "" {
		t.Fatalf("unexpected dry-run #1: %s (%v)", dry1, err)
	}
	if err := json.Unmarshal([]byte(dry2), &p2); err != nil || p1.PlanDigest != p2.PlanDigest {
		t.Fatalf("non-deterministic plan_digest: %q vs %q", p1.PlanDigest, p2.PlanDigest)
	}
	if _, statErr := os.Stat(targetDir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("--dry-run must not create targetDir, stat err=%v", statErr)
	}

	// 2. `update` on empty dir does NOT silently install uninstalled skills.
	updEmpty, _, err := runCLI([]string{"skills", "update", "--dir", targetDir}, nil)
	if err != nil {
		t.Fatalf("update on empty dir failed: %v", err)
	}
	if !strings.Contains(updEmpty, `"skip_not_installed"`) {
		t.Fatalf("expected skip_not_installed on update of empty dir: %s", updEmpty)
	}
	if _, statErr := os.Stat(filepath.Join(targetDir, "ello", "SKILL.md")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("update must not silently install missing skill, stat err=%v", statErr)
	}

	// 3. Real `install` writes SKILL.md stubs and `.ello-managed-files.json`.
	instOut, instErr, err := runCLI([]string{"skills", "install", "--dir", targetDir}, nil)
	if err != nil || instErr != "" {
		t.Fatalf("skills install failed: err=%v stderr=%q", err, instErr)
	}
	if !strings.Contains(instOut, `"installed":2`) {
		t.Fatalf("expected 2 installed skills: %s", instOut)
	}
	manifestPath := filepath.Join(targetDir, system.ManagedSkillsManifestName)
	if _, err := os.Stat(manifestPath); err != nil {
		t.Fatalf("missing managed manifest %s: %v", manifestPath, err)
	}

	// 4. Modify installed SKILL.md locally -> `update` safely skips without overwriting
	//    and reports the active custom --data-dir backup root in guidance.
	elloStubPath := filepath.Join(targetDir, "ello", "SKILL.md")
	customBody := []byte("# Custom User Edits\nDo not clobber.\n")
	if err := os.WriteFile(elloStubPath, customBody, 0o644); err != nil {
		t.Fatalf("modify SKILL.md: %v", err)
	}
	customDataDir := filepath.Join(t.TempDir(), "custom-ello-home")
	skipOut, skipErr, err := runCLI([]string{"--data-dir", customDataDir, "skills", "update", "--dir", targetDir}, nil)
	if err != nil || skipErr != "" || !strings.Contains(skipOut, `"skip_conflict"`) {
		t.Fatalf("expected skip_conflict on modified SKILL.md: err=%v stderr=%q out=%s", err, skipErr, skipOut)
	}
	var skipResp struct {
		Guidance string `json:"guidance"`
	}
	if uErr := json.Unmarshal([]byte(skipOut), &skipResp); uErr != nil {
		t.Fatalf("decode skipOut JSON: %v (%s)", uErr, skipOut)
	}
	wantBackupDir := filepath.Join(customDataDir, "skill-backups")
	if !strings.Contains(skipResp.Guidance, wantBackupDir) || strings.Contains(skipResp.Guidance, "~/.ello/skill-backups") {
		t.Fatalf("conflict guidance should report actual data-dir backup path %q, got %q", wantBackupDir, skipResp.Guidance)
	}
	afterSkip, err := os.ReadFile(elloStubPath)
	if err != nil || !bytes.Equal(afterSkip, customBody) {
		t.Fatalf("modified SKILL.md was unexpectedly overwritten on update without --force")
	}

	// 5. `update --force` backs up modified dir into <dataDir>/skill-backups/<timestamp>/ello/SKILL.md and restores official stub.
	forceOut, forceErr, err := runCLI([]string{"skills", "update", "--dir", targetDir, "--force"}, nil)
	if err != nil || forceErr != "" {
		t.Fatalf("skills update --force failed: err=%v stderr=%q", err, forceErr)
	}
	var forceResp struct {
		BackupDir string                       `json:"backup_dir"`
		Summary   system.SkillExecutionSummary `json:"summary"`
	}
	if uErr := json.Unmarshal([]byte(forceOut), &forceResp); uErr != nil || forceResp.BackupDir == "" || forceResp.Summary.BackedUp != 1 || forceResp.Summary.Updated != 1 {
		t.Fatalf("unexpected --force response: %+v err=%v raw=%s", forceResp, uErr, forceOut)
	}
	backedUpBytes, err := os.ReadFile(filepath.Join(forceResp.BackupDir, "ello", "SKILL.md"))
	if err != nil || !bytes.Equal(backedUpBytes, customBody) {
		t.Fatalf("backup did not preserve user-modified SKILL.md: err=%v content=%q", err, string(backedUpBytes))
	}
	restoredBytes, err := os.ReadFile(elloStubPath)
	if err != nil || !strings.Contains(string(restoredBytes), "ello skills get ello") {
		t.Fatalf("expected restored official stub after --force, got err=%v", err)
	}

	// 6. Symlink target directory MUST be rejected with exit code 2.
	outsideDir := t.TempDir()
	linkTarget := filepath.Join(t.TempDir(), "linked-skills")
	if symErr := os.Symlink(outsideDir, linkTarget); symErr == nil {
		_, symErrOut, runErr := runCLI([]string{"skills", "install", "--dir", linkTarget}, nil)
		var exitErr *ExitError
		if !errors.As(runErr, &exitErr) || exitErr.Code != output.ExitValidation {
			t.Fatalf("symlink --dir: expected exit 2, got err=%v stderr=%q", runErr, symErrOut)
		}
	}

	// 7. Unsafe paths, empty/whitespace/control-char --dir (zero fallback to $HOME/.agents/skills),
	//    control-char args before TrimSpace, and conflicting flags MUST all exit 2.
	defaultAgentsSkillsDir := filepath.Join(home, ".agents", "skills")
	for _, argv := range [][]string{
		{"skills", "install", "--dir", ""},
		{"skills", "install", "--dir", "   "},
		{"skills", "install", "--dir", "\n"},
		{"skills", "install", "--dir", "\t"},
		{"skills", "update", "--dir", ""},
		{"skills", "update", "--dir", "   "},
		{"skills", "install", "--dir", "../escape"},
		{"skills", "install", "--dir", "CON"},
		{"skills", "install", "--dir", "skills::$DATA"},
		{"skills", "install", "--dir", targetDir, "--agent", "claude"},
		{"skills", "install", "--all", "--skill", "ello"},
		{"skills", "install", "--agent", "invalid-agent"},
		{"skills", "install", "--dir", targetDir, "--skill", "ello\n"},
		{"skills", "install", "--dir", targetDir, "--skill", "ello\t"},
		{"skills", "install", "--dir", targetDir, "--skill", "../ello"},
		{"skills", "install", "--dir", targetDir, "--skill", "a/b"},
		{"skills", "get", "ello\n"},
		{"skills", "get", "ello\t"},
		{"skills", "get", "ello", "--reference", "terminal-and-open\n"},
		{"skills", "get", "ello", "--reference", "terminal-and-open\t"},
	} {
		_, badErrOut, runErr := runCLI(argv, nil)
		var exitErr *ExitError
		if !errors.As(runErr, &exitErr) || exitErr.Code != output.ExitValidation {
			t.Fatalf("%v: expected exit 2, got err=%v stderr=%q", argv, runErr, badErrOut)
		}
		if prob := decodeProblemDetail(t, badErrOut); prob.Code != output.CodeValidationError {
			t.Fatalf("%v: expected common.validation_error problem, got %+v", argv, prob)
		}
	}
	if _, statErr := os.Stat(defaultAgentsSkillsDir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("invalid --dir fell back to creating %s (stat err=%v)", defaultAgentsSkillsDir, statErr)
	}

	// 8. Two consecutive --force backups MUST create distinct backup directories
	//    without overwriting prior backups.
	edit1 := []byte("# Custom Edit One\n")
	if err := os.WriteFile(elloStubPath, edit1, 0o644); err != nil {
		t.Fatalf("write edit1: %v", err)
	}
	bOut1, bErr1, err := runCLI([]string{"skills", "update", "--dir", targetDir, "--force"}, nil)
	if err != nil || bErr1 != "" {
		t.Fatalf("first consecutive --force failed: err=%v stderr=%q", err, bErr1)
	}
	var bResp1 struct {
		BackupDir string `json:"backup_dir"`
	}
	if err := json.Unmarshal([]byte(bOut1), &bResp1); err != nil || bResp1.BackupDir == "" {
		t.Fatalf("decode first backup response: %v (%s)", err, bOut1)
	}

	edit2 := []byte("# Custom Edit Two\n")
	if err := os.WriteFile(elloStubPath, edit2, 0o644); err != nil {
		t.Fatalf("write edit2: %v", err)
	}
	bOut2, bErr2, err := runCLI([]string{"skills", "update", "--dir", targetDir, "--force"}, nil)
	if err != nil || bErr2 != "" {
		t.Fatalf("second consecutive --force failed: err=%v stderr=%q", err, bErr2)
	}
	var bResp2 struct {
		BackupDir string `json:"backup_dir"`
	}
	if err := json.Unmarshal([]byte(bOut2), &bResp2); err != nil || bResp2.BackupDir == "" {
		t.Fatalf("decode second backup response: %v (%s)", err, bOut2)
	}
	if bResp1.BackupDir == bResp2.BackupDir {
		t.Fatalf("consecutive --force backups collided on the same directory %q", bResp1.BackupDir)
	}
	gotB1, err := os.ReadFile(filepath.Join(bResp1.BackupDir, "ello", "SKILL.md"))
	if err != nil || !bytes.Equal(gotB1, edit1) {
		t.Fatalf("first backup lost or overwritten: err=%v content=%q", err, string(gotB1))
	}
	gotB2, err := os.ReadFile(filepath.Join(bResp2.BackupDir, "ello", "SKILL.md"))
	if err != nil || !bytes.Equal(gotB2, edit2) {
		t.Fatalf("second backup lost or overwritten: err=%v content=%q", err, string(gotB2))
	}

	// 9. --agent claude --local + --skill ello installs only 'ello' under <cwd>/.claude/skills/.
	localProj := t.TempDir()
	origWD, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	if err := os.Chdir(localProj); err != nil {
		t.Fatalf("chdir localProj: %v", err)
	}
	localOut, localErr, err := runCLI([]string{"skills", "install", "--agent", "claude", "--local", "--skill", "ello"}, nil)
	if err != nil || localErr != "" || !strings.Contains(localOut, `"installed":1`) {
		t.Fatalf("--agent claude --local --skill ello failed: err=%v stderr=%q out=%s", err, localErr, localOut)
	}
	if _, err := os.Stat(filepath.Join(localProj, ".claude", "skills", "ello", "SKILL.md")); err != nil {
		t.Fatalf("missing local claude skill stub: %v", err)
	}
	if _, err := os.Stat(filepath.Join(localProj, ".claude", "skills", "ello-help", "SKILL.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected ello-help installed when only --skill ello requested: stat err=%v", err)
	}
}

// TestSkillsCommandTreeAndReferenceCrossIntegrity enforces Gate 5:
//  1. Every `--reference <name>` mentioned in `skills-src/guides/ello.md` exists
//     in the embedded `skillsdata` bundle and is non-empty.
//  2. Every `ello <subcommand>` invocation across all `skills-src/**` files maps
//     to a real subcommand registered on `NewRootCmd()`.
//  3. Zero removed/obsolete commands or terms (`swarm`, `space`, `config`,
//     `terminal attach`, `--text`, `personal`) appear anywhere in `skills-src/**`
//     or embedded `skillsdata`.
func TestSkillsCommandTreeAndReferenceCrossIntegrity(t *testing.T) {
	bundle, err := skillsdata.Load()
	if err != nil {
		t.Fatalf("skillsdata.Load: %v", err)
	}
	elloTopic, ok := bundle.TopicByName("ello")
	if !ok {
		t.Fatal("missing built-in 'ello' topic in skillsdata")
	}

	// Build exact set of registered top-level commands + aliases from NewRootCmd().
	var outBuf, errBuf bytes.Buffer
	root := NewRootCmd(&outBuf, &errBuf)
	registered := map[string]bool{"help": true}
	for _, sub := range root.Commands() {
		registered[sub.Name()] = true
		for _, alias := range sub.Aliases {
			registered[alias] = true
		}
	}

	repoRoot := findRepoRootFromCLITest(t)
	guideBytes, err := os.ReadFile(filepath.Join(repoRoot, "skills-src", "guides", "ello.md"))
	if err != nil {
		t.Fatalf("read skills-src/guides/ello.md: %v", err)
	}
	guideText := string(guideBytes)

	// 1. Validate every `--reference <name>` (and topic table backtick entry) in guides/ello.md.
	refFlagRe := regexp.MustCompile(`--reference\s+([a-z0-9][a-z0-9./-]*)`)
	for _, m := range refFlagRe.FindAllStringSubmatch(guideText, -1) {
		refName := m[1]
		ref, found := elloTopic.ReferenceByName(refName)
		if !found || strings.TrimSpace(ref.Content) == "" {
			t.Fatalf("skills-src/guides/ello.md references %q which is missing or empty in skillsdata", refName)
		}
	}
	// Also verify every row in Section 7 Reference Manuals table exists in skillsdata.
	tableRefRe := regexp.MustCompile("(?m)^\\|\\s*`([a-z0-9-]+)`\\s*\\|")
	tableMatches := tableRefRe.FindAllStringSubmatch(guideText, -1)
	if len(tableMatches) != 6 {
		t.Fatalf("expected 6 reference rows in guides/ello.md router table, found %d", len(tableMatches))
	}
	for _, m := range tableMatches {
		ref, found := elloTopic.ReferenceByName(m[1])
		if !found || strings.TrimSpace(ref.Content) == "" {
			t.Fatalf("router table entry %q missing or empty in skillsdata", m[1])
		}
	}

	// 2. Scan every markdown file under skills-src/ for `ello <subcommand>` and banned terms.
	cmdRe := regexp.MustCompile("(?m)(?:`|\\$\\s*|^\\s*)ello\\s+([a-z][a-z0-9-]*)\\b")
	bannedPatterns := []struct {
		label string
		re    *regexp.Regexp
	}{
		{"swarm", regexp.MustCompile(`(?i)\bswarm\b`)},
		{"space", regexp.MustCompile(`(?i)\bello\s+space\b`)},
		{"config", regexp.MustCompile(`(?i)\bello\s+config\b`)},
		{"workflow", regexp.MustCompile(`(?i)\bello\s+workflow\b`)},
		{"github watch-pr", regexp.MustCompile(`(?i)\bello\s+github\s+(?:watch-pr|unwatch)\b`)},
		{"terminal attach", regexp.MustCompile(`(?i)\bterminal\s+attach\b`)},
		{"--text", regexp.MustCompile(`--text\b`)},
		{"personal", regexp.MustCompile(`(?i)\bpersonal\b`)},
	}

	skillsSrcRoot := filepath.Join(repoRoot, "skills-src")
	if err := filepath.WalkDir(skillsSrcRoot, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".md") {
			return nil
		}
		raw, rErr := os.ReadFile(p)
		if rErr != nil {
			return rErr
		}
		rel, _ := filepath.Rel(repoRoot, p)
		text := string(raw)

		for _, m := range cmdRe.FindAllStringSubmatch(text, -1) {
			sub := m[1]
			if !registered[sub] {
				t.Errorf("%s references unregistered top-level CLI command 'ello %s'", filepath.ToSlash(rel), sub)
			}
		}
		for _, bp := range bannedPatterns {
			if bp.re.MatchString(text) {
				t.Errorf("%s contains banned obsolete command or term %q", filepath.ToSlash(rel), bp.label)
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("walk skills-src: %v", err)
	}
}

func findRepoRootFromCLITest(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	dir := filepath.Dir(thisFile)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.work")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate repo root from %s", thisFile)
		}
		dir = parent
	}
}

func TestSkillsHeadlessHeadingRenumberingAndCrossEngineGuardrails(t *testing.T) {
	tmp := t.TempDir()
	clearAllElloEnv(t, tmp)
	t.Setenv("ELLO_URL", "http://127.0.0.1:1")

	h2NumRe := regexp.MustCompile(`(?m)^## (\d+)\.\s`)

	assertSequentialHeadings := func(t *testing.T, label, md string, wantCount int) {
		t.Helper()
		matches := h2NumRe.FindAllStringSubmatch(md, -1)
		if len(matches) != wantCount {
			t.Fatalf("%s: got %d numbered H2 headings, want %d (matches=%v)", label, len(matches), wantCount, matches)
		}
		for i, m := range matches {
			want := string(rune('1' + i))
			if m[1] != want {
				t.Fatalf("%s: heading[%d] has number %q, want continuous %q (matches=%v)", label, i, m[1], want, matches)
			}
		}
	}

	// 1. Headless `ello skills get ello` strips desktop-ui and renumbers sections 1..6 cleanly.
	t.Setenv("ELLO_DESKTOP_AVAILABLE", "0")
	headlessGuide, stderr, err := runCLI([]string{"skills", "get", "ello"}, nil)
	if err != nil || stderr != "" {
		t.Fatalf("headless skills get ello: err=%v stderr=%q", err, stderr)
	}
	assertSequentialHeadings(t, "headless guides/ello.md", headlessGuide, 6)

	// Verify AGY background command anti-polling rule and PTY CRLF guardrail in main guide.
	if !strings.Contains(headlessGuide, "schedule") || !strings.Contains(headlessGuide, "manage_task") {
		t.Fatalf("guides/ello.md missing AGY background command anti-polling rule (schedule / manage_task)")
	}
	if !strings.Contains(headlessGuide, `\r\n`) || !strings.Contains(headlessGuide, "cat -A") {
		t.Fatalf("guides/ello.md missing PTY CRLF translation warning")
	}

	// 2. Desktop-enabled `ello skills get ello` keeps all 7 sections 1..7 continuously.
	t.Setenv("ELLO_DESKTOP_AVAILABLE", "1")
	desktopGuide, stderr, err := runCLI([]string{"skills", "get", "ello"}, nil)
	if err != nil || stderr != "" {
		t.Fatalf("desktop skills get ello: err=%v stderr=%q", err, stderr)
	}
	assertSequentialHeadings(t, "desktop guides/ello.md", desktopGuide, 7)

	// 3. Headless `terminal-and-open` strips desktop-ui and renumbers sections 1..3 continuously,
	//    and includes the PTY CRLF guardrail.
	t.Setenv("ELLO_DESKTOP_AVAILABLE", "0")
	termRef, stderr, err := runCLI([]string{"skills", "get", "ello", "--reference", "terminal-and-open"}, nil)
	if err != nil || stderr != "" {
		t.Fatalf("headless terminal-and-open: err=%v stderr=%q", err, stderr)
	}
	assertSequentialHeadings(t, "headless terminal-and-open.md", termRef, 3)
	if !strings.Contains(termRef, `\r\n`) || !strings.Contains(termRef, "CRLF") || !strings.Contains(termRef, "git diff") {
		t.Fatalf("terminal-and-open.md missing PTY CRLF guardrail:\n%s", termRef)
	}

	// 4. `automations-and-events` includes the AGY background command anti-polling guardrail.
	autoRef, stderr, err := runCLI([]string{"skills", "get", "ello", "--reference", "automations-and-events"}, nil)
	if err != nil || stderr != "" {
		t.Fatalf("automations-and-events: err=%v stderr=%q", err, stderr)
	}
	if !strings.Contains(autoRef, "schedule") || !strings.Contains(autoRef, "manage_task") {
		t.Fatalf("automations-and-events.md missing AGY background command anti-polling rule:\n%s", autoRef)
	}
}
