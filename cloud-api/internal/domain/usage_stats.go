package domain

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"time"

	"github.com/google/uuid"
)

// MaxUsageStatsDays bounds GET /api/v1/account/usage/stats to roughly one year
// of local calendar days (53 full weeks).
const MaxUsageStatsDays = 371

// MaxUsageStatsSessions caps how many sessions one summary reads. A user
// translating ten times a day for a year stays well below it; above it the
// oldest sessions in the window are left out and Truncated is set.
const MaxUsageStatsSessions = 20000

// languageTag accepts the short BCP 47 style codes the clients send, such as
// "zh", "en", "pt-BR" or "zh-Hans": a 2–3 letter language and optional
// subtags, 16 characters at most.
var languageTag = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8}){0,2}$`)

// ParseSessionLanguages validates the optional language pair a client sends
// when it starts a translation session. Both empty means "not given"; giving
// only one of them is invalid.
func ParseSessionLanguages(source, target string) (string, string, error) {
	if source == "" && target == "" {
		return "", "", nil
	}
	if len(source) > 16 || len(target) > 16 || !languageTag.MatchString(source) || !languageTag.MatchString(target) {
		return "", "", fmt.Errorf("%w: invalid session language pair", ErrInvalid)
	}
	return source, target, nil
}

// UsageStatsSession is one session as the usage summary reads it: when it
// started, how many audio seconds were billed and its language pair (empty
// for sessions recorded before languages were stored).
type UsageStatsSession struct {
	StartedAt      time.Time
	AudioSeconds   int
	SourceLanguage string
	TargetLanguage string
}

type UsageStatsDay struct {
	Date     string `json:"date"`
	Seconds  int    `json:"seconds"`
	Sessions int    `json:"sessions"`
}

// UsageStatsLanguage totals one language pair. Days holds its seconds for
// each day of the window, aligned with UsageStats.Days, and Hours its seconds
// by local start hour, so clients can split the day and hour charts by pair.
type UsageStatsLanguage struct {
	SourceLanguage string  `json:"source_language"`
	TargetLanguage string  `json:"target_language"`
	Seconds        int     `json:"seconds"`
	Sessions       int     `json:"sessions"`
	Days           []int   `json:"days"`
	Hours          [24]int `json:"hours"`
}

type UsageStatsTotals struct {
	Seconds           int `json:"seconds"`
	Sessions          int `json:"sessions"`
	ActiveDays        int `json:"active_days"`
	LongestStreakDays int `json:"longest_streak_days"`
	CurrentStreakDays int `json:"current_streak_days"`
}

// UsageStats is the per-day, per-hour and per-language summary behind the
// account usage heatmap and charts. Days lists every local calendar day of the
// window, oldest first, zeros included. Hours holds billed seconds by the
// local hour each session started in. Languages is sorted by seconds,
// descending; sessions without a stored pair are counted in
// UnknownLanguageSeconds instead.
type UsageStats struct {
	TimeZone               string               `json:"time_zone"`
	From                   string               `json:"from"`
	To                     string               `json:"to"`
	Totals                 UsageStatsTotals     `json:"totals"`
	Days                   []UsageStatsDay      `json:"days"`
	Hours                  [24]int              `json:"hours"`
	Languages              []UsageStatsLanguage `json:"languages"`
	UnknownLanguageSeconds int                  `json:"unknown_language_seconds"`
	Truncated              bool                 `json:"truncated"`
	// Previous is only present when the caller asked for a comparison window.
	Previous *UsageStatsPrevious `json:"previous,omitempty"`
}

// UsageStatsPrevious totals the comparison window that ends the day before the
// main window starts, so clients can say "up 23% on last week".
type UsageStatsPrevious struct {
	From       string `json:"from"`
	To         string `json:"to"`
	Seconds    int    `json:"seconds"`
	Sessions   int    `json:"sessions"`
	ActiveDays int    `json:"active_days"`
}

// LocalDay returns the first instant of a calendar day in location; day may lie
// outside the month, as for time.Date. That is usually 00:00, but some zones
// change their clocks at midnight: then the day has no 00:00, and time.Date may
// answer with 23:00 of the day before, or it has two, and the earlier counts.
func LocalDay(year int, month time.Month, day int, location *time.Location) time.Time {
	date := time.Date(year, month, day, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
	start := time.Date(year, month, day, 0, 0, 0, 0, location)
	if start.Format(time.DateOnly) < date {
		_, change := start.ZoneBounds()
		return change
	}
	if change, _ := start.ZoneBounds(); !change.IsZero() {
		if before := change.Add(-time.Nanosecond); before.Format(time.DateOnly) == date {
			_, earlier := before.Zone()
			_, later := start.Zone()
			return start.Add(time.Duration(later-earlier) * time.Second)
		}
	}
	return start
}

// UsageStatsWindow returns the window's first instant, the instant right after
// it, and its local calendar days: `days` days ending with the local day that
// contains end.
func UsageStatsWindow(end time.Time, location *time.Location, days int) (time.Time, time.Time, []time.Time) {
	local := end.In(location)
	out := make([]time.Time, days+1)
	for index := range out {
		out[index] = LocalDay(local.Year(), local.Month(), local.Day()+index-days+1, location)
	}
	return out[0], out[days], out[:days:days]
}

// SummarizeUsage buckets sessions into the window's local days, local start
// hours and language pairs. Sessions outside the window are ignored. The
// current streak is the run of active days that reaches the window's last day
// (or the day before it, when the last day has no use yet).
func SummarizeUsage(sessions []UsageStatsSession, end time.Time, location *time.Location, days int, truncated bool) UsageStats {
	_, _, window := UsageStatsWindow(end, location, days)
	index := make(map[string]int, len(window))
	stats := UsageStats{
		TimeZone:  location.String(),
		From:      window[0].Format(time.DateOnly),
		To:        window[len(window)-1].Format(time.DateOnly),
		Days:      make([]UsageStatsDay, len(window)),
		Languages: []UsageStatsLanguage{},
		Truncated: truncated,
	}
	for i, day := range window {
		date := day.Format(time.DateOnly)
		stats.Days[i] = UsageStatsDay{Date: date}
		index[date] = i
	}
	type pair struct{ source, target string }
	languages := map[pair]*UsageStatsLanguage{}
	for _, session := range sessions {
		local := session.StartedAt.In(location)
		i, ok := index[local.Format(time.DateOnly)]
		if !ok {
			continue
		}
		seconds := max(session.AudioSeconds, 0)
		stats.Days[i].Seconds += seconds
		stats.Days[i].Sessions++
		stats.Hours[local.Hour()] += seconds
		stats.Totals.Seconds += seconds
		stats.Totals.Sessions++
		if session.SourceLanguage == "" || session.TargetLanguage == "" {
			stats.UnknownLanguageSeconds += seconds
			continue
		}
		key := pair{session.SourceLanguage, session.TargetLanguage}
		entry := languages[key]
		if entry == nil {
			entry = &UsageStatsLanguage{SourceLanguage: key.source, TargetLanguage: key.target, Days: make([]int, len(window))}
			languages[key] = entry
		}
		entry.Seconds += seconds
		entry.Sessions++
		entry.Days[i] += seconds
		entry.Hours[local.Hour()] += seconds
	}
	streak := 0
	for _, day := range stats.Days {
		if day.Sessions > 0 {
			stats.Totals.ActiveDays++
			streak++
			stats.Totals.LongestStreakDays = max(stats.Totals.LongestStreakDays, streak)
		} else {
			streak = 0
		}
	}
	// The current streak may still continue today: a day without use so far
	// only ends it once the day is over, so an empty today counts from yesterday.
	for i := len(stats.Days) - 1; i >= 0; i-- {
		if stats.Days[i].Sessions > 0 {
			stats.Totals.CurrentStreakDays++
		} else if i < len(stats.Days)-1 || stats.Totals.CurrentStreakDays > 0 {
			break
		}
	}
	for _, entry := range languages {
		stats.Languages = append(stats.Languages, *entry)
	}
	sort.Slice(stats.Languages, func(a, b int) bool {
		left, right := stats.Languages[a], stats.Languages[b]
		if left.Seconds != right.Seconds {
			return left.Seconds > right.Seconds
		}
		if left.SourceLanguage != right.SourceLanguage {
			return left.SourceLanguage < right.SourceLanguage
		}
		return left.TargetLanguage < right.TargetLanguage
	})
	return stats
}

// MaxUsageSessionsDays bounds GET /api/v1/account/usage/sessions to about a
// month of local days; the list is for one week or one day of the charts.
const MaxUsageSessionsDays = 31

// MaxUsageSessionsLimit caps one page of that list.
const MaxUsageSessionsLimit = 500

// UsageSession is one billed session in the usage session list: when it
// started and ended, the billed audio seconds and its language pair (empty
// for sessions recorded before languages were stored). EndedAt is absent for
// a session that was never ended explicitly.
type UsageSession struct {
	SessionID      uuid.UUID  `json:"session_id"`
	StartedAt      time.Time  `json:"started_at"`
	EndedAt        *time.Time `json:"ended_at,omitempty"`
	AudioSeconds   int        `json:"audio_seconds"`
	SourceLanguage string     `json:"source_language,omitempty"`
	TargetLanguage string     `json:"target_language,omitempty"`
}

// UsageSessionsFilter selects the caller's billed sessions that started in
// [Since, Until); a non-empty pair keeps only sessions with that pair.
type UsageSessionsFilter struct {
	Since, Until   time.Time
	SourceLanguage string
	TargetLanguage string
	Limit          int
}

// UsageStatsStore reads what the usage summary and session list need.
type UsageStatsStore interface {
	// ListUsageStatsSessions returns the caller's billed sessions that started
	// in [since, until), newest first, at most limit of them.
	ListUsageStatsSessions(ctx context.Context, user uuid.UUID, since, until time.Time, limit int) ([]UsageStatsSession, error)
	// ListUsageSessions returns the caller's billed sessions that match the
	// filter, newest first, at most filter.Limit of them. It counts the same
	// sessions as ListUsageStatsSessions.
	ListUsageSessions(ctx context.Context, user uuid.UUID, filter UsageSessionsFilter) ([]UsageSession, error)
}

// SummarizePreviousUsage totals the `days` local days that end with the local
// day containing end. Sessions outside that window are ignored.
func SummarizePreviousUsage(sessions []UsageStatsSession, end time.Time, location *time.Location, days int) UsageStatsPrevious {
	_, _, window := UsageStatsWindow(end, location, days)
	previous := UsageStatsPrevious{From: window[0].Format(time.DateOnly), To: window[len(window)-1].Format(time.DateOnly)}
	inWindow := make(map[string]bool, len(window))
	for _, day := range window {
		inWindow[day.Format(time.DateOnly)] = false
	}
	for _, session := range sessions {
		date := session.StartedAt.In(location).Format(time.DateOnly)
		active, ok := inWindow[date]
		if !ok {
			continue
		}
		previous.Seconds += max(session.AudioSeconds, 0)
		previous.Sessions++
		if !active {
			inWindow[date] = true
			previous.ActiveDays++
		}
	}
	return previous
}
