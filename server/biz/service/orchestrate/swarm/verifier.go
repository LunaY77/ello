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
)

const verifierKillGrace = 2 * time.Second

// VerifierExecFunc executes a tokenized verification command without invoking a
// shell and returns (exitCode, combinedStdoutStderr).
type VerifierExecFunc func(ctx context.Context, argv []string, cwd string, timeout time.Duration) (int, string)

// ValidateHandoffPayload strictly validates a worker HandoffPayload JSON object
// (exact case-sensitive keys, required non-null fields, schema_version="1.0",
// and the 4 KB UTF-8 hard size cap).
func ValidateHandoffPayload(raw json.RawMessage) (HandoffPayload, string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return HandoffPayload{}, "", errno.SwarmInvalidState.WithMessage("HandoffPayload must be a JSON object.")
	}
	allowedKeys := map[string]bool{
		"schema_version":          true,
		"task_id":                 true,
		"dispatch_id":             true,
		"worktree_id":             true,
		"branch":                  true,
		"base_sha":                true,
		"head_sha":                true,
		"summary":                 true,
		"changed_files":           true,
		"verification_receipt_id": true,
		"unresolved_risks":        true,
		"detail_session_ref":      true,
	}
	nonNullKeys := []string{"schema_version", "task_id", "dispatch_id", "summary", "changed_files", "unresolved_risks"}
	if err := checkStrictObjectKeys(trimmed, allowedKeys, nonNullKeys, errno.SwarmInvalidState); err != nil {
		return HandoffPayload{}, "", err
	}

	var payload HandoffPayload
	payload.SchemaVersion = "1.0"
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&payload); err != nil {
		return HandoffPayload{}, "", errno.SwarmInvalidState.WithMessage(fmt.Sprintf("Invalid HandoffPayload schema: %v", err))
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return HandoffPayload{}, "", errno.SwarmInvalidState.WithMessage("Unexpected trailing tokens in HandoffPayload.")
	}
	if payload.SchemaVersion != "1.0" {
		return HandoffPayload{}, "", errno.SwarmInvalidState.WithMessage("HandoffPayload schema_version must be '1.0'.")
	}
	if strings.TrimSpace(payload.TaskID) == "" || strings.TrimSpace(payload.DispatchID) == "" {
		return HandoffPayload{}, "", errno.SwarmInvalidState.WithMessage("HandoffPayload requires non-empty task_id and dispatch_id.")
	}
	summaryLen := utf8.RuneCountInString(strings.TrimSpace(payload.Summary))
	if summaryLen == 0 || summaryLen > 2000 {
		return HandoffPayload{}, "", errno.SwarmInvalidState.WithMessage("HandoffPayload summary length must be between 1 and 2000 characters.")
	}
	for _, cf := range payload.ChangedFiles {
		if strings.TrimSpace(cf.Path) == "" || len(cf.Path) > 512 || cf.Added < 0 || cf.Removed < 0 {
			return HandoffPayload{}, "", errno.SwarmInvalidState.WithMessage("Invalid changed_files entry in HandoffPayload.")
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

// ParseVerificationPolicy strictly validates and normalizes a VerificationPolicy JSON object.
func ParseVerificationPolicy(raw json.RawMessage) (*VerificationPolicy, string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, "", nil
	}
	if trimmed[0] != '{' {
		return nil, "", errno.ValidationError.WithMessage("verification_policy must be a JSON object.")
	}
	allowedKeys := map[string]bool{
		"command":                    true,
		"timeout_seconds":            true,
		"require_clean_git":          true,
		"require_independent_review": true,
		"reviewer_bot_id":            true,
	}
	nonNullKeys := []string{"timeout_seconds", "require_clean_git", "require_independent_review"}
	if err := checkStrictObjectKeys(trimmed, allowedKeys, nonNullKeys, errno.ValidationError); err != nil {
		return nil, "", err
	}

	policy := VerificationPolicy{
		TimeoutSeconds:  DefaultVerifierTimeoutSeconds,
		RequireCleanGit: true,
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&policy); err != nil {
		return nil, "", errno.ValidationError.WithMessage(fmt.Sprintf("Invalid verification_policy: %v", err))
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
		policy.Command = &cmdTrim
	}
	policy.ReviewerBotID = ports.CleanOptionalText(policy.ReviewerBotID)
	encoded, err := ports.MarshalJSONNoEscape(policy)
	if err != nil {
		return nil, "", fmt.Errorf("marshal verification_policy: %w", err)
	}
	return &policy, string(encoded), nil
}

func checkStrictObjectKeys(raw []byte, allowed map[string]bool, nonNull []string, baseErr errno.ErrNo) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return baseErr.WithMessage("Expected a valid JSON object.")
	}
	for k := range fields {
		if !allowed[k] {
			return baseErr.WithMessage(fmt.Sprintf("Unknown field %q.", k))
		}
	}
	for _, k := range nonNull {
		if val, ok := fields[k]; ok && bytes.Equal(bytes.TrimSpace(val), []byte("null")) {
			return baseErr.WithMessage(fmt.Sprintf("Field %q cannot be null.", k))
		}
	}
	return nil
}

// VerifierGate executes deterministic verification commands in a target
// worktree under process-tree confinement and records independent reviewer verdicts.
type VerifierGate struct {
	db      *dal.DBPair
	runExec VerifierExecFunc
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

// RunDeterministicGate executes git cleanliness and command verification, then
// persists a verification_receipts record atomically.
func (g *VerifierGate) RunDeterministicGate(ctx context.Context, in DeterministicGateInput) (*model.VerificationReceipt, bool, error) {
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
		headSHA, dirtyLines, gitErrMsg = g.readWorktreeGitState(ctx, wtPath)
	}

	cmdStr := "git-clean-check"
	if in.Policy.Command != nil && strings.TrimSpace(*in.Policy.Command) != "" {
		cmdStr = strings.TrimSpace(*in.Policy.Command)
	}

	exitCode, stdoutTail := g.evaluateGateOutcome(ctx, wtPath, wtExists, dirtyLines, gitErrMsg, in.Policy)

	receiptID, err := constants.NewPrefixedID(constants.PrefixVerificationReceipt)
	if err != nil {
		return nil, false, err
	}
	receipt := &model.VerificationReceipt{
		ID:         receiptID,
		TaskID:     in.TaskID,
		DispatchID: in.DispatchID,
		HeadSHA:    headSHA,
		Command:    cmdStr,
		ExitCode:   int64(exitCode),
		StdoutTail: truncateUTF8Tail(stdoutTail, MaxReceiptStdoutBytes),
		VerifiedAt: g.db.NowISO(),
	}
	if err := g.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, tx.VerificationReceipt.WithContext(ctx).Create(receipt)
	}); err != nil {
		return nil, false, err
	}
	return receipt, exitCode == 0, nil
}

// evaluateGateOutcome enforces fail-closed worktree, git-cleanliness, and
// verification command checks. Notably, RequireCleanGit with an empty wtPath
// fails closed rather than silently succeeding without a repository check.
func (g *VerifierGate) evaluateGateOutcome(
	ctx context.Context,
	wtPath string,
	wtExists bool,
	dirtyLines []string,
	gitErrMsg string,
	policy VerificationPolicy,
) (int, string) {
	if wtPath == "" && policy.RequireCleanGit {
		return 1, "Worktree path is required when require_clean_git is enabled."
	}
	if wtPath != "" && !wtExists {
		return 1, "Target worktree directory does not exist for deterministic verification."
	}
	if wtPath != "" && gitErrMsg != "" {
		return 1, truncateUTF8Tail("Failed to read git state for verification: "+gitErrMsg, MaxReceiptStdoutBytes)
	}
	if wtPath != "" && policy.RequireCleanGit && len(dirtyLines) > 0 {
		shown := dirtyLines
		if len(shown) > 20 {
			shown = shown[:20]
		}
		return 1, truncateUTF8Tail(
			fmt.Sprintf("Dirty worktree detected (%d uncommitted entries):\n%s", len(dirtyLines), strings.Join(shown, "\n")),
			MaxReceiptStdoutBytes,
		)
	}
	if policy.Command == nil || strings.TrimSpace(*policy.Command) == "" {
		return 0, "Clean worktree verified."
	}
	if wtPath == "" {
		return 1, "Target worktree directory does not exist for deterministic verification."
	}
	argv, err := ports.SplitPOSIXArgv(*policy.Command)
	if err != nil {
		return 1, truncateUTF8Tail("Invalid verification command syntax: "+err.Error(), MaxReceiptStdoutBytes)
	}
	if len(argv) == 0 {
		return 1, "Empty verification command."
	}
	timeout := time.Duration(policy.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = DefaultVerifierTimeoutSeconds * time.Second
	}
	return g.runExec(ctx, argv, wtPath, timeout)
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
// proc.TreeGuard and sanitized environment (via pkg/envguard). Failure to
// initialize or attach the process tree guard fails closed so verification
// commands can never leak orphaned child processes.
func defaultVerifierExec(ctx context.Context, argv []string, cwd string, timeout time.Duration) (int, string) {
	if len(argv) == 0 {
		return 1, "Empty command."
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	guard, guardErr := proc.NewTreeGuard()
	if guardErr != nil {
		return 1, truncateUTF8Tail(fmt.Sprintf("Failed to initialize process tree guard: %v", guardErr), MaxReceiptStdoutBytes)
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

	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf

	if err := cmd.Start(); err != nil {
		return 127, truncateUTF8Tail(fmt.Sprintf("Failed to execute command %q: %v", argv[0], err), MaxReceiptStdoutBytes)
	}
	if cmd.Process != nil {
		if attachErr := guard.Attach(cmd.Process.Pid); attachErr != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return 1, truncateUTF8Tail(fmt.Sprintf("Failed to attach process tree guard: %v", attachErr), MaxReceiptStdoutBytes)
		}
	}

	waitErr := cmd.Wait()
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		termCtx, termCancel := context.WithTimeout(context.WithoutCancel(ctx), verifierKillGrace)
		_, _ = guard.Terminate(termCtx, verifierKillGrace)
		termCancel()
		return 124, fmt.Sprintf("Verification command timed out after %ds.", int(timeout.Seconds()))
	}
	output := strings.TrimSpace(outBuf.String())
	if waitErr == nil {
		return 0, truncateUTF8Tail(output, MaxReceiptStdoutBytes)
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		return exitErr.ExitCode(), truncateUTF8Tail(output, MaxReceiptStdoutBytes)
	}
	return 1, truncateUTF8Tail(fmt.Sprintf("%s\n%v", output, waitErr), MaxReceiptStdoutBytes)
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
