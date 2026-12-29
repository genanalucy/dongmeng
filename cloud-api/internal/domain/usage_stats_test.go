package domain

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestParseSessionLanguages(t *testing.T) {
	for _, valid := range [][2]string{{"", ""}, {"zh", "en"}, {"pt-BR", "zh-Hans"}, {"yue", "en"}} {
		source, target, err := ParseSessionLanguages(valid[0], valid[1])
		if err != nil || source != valid[0] || target != valid[1] {
			t.Fatalf("ParseSessionLanguages(%q, %q) = %q, %q, %v", valid[0], valid[1], source, target, err)
		}
	}
	for _, invalid := range [][2]string{{"zh", ""}, {"", "en"}, {"ZH", "en"}, {"z", "en"}, {"zh", "en_US"}, {"zh", "en-"}, {"zh-Hans-CN-x", "en"}, {"zh", "abcdefghijklmnopq"}, {"zh;", "en"}} {
		if _, _, err := ParseSessionLanguages(invalid[0], invalid[1]); !errors.Is(err, ErrInvalid) {
			t.Fatalf("ParseSessionLanguages(%q, %q) error = %v, want ErrInvalid", invalid[0], invalid[1], err)
		}
	}
}

func TestSummarizeUsageBucketsByLocalDayHourAndLanguage(t *testing.T) {
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Skip("time zone database unavailable")
	}
	// 2026-12-16 10:00 in Shanghai.
	now := time.Date(2026, 12, 16, 2, 0, 0, 0, time.UTC)
	sessions := []UsageStatsSession{
		// 2026-12-16 09:30 local.
		{StartedAt: time.Date(2026, 12, 16, 1, 30, 0, 0, time.UTC), AudioSeconds: 600, SourceLanguage: "zh", TargetLanguage: "en"},
		// 2026-12-15 23:30 UTC is 2026-12-16 07:30 local: same local day as above.
		{StartedAt: time.Date(2026, 12, 15, 23, 30, 0, 0, time.UTC), AudioSeconds: 300, SourceLanguage: "zh", TargetLanguage: "fr"},
		// 2026-12-15 21:00 local.
		{StartedAt: time.Date(2026, 12, 15, 13, 0, 0, 0, time.UTC), AudioSeconds: 1200, SourceLanguage: "zh", TargetLanguage: "en"},
		// 2026-12-14 21:10 local, recorded before languages were stored.
		{StartedAt: time.Date(2026, 12, 14, 13, 10, 0, 0, time.UTC), AudioSeconds: 60},
		// 2026-12-12 local: a gap of one day breaks the streak.
		{StartedAt: time.Date(2026, 12, 12, 4, 0, 0, 0, time.UTC), AudioSeconds: 30, SourceLanguage: "en", TargetLanguage: "zh"},
		// Before the 7-day window (window starts 2026-12-10 local).
		{StartedAt: time.Date(2026, 12, 9, 4, 0, 0, 0, time.UTC), AudioSeconds: 999, SourceLanguage: "zh", TargetLanguage: "ja"},
		// Negative seconds never subtract.
		{StartedAt: time.Date(2026, 12, 12, 5, 0, 0, 0, time.UTC), AudioSeconds: -5, SourceLanguage: "en", TargetLanguage: "zh"},
	}
	stats := SummarizeUsage(sessions, now, shanghai, 7, false)

	if stats.TimeZone != "Asia/Shanghai" || stats.From != "2026-12-10" || stats.To != "2026-12-16" || len(stats.Days) != 7 {
		t.Fatalf("window = %s %s..%s (%d days)", stats.TimeZone, stats.From, stats.To, len(stats.Days))
	}
	want := map[string][2]int{"2026-12-16": {900, 2}, "2026-12-15": {1200, 1}, "2026-12-14": {60, 1}, "2026-12-13": {0, 0}, "2026-12-12": {30, 2}, "2026-12-10": {0, 0}}
	for _, day := range stats.Days {
		if expected, ok := want[day.Date]; ok && (day.Seconds != expected[0] || day.Sessions != expected[1]) {
			t.Fatalf("day %s = %d s / %d sessions, want %v", day.Date, day.Seconds, day.Sessions, expected)
		}
	}
	if stats.Totals != (UsageStatsTotals{Seconds: 2190, Sessions: 6, ActiveDays: 4, LongestStreakDays: 3, CurrentStreakDays: 3}) {
		t.Fatalf("totals = %#v", stats.Totals)
	}
	if stats.Hours[9] != 600 || stats.Hours[7] != 300 || stats.Hours[21] != 1260 || stats.Hours[12] != 30 {
		t.Fatalf("hours = %v", stats.Hours)
	}
	if stats.UnknownLanguageSeconds != 60 {
		t.Fatalf("unknown language seconds = %d", stats.UnknownLanguageSeconds)
	}
	// Each pair also carries its own seconds per window day (12-10 … 12-16)
	// and per local start hour, for charts split by language pair.
	hours := func(pairs ...int) (out [24]int) {
		for i := 0; i < len(pairs); i += 2 {
			out[pairs[i]] = pairs[i+1]
		}
		return out
	}
	wantLanguages := []UsageStatsLanguage{
		{SourceLanguage: "zh", TargetLanguage: "en", Seconds: 1800, Sessions: 2, Days: []int{0, 0, 0, 0, 0, 1200, 600}, Hours: hours(9, 600, 21, 1200)},
		{SourceLanguage: "zh", TargetLanguage: "fr", Seconds: 300, Sessions: 1, Days: []int{0, 0, 0, 0, 0, 0, 300}, Hours: hours(7, 300)},
		{SourceLanguage: "en", TargetLanguage: "zh", Seconds: 30, Sessions: 2, Days: []int{0, 0, 30, 0, 0, 0, 0}, Hours: hours(12, 30)},
	}
	if len(stats.Languages) != len(wantLanguages) {
		t.Fatalf("languages = %#v", stats.Languages)
	}
	for i := range wantLanguages {
		if !reflect.DeepEqual(stats.Languages[i], wantLanguages[i]) {
			t.Fatalf("languages[%d] = %#v, want %#v", i, stats.Languages[i], wantLanguages[i])
		}
	}
}

func TestSummarizeUsageCurrentStreakSurvivesAnEmptyToday(t *testing.T) {
	now := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	day := func(d int) UsageStatsSession {
		return UsageStatsSession{StartedAt: time.Date(2026, 12, d, 6, 0, 0, 0, time.UTC), AudioSeconds: 60}
	}
	stats := SummarizeUsage([]UsageStatsSession{day(15), day(14)}, now, time.UTC, 5, false)
	if stats.Totals.CurrentStreakDays != 2 || stats.Totals.LongestStreakDays != 2 {
		t.Fatalf("streaks = %#v", stats.Totals)
	}
	stats = SummarizeUsage([]UsageStatsSession{day(14), day(13)}, now, time.UTC, 5, false)
	if stats.Totals.CurrentStreakDays != 0 || stats.Totals.LongestStreakDays != 2 {
		t.Fatalf("broken streak = %#v", stats.Totals)
	}
}

func TestSummarizeUsageEmptyWindowKeepsEveryDay(t *testing.T) {
	stats := SummarizeUsage(nil, time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC), time.UTC, MaxUsageStatsDays, true)
	if len(stats.Days) != MaxUsageStatsDays || stats.To != "2026-03-01" || stats.From != "2025-02-24" || stats.Languages == nil || !stats.Truncated {
		t.Fatalf("empty stats = %s..%s, %d days, languages %#v, truncated %v", stats.From, stats.To, len(stats.Days), stats.Languages, stats.Truncated)
	}
}

// Some zones change their clocks at midnight, so once a year a day has no
// 00:00 (or has it twice). Every date must still appear exactly once, start
// where the one before ends, and count what was used on it.
func TestUsageWindowKeepsDaysWithoutMidnight(t *testing.T) {
	for zone, changes := range map[string][]string{
		"America/Santiago": {"2026-09-06", "2026-04-05"},
		"America/Havana":   {"2026-03-08", "2026-11-01"},
		"Africa/Cairo":     {"2026-04-24", "2026-10-30"},
		"Asia/Beirut":      {"2026-03-29", "2026-10-25"},
		"Australia/Sydney": {"2026-10-04", "2026-04-05"},
	} {
		location, err := time.LoadLocation(zone)
		if err != nil {
			t.Skip("time zone database unavailable")
		}
		for _, change := range changes {
			date, _ := time.Parse(time.DateOnly, change)
			for ahead := range 3 {
				end := date.AddDate(0, 0, ahead)
				since, until, window := UsageStatsWindow(LocalDay(end.Year(), end.Month(), end.Day(), location), location, 5)
				if !since.Equal(window[0]) {
					t.Fatalf("%s %s: window starts at %s, first day at %s", zone, change, since, window[0])
				}
				for i, start := range append(window[1:len(window):len(window)], until) {
					want := end.AddDate(0, 0, i-3).Format(time.DateOnly)
					if got := start.Format(time.DateOnly); got != want {
						t.Fatalf("%s %s: day %d is %s, want %s", zone, change, i+1, got, want)
					}
					if before := start.Add(-time.Nanosecond).Format(time.DateOnly); before >= want {
						t.Fatalf("%s: %s does not start at %s, it had begun before", zone, want, start)
					}
				}
				noon := time.Date(date.Year(), date.Month(), date.Day(), 12, 0, 0, 0, location)
				stats := SummarizeUsage([]UsageStatsSession{{StartedAt: noon, AudioSeconds: 60}}, window[4], location, 5, false)
				if day := stats.Days[4-ahead]; day.Date != change || day.Seconds != 60 || stats.Totals.ActiveDays != 1 {
					t.Fatalf("%s: %s = %#v, active days %d", zone, change, day, stats.Totals.ActiveDays)
				}
			}
		}
	}
}
