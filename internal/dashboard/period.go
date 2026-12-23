package dashboard

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// statsTZ is the timezone in which the admin provides and interprets calendar
// dates/times. The bot operates in Asia/Yekaterinburg; DB timestamps are stored
// in UTC, so parsed bounds are normalized to UTC before querying.
var statsTZ = func() *time.Location {
	loc, err := time.LoadLocation("Asia/Yekaterinburg")
	if err != nil {
		return time.UTC
	}
	return loc
}()

// StatsTZ exposes the statistics timezone for tests and external callers.
var StatsTZ = statsTZ

// PeriodSpec describes the time window for dashboard statistics and how it was
// expressed by the caller (for display).
type PeriodSpec struct {
	Start      time.Time
	End        time.Time
	Label      string
	IsRelative bool
}

// ParsePeriodSpec parses a period argument describing the statistics window.
// It supports three forms:
//
//	"7d"                 relative window ending now (h/d/w/m/y suffixed number);
//	"2026-08-20..2026-08-27" an inclusive calendar range between two dates;
//	"48h@2026-08-20 12:00"  an offset (h/d/w/m/y) starting at a given moment.
//
// In the range/since forms, bare dates are interpreted as start-of-day in
// statsTZ. For a range, the end is expanded to the last instant of its day so
// the full final day is included. An unparseable input returns ok=false and the
// caller falls back to the default window.
func ParsePeriodSpec(str string) (PeriodSpec, bool) {
	if str == "" {
		return PeriodSpec{}, false
	}

	// 1) Relative window: "3d", "48h", "2w", "1m", "1y".
	if dur, ok := parseRelativePeriod(str); ok && dur > 0 {
		now := time.Now()
		return PeriodSpec{
			Start:      now.Add(-dur),
			End:        now,
			IsRelative: true,
		}, true
	}

	// 2) Range "A..B" (inclusive dates).
	if i := strings.Index(str, ".."); i >= 0 {
		start, ok1 := parseRangeStart(str[:i])
		endRaw := str[i+2:]
		end, ok2 := parseRangeStart(endRaw)
		if !ok1 || !ok2 {
			return PeriodSpec{}, false
		}
		// Include the whole final day.
		end = end.Add(24*time.Hour - time.Millisecond)
		if !start.Before(end) {
			return PeriodSpec{}, false
		}
		return PeriodSpec{
			Start: start.UTC(),
			End:   end.UTC(),
			Label: fmt.Sprintf("%s → %s", formatDateLocal(start), formatDateLocal(end)),
		}, true
	}

	// 3) Since-offset "48h@2026-08-20 12:00".
	if at := strings.Index(str, "@"); at >= 0 {
		dur, ok := parseRelativePeriod(str[:at])
		if !ok || dur <= 0 {
			return PeriodSpec{}, false
		}
		moment, ok := parseMoment(strings.TrimSpace(str[at+1:]))
		if !ok {
			return PeriodSpec{}, false
		}
		return PeriodSpec{
			Start:      moment.UTC(),
			End:        moment.Add(dur).UTC(),
			Label:      fmt.Sprintf("%s from %s", FormatDuration(dur), FormatMomentLocal(moment)),
			IsRelative: false,
		}, true
	}

	return PeriodSpec{}, false
}

// parseRelativePeriod parses a h/d/w/m/y-suffixed duration such as "48h" or
// "7d" into a time.Duration.
func parseRelativePeriod(str string) (time.Duration, bool) {
	re := regexp.MustCompile(`^(\d+)\s*(h|d|w|m|y)?$`)
	matches := re.FindStringSubmatch(strings.TrimSpace(str))
	if len(matches) < 2 {
		return 0, false
	}
	suffix := ""
	if len(matches) > 2 {
		suffix = matches[2]
	}
	multiplier := time.Hour
	switch suffix {
	case "d":
		multiplier = 24 * time.Hour
	case "w":
		multiplier = 7 * 24 * time.Hour
	case "m":
		multiplier = 30 * 24 * time.Hour
	case "y":
		multiplier = 365 * 24 * time.Hour
	}

	num, err := strconv.Atoi(matches[1])
	if err != nil {
		return 0, false
	}
	return time.Duration(multiplier * time.Duration(num)), true
}

// parseRangeStart parses the start bound of a range: a full moment or a bare
// date (which becomes start-of-day in statsTZ).
func parseRangeStart(str string) (time.Time, bool) {
	str = strings.TrimSpace(str)
	if t, ok := parseMoment(str); ok {
		return t, true
	}
	if t, ok := parseDate(str); ok {
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, statsTZ), true
	}
	return time.Time{}, false
}

// parseMoment parses a full timestamp in statsTZ, e.g. "2026-08-20 12:00" or
// "2026-08-20T12:00:00".
func parseMoment(str string) (time.Time, bool) {
	for _, layout := range []string{"2006-01-02 15:04", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
		if t, err := time.ParseInLocation(layout, str, statsTZ); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// parseDate parses a bare calendar date "2006-01-02" (no time component).
func parseDate(str string) (time.Time, bool) {
	t, err := time.ParseInLocation("2006-01-02", str, statsTZ)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// formatDateLocal renders a time as a local date "2006-01-02".
func formatDateLocal(t time.Time) string {
	return t.In(statsTZ).Format("2006-01-02")
}

// formatMomentLocal renders a time as a local moment "2006-01-02 15:04".
func formatMomentLocal(t time.Time) string {
	return t.In(statsTZ).Format("2006-01-02 15:04")
}

// FormatDateLocal renders a time as a local date "2006-01-02".
func FormatDateLocal(t time.Time) string {
	return formatDateLocal(t)
}

// FormatMomentLocal renders a time as a local moment "2006-01-02 15:04".
func FormatMomentLocal(t time.Time) string {
	return formatMomentLocal(t)
}

// FormatDuration renders a duration as a short human string.
func FormatDuration(d time.Duration) string {
	switch {
	case d%(365*24*time.Hour) == 0:
		return fmt.Sprintf("%dy", d/(365*24*time.Hour))
	case d%(30*24*time.Hour) == 0:
		return fmt.Sprintf("%dm", d/(30*24*time.Hour))
	case d%(7*24*time.Hour) == 0:
		return fmt.Sprintf("%dw", d/(7*24*time.Hour))
	case d%(24*time.Hour) == 0:
		return fmt.Sprintf("%dd", d/(24*time.Hour))
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	default:
		return d.String()
	}
}

// GeneralPeriodLabel renders a human description of the statistics window.
func GeneralPeriodLabel(spec PeriodSpec) string {
	if spec.Label != "" {
		return spec.Label
	}
	if spec.IsRelative {
		return fmt.Sprintf("last %s", FormatDuration(spec.End.Sub(spec.Start)))
	}
	return fmt.Sprintf("%s → %s", FormatMomentLocal(spec.Start), FormatMomentLocal(spec.End))
}
