package cron

import (
	"testing"
	"time"
)

func TestNext(t *testing.T) {
	sh, _ := time.LoadLocation("Asia/Shanghai")
	ny, _ := time.LoadLocation("America/New_York")
	cases := []struct {
		expr, tz string
		after    time.Time
		want     time.Time
	}{
		{"*/15 * * * *", "", time.Date(2026, 1, 1, 10, 7, 30, 0, time.UTC), time.Date(2026, 1, 1, 10, 15, 0, 0, time.UTC)},
		{"0 3 * * *", "Asia/Shanghai", time.Date(2026, 1, 1, 3, 0, 0, 0, sh), time.Date(2026, 1, 2, 3, 0, 0, 0, sh)},
		{"0 3 * * *", "Asia/Shanghai", time.Date(2026, 1, 1, 2, 59, 59, 0, sh), time.Date(2026, 1, 1, 3, 0, 0, 0, sh)},
		{"30 9 * * 1-5", "", time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC), time.Date(2026, 12, 21, 9, 30, 0, 0, time.UTC)}, // 周五之后是周一
		{"0 0 29 2 *", "", time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), time.Date(2028, 2, 29, 0, 0, 0, 0, time.UTC)},
		{"0 12 1 * 0", "", time.Date(2026, 1, 1, 13, 0, 0, 0, time.UTC), time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)}, // dom 或 dow
		// 夏令时开始（纽约 2026-03-08 02:00 → 03:00）：不存在的 02:30 跳过。
		{"30 2 * * *", "America/New_York", time.Date(2026, 3, 7, 3, 0, 0, 0, ny), time.Date(2026, 3, 9, 2, 30, 0, 0, ny)},
		// 夏令时结束（2026-11-01 02:00 → 01:00）：01:30 只触发一次。
		{"30 1 * * *", "America/New_York", time.Date(2026, 11, 1, 1, 30, 0, 0, ny), time.Date(2026, 11, 2, 1, 30, 0, 0, ny)},
	}
	for _, c := range cases {
		s, err := Parse(c.expr, c.tz)
		if err != nil {
			t.Fatalf("%s: %v", c.expr, err)
		}
		if got := s.Next(c.after); !got.Equal(c.want) {
			t.Errorf("Next(%q, %s, %v) = %v, want %v", c.expr, c.tz, c.after, got, c.want)
		}
	}
	never, _ := Parse("0 0 31 2 *", "")
	if got := never.Next(time.Now()); !got.IsZero() {
		t.Errorf("Feb 31 = %v", got)
	}
	for _, bad := range []string{"* * * *", "60 * * * *", "* * * * 8", "a * * * *", "*/0 * * * *"} {
		if _, err := Parse(bad, ""); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, err := Parse("* * * * *", "Mars/Base"); err == nil {
		t.Error("bad tz accepted")
	}
}
