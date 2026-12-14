package cron

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Schedule 是解析后的 5 字段 cron 表达式（minute hour dom month dow），在指定时区里匹配。
// 解析部分来自 Puff gateway。
type Schedule struct {
	minute  uint64 // bit 0..59
	hour    uint32 // bit 0..23
	dom     uint32 // bit 1..31
	month   uint16 // bit 1..12
	dow     uint8  // bit 0..6 (0=Sunday)
	domWild bool
	dowWild bool
	loc     *time.Location
}

var validCronField = regexp.MustCompile(`^[0-9*/,\-]+$`)

// Parse 解析 5 字段 cron 表达式（只支持数字和 * / , -），tz 为空时用 UTC。
func Parse(expr, tz string) (Schedule, error) {
	loc := time.UTC
	if tz != "" {
		var err error
		if loc, err = time.LoadLocation(tz); err != nil {
			return Schedule{}, fmt.Errorf("unknown time zone %q", tz)
		}
	}
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return Schedule{}, fmt.Errorf("schedule must have 5 fields, got %q", expr)
	}
	minute, _, err := parseCronField(fields[0], 0, 59, false)
	if err != nil {
		return Schedule{}, fmt.Errorf("invalid minute field %q: %w", fields[0], err)
	}
	hour, _, err := parseCronField(fields[1], 0, 23, false)
	if err != nil {
		return Schedule{}, fmt.Errorf("invalid hour field %q: %w", fields[1], err)
	}
	dom, domWild, err := parseCronField(fields[2], 1, 31, false)
	if err != nil {
		return Schedule{}, fmt.Errorf("invalid day-of-month field %q: %w", fields[2], err)
	}
	month, _, err := parseCronField(fields[3], 1, 12, false)
	if err != nil {
		return Schedule{}, fmt.Errorf("invalid month field %q: %w", fields[3], err)
	}
	dow, dowWild, err := parseCronField(fields[4], 0, 6, true)
	if err != nil {
		return Schedule{}, fmt.Errorf("invalid day-of-week field %q: %w", fields[4], err)
	}
	return Schedule{minute: minute, hour: uint32(hour), dom: uint32(dom), month: uint16(month), dow: uint8(dow),
		domWild: domWild, dowWild: dowWild, loc: loc}, nil
}

func (s Schedule) dayMatches(t time.Time) bool {
	domMatch := s.dom&(1<<uint(t.Day())) != 0
	dowMatch := s.dow&(1<<uint(t.Weekday())) != 0
	// 标准 Vixie cron：dom 和 dow 都不是 * 时满足任一即可。
	if !s.domWild && !s.dowWild {
		return domMatch || dowMatch
	}
	return domMatch && dowMatch
}

// Next 返回严格晚于 after 的下一次触发时间（按 Schedule 的时区计算，分钟粒度）。
// 夏令时跳过的本地时间不会触发；重复的本地时间只触发第一次。5 年内没有匹配时返回零值。
func (s Schedule) Next(after time.Time) time.Time {
	t := after.In(s.loc).Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(5, 0, 0)
	for t.Before(limit) {
		if s.month&(1<<uint(t.Month())) == 0 {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, s.loc)
			continue
		}
		if !s.dayMatches(t) {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, s.loc)
			continue
		}
		if s.hour&(1<<uint(t.Hour())) == 0 {
			next := time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, s.loc)
			if !next.After(t) { // 夏令时回拨时 time.Date 可能回到同一时刻
				next = t.Add(time.Hour).Truncate(time.Hour)
			}
			t = next
			continue
		}
		if s.minute&(1<<uint(t.Minute())) == 0 {
			t = t.Add(time.Minute)
			continue
		}
		// 夏令时回拨时同一个本地时间出现两次，只在第一次触发。
		if prev := t.Add(-time.Hour); prev.Hour() == t.Hour() && prev.Day() == t.Day() {
			t = t.Add(time.Minute)
			continue
		}
		if t.After(after) {
			return t
		}
		t = t.Add(time.Minute)
	}
	return time.Time{}
}

func parseCronField(field string, minVal, maxVal int, allowSevenAsSunday bool) (uint64, bool, error) {
	if !validCronField.MatchString(field) {
		return 0, false, fmt.Errorf("invalid characters")
	}
	wildcard := strings.HasPrefix(field, "*")
	var bits uint64
	for _, part := range strings.Split(field, ",") {
		if part == "" {
			return 0, false, fmt.Errorf("empty list item")
		}
		base, stepStr, hasStep := strings.Cut(part, "/")
		step := 1
		if hasStep {
			if strings.Contains(stepStr, "/") || stepStr == "" {
				return 0, false, fmt.Errorf("invalid step in %q", part)
			}
			v, err := strconv.Atoi(stepStr)
			if err != nil || v <= 0 {
				return 0, false, fmt.Errorf("step must be a positive integer in %q", part)
			}
			step = v
		}

		maxAllowed := maxVal
		if allowSevenAsSunday {
			maxAllowed = 7
		}

		var start, end int
		switch {
		case base == "*":
			start, end = minVal, maxVal
		case strings.Contains(base, "-"):
			aStr, bStr, ok := strings.Cut(base, "-")
			if !ok || aStr == "" || bStr == "" || strings.Contains(bStr, "-") {
				return 0, false, fmt.Errorf("invalid range %q", base)
			}
			a, err := strconv.Atoi(aStr)
			if err != nil {
				return 0, false, fmt.Errorf("invalid range start %q", aStr)
			}
			b, err := strconv.Atoi(bStr)
			if err != nil {
				return 0, false, fmt.Errorf("invalid range end %q", bStr)
			}
			if a < minVal || b > maxAllowed || a > b {
				return 0, false, fmt.Errorf("range %d-%d out of bounds [%d,%d]", a, b, minVal, maxAllowed)
			}
			start, end = a, b
		default:
			v, err := strconv.Atoi(base)
			if err != nil {
				return 0, false, fmt.Errorf("invalid number %q", base)
			}
			if v < minVal || v > maxAllowed {
				return 0, false, fmt.Errorf("value %d out of bounds [%d,%d]", v, minVal, maxAllowed)
			}
			start = v
			if hasStep {
				end = maxAllowed
			} else {
				end = v
			}
		}

		for v := start; ; v += step {
			bit := v
			if allowSevenAsSunday && bit == 7 {
				bit = 0
			}
			bits |= 1 << uint(bit)
			if step > end-v {
				break
			}
		}
	}
	return bits, wildcard, nil
}
