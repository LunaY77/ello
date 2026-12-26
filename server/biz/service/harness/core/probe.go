package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/mod/semver"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// Shared discovery caps across external and native harness adapters.
const (
	MaxDiscoveredModels     = 512
	MaxModelIDBytes         = 256
	MaxLocalConfigFileBytes = 2 * 1024 * 1024
)

// NeverOverrideEnvNames lists host master credentials that must NEVER be
// injected into external harness subprocesses via overrides or extraPass.
var NeverOverrideEnvNames = map[string]struct{}{
	"ELLO_API_TOKEN":            {},
	"ELLO_AUTH_TOKEN":           {},
	"ELLO_SERVER_TOKEN":         {},
	"ELLO_TOKEN":                {},
	"ELLO_BRIDGE_TOKEN":         {},
	"ELLO_SECRET":               {},
	"ELLO_SECRET_KEY":           {},
	"ELLO_ENCRYPTION_KEY":       {},
	"ELLO_MASTER_KEY":           {},
	"ELLO_KEYRING_SECRET":       {},
	"ELLO_STREAM_TICKET_SECRET": {},
	"LANGFUSE_PUBLIC_KEY":       {},
	"LANGFUSE_SECRET_KEY":       {},
}

var deniedEnvSuffixes = []string{
	"_APP_SECRET",
	"_ENCRYPT_KEY",
	"_VERIFICATION_TOKEN",
	"_TENANT_ACCESS_TOKEN",
	"_TOKEN",
	"_SECRET",
	"_KEY",
	"_PASSWORD",
}

const minBlockedSecretValueLen = 6

func isDeniedEnvName(upper string) bool {
	if _, denied := DefaultDeniedEnvNames[upper]; denied {
		return true
	}
	if _, protected := NeverOverrideEnvNames[upper]; protected {
		return true
	}
	for _, suffix := range deniedEnvSuffixes {
		if strings.HasSuffix(upper, suffix) {
			return true
		}
	}
	return strings.HasPrefix(upper, "ELLO_") && strings.HasSuffix(upper, "_APP_ID")
}

func isEnvKeyBlocked(upper string, extraPass map[string]struct{}) bool {
	if _, protected := NeverOverrideEnvNames[upper]; protected {
		return true
	}
	if !isDeniedEnvName(upper) {
		return false
	}
	_, allowed := extraPass[upper]
	return !allowed
}

// FilterSubprocessEnv merges base and overrides, then uniformly enforces the
// host credential denylist (exact names, sensitive suffixes, never-override
// master keys, and secret-value alias fingerprinting) so overrides can never
// re-inject host secrets into external subprocesses.
func FilterSubprocessEnv(base []string, overrides map[string]string, extraPass map[string]struct{}) []string {
	blockedValues := make(map[string]struct{})
	candidates := make(map[string]string, len(base)+len(overrides))
	keyByUpper := make(map[string]string, len(base)+len(overrides))

	for _, kv := range base {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(k)
		if isEnvKeyBlocked(upper, extraPass) && len(v) >= minBlockedSecretValueLen {
			blockedValues[v] = struct{}{}
		}
		if prevKey, exists := keyByUpper[upper]; exists && prevKey != k {
			delete(candidates, prevKey)
		}
		candidates[k] = v
		keyByUpper[upper] = k
	}
	for k, v := range overrides {
		upper := strings.ToUpper(k)
		if prevKey, exists := keyByUpper[upper]; exists && prevKey != k {
			delete(candidates, prevKey)
		}
		candidates[k] = v
		keyByUpper[upper] = k
	}

	out := make([]string, 0, len(candidates))
	for k, v := range candidates {
		upper := strings.ToUpper(k)
		if isEnvKeyBlocked(upper, extraPass) {
			continue
		}
		if len(v) >= minBlockedSecretValueLen {
			if _, leaked := blockedValues[v]; leaked {
				continue
			}
		}
		out = append(out, k+"="+v)
	}
	return out
}

// MarshalCanonicalJSON encodes v without HTML escaping (`&`, `<`, `>` remain literal).
func MarshalCanonicalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// RenderRunInputs flattens structured session.RunInputItem entries into prompt
// text, emitting a concise image placeholder when an input carries only
// multimodal `input_image` attachments without accompanying user text.
func RenderRunInputs(inputs []scheduler.RunInputItem) string {
	chunks := make([]string, 0, len(inputs))
	imageCount := 0
	for _, item := range inputs {
		if t := strings.TrimSpace(item.Text); t != "" {
			chunks = append(chunks, t)
		}
		for _, rawPart := range item.Parts {
			if _, ok := ParseRawImagePart(rawPart, ""); ok {
				imageCount++
			}
		}
	}
	if len(chunks) == 0 && imageCount > 0 {
		if imageCount == 1 {
			return "[Attached image]"
		}
		return fmt.Sprintf("[Attached %d images]", imageCount)
	}
	return strings.Join(chunks, "\n\n")
}

// DefaultDetailedVersionProber checks binary presence via exec.LookPath first
// (when cmdFactory is nil) and then runs `<binary> --version` under
// proc.TreeGuard so an installed binary that exits non-zero or times out is
// reported as `Installed: true, Healthy: false` rather than absent.
func DefaultDetailedVersionProber(cmdFactory CommandFactory) DetailedVersionProber {
	return func(ctx context.Context, binary string) VersionProbeOutcome {
		if cmdFactory == nil {
			if _, err := exec.LookPath(binary); err != nil {
				return VersionProbeOutcome{Installed: false, Healthy: false}
			}
		}
		probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		stdout, stderr, code, err := RunGuardedCommandOutput(
			probeCtx, cmdFactory, binary, []string{"--version"}, nil, 16*1024, 16*1024,
		)
		if err != nil {
			if cmdFactory != nil && errors.Is(err, exec.ErrNotFound) {
				return VersionProbeOutcome{Installed: false, Healthy: false}
			}
			hint := strings.TrimSpace(string(stderr))
			if hint == "" {
				hint = fmt.Sprintf("`%s --version` failed (exit %d): %v", binary, code, err)
			}
			if len(hint) > 200 {
				hint = hint[:200]
			}
			return VersionProbeOutcome{
				Installed: true,
				Healthy:   false,
				Hint:      hint,
			}
		}
		combined := strings.TrimSpace(string(stdout))
		if combined == "" {
			combined = strings.TrimSpace(string(stderr))
		}
		return VersionProbeOutcome{
			Installed: true,
			Healthy:   true,
			Version:   ParseSemverToken(combined),
		}
	}
}

// DefaultVersionProber runs `<binary> --version` with a short timeout under
// proc.TreeGuard using cmdFactory (or exec.CommandContext when nil).
func DefaultVersionProber(cmdFactory CommandFactory) VersionProber {
	detailed := DefaultDetailedVersionProber(cmdFactory)
	return func(ctx context.Context, binary string) (bool, string) {
		out := detailed(ctx, binary)
		return out.Installed && out.Healthy, out.Version
	}
}

// CLIProbeSpec parameterizes ProbeCLIHarness across CLI-backed adapters.
type CLIProbeSpec struct {
	HarnessID       sse.HarnessID
	DisplayName     string
	Binary          string
	MinVersion      string
	Capabilities    Capabilities
	DefaultModels   []ModelCapabilitySchema
	DefaultCommands []SlashCommandSpec
	VersionProber   VersionProber
	DetailedProber  DetailedVersionProber
	Clock           func() time.Time
}

// ProbeCLIHarness runs binary/version probing and builds a normalized ProbeResult
// separating uninstalled binaries from installed-but-unhealthy binaries.
func ProbeCLIHarness(ctx context.Context, spec CLIProbeSpec) ProbeResult {
	var outcome VersionProbeOutcome
	switch {
	case spec.DetailedProber != nil:
		outcome = spec.DetailedProber(ctx, spec.Binary)
	case spec.VersionProber != nil:
		installed, ver := spec.VersionProber(ctx, spec.Binary)
		outcome = VersionProbeOutcome{Installed: installed, Healthy: installed, Version: ver}
	default:
		outcome = DefaultDetailedVersionProber(nil)(ctx, spec.Binary)
	}

	var cliVer *string
	if outcome.Version != "" {
		cliVer = &outcome.Version
	}
	upgradeAvail := false
	var upgradeHint *string
	if outcome.Installed && outcome.Healthy && outcome.Version != "" && VersionIsBelow(outcome.Version, spec.MinVersion) {
		upgradeAvail = true
		hint := fmt.Sprintf("%s %s is below recommended minimum %s.", spec.DisplayName, outcome.Version, spec.MinVersion)
		upgradeHint = &hint
	} else if outcome.Installed && !outcome.Healthy && outcome.Hint != "" {
		hint := fmt.Sprintf("%s is installed but unhealthy: %s", spec.DisplayName, outcome.Hint)
		upgradeHint = &hint
	}

	models := make([]ModelCapabilitySchema, 0, len(spec.DefaultModels))
	for _, m := range spec.DefaultModels {
		mc := m
		mc.Available = outcome.Installed && outcome.Healthy && m.Available
		mc.CLIVersion = cliVer
		mc.UpgradeHint = upgradeHint
		models = append(models, mc)
	}
	authMode := AuthModeUnknown
	if outcome.Installed {
		authMode = AuthModePersonalSubscription
	}
	return ProbeResult{
		HarnessID:        spec.HarnessID,
		Installed:        outcome.Installed,
		Healthy:          outcome.Installed && outcome.Healthy,
		AuthMode:         authMode,
		CLIVersion:       cliVer,
		UpgradeAvailable: upgradeAvail,
		UpgradeHint:      upgradeHint,
		Capabilities:     spec.Capabilities,
		Models:           models,
		ProviderCommands: spec.DefaultCommands,
		SkillRoots:       []string{},
		CircuitBreaker:   CircuitBreakerSnapshot{State: "closed"},
		ProbedAt:         NowISO(spec.Clock),
	}
}

// ParseSemverToken extracts the first dotted version token from CLI `--version` output.
func ParseSemverToken(raw string) string {
	fields := strings.Fields(raw)
	for _, f := range fields {
		clean := strings.TrimPrefix(strings.Trim(f, "(),[]"), "v")
		parts := strings.Split(clean, ".")
		if len(parts) >= 2 && isDigits(parts[0]) && isDigits(strings.Split(parts[1], "-")[0]) {
			return clean
		}
	}
	return strings.TrimSpace(raw)
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// VersionIsBelow compares dotted semver strings using golang.org/x/mod/semver
// (normalizing 1/2-part versions and stripping prerelease labels so core version
// gates remain consistent) and returns true when current < minVer.
func VersionIsBelow(current, minVer string) bool {
	curNorm, ok1 := normalizeSemverCore(current)
	minNorm, ok2 := normalizeSemverCore(minVer)
	if !ok1 || !ok2 {
		return false
	}
	return semver.Compare(curNorm, minNorm) < 0
}

func normalizeSemverCore(raw string) (string, bool) {
	v := strings.TrimPrefix(strings.TrimSpace(raw), "v")
	if v == "" {
		return "", false
	}
	mainPart, _, _ := strings.Cut(v, "-")
	mainPart, _, _ = strings.Cut(mainPart, "+")
	segs := strings.Split(mainPart, ".")
	if len(segs) == 0 || len(segs) > 3 {
		return "", false
	}
	parts := [3]int{}
	for i, seg := range segs {
		if !isDigits(seg) {
			return "", false
		}
		n, err := strconv.Atoi(seg)
		if err != nil {
			return "", false
		}
		parts[i] = n
	}
	canon := fmt.Sprintf("v%d.%d.%d", parts[0], parts[1], parts[2])
	return canon, semver.IsValid(canon)
}

// --- JSON & Model Discovery Shared Helpers ---

// IsJSONObject reports whether raw is a valid JSON object (`{...}`).
func IsJSONObject(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == '{' && json.Valid(trimmed)
}

// NormalizeJSONObjectRaw returns a detached copy of raw if it is a valid JSON
// object, or `{}` otherwise.
func NormalizeJSONObjectRaw(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		return json.RawMessage(`{}`)
	}
	cp := make([]byte, len(trimmed))
	copy(cp, trimmed)
	return json.RawMessage(cp)
}

// RedactRawJSON scrubs secrets from a valid non-null JSON payload.
func RedactRawJSON(r *eventbus.SecretRedactor, raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || !json.Valid(trimmed) {
		return nil
	}
	return sse.RedactEventPayload(r, trimmed)
}

// ExtractStrictJSONString decodes raw only when it is a JSON string token.
func ExtractStrictJSONString(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", false
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", false
	}
	return s, true
}

// ParseStrictJSONBool decodes raw only when it is literally `true` or `false`.
func ParseStrictJSONBool(raw json.RawMessage) (bool, bool) {
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("true")) {
		return true, true
	}
	if bytes.Equal(trimmed, []byte("false")) {
		return false, true
	}
	return false, false
}

// ParseStrictJSONNumber decodes raw only when it is a finite JSON number.
func ParseStrictJSONNumber(raw json.RawMessage) (float64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0, false
	}
	first := trimmed[0]
	if first != '-' && (first < '0' || first > '9') {
		return 0, false
	}
	var f float64
	if err := json.Unmarshal(trimmed, &f); err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

// ParsePositiveJSONInt64 extracts the first positive JSON number from raws,
// saturating values above math.MaxInt64 instead of overflowing negative.
func ParsePositiveJSONInt64(raws ...json.RawMessage) int64 {
	for _, raw := range raws {
		if n, ok := parsePositiveJSONTokenInt64(raw); ok {
			return n
		}
	}
	return 0
}

func parsePositiveJSONTokenInt64(raw json.RawMessage) (int64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0, false
	}
	first := trimmed[0]
	if first != '-' && (first < '0' || first > '9') {
		return 0, false
	}
	var i int64
	if err := json.Unmarshal(trimmed, &i); err == nil {
		if i > 0 {
			return i, true
		}
		return 0, false
	}
	var u uint64
	if err := json.Unmarshal(trimmed, &u); err == nil {
		if u == 0 {
			return 0, false
		}
		if u > math.MaxInt64 {
			return math.MaxInt64, true
		}
		return int64(u), true
	}
	var f float64
	if err := json.Unmarshal(trimmed, &f); err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 {
		return 0, false
	}
	if f >= float64(math.MaxInt64) {
		return math.MaxInt64, true
	}
	n := int64(f)
	if n > 0 {
		return n, true
	}
	return 0, false
}

// FirstNonEmpty returns the first non-empty string in vals.
func FirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// NowISO returns an RFC3339 UTC timestamp from clock (or time.Now).
func NowISO(clock func() time.Time) string {
	if clock == nil {
		return dal.FormatISO(time.Now().UTC())
	}
	return dal.FormatISO(clock().UTC())
}

// StrPtr returns a pointer to s when non-empty, or nil otherwise.
func StrPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// DefaultRedactor returns r if non-nil, otherwise a default SecretRedactor.
func DefaultRedactor(r *eventbus.SecretRedactor) *eventbus.SecretRedactor {
	if r != nil {
		return r
	}
	return eventbus.NewSecretRedactor()
}

// DefaultCmdFactory returns f if non-nil, otherwise exec.CommandContext.
func DefaultCmdFactory(f CommandFactory) CommandFactory {
	if f != nil {
		return f
	}
	return exec.CommandContext
}

// BaseHostEnv returns the current process environment slice.
func BaseHostEnv() []string {
	return os.Environ()
}

// MapErrCode maps err into a canonical domain.reason error code (promoting 401
// strings to harness.auth_required and defaulting to harness.execution_error).
func MapErrCode(err error) string {
	if err == nil {
		return ""
	}
	if e, ok := errno.AsError(err); ok {
		return e.Code()
	}
	if strings.Contains(err.Error(), "401") {
		return errno.HarnessAuthRequired.Code
	}
	return errno.HarnessExecutionError.Code
}

// ExtractErrKey extracts a registered domain.reason code or falls back to
// harness.execution_error.
func ExtractErrKey(err error) string {
	if err == nil {
		return ""
	}
	if e, ok := errno.AsError(err); ok {
		return e.Code()
	}
	return errno.HarnessExecutionError.Code
}

// SafeErrorDetail returns a secret-redacted public detail message for err.
// For *errno.Error values it extracts Detail() exclusively (never .Error(),
// which concatenates "[code]" prefixes and internal causes); for unclassified
// bare errors it falls back to fallback.DefaultDetail so raw internal errors
// never leak into persisted run outcomes or SSE error payloads.
func SafeErrorDetail(redactor *eventbus.SecretRedactor, err error, fallback errno.Spec) string {
	if err == nil {
		return ""
	}
	redact := func(s string) string {
		if s == "" {
			return ""
		}
		if redactor != nil {
			return redactor.RedactText(s)
		}
		return eventbus.NewSecretRedactor().RedactText(s)
	}
	if appErr, ok := errno.AsError(err); ok {
		detail := strings.TrimSpace(redact(appErr.Detail()))
		if detail != "" {
			return detail
		}
		return appErr.Spec().DefaultDetail
	}
	return fallback.DefaultDetail
}

// CloneRawJSON returns a detached copy of trimmed raw JSON bytes.
func CloneRawJSON(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	cp := make([]byte, len(trimmed))
	copy(cp, trimmed)
	return json.RawMessage(cp)
}

var canonicalEffortOrder = []string{
	"none",
	"minimal",
	"low",
	"medium",
	"high",
	"xhigh",
	"max",
	"ultra",
}

var canonicalEffortRank = map[string]int{
	"none":    0,
	"minimal": 1,
	"low":     2,
	"medium":  3,
	"high":    4,
	"xhigh":   5,
	"max":     6,
	"ultra":   7,
}

// ParseContextWindowRaw extracts a positive token context window from numeric or shorthand JSON tokens.
func ParseContextWindowRaw(raws ...json.RawMessage) int64 {
	for _, raw := range raws {
		if n := ParsePositiveJSONInt64(raw); n > 0 {
			return n
		}
		if s, ok := ExtractStrictJSONString(raw); ok {
			if n, valid := ParseContextWindowString(s); valid && n > 0 {
				return n
			}
		}
	}
	return 0
}

// ParseContextWindowString parses integer or shorthand ("200k", "1m") token
// context window sizes, returning false for non-positive or malformed inputs.
func ParseContextWindowString(raw string) (int64, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return 0, false
	}
	var mult int64 = 1
	switch {
	case strings.HasSuffix(s, "m"):
		mult = 1_000_000
		s = strings.TrimSuffix(s, "m")
	case strings.HasSuffix(s, "k"):
		mult = 1_000
		s = strings.TrimSuffix(s, "k")
	}
	if s == "" {
		return 0, false
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
		return n * mult, true
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil && f > 0 && mult > 1 {
		n := int64(f * float64(mult))
		if n > 0 {
			return n, true
		}
	}
	return 0, false
}

// IsCanonicalEffort normalizes and validates an effort level name.
func IsCanonicalEffort(raw string) (string, bool) {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if _, ok := canonicalEffortRank[lower]; ok {
		return lower, true
	}
	return "", false
}

// CanonicalizeEffortLevels deduplicates effort levels and orders them in the
// canonical low-to-high progression.
func CanonicalizeEffortLevels(raw []string) []string {
	seen := make(map[string]struct{}, len(raw))
	for _, item := range raw {
		if canon, ok := IsCanonicalEffort(item); ok {
			seen[canon] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for _, level := range canonicalEffortOrder {
		if _, ok := seen[level]; ok {
			out = append(out, level)
		}
	}
	return out
}

// SanitizeModelID trims raw and rejects empty values, IDs longer than
// MaxModelIDBytes, leading '-' (CLI flag injection guard), control characters,
// and embedded whitespace.
func SanitizeModelID(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > MaxModelIDBytes || strings.HasPrefix(trimmed, "-") {
		return "", false
	}
	for _, r := range trimmed {
		if r == 0 || r < 0x20 || r == 0x7f || unicode.IsSpace(r) {
			return "", false
		}
	}
	return trimmed, true
}

// FirstStrictJSONString returns the first non-empty trimmed JSON string in raws.
func FirstStrictJSONString(raws ...json.RawMessage) string {
	for _, raw := range raws {
		if s, ok := ExtractStrictJSONString(raw); ok {
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

// FirstStrictJSONBool returns the first literal JSON boolean in raws.
func FirstStrictJSONBool(raws ...json.RawMessage) (bool, bool) {
	for _, raw := range raws {
		if b, ok := ParseStrictJSONBool(raw); ok {
			return b, true
		}
	}
	return false, false
}

// ParseLooseBool parses common truthy/falsy configuration strings.
func ParseLooseBool(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true, true
	case "0", "false", "no", "off":
		return false, true
	default:
		return false, false
	}
}

// FileStatFingerprint captures lightweight metadata for a local config file so
// adapters can detect on-disk modifications via os.Stat without reading bytes.
type FileStatFingerprint struct {
	Path        string
	Exists      bool
	Size        int64
	ModTimeNano int64
}

// StatFileFingerprint returns a comparable metadata snapshot for path.
func StatFileFingerprint(path string) FileStatFingerprint {
	clean := strings.TrimSpace(path)
	if clean == "" || strings.ContainsRune(clean, '\x00') {
		return FileStatFingerprint{}
	}
	info, err := os.Stat(clean)
	if err != nil {
		return FileStatFingerprint{Path: clean}
	}
	return FileStatFingerprint{
		Path:        clean,
		Exists:      true,
		Size:        info.Size(),
		ModTimeNano: info.ModTime().UnixNano(),
	}
}

// SplitTrailingEffort splits a trailing `:<effort>` suffix if canonical.
func SplitTrailingEffort(s string) (prefix, effort string, ok bool) {
	colonIdx := strings.LastIndexByte(s, ':')
	if colonIdx <= 0 {
		return s, "", false
	}
	if canon, valid := IsCanonicalEffort(s[colonIdx+1:]); valid {
		return s[:colonIdx], canon, true
	}
	return s, "", false
}

// SplitTrailingContextSuffix splits a trailing `[200k]` or `[1m]` context suffix.
func SplitTrailingContextSuffix(s string) (prefix, suffix string, ctxWin int64, ok bool) {
	if !strings.HasSuffix(s, "]") {
		return s, "", 0, false
	}
	openIdx := strings.LastIndexByte(s, '[')
	if openIdx <= 0 {
		return s, "", 0, false
	}
	inner := s[openIdx+1 : len(s)-1]
	parsedWin, valid := ParseContextWindowString(inner)
	if !valid || parsedWin <= 0 {
		return s, "", 0, false
	}
	return s[:openIdx], s[openIdx:], parsedWin, true
}

// ReadRegularFileLimited reads path up to maxBytes after verifying that the
// resolved target is a regular file (supporting user dotfiles symlinks while
// blocking FIFOs, sockets, devices, directories, and oversized files).
func ReadRegularFileLimited(path string, maxBytes int64) ([]byte, bool) {
	cleanPath := strings.TrimSpace(path)
	if cleanPath == "" || strings.ContainsRune(cleanPath, '\x00') {
		return nil, false
	}
	info, err := os.Stat(cleanPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxBytes {
		return nil, false
	}
	f, err := os.Open(cleanPath)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxBytes {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || int64(len(data)) > maxBytes {
		return nil, false
	}
	return data, true
}

// IndexDefaultModels indexes default model schemas case-insensitively by ModelID.
func IndexDefaultModels(defaults []ModelCapabilitySchema) map[string]*ModelCapabilitySchema {
	idx := make(map[string]*ModelCapabilitySchema, len(defaults))
	for i := range defaults {
		key := strings.ToLower(defaults[i].ModelID)
		m := defaults[i]
		idx[key] = &m
	}
	return idx
}

// CloneModelSchemas returns a deep copy of a ModelCapabilitySchema slice.
func CloneModelSchemas(in []ModelCapabilitySchema) []ModelCapabilitySchema {
	out := make([]ModelCapabilitySchema, 0, len(in))
	for _, m := range in {
		out = append(out, CloneModelSchema(m))
	}
	return out
}

// CloneModelSchema returns an isolated deep copy of m.
func CloneModelSchema(m ModelCapabilitySchema) ModelCapabilitySchema {
	cp := m
	if m.RoutingGroup != nil {
		g := *m.RoutingGroup
		cp.RoutingGroup = &g
	}
	if m.CLIVersion != nil {
		v := *m.CLIVersion
		cp.CLIVersion = &v
	}
	if m.UpgradeHint != nil {
		h := *m.UpgradeHint
		cp.UpgradeHint = &h
	}
	if m.EffortLevels != nil {
		cp.EffortLevels = append([]string{}, m.EffortLevels...)
	} else {
		cp.EffortLevels = []string{}
	}
	if m.PricingPerMTok != nil {
		p := make(map[string]float64, len(m.PricingPerMTok))
		for k, v := range m.PricingPerMTok {
			p[k] = v
		}
		cp.PricingPerMTok = p
	}
	if m.ProviderCommands != nil {
		cp.ProviderCommands = append([]SlashCommandSpec{}, m.ProviderCommands...)
	}
	return cp
}

type effortObjectEntry struct {
	Effort          json.RawMessage `json:"effort"`
	Value           json.RawMessage `json:"value"`
	Level           json.RawMessage `json:"level"`
	ReasoningEffort json.RawMessage `json:"reasoningEffort"`
	ReasoningSnake  json.RawMessage `json:"reasoning_effort"`
	ID              json.RawMessage `json:"id"`
}

// ParseEffortFieldRaw extracts canonical reasoning effort levels from a bool
// toggle, a delimited string, or a JSON array of effort strings/objects.
func ParseEffortFieldRaw(raws ...json.RawMessage) ([]string, bool) {
	for _, raw := range raws {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			continue
		}
		if b, ok := ParseStrictJSONBool(trimmed); ok {
			if b {
				return []string{"low", "medium", "high"}, true
			}
			return []string{}, true
		}
		if s, ok := ExtractStrictJSONString(trimmed); ok {
			if b, ok := ParseLooseBool(s); ok {
				if b {
					return []string{"low", "medium", "high"}, true
				}
				return []string{}, true
			}
			parts := strings.FieldsFunc(s, func(r rune) bool {
				return r == '|' || r == '/' || r == '+' || unicode.IsSpace(r)
			})
			levels := CanonicalizeEffortLevels(parts)
			if len(levels) > 0 {
				return levels, true
			}
			continue
		}
		if levels, ok := ParseEffortJSONArray(trimmed); ok {
			return levels, true
		}
	}
	return nil, false
}

// ParseEffortJSONArray decodes a JSON array of effort strings or objects.
func ParseEffortJSONArray(raw json.RawMessage) ([]string, bool) {
	if len(raw) == 0 || raw[0] != '[' {
		return nil, false
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, false
	}
	collected := make([]string, 0, len(items))
	for _, item := range items {
		if s, ok := ExtractStrictJSONString(item); ok {
			collected = append(collected, s)
			continue
		}
		if !IsJSONObject(item) {
			continue
		}
		var obj effortObjectEntry
		if err := json.Unmarshal(item, &obj); err != nil {
			continue
		}
		if s := FirstStrictJSONString(obj.Effort, obj.Value, obj.Level, obj.ReasoningEffort, obj.ReasoningSnake, obj.ID); s != "" {
			collected = append(collected, s)
		}
	}
	return CanonicalizeEffortLevels(collected), true
}
