package workflow

import (
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // Embed IANA timezone database for cross-platform schedule resolution.

	"github.com/robfig/cron/v3"

	"github.com/LunaY77/ello/server/biz/service/orchestrate/ports"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// MaxIntervalSeconds caps interval workflow schedules at 365 days.
const MaxIntervalSeconds = 365 * 86400

var (
	cronParser     = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	intervalExprRe = regexp.MustCompile(`(?i)^(\d+)([smhd])?$`)
	eventPatternRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:*?-]{0,127}$`)
)

// CronSchedule wraps a parsed standard 5-field robfig/cron/v3 schedule
// (minute, hour, day-of-month, month, day-of-week).
type CronSchedule struct {
	Raw  string
	spec cron.Schedule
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

// ParseCron parses and validates a standard 5-field Vixie Cron expression via
// github.com/robfig/cron/v3, rejecting embedded TZ=/CRON_TZ= prefixes, zero
// steps, out-of-range fields, and impossible calendar dates (such as Feb 30).
func ParseCron(expr string) (*CronSchedule, error) {
	trimmed := strings.TrimSpace(expr)
	if strings.HasPrefix(trimmed, "TZ=") || strings.HasPrefix(trimmed, "CRON_TZ=") {
		return nil, errno.WorkflowInvalidSchedule.WithMessage(
			"Cron expression must not embed TZ= or CRON_TZ=; pass timezone separately.",
		).WithDetails(map[string]string{"schedule_expr": expr})
	}
	fields := strings.Fields(trimmed)
	if len(fields) != 5 {
		return nil, errno.WorkflowInvalidSchedule.WithMessage(
			"Cron expression must have exactly 5 fields (minute hour day-of-month month day-of-week).",
		).WithDetails(map[string]string{"schedule_expr": expr})
	}
	normalized := strings.Join(fields, " ")

	// Standard Vixie cron treats Sunday as both 0 and 7; robfig/cron/v3 bounds
	// day-of-week strictly to [0, 6], so translate 7 -> 0 in the 5th field.
	parseFields := make([]string, 5)
	copy(parseFields, fields)
	dowField, err := normalizeDowSeven(parseFields[4])
	if err != nil {
		return nil, errno.WorkflowInvalidSchedule.WithMessage(
			fmt.Sprintf("Invalid 5-field cron expression %q (day-of-week): %v", expr, err),
		).WithDetails(map[string]string{"schedule_expr": expr})
	}
	parseFields[4] = dowField

	spec, err := cronParser.Parse(strings.Join(parseFields, " "))
	if err != nil {
		return nil, errno.WorkflowInvalidSchedule.WithMessage(
			fmt.Sprintf("Invalid 5-field cron expression %q: %v", expr, err),
		).WithDetails(map[string]string{"schedule_expr": expr})
	}

	// Verify at least one calendar instant exists within a 5-year leap cycle
	// (rejecting impossible dates like Feb 30 or Apr 31).
	anchor := time.Date(time.Now().UTC().Year(), 1, 1, 0, 0, 0, 0, time.UTC)
	if spec.Next(anchor).IsZero() {
		return nil, errno.WorkflowInvalidSchedule.WithMessage(
			fmt.Sprintf("Cron expression %q matches no valid calendar date.", expr),
		).WithDetails(map[string]string{"schedule_expr": expr})
	}
	return &CronSchedule{Raw: normalized, spec: spec}, nil
}

// NextFire computes the next UTC instant strictly after afterUTC according to
// s in loc. Because robfig/cron/v3 advances monotonic instants in loc directly,
// DST fall-back repeated hours continue firing without skipping an hour and
// spring-forward nonexistent wall times advance cleanly past the gap.
func (s *CronSchedule) NextFire(loc *time.Location, afterUTC time.Time) (time.Time, error) {
	if loc == nil {
		loc = time.UTC
	}
	next := s.spec.Next(afterUTC.UTC().In(loc))
	if next.IsZero() {
		return time.Time{}, errno.WorkflowInvalidSchedule.WithMessage(
			fmt.Sprintf("Cron expression %q has no valid next fire time.", s.Raw),
		).WithDetails(map[string]string{"schedule_expr": s.Raw, "timezone": loc.String()})
	}
	return next.UTC(), nil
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
// across up to 2000 samples / 366 days on a pure UTC leap-safe calendar span.
func MinCronIntervalSeconds(expr string, earlyStopBelow int) (int, bool, error) {
	sched, err := ParseCron(expr)
	if err != nil {
		return 0, false, err
	}
	epoch := time.Date(time.Now().UTC().Year(), 1, 1, 0, 0, 0, 0, time.UTC)
	prev := sched.spec.Next(epoch.Add(-time.Second))
	if prev.IsZero() {
		return 0, false, nil
	}
	horizon := epoch.AddDate(0, 0, 366)
	minGap := -1
	for samples := 1; samples < 2000; samples++ {
		curr := sched.spec.Next(prev)
		if curr.IsZero() {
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
// "1h", "1d") within [1, MaxIntervalSeconds] without integer overflow.
func ParseIntervalSeconds(expr string) (int, error) {
	cleaned := strings.TrimSpace(expr)
	m := intervalExprRe.FindStringSubmatch(cleaned)
	if m == nil {
		return 0, errno.WorkflowInvalidSchedule.WithMessage(
			fmt.Sprintf("Invalid interval expression %q; expected positive seconds or suffix s/m/h/d.", expr),
		).WithDetails(map[string]string{"schedule_expr": expr})
	}
	amount, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return 0, errno.WorkflowInvalidSchedule.WithMessage(
			fmt.Sprintf("Interval %q exceeds allowed range [1, %d] seconds.", expr, MaxIntervalSeconds),
		).WithDetails(map[string]string{"schedule_expr": expr})
	}
	var mult int64 = 1
	switch strings.ToLower(m[2]) {
	case "m":
		mult = 60
	case "h":
		mult = 3600
	case "d":
		mult = 86400
	}
	if amount < 1 || amount > int64(MaxIntervalSeconds)/mult {
		return 0, errno.WorkflowInvalidSchedule.WithMessage(
			fmt.Sprintf("Interval %q must be between 1 and %d seconds.", expr, MaxIntervalSeconds),
		).WithDetails(map[string]string{"schedule_expr": expr})
	}
	return int(amount * mult), nil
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
func ValidateScheduleForTrigger(triggerKind TriggerKind, scheduleExpr *string, timezone string) (*string, string, error) {
	_, normTZ, err := ValidateTimezone(timezone)
	if err != nil {
		return nil, "", err
	}
	trimmed := ports.CleanOptionalText(scheduleExpr)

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
func ComputeNextFireAt(triggerKind TriggerKind, scheduleExpr *string, timezone string, afterUTC time.Time, enabled bool) (time.Time, bool, error) {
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

// normalizeDowSeven maps standard Vixie Sunday value 7 into robfig/cron/v3's
// canonical 0 across comma-separated list elements, ranges (e.g. 5-7 -> 5-6,0),
// and stepped expressions while strictly validating step syntax and bounds
// before rewriting.
//
// Invariant: single-day stepped expressions such as "7/2" or "7-7/2" validate
// a positive integer step and map strictly to Sunday ("0") rather than "0/2"
// (which robfig/cron would expand across Sun/Tue/Thu/Sat).
func normalizeDowSeven(raw string) (string, error) {
	if !strings.Contains(raw, "7") {
		return raw, nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts)+1)
	for _, part := range parts {
		base, step, hasStep := strings.Cut(part, "/")
		var stepNum int
		if hasStep {
			if strings.Contains(step, "/") {
				return "", fmt.Errorf("invalid step %q", step)
			}
			parsedStep, err := strconv.Atoi(step)
			if err != nil || parsedStep < 1 {
				return "", fmt.Errorf("invalid step %q", step)
			}
			stepNum = parsedStep
		}

		if base == "7" {
			out = append(out, "0")
			continue
		}

		left, right, hasDash := strings.Cut(base, "-")
		if !hasDash {
			out = append(out, part)
			continue
		}
		if strings.Contains(right, "-") {
			return "", fmt.Errorf("invalid range %q", base)
		}
		if left == "7" {
			if right == "7" {
				out = append(out, "0")
				continue
			}
			return "", fmt.Errorf("invalid range %q", base)
		}
		if right == "7" {
			startNum, err := parseDowAtom(left)
			if err != nil || startNum < 0 || startNum > 6 {
				return "", fmt.Errorf("invalid range %q", base)
			}
			if hasStep {
				for v := startNum; v <= 7; v += stepNum {
					if v == 7 {
						out = append(out, "0")
					} else {
						out = append(out, strconv.Itoa(v))
					}
				}
				continue
			}
			if startNum == 0 {
				out = append(out, "0-6")
			} else {
				out = append(out, strconv.Itoa(startNum)+"-6", "0")
			}
			continue
		}
		out = append(out, part)
	}
	return strings.Join(out, ","), nil
}

func parseDowAtom(s string) (int, error) {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "SUN":
		return 0, nil
	case "MON":
		return 1, nil
	case "TUE":
		return 2, nil
	case "WED":
		return 3, nil
	case "THU":
		return 4, nil
	case "FRI":
		return 5, nil
	case "SAT":
		return 6, nil
	default:
		return strconv.Atoi(s)
	}
}
