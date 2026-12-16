package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// AgyQuotaWindow enumerates quota reset windows aligned with OpenAPI `AgyQuotaWindow`.
type AgyQuotaWindow string

// Canonical AgyQuotaWindow values.
const (
	AgyQuotaWindow5h      AgyQuotaWindow = "5h"
	AgyQuotaWindowWeekly  AgyQuotaWindow = "weekly"
	AgyQuotaWindowUnknown AgyQuotaWindow = "unknown"
)

// AgyQuotaStatus enumerates AGY quota poll states aligned with OpenAPI `AgyQuotaStatus`.
type AgyQuotaStatus string

// Canonical AgyQuotaStatus values.
const (
	AgyQuotaStatusOK                 AgyQuotaStatus = "ok"
	AgyQuotaStatusMissingCredentials AgyQuotaStatus = "missing_credentials"
	AgyQuotaStatusNoSubscription     AgyQuotaStatus = "no_subscription"
	AgyQuotaStatusRateLimited        AgyQuotaStatus = "rate_limited"
	AgyQuotaStatusUnavailable        AgyQuotaStatus = "unavailable"
	AgyQuotaStatusError              AgyQuotaStatus = "error"
)

var (
	agyLimitRemainingSuffix = regexp.MustCompile(`(?i)\s*limit\s+remaining\s*$`)
	agyWindowMinutesMap     = map[AgyQuotaWindow]int{
		AgyQuotaWindow5h:      300,
		AgyQuotaWindowWeekly:  10080,
		AgyQuotaWindowUnknown: 0,
	}
)

// AgyQuotaBucket describes one Antigravity model-pool quota bucket aligned 1:1
// with OpenAPI `AgyQuotaBucket`.
type AgyQuotaBucket struct {
	ID                string         `json:"id"`
	Group             string         `json:"group"`
	Label             string         `json:"label"`
	Window            AgyQuotaWindow `json:"window"`
	WindowMinutes     int            `json:"window_minutes"`
	RemainingFraction float64        `json:"remaining_fraction"`
	UsedPercent       int            `json:"used_percent"`
	ResetsAt          *string        `json:"resets_at"`
}

// AgyQuotaSnapshot is the response payload for AGY quota read and refresh
// endpoints aligned 1:1 with OpenAPI `AgyQuotaSnapshot`.
type AgyQuotaSnapshot struct {
	Status                 AgyQuotaStatus   `json:"status"`
	FetchedAt              *string          `json:"fetched_at"`
	Stale                  bool             `json:"stale"`
	ErrorMessage           *string          `json:"error_message"`
	Buckets                []AgyQuotaBucket `json:"buckets"`
	MostConstrainedPercent *int             `json:"most_constrained_percent"`
}

// AgyUsageProbeFunc executes the zero-billing AGY usage probe command and
// returns raw stdout bytes (injectable in unit tests).
type AgyUsageProbeFunc func(ctx context.Context) ([]byte, error)

type agyUsageEnvelope struct {
	NumTurns            json.RawMessage `json:"num_turns"`
	NumTurnsCamel       json.RawMessage `json:"numTurns"`
	ConversationID      json.RawMessage `json:"conversation_id"`
	ConversationIDCamel json.RawMessage `json:"conversationId"`
	Status              json.RawMessage `json:"status"`
	Error               json.RawMessage `json:"error"`
	Message             json.RawMessage `json:"message"`
	Command             json.RawMessage `json:"command"`
}

type agyUsageCommand struct {
	Name json.RawMessage `json:"name"`
	Data json.RawMessage `json:"data"`
}

type agyUsageData struct {
	Groups json.RawMessage `json:"groups"`
}

type agyUsageGroup struct {
	Name    json.RawMessage `json:"name"`
	Buckets json.RawMessage `json:"buckets"`
}

type agyUsageBucketRaw struct {
	Disabled               json.RawMessage `json:"disabled"`
	RemainingFraction      json.RawMessage `json:"remaining_fraction"`
	RemainingFractionCamel json.RawMessage `json:"remainingFraction"`
	Window                 json.RawMessage `json:"window"`
	ID                     json.RawMessage `json:"id"`
	Name                   json.RawMessage `json:"name"`
	Label                  json.RawMessage `json:"label"`
	ResetTime              json.RawMessage `json:"reset_time"`
	ResetsAt               json.RawMessage `json:"resets_at"`
	ResetAt                json.RawMessage `json:"reset_at"`
}

// ParseAgyUsageJSON parses `agy -p /usage --output-format json --print-timeout 20s`
// output (including non-JSON leading noise lines and real `command.data.groups[].buckets[]`
// payloads), filters disabled buckets, and enforces the Billing Guard: if
// `num_turns > 0` or `conversation_id` is set, billingTripped is true.
func ParseAgyUsageJSON(raw []byte) (buckets []AgyQuotaBucket, billingTripped bool, err error) {
	envelope, ok := extractUsageJSONEnvelope(string(raw))
	if !ok {
		return nil, false, fmt.Errorf("parse agy usage json: no valid JSON object envelope found")
	}
	if hasPositiveNonBoolTurns(envelope) {
		return nil, true, errno.TosViolation.WithMessage("AGY /usage probe unexpectedly executed a billed turn (num_turns > 0).")
	}
	cid1, _ := extractStrictJSONString(envelope.ConversationID)
	cid2, _ := extractStrictJSONString(envelope.ConversationIDCamel)
	if cid := strings.TrimSpace(firstNonEmpty(cid1, cid2)); cid != "" {
		return nil, true, errno.TosViolation.WithMessage("AGY /usage probe unexpectedly opened a billed conversation_id.")
	}
	statusStr, _ := extractStrictJSONString(envelope.Status)
	if !strings.EqualFold(strings.TrimSpace(statusStr), "SUCCESS") {
		e1, _ := extractStrictJSONString(envelope.Error)
		e2, _ := extractStrictJSONString(envelope.Message)
		errMsg := firstNonEmpty(e1, e2, "agy /usage returned non-SUCCESS status")
		return nil, false, fmt.Errorf("agy /usage status error: %s", errMsg)
	}
	if !isJSONObject(envelope.Command) {
		return nil, false, fmt.Errorf("agy /usage response missing command.name=usage")
	}
	var cmd agyUsageCommand
	if err := json.Unmarshal(envelope.Command, &cmd); err != nil {
		return nil, false, fmt.Errorf("agy /usage response missing command.name=usage")
	}
	cmdName, _ := extractStrictJSONString(cmd.Name)
	if !strings.EqualFold(strings.TrimSpace(cmdName), "usage") {
		return nil, false, fmt.Errorf("agy /usage response missing command.name=usage")
	}
	if !isJSONObject(cmd.Data) {
		return nil, false, fmt.Errorf("agy /usage response missing command.data")
	}
	var data agyUsageData
	if err := json.Unmarshal(cmd.Data, &data); err != nil {
		return nil, false, fmt.Errorf("agy /usage response missing command.data")
	}
	parsed, ok := parseAgyGroupBuckets(data.Groups)
	if !ok {
		return nil, false, fmt.Errorf("agy /usage response missing command.data.groups array")
	}
	return parsed, false, nil
}

// ClassifyAgyUsageError classifies `/usage` error text into an OpenAPI AgyQuotaStatus.
func ClassifyAgyUsageError(text string) AgyQuotaStatus {
	lower := strings.ToLower(text)
	for _, tok := range []string{"unauthenticated", "authentication required", "401", "not logged in"} {
		if strings.Contains(lower, tok) {
			return AgyQuotaStatusMissingCredentials
		}
	}
	for _, tok := range []string{"permission_denied", "403", "subscription_required", "no subscription"} {
		if strings.Contains(lower, tok) {
			return AgyQuotaStatusNoSubscription
		}
	}
	for _, tok := range []string{"resource_exhausted", "429", "rate limit", "quota exceeded"} {
		if strings.Contains(lower, tok) {
			return AgyQuotaStatusRateLimited
		}
	}
	return AgyQuotaStatusError
}

func extractUsageJSONEnvelope(stdoutText string) (agyUsageEnvelope, bool) {
	for _, line := range strings.Split(stdoutText, "\n") {
		trimmed := bytes.TrimSpace([]byte(line))
		if len(trimmed) == 0 || trimmed[0] != '{' {
			continue
		}
		var env agyUsageEnvelope
		if err := json.Unmarshal(trimmed, &env); err == nil {
			return env, true
		}
	}
	trimmedAll := bytes.TrimSpace([]byte(stdoutText))
	if len(trimmedAll) > 0 && trimmedAll[0] == '{' {
		var env agyUsageEnvelope
		if err := json.Unmarshal(trimmedAll, &env); err == nil {
			return env, true
		}
	}
	return agyUsageEnvelope{}, false
}

func hasPositiveNonBoolTurns(env agyUsageEnvelope) bool {
	for _, raw := range []json.RawMessage{env.NumTurns, env.NumTurnsCamel} {
		if v, ok := parseStrictJSONNumber(raw); ok && v > 0 {
			return true
		}
	}
	return false
}

func parseAgyGroupBuckets(groupsRaw json.RawMessage) ([]AgyQuotaBucket, bool) {
	trimmed := bytes.TrimSpace(groupsRaw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, false
	}
	var rawGroups []json.RawMessage
	if err := json.Unmarshal(trimmed, &rawGroups); err != nil {
		return nil, false
	}
	buckets := make([]AgyQuotaBucket, 0, len(rawGroups)*2)
	for _, grpRaw := range rawGroups {
		if !isJSONObject(grpRaw) {
			continue
		}
		var grp agyUsageGroup
		if err := json.Unmarshal(grpRaw, &grp); err != nil {
			continue
		}
		gName, _ := extractStrictJSONString(grp.Name)
		groupName := strings.TrimSpace(gName)
		if groupName == "" {
			groupName = "Antigravity"
		}
		bTrimmed := bytes.TrimSpace(grp.Buckets)
		if len(bTrimmed) == 0 || bTrimmed[0] != '[' {
			continue
		}
		var rawBuckets []json.RawMessage
		if err := json.Unmarshal(bTrimmed, &rawBuckets); err != nil {
			continue
		}
		for _, bRaw := range rawBuckets {
			if parsed, ok := parseSingleAgyBucket(groupName, bRaw); ok {
				buckets = append(buckets, parsed)
			}
		}
	}
	return buckets, true
}

func parseSingleAgyBucket(groupName string, raw json.RawMessage) (AgyQuotaBucket, bool) {
	if !isJSONObject(raw) {
		return AgyQuotaBucket{}, false
	}
	var b agyUsageBucketRaw
	if err := json.Unmarshal(raw, &b); err != nil {
		return AgyQuotaBucket{}, false
	}
	if disabled, ok := parseStrictJSONBool(b.Disabled); ok && disabled {
		return AgyQuotaBucket{}, false
	}
	rem, hasRem := parseStrictJSONNumber(b.RemainingFraction)
	if !hasRem {
		rem, hasRem = parseStrictJSONNumber(b.RemainingFractionCamel)
	}
	if !hasRem {
		return AgyQuotaBucket{}, false
	}
	if rem < 0 {
		rem = 0
	}
	if rem > 1 {
		rem = 1
	}
	usedPct := int(math.Round((1.0 - rem) * 100.0))
	if usedPct < 0 {
		usedPct = 0
	}
	if usedPct > 100 {
		usedPct = 100
	}
	winRaw, _ := extractStrictJSONString(b.Window)
	win := normalizeAgyQuotaWindow(winRaw)
	bID, _ := extractStrictJSONString(b.ID)
	bucketID := strings.TrimSpace(firstNonEmpty(bID, fmt.Sprintf("%s-%s", strings.ToLower(groupName), win)))
	bName, _ := extractStrictJSONString(b.Name)
	bLabel, _ := extractStrictJSONString(b.Label)
	rawName := firstNonEmpty(bName, bLabel, string(win))
	rt1, _ := extractStrictJSONString(b.ResetTime)
	rt2, _ := extractStrictJSONString(b.ResetsAt)
	rt3, _ := extractStrictJSONString(b.ResetAt)
	return AgyQuotaBucket{
		ID:                bucketID,
		Group:             groupName,
		Label:             normalizeAgyQuotaLabel(rawName, win),
		Window:            win,
		WindowMinutes:     agyWindowMinutesMap[win],
		RemainingFraction: rem,
		UsedPercent:       usedPct,
		ResetsAt:          normalizeAgyResetTime(firstNonEmpty(rt1, rt2, rt3)),
	}, true
}

func normalizeAgyQuotaWindow(raw string) AgyQuotaWindow {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "5h", "5_hour", "five_hour", "five-hour":
		return AgyQuotaWindow5h
	case "weekly", "week", "7d":
		return AgyQuotaWindowWeekly
	default:
		return AgyQuotaWindowUnknown
	}
}

func normalizeAgyQuotaLabel(rawName string, win AgyQuotaWindow) string {
	cleaned := strings.TrimSpace(agyLimitRemainingSuffix.ReplaceAllString(strings.TrimSpace(rawName), ""))
	if cleaned != "" {
		return cleaned
	}
	if win == AgyQuotaWindow5h {
		return "5h"
	}
	if win == AgyQuotaWindowWeekly {
		return "Weekly"
	}
	if s := strings.TrimSpace(rawName); s != "" {
		return s
	}
	return "Quota"
}

func normalizeAgyResetTime(raw string) *string {
	text := strings.TrimSpace(raw)
	if text == "" || strings.HasPrefix(text, "1970-01-01T00:00:00") {
		return nil
	}
	return &text
}

func computeMostConstrainedPercent(buckets []AgyQuotaBucket) *int {
	if len(buckets) == 0 {
		return nil
	}
	maxUsed := buckets[0].UsedPercent
	for _, b := range buckets[1:] {
		if b.UsedPercent > maxUsed {
			maxUsed = b.UsedPercent
		}
	}
	return &maxUsed
}
