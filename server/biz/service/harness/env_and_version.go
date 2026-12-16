package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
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

// RenderRunInputs flattens structured session.RunInputItem entries into plain prompt text.
func RenderRunInputs(inputs []session.RunInputItem) string {
	chunks := make([]string, 0, len(inputs))
	for _, item := range inputs {
		if t := strings.TrimSpace(item.Text); t != "" {
			chunks = append(chunks, t)
		}
	}
	return strings.Join(chunks, "\n\n")
}

// DefaultVersionProber runs `<binary> --version` with a short timeout under
// proc.TreeGuard using cmdFactory (or exec.CommandContext when nil).
func DefaultVersionProber(cmdFactory CommandFactory) VersionProber {
	return func(ctx context.Context, binary string) (bool, string) {
		if _, err := exec.LookPath(binary); err != nil && cmdFactory == nil {
			return false, ""
		}
		probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		stdout, stderr, _, err := runGuardedCommandOutput(
			probeCtx, cmdFactory, binary, []string{"--version"}, nil, 16*1024, 16*1024,
		)
		if err != nil {
			return false, ""
		}
		combined := strings.TrimSpace(string(stdout))
		if combined == "" {
			combined = strings.TrimSpace(string(stderr))
		}
		return true, parseSemverToken(combined)
	}
}

type cliProbeSpec struct {
	harnessID       session.HarnessID
	displayName     string
	binary          string
	minVersion      string
	capabilities    Capabilities
	defaultModels   []ModelCapabilitySchema
	defaultCommands []SlashCommandSpec
	versionProber   VersionProber
	clock           func() time.Time
}

func probeCLIHarness(ctx context.Context, spec cliProbeSpec) ProbeResult {
	installed, ver := spec.versionProber(ctx, spec.binary)
	var cliVer *string
	if ver != "" {
		cliVer = &ver
	}
	upgradeAvail := false
	var upgradeHint *string
	if installed && ver != "" && VersionIsBelow(ver, spec.minVersion) {
		upgradeAvail = true
		hint := fmt.Sprintf("%s %s is below recommended minimum %s.", spec.displayName, ver, spec.minVersion)
		upgradeHint = &hint
	}
	models := make([]ModelCapabilitySchema, 0, len(spec.defaultModels))
	for _, m := range spec.defaultModels {
		mc := m
		mc.Available = installed && m.Available
		mc.CLIVersion = cliVer
		mc.UpgradeHint = upgradeHint
		models = append(models, mc)
	}
	authMode := AuthModeUnknown
	if installed {
		authMode = AuthModePersonalSubscription
	}
	return ProbeResult{
		HarnessID:        spec.harnessID,
		Installed:        installed,
		Healthy:          installed,
		AuthMode:         authMode,
		CLIVersion:       cliVer,
		UpgradeAvailable: upgradeAvail,
		UpgradeHint:      upgradeHint,
		Capabilities:     spec.capabilities,
		Models:           models,
		ProviderCommands: spec.defaultCommands,
		SkillRoots:       []string{},
		CircuitBreaker:   CircuitBreakerSnapshot{State: "closed"},
		ProbedAt:         nowISO(spec.clock),
	}
}

func parseSemverToken(raw string) string {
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

// VersionIsBelow compares dotted semver strings and returns true when current < minVer.
func VersionIsBelow(current, minVer string) bool {
	curParts := parseVersionInts(current)
	minParts := parseVersionInts(minVer)
	if len(curParts) == 0 || len(minParts) == 0 {
		return false
	}
	n := max(len(curParts), len(minParts))
	for i := 0; i < n; i++ {
		c, m := 0, 0
		if i < len(curParts) {
			c = curParts[i]
		}
		if i < len(minParts) {
			m = minParts[i]
		}
		if c != m {
			return c < m
		}
	}
	return false
}

func parseVersionInts(v string) []int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if v == "" {
		return nil
	}
	mainPart, _, _ := strings.Cut(v, "-")
	segs := strings.Split(mainPart, ".")
	out := make([]int, 0, len(segs))
	for _, seg := range segs {
		if !isDigits(seg) {
			return nil
		}
		val := 0
		for i := 0; i < len(seg); i++ {
			val = val*10 + int(seg[i]-'0')
		}
		out = append(out, val)
	}
	return out
}

func isJSONObject(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == '{' && json.Valid(trimmed)
}

func normalizeJSONObjectRaw(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		return json.RawMessage(`{}`)
	}
	cp := make([]byte, len(trimmed))
	copy(cp, trimmed)
	return json.RawMessage(cp)
}

func redactRawJSON(r *eventbus.SecretRedactor, raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || !json.Valid(trimmed) {
		return nil
	}
	return session.RedactEventPayload(r, trimmed)
}

func extractStrictJSONString(raw json.RawMessage) (string, bool) {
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

func parseStrictJSONBool(raw json.RawMessage) (bool, bool) {
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("true")) {
		return true, true
	}
	if bytes.Equal(trimmed, []byte("false")) {
		return false, true
	}
	return false, false
}

func parseStrictJSONNumber(raw json.RawMessage) (float64, bool) {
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

func parsePositiveJSONInt64(raws ...json.RawMessage) int64 {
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

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func nowISO(clock func() time.Time) string {
	if clock == nil {
		return dal.FormatISO(time.Now().UTC())
	}
	return dal.FormatISO(clock().UTC())
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func defaultRedactor(r *eventbus.SecretRedactor) *eventbus.SecretRedactor {
	if r != nil {
		return r
	}
	return eventbus.NewSecretRedactor()
}

func defaultCmdFactory(f CommandFactory) CommandFactory {
	if f != nil {
		return f
	}
	return exec.CommandContext
}

func baseHostEnv() []string {
	return os.Environ()
}

func mapErrCode(err error) string {
	if err == nil {
		return ""
	}
	var e errno.ErrNo
	if errors.As(err, &e) && e.Key != "" {
		return e.Key
	}
	if strings.Contains(err.Error(), "401") {
		return errno.HarnessAuthRequired.Key
	}
	return errno.HarnessProcessError.Key
}

func extractErrKey(err error) string {
	if err == nil {
		return ""
	}
	var e errno.ErrNo
	if errors.As(err, &e) && e.Key != "" {
		return e.Key
	}
	return errno.HarnessProcessError.Key
}
