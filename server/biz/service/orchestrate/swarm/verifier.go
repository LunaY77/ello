package swarm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/envguard"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/proc"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

const (
	verifierKillGrace   = 2 * time.Second
	maxExpectedOutputs  = 100
	maxOutputPathLength = 512
)

var (
	handoffPayloadAllowedFields = []string{
		"base_sha",
		"branch",
		"changed_files",
		"detail_session_ref",
		"dispatch_id",
		"head_sha",
		"schema_version",
		"summary",
		"task_id",
		"unresolved_risks",
		"verification_receipt_id",
		"worktree_id",
	}

	verificationPolicyAllowedFields = []string{
		"command",
		"expected_outputs",
		"require_clean_git",
		"require_independent_review",
		"reviewer_bot_id",
		"timeout_seconds",
	}
)

const (
	handoffPayloadUsageHint = `Allowed HandoffPayload fields: base_sha, branch, changed_files, detail_session_ref, dispatch_id, head_sha, schema_version, summary, task_id, unresolved_risks, verification_receipt_id, worktree_id. Example: {"schema_version":"1.0","task_id":"stask_...","dispatch_id":"sdsp_...","summary":"Implemented and tested","changed_files":[{"path":"main.go","added":10,"removed":2}],"unresolved_risks":[]}`

	verificationPolicyUsageHint = `Allowed VerificationPolicy fields: command, expected_outputs, require_clean_git, require_independent_review, reviewer_bot_id, timeout_seconds. Example: {"command":"go test ./...","expected_outputs":["report.md"],"timeout_seconds":300,"require_clean_git":true,"require_independent_review":false,"reviewer_bot_id":"bot_..."}`
)

// VerifierExecFunc executes a tokenized verification command without invoking a
// shell and returns (exitCode, combinedStdoutStderr).
type VerifierExecFunc func(ctx context.Context, argv []string, cwd string, timeout time.Duration) (int, string)

// ValidateHandoffPayload strictly validates a worker HandoffPayload JSON object
// (exact case-sensitive keys, required non-null fields, schema_version="1.0",
// and the 4 KB UTF-8 hard size cap). Unknown fields return HTTP 422
// VALIDATION_ERROR listing every legal field name and an actionable usage_hint.
func ValidateHandoffPayload(raw json.RawMessage) (HandoffPayload, string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return HandoffPayload{}, "", errno.ValidationError.WithMessage("HandoffPayload must be a JSON object.").
			WithDetails(map[string]string{"usage_hint": handoffPayloadUsageHint})
	}
	allowedKeys := sliceToSet(handoffPayloadAllowedFields)
	nonNullKeys := []string{"schema_version", "task_id", "dispatch_id", "summary", "changed_files", "unresolved_risks"}
	if err := checkStrictObjectKeys(trimmed, "HandoffPayload", handoffPayloadAllowedFields, allowedKeys, nonNullKeys, handoffPayloadUsageHint, errno.ValidationError); err != nil {
		return HandoffPayload{}, "", err
	}

	var payload HandoffPayload
	payload.SchemaVersion = "1.0"
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&payload); err != nil {
		return HandoffPayload{}, "", errno.ValidationError.WithMessage(fmt.Sprintf("Invalid HandoffPayload schema: %v", err)).
			WithDetails(map[string]string{
				"allowed_fields": strings.Join(handoffPayloadAllowedFields, ", "),
				"usage_hint":     handoffPayloadUsageHint,
			})
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return HandoffPayload{}, "", errno.ValidationError.WithMessage("Unexpected trailing tokens in HandoffPayload.")
	}
	if payload.SchemaVersion != "1.0" {
		return HandoffPayload{}, "", errno.ValidationError.WithMessage("HandoffPayload schema_version must be '1.0'.")
	}
	if strings.TrimSpace(payload.TaskID) == "" || strings.TrimSpace(payload.DispatchID) == "" {
		return HandoffPayload{}, "", errno.ValidationError.WithMessage("HandoffPayload requires non-empty task_id and dispatch_id.")
	}
	summaryLen := utf8.RuneCountInString(strings.TrimSpace(payload.Summary))
	if summaryLen == 0 || summaryLen > 2000 {
		return HandoffPayload{}, "", errno.ValidationError.WithMessage("HandoffPayload summary length must be between 1 and 2000 characters.")
	}
	for _, cf := range payload.ChangedFiles {
		if strings.TrimSpace(cf.Path) == "" || len(cf.Path) > maxOutputPathLength || cf.Added < 0 || cf.Removed < 0 {
			return HandoffPayload{}, "", errno.ValidationError.WithMessage("Invalid changed_files entry in HandoffPayload.")
		}
	}
	if payload.ChangedFiles == nil {
		payload.ChangedFiles = []HandoffChangedFile{}
	}
	if payload.UnresolvedRisks == nil {
		payload.UnresolvedRisks = []string{}
	}
	encoded, err := ports.MarshalJSONNoEscape(payload)
	if err != nil {
		return HandoffPayload{}, "", fmt.Errorf("marshal handoff payload: %w", err)
	}
	if len(encoded) > MaxHandoffPayloadBytes {
		return HandoffPayload{}, "", errno.SwarmInvalidState.WithMessage(
			fmt.Sprintf("HandoffPayload exceeds %d bytes limit (got %d bytes).", MaxHandoffPayloadBytes, len(encoded)),
		).WithDetails(map[string]string{
			"max_bytes":    fmt.Sprintf("%d", MaxHandoffPayloadBytes),
			"actual_bytes": fmt.Sprintf("%d", len(encoded)),
		})
	}
	return payload, string(encoded), nil
}

// ParseVerificationPolicy strictly validates and normalizes a VerificationPolicy
// JSON object, including safe relative paths in expected_outputs and direct-argv
// command syntax (rejecting shell operators like '&&' or '|').
func ParseVerificationPolicy(raw json.RawMessage) (*VerificationPolicy, string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, "", nil
	}
	if trimmed[0] != '{' {
		return nil, "", errno.ValidationError.WithMessage("verification_policy must be a JSON object.").
			WithDetails(map[string]string{"usage_hint": verificationPolicyUsageHint})
	}
	allowedKeys := sliceToSet(verificationPolicyAllowedFields)
	nonNullKeys := []string{"timeout_seconds", "require_clean_git", "require_independent_review"}
	if err := checkStrictObjectKeys(trimmed, "VerificationPolicy", verificationPolicyAllowedFields, allowedKeys, nonNullKeys, verificationPolicyUsageHint, errno.ValidationError); err != nil {
		return nil, "", err
	}

	policy := VerificationPolicy{
		TimeoutSeconds:  DefaultVerifierTimeoutSeconds,
		RequireCleanGit: true,
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&policy); err != nil {
		return nil, "", errno.ValidationError.WithMessage(fmt.Sprintf("Invalid verification_policy: %v", err)).
			WithDetails(map[string]string{
				"allowed_fields": strings.Join(verificationPolicyAllowedFields, ", "),
				"usage_hint":     verificationPolicyUsageHint,
			})
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, "", errno.ValidationError.WithMessage("Unexpected trailing tokens in verification_policy.")
	}
	if policy.TimeoutSeconds < 1 || policy.TimeoutSeconds > 3600 {
		return nil, "", errno.ValidationError.WithMessage("verification_policy timeout_seconds must be between 1 and 3600.")
	}
	if policy.Command != nil {
		cmdTrim := strings.TrimSpace(*policy.Command)
		if cmdTrim == "" || len(cmdTrim) > 2000 {
			return nil, "", errno.ValidationError.WithMessage("verification_policy command length must be between 1 and 2000.")
		}
		if _, argvErr := ports.SplitPOSIXArgv(cmdTrim); argvErr != nil {
			return nil, "", errno.ValidationError.WithMessage(
				fmt.Sprintf("Invalid verification_policy command syntax (direct argv only, no shell operators like '&&' or '|'): %v", argvErr),
			).WithDetails(map[string]string{
				"field":      "command",
				"usage_hint": "Pass a single direct-argv command without shell operators (e.g. \"go test ./...\" instead of \"cd server && go test ./...\"); commands execute with cwd set to the task worktree root.",
			})
		}
		policy.Command = &cmdTrim
	}
	if len(policy.ExpectedOutputs) > 0 {
		normalized, outErr := validateExpectedOutputs(policy.ExpectedOutputs)
		if outErr != nil {
			return nil, "", outErr
		}
		policy.ExpectedOutputs = normalized
	}
	policy.ReviewerBotID = ports.CleanOptionalText(policy.ReviewerBotID)
	encoded, err := ports.MarshalJSONNoEscape(policy)
	if err != nil {
		return nil, "", fmt.Errorf("marshal verification_policy: %w", err)
	}
	return &policy, string(encoded), nil
}

// policyNeedsWorkspace reports whether policy requires a valid on-disk worktree
// directory during deterministic verification (command execution, git cleanliness
// checks, or expected_outputs artifact checks).
func policyNeedsWorkspace(policy *VerificationPolicy) bool {
	if policy == nil {
		return false
	}
	if policy.RequireCleanGit {
		return true
	}
	if policy.Command != nil && strings.TrimSpace(*policy.Command) != "" {
		return true
	}
	return len(policy.ExpectedOutputs) > 0
}

// validateExpectedOutputs strictly verifies that every expected_outputs entry is
// a safe relative path confined within the task's working directory (rejecting
// absolute paths, drive-relative paths, '..' traversal, NTFS ADS, Windows
// extended prefixes, trailing dots/spaces, and Windows reserved device names).
func validateExpectedOutputs(raw []string) ([]string, error) {
	if len(raw) > maxExpectedOutputs {
		return nil, errno.ValidationError.WithMessage(
			fmt.Sprintf("verification_policy expected_outputs supports at most %d entries.", maxExpectedOutputs),
		)
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, entry := range raw {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" || len(trimmed) > maxOutputPathLength {
			return nil, errno.ValidationError.WithMessage("Each expected_outputs entry must be a non-empty relative path (<= 512 chars).")
		}
		if err := safefs.RejectForbiddenRawSyntax(trimmed); err != nil {
			return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid expected_outputs path %q: %v", entry, err))
		}
		if filepath.IsAbs(trimmed) || strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, `\`) ||
			(len(trimmed) >= 2 && safefs.IsASCIIAlpha(trimmed[0]) && trimmed[1] == ':') {
			return nil, errno.ValidationError.WithMessage(fmt.Sprintf("expected_outputs path %q must be a relative path inside the workspace.", entry))
		}
		slash := strings.ReplaceAll(trimmed, `\`, "/")
		if safefs.HasUnsafeSegment(slash) {
			return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Unsafe segment in expected_outputs path %q (traversal, trailing dot/space, and reserved device names are forbidden).", entry))
		}
		cleaned := filepath.ToSlash(filepath.Clean(filepath.FromSlash(slash)))
		if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
			return nil, errno.ValidationError.WithMessage(fmt.Sprintf("expected_outputs path %q escapes workspace root.", entry))
		}
		if safefs.HasUnsafeSegment(cleaned) {
			return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Unsafe segment in expected_outputs path %q.", entry))
		}
		if _, dup := seen[cleaned]; !dup {
			seen[cleaned] = struct{}{}
			out = append(out, cleaned)
		}
	}
	return out, nil
}

func sliceToSet(items []string) map[string]bool {
	set := make(map[string]bool, len(items))
	for _, item := range items {
		set[item] = true
	}
	return set
}

func checkStrictObjectKeys(
	raw []byte,
	schemaName string,
	allowedList []string,
	allowed map[string]bool,
	nonNull []string,
	usageHint string,
	baseErr errno.ErrNo,
) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return baseErr.WithMessage(fmt.Sprintf("Expected a valid %s JSON object.", schemaName)).
			WithDetails(map[string]string{
				"schema":         schemaName,
				"allowed_fields": strings.Join(allowedList, ", "),
				"usage_hint":     usageHint,
			})
	}
	var unknown []string
	for k := range fields {
		if !allowed[k] {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		allowedJoined := strings.Join(allowedList, ", ")
		return baseErr.WithMessage(
			fmt.Sprintf("Unknown field %q in %s. Allowed fields: %s.", unknown[0], schemaName, allowedJoined),
		).WithDetails(map[string]string{
			"schema":         schemaName,
			"unknown_field":  unknown[0],
			"allowed_fields": allowedJoined,
			"usage_hint":     usageHint,
		})
	}
	for _, k := range nonNull {
		if val, ok := fields[k]; ok && bytes.Equal(bytes.TrimSpace(val), []byte("null")) {
			return baseErr.WithMessage(fmt.Sprintf("Field %q in %s cannot be null.", k, schemaName)).
				WithDetails(map[string]string{
					"schema":     schemaName,
					"field":      k,
					"usage_hint": usageHint,
				})
		}
	}
	return nil
}

// summarizeFailureHeadTail compacts long deterministic failure output into a
// bounded head+tail summary (at most maxRunes Unicode code points) so rework
// notes and coordinator notifications stay concise while preserving both the
// leading context and trailing error lines. Full output remains in the receipt's
// stdout_tail and stderr_tail fields.
func summarizeFailureHeadTail(raw string, maxRunes int) string {
	trimmed := strings.TrimSpace(raw)
	if maxRunes <= 0 {
		maxRunes = MaxFailureSummaryRunes
	}
	runes := []rune(trimmed)
	if len(runes) <= maxRunes {
		return trimmed
	}
	const sep = "\n... [truncated; full output in receipt stdout_tail/stderr_tail] ...\n"
	sepRunes := []rune(sep)
	if maxRunes <= len(sepRunes)+20 {
		return string(runes[:maxRunes])
	}
	budget := maxRunes - len(sepRunes)
	headLen := budget / 2
	tailLen := budget - headLen
	return strings.TrimRight(string(runes[:headLen]), " \t\n") + sep + strings.TrimLeft(string(runes[len(runes)-tailLen:]), " \t\n")
}

// VerifierGate executes deterministic verification commands in a target
// worktree under process-tree confinement and records independent reviewer verdicts.
type VerifierGate struct {
	db             *dal.DBPair
	runExec        VerifierExecFunc
	customExecUsed bool
}

// NewSwarmVerifierGate constructs a VerifierGate backed by db.
func NewSwarmVerifierGate(db *dal.DBPair) *VerifierGate {
	return &VerifierGate{
		db:      db,
		runExec: defaultVerifierExec,
	}
}

// SetExecFunc overrides the command execution seam (used by deterministic unit tests).
func (g *VerifierGate) SetExecFunc(fn VerifierExecFunc) {
	if fn != nil {
		g.runExec = fn
		g.customExecUsed = true
	}
}

// DeterministicGateInput carries inputs for running the deterministic verifier.
type DeterministicGateInput struct {
	TaskID          string
	DispatchID      string
	WorktreePath    string
	Policy          VerificationPolicy
	FallbackHeadSHA string
}

// DeterministicGateOutcome carries the persisted receipt row alongside runtime
// execution metadata (resolved cwd and separate stdout/stderr tails).
type DeterministicGateOutcome struct {
	Receipt    *model.VerificationReceipt
	Passed     bool
	Cwd        string
	StdoutTail string
	StderrTail string
}

// RunDeterministicGate executes git cleanliness, command verification, and
// expected_outputs artifact verification, then persists a verification_receipts
// record atomically.
func (g *VerifierGate) RunDeterministicGate(ctx context.Context, in DeterministicGateInput) (DeterministicGateOutcome, error) {
	headSHA := strings.TrimSpace(in.FallbackHeadSHA)
	if headSHA == "" {
		headSHA = "no-worktree"
	}
	wtPath := strings.TrimSpace(in.WorktreePath)
	wtExists := false
	if wtPath != "" {
		if st, err := os.Stat(wtPath); err == nil && st.IsDir() {
			wtExists = true
		}
	}

	var (
		dirtyLines []string
		gitErrMsg  string
	)
	if wtPath != "" && wtExists {
		gitHead, gitDirty, gitErr := g.readWorktreeGitState(ctx, wtPath)
		if gitErr == "" && gitHead != "" {
			headSHA = gitHead
		}
		dirtyLines = gitDirty
		gitErrMsg = gitErr
	}

	cmdStr := "git-clean-check"
	switch {
	case in.Policy.Command != nil && strings.TrimSpace(*in.Policy.Command) != "":
		cmdStr = strings.TrimSpace(*in.Policy.Command)
	case !in.Policy.RequireCleanGit && len(in.Policy.ExpectedOutputs) > 0:
		cmdStr = "expected-outputs-check"
	}

	exitCode, stdoutTail, stderrTail := g.evaluateGateOutcome(ctx, wtPath, wtExists, dirtyLines, gitErrMsg, in.Policy)
	stdoutTail = truncateUTF8Tail(stdoutTail, MaxReceiptStdoutBytes)
	stderrTail = truncateUTF8Tail(stderrTail, MaxReceiptStdoutBytes)

	persistedTail := stdoutTail
	if stderrTail != "" {
		if persistedTail != "" {
			persistedTail = truncateUTF8Tail(persistedTail+"\n[stderr]\n"+stderrTail, MaxReceiptStdoutBytes)
		} else {
			persistedTail = stderrTail
		}
	}

	receiptID, err := constants.NewPrefixedID(constants.PrefixVerificationReceipt)
	if err != nil {
		return DeterministicGateOutcome{}, err
	}
	receipt := &model.VerificationReceipt{
		ID:         receiptID,
		TaskID:     in.TaskID,
		DispatchID: in.DispatchID,
		HeadSHA:    headSHA,
		Command:    cmdStr,
		ExitCode:   int64(exitCode),
		StdoutTail: persistedTail,
		VerifiedAt: g.db.NowISO(),
	}
	if err := g.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.VerificationReceipt.WithContext(ctx).Create(receipt)
	}); err != nil {
		return DeterministicGateOutcome{}, err
	}
	return DeterministicGateOutcome{
		Receipt:    receipt,
		Passed:     exitCode == 0,
		Cwd:        wtPath,
		StdoutTail: stdoutTail,
		StderrTail: stderrTail,
	}, nil
}

// evaluateGateOutcome enforces fail-closed worktree, git-cleanliness,
// verification command, and expected_outputs artifact checks.
func (g *VerifierGate) evaluateGateOutcome(
	ctx context.Context,
	wtPath string,
	wtExists bool,
	dirtyLines []string,
	gitErrMsg string,
	policy VerificationPolicy,
) (exitCode int, stdoutTail string, stderrTail string) {
	if wtPath == "" && policyNeedsWorkspace(&policy) {
		return 1, "", "Worktree path is required when deterministic verification (command, require_clean_git, or expected_outputs) is enabled."
	}
	if wtPath != "" && !wtExists && policyNeedsWorkspace(&policy) {
		return 1, "", "Target worktree directory does not exist for deterministic verification."
	}
	if policy.RequireCleanGit {
		if wtPath != "" && gitErrMsg != "" {
			return 1, "", truncateUTF8Tail("Failed to read git state for verification: "+gitErrMsg, MaxReceiptStdoutBytes)
		}
		if wtPath != "" && len(dirtyLines) > 0 {
			shown := dirtyLines
			if len(shown) > 20 {
				shown = shown[:20]
			}
			return 1, "", truncateUTF8Tail(
				fmt.Sprintf("Dirty worktree detected (%d uncommitted entries):\n%s", len(dirtyLines), strings.Join(shown, "\n")),
				MaxReceiptStdoutBytes,
			)
		}
	}

	var cmdOut, cmdErr string
	if policy.Command != nil && strings.TrimSpace(*policy.Command) != "" {
		argv, err := ports.SplitPOSIXArgv(*policy.Command)
		if err != nil {
			return 1, "", truncateUTF8Tail("Invalid verification command syntax: "+err.Error(), MaxReceiptStdoutBytes)
		}
		if len(argv) == 0 {
			return 1, "", "Empty verification command."
		}
		timeout := time.Duration(policy.TimeoutSeconds) * time.Second
		if timeout <= 0 {
			timeout = DefaultVerifierTimeoutSeconds * time.Second
		}
		if g.customExecUsed {
			code, combined := g.runExec(ctx, argv, wtPath, timeout)
			cmdOut = combined
			if code != 0 {
				return code, cmdOut, ""
			}
		} else {
			code, outStr, errStr := defaultVerifierExecSplit(ctx, argv, wtPath, timeout)
			cmdOut, cmdErr = outStr, errStr
			if code != 0 {
				return code, cmdOut, cmdErr
			}
		}
	}

	if len(policy.ExpectedOutputs) > 0 {
		if missingMsg := checkExpectedOutputsInDir(wtPath, policy.ExpectedOutputs); missingMsg != "" {
			if cmdErr != "" {
				cmdErr = cmdErr + "\n" + missingMsg
			} else {
				cmdErr = missingMsg
			}
			return 1, cmdOut, cmdErr
		}
	}

	if cmdOut == "" && cmdErr == "" {
		switch {
		case len(policy.ExpectedOutputs) > 0:
			cmdOut = fmt.Sprintf("Verified %d expected output(s).", len(policy.ExpectedOutputs))
		case policy.RequireCleanGit:
			cmdOut = "Clean worktree verified."
		default:
			cmdOut = "Verification passed."
		}
	}
	return 0, cmdOut, cmdErr
}

// checkExpectedOutputsInDir confines verification strictly inside wtPath using
// safefs.Sandbox (Go 1.25 os.Root + ancestor symlink/NTFS junction checks) and
// reports any missing file or empty directory.
func checkExpectedOutputsInDir(wtPath string, expected []string) string {
	sb, err := safefs.Open(wtPath)
	if err != nil {
		return fmt.Sprintf("Failed to open workspace sandbox for expected_outputs check: %v", err)
	}
	defer func() { _ = sb.Close() }()

	var failures []string
	for _, rel := range expected {
		relSlash, _, rErr := sb.Resolve(rel, false)
		if rErr != nil {
			failures = append(failures, fmt.Sprintf("%s (unsafe path: %v)", rel, rErr))
			continue
		}
		info, sErr := sb.OSRoot().Stat(relSlash)
		if sErr != nil {
			if errors.Is(sErr, os.ErrNotExist) {
				failures = append(failures, fmt.Sprintf("%s (missing)", rel))
			} else {
				failures = append(failures, fmt.Sprintf("%s (stat error: %v)", rel, sErr))
			}
			continue
		}
		if info.IsDir() {
			dirFile, oErr := sb.OSRoot().Open(relSlash)
			if oErr != nil {
				failures = append(failures, fmt.Sprintf("%s (open dir error: %v)", rel, oErr))
				continue
			}
			entries, dErr := dirFile.ReadDir(1)
			_ = dirFile.Close()
			if dErr != nil && !errors.Is(dErr, io.EOF) {
				failures = append(failures, fmt.Sprintf("%s (read dir error: %v)", rel, dErr))
			} else if len(entries) == 0 {
				failures = append(failures, fmt.Sprintf("%s (empty directory)", rel))
			}
		}
	}
	if len(failures) == 0 {
		return ""
	}
	return fmt.Sprintf("Missing or empty expected_outputs under %s: %s", sb.RootDir(), strings.Join(failures, ", "))
}

func (g *VerifierGate) readWorktreeGitState(ctx context.Context, wtPath string) (headSHA string, dirty []string, errMsg string) {
	headCode, headOut := g.runExec(ctx, []string{"git", "rev-parse", "HEAD"}, wtPath, 15*time.Second)
	headSHA = "unknown"
	if headCode == 0 && strings.TrimSpace(headOut) != "" {
		headSHA = strings.TrimSpace(strings.Split(headOut, "\n")[0])
	}
	statusCode, statusOut := g.runExec(ctx, []string{"git", "status", "--porcelain"}, wtPath, 15*time.Second)
	if statusCode == 0 && statusOut != "" {
		for _, line := range strings.Split(statusOut, "\n") {
			if strings.TrimSpace(line) != "" {
				dirty = append(dirty, line)
			}
		}
	}
	var errs []string
	if headCode != 0 {
		errs = append(errs, fmt.Sprintf("git rev-parse HEAD failed (exit %d): %s", headCode, headOut))
	}
	if statusCode != 0 {
		errs = append(errs, fmt.Sprintf("git status --porcelain failed (exit %d): %s", statusCode, statusOut))
	}
	return headSHA, dirty, strings.Join(errs, "; ")
}

// RecordReviewInput carries parameters for recording an independent review verdict.
type RecordReviewInput struct {
	ReceiptID             string
	ReviewerBotID         string
	WorkerBotID           *string
	Verdict               VerificationVerdict
	Notes                 *string
	ExpectedTaskID        string
	ExpectedDispatchID    string
	ExpectedReviewerBotID *string
}

// RecordIndependentReview records a reviewer's verdict while enforcing
// non-self-review, designated reviewer checks, active-dispatch fencing (409
// STALE_DISPATCH), and deterministic gate pass requirements.
func (g *VerifierGate) RecordIndependentReview(ctx context.Context, in RecordReviewInput) (*model.VerificationReceipt, error) {
	if in.WorkerBotID != nil && *in.WorkerBotID == in.ReviewerBotID {
		return nil, errno.SwarmScopeForbidden.WithMessage(
			fmt.Sprintf("Bot %q cannot independently review its own task.", in.ReviewerBotID),
		).WithDetails(map[string]string{
			"reviewer_bot_id": in.ReviewerBotID,
			"worker_bot_id":   *in.WorkerBotID,
		})
	}
	if in.ExpectedReviewerBotID != nil && *in.ExpectedReviewerBotID != in.ReviewerBotID {
		return nil, errno.SwarmScopeForbidden.WithMessage(
			fmt.Sprintf("Bot %q is not the designated reviewer %q.", in.ReviewerBotID, *in.ExpectedReviewerBotID),
		).WithDetails(map[string]string{
			"reviewer_bot_id":          in.ReviewerBotID,
			"expected_reviewer_bot_id": *in.ExpectedReviewerBotID,
		})
	}

	var updated *model.VerificationReceipt
	err := g.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		row, qErr := tx.VerificationReceipt.WithContext(ctx).
			Where(tx.VerificationReceipt.ID.Eq(in.ReceiptID)).
			First()
		if qErr != nil {
			if errors.Is(qErr, gorm.ErrRecordNotFound) {
				return nil, errno.SwarmTargetNotFound.WithMessage(fmt.Sprintf("Verification receipt %q was not found.", in.ReceiptID))
			}
			return nil, qErr
		}
		if in.ExpectedTaskID != "" && row.TaskID != in.ExpectedTaskID {
			return nil, errno.SwarmScopeForbidden.WithMessage(
				fmt.Sprintf("Verification receipt %q belongs to task %q, not %q.", in.ReceiptID, row.TaskID, in.ExpectedTaskID),
			)
		}
		if in.ExpectedDispatchID != "" && row.DispatchID != in.ExpectedDispatchID {
			return nil, errno.StaleDispatch.WithMessage(
				fmt.Sprintf("Verification receipt %q belongs to stale dispatch %q; active dispatch is %q.", in.ReceiptID, row.DispatchID, in.ExpectedDispatchID),
			).WithDetails(map[string]string{
				"receipt_id":         in.ReceiptID,
				"dispatch_id":        row.DispatchID,
				"active_dispatch_id": in.ExpectedDispatchID,
			})
		}
		if in.Verdict == VerdictApproved && row.ExitCode != 0 {
			return nil, errno.SwarmInvalidState.WithMessage(
				fmt.Sprintf("Cannot approve verification receipt %q because deterministic gate failed (exit_code=%d).", in.ReceiptID, row.ExitCode),
			)
		}
		if _, uErr := tx.VerificationReceipt.WithContext(ctx).
			Where(tx.VerificationReceipt.ID.Eq(in.ReceiptID)).
			UpdateSimple(
				tx.VerificationReceipt.ReviewerBotID.Value(in.ReviewerBotID),
				tx.VerificationReceipt.ReviewVerdict.Value(string(in.Verdict)),
				ports.NullableStringAssign(tx.VerificationReceipt.ReviewNotes, in.Notes),
			); uErr != nil {
			return nil, uErr
		}
		rev := string(in.Verdict)
		row.ReviewerBotID = &in.ReviewerBotID
		row.ReviewVerdict = &rev
		row.ReviewNotes = in.Notes
		updated = row
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// defaultVerifierExec executes argv directly (no shell) under a mandatory
// proc.TreeGuard and returns combined output for single-string callers.
func defaultVerifierExec(ctx context.Context, argv []string, cwd string, timeout time.Duration) (int, string) {
	code, outStr, errStr := defaultVerifierExecSplit(ctx, argv, cwd, timeout)
	if errStr == "" {
		return code, outStr
	}
	if outStr == "" {
		return code, errStr
	}
	return code, truncateUTF8Tail(outStr+"\n"+errStr, MaxReceiptStdoutBytes)
}

// defaultVerifierExecSplit executes argv directly (no shell) under a mandatory
// proc.TreeGuard and sanitized environment (via pkg/envguard), capturing stdout
// and stderr separately so receipts retain both streams cleanly. Failure to
// initialize or attach the process tree guard fails closed so verification
// commands can never leak orphaned child processes.
func defaultVerifierExecSplit(ctx context.Context, argv []string, cwd string, timeout time.Duration) (int, string, string) {
	if len(argv) == 0 {
		return 1, "", "Empty command."
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	guard, guardErr := proc.NewTreeGuard()
	if guardErr != nil {
		return 1, "", truncateUTF8Tail(fmt.Sprintf("Failed to initialize process tree guard: %v", guardErr), MaxReceiptStdoutBytes)
	}
	defer func() { _ = guard.Close() }()

	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	cmd.Dir = cwd
	cmd.Env = envguard.SanitizeEnv(nil)
	cmd.WaitDelay = verifierKillGrace
	cmd.Cancel = func() error {
		termCtx, termCancel := context.WithTimeout(context.WithoutCancel(ctx), verifierKillGrace)
		defer termCancel()
		sig, termErr := guard.Terminate(termCtx, verifierKillGrace)
		if sig == proc.StopSignalNone && cmd.Process != nil {
			return cmd.Process.Kill()
		}
		return termErr
	}
	guard.ConfigureCmd(cmd)

	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf

	if err := cmd.Start(); err != nil {
		return 127, "", truncateUTF8Tail(fmt.Sprintf("Failed to execute command %q: %v", argv[0], err), MaxReceiptStdoutBytes)
	}
	if cmd.Process != nil {
		if attachErr := guard.Attach(cmd.Process.Pid); attachErr != nil && !errors.Is(attachErr, proc.ErrProcessExited) {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return 1, "", truncateUTF8Tail(fmt.Sprintf("Failed to attach process tree guard: %v", attachErr), MaxReceiptStdoutBytes)
		}
	}

	waitErr := cmd.Wait()
	stdout := truncateUTF8Tail(strings.TrimSpace(outBuf.String()), MaxReceiptStdoutBytes)
	stderr := truncateUTF8Tail(strings.TrimSpace(errBuf.String()), MaxReceiptStdoutBytes)
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		termCtx, termCancel := context.WithTimeout(context.WithoutCancel(ctx), verifierKillGrace)
		_, _ = guard.Terminate(termCtx, verifierKillGrace)
		termCancel()
		timeoutMsg := fmt.Sprintf("Verification command timed out after %ds.", int(timeout.Seconds()))
		if stderr != "" {
			stderr = truncateUTF8Tail(stderr+"\n"+timeoutMsg, MaxReceiptStdoutBytes)
		} else {
			stderr = timeoutMsg
		}
		return 124, stdout, stderr
	}
	if waitErr == nil {
		return 0, stdout, stderr
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		return exitErr.ExitCode(), stdout, stderr
	}
	if stderr != "" {
		stderr = truncateUTF8Tail(fmt.Sprintf("%s\n%v", stderr, waitErr), MaxReceiptStdoutBytes)
	} else {
		stderr = truncateUTF8Tail(waitErr.Error(), MaxReceiptStdoutBytes)
	}
	return 1, stdout, stderr
}

func truncateUTF8Tail(text string, maxBytes int) string {
	if len(text) <= maxBytes {
		return text
	}
	start := len(text) - maxBytes
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return text[start:]
}
