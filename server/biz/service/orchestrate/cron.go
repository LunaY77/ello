package orchestrate

import (
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // Embed IANA timezone database for cross-platform schedule resolution.

	"github.com/LunaY77/ello/server/pkg/errno"
)

// MaxIntervalSeconds caps interval workflow schedules at 365 days.
const MaxIntervalSeconds = 365 * 86400

var (
	intervalExprRe = regexp.MustCompile(`(?i)^(\d+)([smhd])?$`)
	eventPatternRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:*?-]{0,127}$`)

	monthAliases = map[string]int{
		"JAN": 1, "FEB": 2, "MAR": 3, "APR": 4, "MAY": 5, "JUN": 6,
		"JUL": 7, "AUG": 8, "SEP": 9, "OCT": 10, "NOV": 11, "DEC": 12,
	}
	dowAliases = map[string]int{
		"SUN": 0, "MON": 1, "TUE": 2, "WED": 3, "THU": 4, "FRI": 5, "SAT": 6,
	}
)

// CronSchedule holds a parsed standard 5-field Cron specification
// (minute, hour, day-of-month, month, day-of-week).
type CronSchedule struct {
	Raw         string
	Minutes     uint64
	Hours       uint32
	DaysOfMonth uint32
	Months      uint16
	DaysOfWeek  uint8
	DOMWildcard bool
	DOWWildcard bool
}

// ValidateTimezone validates an explicit IANA timezone name (such as "UTC" or
// "Asia/Shanghai") and returns the loaded *time.Location and canonical name.
func ValidateTimezone(raw string) (*time.Location, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "Local") {
		return nil, "", errno.WorkflowInvalidSchedule.WithMessage(
			fmt.Sprintf("Invalid IANA timezone %q.", raw),
		).WithDetails(map[string]string{"timezone": raw})
	}
	loc, err := time.LoadLocation(trimmed)
	if err != nil {
		return nil, "", errno.WorkflowInvalidSchedule.WithMessage(
			fmt.Sprintf("Invalid IANA timezone %q.", raw),
		).WithDetails(map[string]string{"timezone": raw})
	}
	return loc, trimmed, nil
}

// ParseCron parses and validates a standard 5-field Cron expression.
func ParseCron(expr string) (*CronSchedule, error) {
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 5 {
		return nil, errno.WorkflowInvalidSchedule.WithMessage(
			"Cron expression must have exactly 5 fields (minute hour day-of-month month day-of-week).",
		).WithDetails(map[string]string{"schedule_expr": expr})
	}
	normalized := strings.Join(fields, " ")

	minBits, _, err := parseCronField(fields[0], 0, 59, nil, false)
	if err != nil {
		return nil, invalidCronErr(expr, "minute", err)
	}
	hourBits, _, err := parseCronField(fields[1], 0, 23, nil, false)
	if err != nil {
		return nil, invalidCronErr(expr, "hour", err)
	}
	domBits, domWild, err := parseCronField(fields[2], 1, 31, nil, false)
	if err != nil {
		return nil, invalidCronErr(expr, "day-of-month", err)
	}
	monthBits, _, err := parseCronField(fields[3], 1, 12, monthAliases, false)
	if err != nil {
		return nil, invalidCronErr(expr, "month", err)
	}
	dowBits, dowWild, err := parseCronField(fields[4], 0, 6, dowAliases, true)
	if err != nil {
		return nil, invalidCronErr(expr, "day-of-week", err)
	}

	sched := &CronSchedule{
		Raw:         normalized,
		Minutes:     minBits,
		Hours:       uint32(hourBits),
		DaysOfMonth: uint32(domBits),
		Months:      uint16(monthBits),
		DaysOfWeek:  uint8(dowBits),
		DOMWildcard: domWild,
		DOWWildcard: dowWild,
	}
	// Verify at least one calendar instant exists within a 4-year leap cycle
	// (rejecting impossible dates like Feb 30 or Apr 31).
	anchor := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, ok := sched.nextWallAfter(anchor, time.UTC); !ok {
		return nil, errno.WorkflowInvalidSchedule.WithMessage(
			fmt.Sprintf("Cron expression %q matches no valid calendar date.", expr),
		).WithDetails(map[string]string{"schedule_expr": expr})
	}
	return sched, nil
}

// NextFire computes the next UTC instant strictly after afterUTC according to
// s in loc, skipping nonexistent DST spring-forward minutes and firing once on
// ambiguous fall-back minutes.
func (s *CronSchedule) NextFire(loc *time.Location, afterUTC time.Time) (time.Time, error) {
	if loc == nil {
		loc = time.UTC
	}
	targetAfter := afterUTC.UTC()
	localStart := targetAfter.In(loc).Truncate(time.Minute).Add(time.Minute)
	y, m, d := localStart.Date()
	hh, mm, _ := localStart.Clock()
	wall := time.Date(y, m, d, hh, mm, 0, 0, time.UTC)

	limit := wall.AddDate(5, 0, 0)
	for !wall.After(limit) {
		cand, ok := s.nextWallAtOrAfter(wall)
		if !ok {
			break
		}
		instant := time.Date(cand.Year(), cand.Month(), cand.Day(), cand.Hour(), cand.Minute(), 0, 0, loc)
		iy, im, id := instant.Date()
		ih, imin, _ := instant.Clock()
		// Skip nonexistent DST gap wall times where Go shifts forward.
		if iy == cand.Year() && im == cand.Month() && id == cand.Day() && ih == cand.Hour() && imin == cand.Minute() {
			utcInstant := instant.UTC()
			if utcInstant.After(targetAfter) {
				return utcInstant, nil
			}
		}
		wall = cand.Add(time.Minute)
	}
	return time.Time{}, errno.WorkflowInvalidSchedule.WithMessage(
		fmt.Sprintf("Cron expression %q has no valid next fire time.", s.Raw),
	).WithDetails(map[string]string{"schedule_expr": s.Raw, "timezone": loc.String()})
}

func (s *CronSchedule) nextWallAfter(afterWall time.Time, _ *time.Location) (time.Time, bool) {
	return s.nextWallAtOrAfter(afterWall.Truncate(time.Minute).Add(time.Minute))
}

func (s *CronSchedule) nextWallAtOrAfter(start time.Time) (time.Time, bool) {
	t := start.UTC().Truncate(time.Minute)
	limit := t.AddDate(5, 0, 0)
	for !t.After(limit) {
		if (s.Months & (1 << uint(t.Month()))) == 0 {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, time.UTC)
			continue
		}
		if !s.matchesDay(t) {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, time.UTC)
			continue
		}
		if (s.Hours & (1 << uint(t.Hour()))) == 0 {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, time.UTC)
			continue
		}
		if (s.Minutes & (1 << uint(t.Minute()))) == 0 {
			t = t.Add(time.Minute)
			continue
		}
		return t, true
	}
	return time.Time{}, false
}

func (s *CronSchedule) matchesDay(t time.Time) bool {
	domMatch := (s.DaysOfMonth & (1 << uint(t.Day()))) != 0
	dowMatch := (s.DaysOfWeek & (1 << uint(t.Weekday()))) != 0
	if s.DOMWildcard && s.DOWWildcard {
		return true
	}
	if s.DOMWildcard {
		return dowMatch
	}
	if s.DOWWildcard {
		return domMatch
	}
	// Standard Vixie cron semantics: when both DOM and DOW are restricted,
	// either match satisfies the day constraint.
	return domMatch || dowMatch
}

// NextCronFire parses expr and tz and returns the next UTC trigger instant
// strictly after afterUTC.
func NextCronFire(expr, tz string, afterUTC time.Time) (time.Time, error) {
	sched, err := ParseCron(expr)
	if err != nil {
		return time.Time{}, err
	}
	loc, _, err := ValidateTimezone(tz)
	if err != nil {
		return time.Time{}, err
	}
	return sched.NextFire(loc, afterUTC)
}

// MinCronIntervalSeconds computes the minimum consecutive fire gap in seconds
// across up to 2000 samples / 366 days on a pure UTC calendar epoch.
func MinCronIntervalSeconds(expr string, earlyStopBelow int) (int, bool, error) {
	sched, err := ParseCron(expr)
	if err != nil {
		return 0, false, err
	}
	epoch := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	prev, ok := sched.nextWallAtOrAfter(epoch)
	if !ok {
		return 0, false, nil
	}
	horizon := epoch.AddDate(0, 0, 366)
	minGap := -1
	for samples := 1; samples < 2000; samples++ {
		curr, ok := sched.nextWallAtOrAfter(prev.Add(time.Minute))
		if !ok {
			break
		}
		gap := int(curr.Sub(prev).Seconds())
		if gap > 0 && (minGap < 0 || gap < minGap) {
			minGap = gap
			if earlyStopBelow > 0 && minGap < earlyStopBelow {
				return minGap, true, nil
			}
		}
		prev = curr
		if !curr.Before(horizon) && minGap > 0 {
			break
		}
	}
	if minGap < 0 {
		return 0, false, nil
	}
	return minGap, true, nil
}

// ParseIntervalSeconds parses positive interval expressions (e.g. "60", "15m",
// "1h", "1d") within [1, MaxIntervalSeconds].
func ParseIntervalSeconds(expr string) (int, error) {
	cleaned := strings.TrimSpace(expr)
	m := intervalExprRe.FindStringSubmatch(cleaned)
	if m == nil {
		return 0, errno.WorkflowInvalidSchedule.WithMessage(
			fmt.Sprintf("Invalid interval expression %q; expected positive seconds or suffix s/m/h/d.", expr),
		).WithDetails(map[string]string{"schedule_expr": expr})
	}
	amount, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, errno.WorkflowInvalidSchedule.WithMessage(fmt.Sprintf("Invalid interval expression %q.", expr))
	}
	mult := 1
	switch strings.ToLower(m[2]) {
	case "m":
		mult = 60
	case "h":
		mult = 3600
	case "d":
		mult = 86400
	}
	seconds := amount * mult
	if seconds < 1 || seconds > MaxIntervalSeconds {
		return 0, errno.WorkflowInvalidSchedule.WithMessage(
			fmt.Sprintf("Interval must be between 1 and %d seconds, got %d.", MaxIntervalSeconds, seconds),
		).WithDetails(map[string]string{"schedule_expr": expr})
	}
	return seconds, nil
}

// ValidateEventPattern validates an event name or glob pattern for event triggers.
func ValidateEventPattern(expr string) (string, error) {
	cleaned := strings.TrimSpace(expr)
	if cleaned == "" || !eventPatternRe.MatchString(cleaned) {
		return "", errno.WorkflowInvalidSchedule.WithMessage(
			fmt.Sprintf("Invalid event trigger pattern %q.", expr),
		).WithDetails(map[string]string{"schedule_expr": expr})
	}
	return cleaned, nil
}

// MatchesEventPattern reports whether eventName matches a case-sensitive glob pattern.
func MatchesEventPattern(pattern, eventName string) bool {
	if pattern == eventName {
		return true
	}
	matched, err := path.Match(pattern, eventName)
	return err == nil && matched
}

// ValidateScheduleForTrigger validates and normalizes (schedule_expr, timezone)
// according to triggerKind.
func ValidateScheduleForTrigger(triggerKind WorkflowTriggerKind, scheduleExpr *string, timezone string) (*string, string, error) {
	_, normTZ, err := ValidateTimezone(timezone)
	if err != nil {
		return nil, "", err
	}
	trimmed := cleanOptionalText(scheduleExpr)

	switch triggerKind {
	case WorkflowTriggerCron:
		if trimmed == nil {
			return nil, "", errno.WorkflowInvalidSchedule.WithMessage("Cron workflow requires a 5-field 'schedule_expr'.")
		}
		sched, err := ParseCron(*trimmed)
		if err != nil {
			return nil, "", err
		}
		return &sched.Raw, normTZ, nil
	case WorkflowTriggerInterval:
		if trimmed == nil {
			return nil, "", errno.WorkflowInvalidSchedule.WithMessage("Interval workflow requires 'schedule_expr'.")
		}
		sec, err := ParseIntervalSeconds(*trimmed)
		if err != nil {
			return nil, "", err
		}
		s := strconv.Itoa(sec)
		return &s, normTZ, nil
	case WorkflowTriggerEvent:
		if trimmed == nil {
			return nil, "", errno.WorkflowInvalidSchedule.WithMessage("Event workflow requires an event name or pattern in 'schedule_expr'.")
		}
		pat, err := ValidateEventPattern(*trimmed)
		if err != nil {
			return nil, "", err
		}
		return &pat, normTZ, nil
	case WorkflowTriggerManual:
		if trimmed != nil {
			return nil, "", errno.WorkflowInvalidSchedule.WithMessage("Manual workflow must not specify 'schedule_expr'.")
		}
		return nil, normTZ, nil
	default:
		return nil, "", errno.WorkflowValidationError.WithMessage(fmt.Sprintf("Unsupported trigger_kind %q.", triggerKind))
	}
}

// ComputeNextFireAt calculates the next UTC trigger timestamp for enabled
// cron/interval workflows, returning ok=false for disabled, event, or manual workflows.
func ComputeNextFireAt(triggerKind WorkflowTriggerKind, scheduleExpr *string, timezone string, afterUTC time.Time, enabled bool) (time.Time, bool, error) {
	if !enabled {
		return time.Time{}, false, nil
	}
	switch triggerKind {
	case WorkflowTriggerCron:
		if scheduleExpr == nil || strings.TrimSpace(*scheduleExpr) == "" {
			return time.Time{}, false, errno.WorkflowInvalidSchedule.WithMessage("Cron workflow requires 'schedule_expr'.")
		}
		next, err := NextCronFire(*scheduleExpr, timezone, afterUTC)
		if err != nil {
			return time.Time{}, false, err
		}
		return next, true, nil
	case WorkflowTriggerInterval:
		if scheduleExpr == nil || strings.TrimSpace(*scheduleExpr) == "" {
			return time.Time{}, false, errno.WorkflowInvalidSchedule.WithMessage("Interval workflow requires 'schedule_expr'.")
		}
		sec, err := ParseIntervalSeconds(*scheduleExpr)
		if err != nil {
			return time.Time{}, false, err
		}
		return afterUTC.UTC().Add(time.Duration(sec) * time.Second), true, nil
	default:
		return time.Time{}, false, nil
	}
}

func parseCronField(raw string, minVal, maxVal int, aliases map[string]int, allowSevenAsZero bool) (uint64, bool, error) {
	if raw == "" {
		return 0, false, fmt.Errorf("empty field")
	}
	isWildcard := raw == "*"
	var bits uint64
	for _, part := range strings.Split(raw, ",") {
		partBits, err := parseCronPart(part, minVal, maxVal, aliases, allowSevenAsZero)
		if err != nil {
			return 0, false, err
		}
		bits |= partBits
	}
	if bits == 0 {
		return 0, false, fmt.Errorf("field matches no values")
	}
	return bits, isWildcard, nil
}

func parseCronPart(part string, minVal, maxVal int, aliases map[string]int, allowSevenAsZero bool) (uint64, error) {
	if part == "" {
		return 0, fmt.Errorf("empty list element")
	}
	baseStr, step, hasStep, err := parseCronStep(part)
	if err != nil {
		return 0, err
	}
	startVal, endVal, err := parseCronBounds(baseStr, hasStep, minVal, maxVal, aliases, allowSevenAsZero)
	if err != nil {
		return 0, err
	}
	return setCronBits(startVal, endVal, step, allowSevenAsZero), nil
}

func parseCronStep(part string) (baseStr string, step int, hasStep bool, err error) {
	baseStr, stepStr, hasStep := strings.Cut(part, "/")
	if !hasStep {
		return baseStr, 1, false, nil
	}
	if stepStr == "" || strings.Contains(stepStr, "/") {
		return "", 0, false, fmt.Errorf("invalid step in %q", part)
	}
	parsed, err := strconv.Atoi(stepStr)
	if err != nil || parsed < 1 {
		return "", 0, false, fmt.Errorf("invalid step %q", stepStr)
	}
	return baseStr, parsed, true, nil
}

func parseCronBounds(baseStr string, hasStep bool, minVal, maxVal int, aliases map[string]int, allowSevenAsZero bool) (int, int, error) {
	if baseStr == "*" {
		return minVal, maxVal, nil
	}
	if strings.Contains(baseStr, "-") {
		left, right, _ := strings.Cut(baseStr, "-")
		if left == "" || right == "" || strings.Contains(right, "-") {
			return 0, 0, fmt.Errorf("invalid range %q", baseStr)
		}
		s, err := parseCronAtom(left, minVal, maxVal, aliases, allowSevenAsZero)
		if err != nil {
			return 0, 0, err
		}
		e, err := parseCronAtom(right, minVal, maxVal, aliases, allowSevenAsZero)
		if err != nil {
			return 0, 0, err
		}
		if s > e {
			return 0, 0, fmt.Errorf("range start %d > end %d in %q", s, e, baseStr)
		}
		return s, e, nil
	}
	val, err := parseCronAtom(baseStr, minVal, maxVal, aliases, allowSevenAsZero)
	if err != nil {
		return 0, 0, err
	}
	if hasStep {
		return val, maxVal, nil
	}
	return val, val, nil
}

func setCronBits(startVal, endVal, step int, allowSevenAsZero bool) uint64 {
	var bits uint64
	for v := startVal; v <= endVal; v += step {
		bitVal := v
		if allowSevenAsZero && bitVal == 7 {
			bitVal = 0
		}
		bits |= 1 << uint(bitVal)
	}
	return bits
}

func parseCronAtom(raw string, minVal, maxVal int, aliases map[string]int, allowSevenAsZero bool) (int, error) {
	upper := strings.ToUpper(strings.TrimSpace(raw))
	if aliases != nil {
		if v, ok := aliases[upper]; ok {
			return v, nil
		}
	}
	v, err := strconv.Atoi(upper)
	if err != nil {
		return 0, fmt.Errorf("invalid token %q", raw)
	}
	if allowSevenAsZero && v == 7 {
		return 7, nil
	}
	if v < minVal || v > maxVal {
		return 0, fmt.Errorf("value %d out of range [%d,%d]", v, minVal, maxVal)
	}
	return v, nil
}

func invalidCronErr(expr, fieldName string, err error) error {
	return errno.WorkflowInvalidSchedule.WithMessage(
		fmt.Sprintf("Invalid 5-field cron expression %q (%s): %v", expr, fieldName, err),
	).WithDetails(map[string]string{"schedule_expr": expr})
}
