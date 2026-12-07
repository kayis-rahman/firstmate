// Package jevquota gates calls to Jev (the TypeSafe typed-decision model, run
// through the Command Code subscription) so a runaway caller cannot burn the
// 5-hour or weekly window. It reads the Command Code windows from quota-axi,
// refuses a call when either window is under the floor or when today's fair
// share of the weekly allowance is spent, and records one line per state change.
package jevquota

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Guard states. Only StateOK and StateUnknown allow a call.
const (
	StateOK          = "ok"
	StateUnknown     = "unknown"
	StateFiveHourLow = "five_hour_low"
	StateWeeklyLow   = "weekly_low"
	StateDailySpent  = "daily_share_spent"
)

// Defaults for config/jev-quota-guard.
const (
	DefaultFloorPercent = 20.0
	DefaultCacheSeconds = 120
	// fallbackDaysLeft is used when quota-axi omits the weekly resetsAt.
	fallbackDaysLeft = 7
)

// Config is the parsed config/jev-quota-guard file.
type Config struct {
	FloorPercent float64 // refuse when a window has less than this percent left
	DailyShare   float64 // weekly percentage points allowed per day; 0 means auto
	CacheSeconds int
}

// DefaultConfig returns the shipped defaults.
func DefaultConfig() Config {
	return Config{FloorPercent: DefaultFloorPercent, CacheSeconds: DefaultCacheSeconds}
}

// ParseConfig reads "key=value" lines; blank lines and # comments are ignored.
// Unknown keys and bad values are returned as warnings, never errors, so a typo
// keeps the guard running on its defaults.
func ParseConfig(text string) (Config, []string) {
	cfg := DefaultConfig()
	var warns []string
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok {
			warns = append(warns, "ignored line without '=': "+line)
			continue
		}
		switch k {
		case "floor_percent":
			f, err := strconv.ParseFloat(v, 64)
			if err != nil || f < 0 || f > 100 {
				warns = append(warns, "bad floor_percent "+v)
				continue
			}
			cfg.FloorPercent = f
		case "daily_share":
			if v == "auto" || v == "" {
				cfg.DailyShare = 0
				continue
			}
			f, err := strconv.ParseFloat(v, 64)
			if err != nil || f <= 0 || f > 100 {
				warns = append(warns, "bad daily_share "+v)
				continue
			}
			cfg.DailyShare = f
		case "cache_seconds":
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				warns = append(warns, "bad cache_seconds "+v)
				continue
			}
			cfg.CacheSeconds = n
		default:
			warns = append(warns, "unknown key "+k)
		}
	}
	return cfg, warns
}

// Reading is the Command Code quota at one moment. A nil percent means that
// window was not reported.
type Reading struct {
	FiveHour       *float64
	Weekly         *float64
	WeeklyResetsAt time.Time // zero when unknown
}

// ParseQuotaJSON extracts the commandcode row from quota-axi --json output.
func ParseQuotaJSON(data []byte) (Reading, error) {
	var snap struct {
		Providers []struct {
			Provider string `json:"provider"`
			Windows  []struct {
				ID               string   `json:"id"`
				PercentRemaining *float64 `json:"percentRemaining"`
				ResetsAt         string   `json:"resetsAt"`
			} `json:"windows"`
		} `json:"providers"`
	}
	var r Reading
	if err := json.Unmarshal(data, &snap); err != nil {
		return r, fmt.Errorf("quota-axi output is not JSON: %w", err)
	}
	for _, p := range snap.Providers {
		if p.Provider != "commandcode" {
			continue
		}
		for _, w := range p.Windows {
			switch w.ID {
			case "five_hour":
				r.FiveHour = w.PercentRemaining
			case "weekly":
				r.Weekly = w.PercentRemaining
				if t, err := time.Parse(time.RFC3339, w.ResetsAt); err == nil {
					r.WeeklyResetsAt = t
				}
			}
		}
		return r, nil
	}
	return r, fmt.Errorf("no commandcode provider row in quota-axi output")
}

// Day is the per-day budget baseline persisted between calls.
type Day struct {
	Date       string  `json:"date"`        // local YYYY-MM-DD the baseline belongs to
	StartPct   float64 `json:"start_pct"`   // weekly percent remaining when the day began
	ShareLimit float64 `json:"share_limit"` // weekly percentage points allowed today
}

// Decision is the outcome of one evaluation.
type Decision struct {
	State  string
	Allow  bool
	Detail string
	Day    Day // updated baseline to persist
}

func pct(f float64) string { return strconv.FormatFloat(math.Round(f*10)/10, 'f', -1, 64) + "%" }

// daysLeft counts the days left in the weekly window, rounded up, at least 1.
func daysLeft(now, resets time.Time) float64 {
	if resets.IsZero() || !resets.After(now) {
		if resets.IsZero() {
			return fallbackDaysLeft
		}
		return 1
	}
	return math.Max(1, math.Ceil(resets.Sub(now).Hours()/24))
}

// Evaluate decides one call. prev is the persisted day baseline (zero value when
// none); the returned Decision.Day is the baseline to persist.
func Evaluate(cfg Config, r Reading, prev Day, now time.Time) Decision {
	if r.FiveHour == nil && r.Weekly == nil {
		return Decision{State: StateUnknown, Allow: true, Detail: "quota windows not reported", Day: prev}
	}
	if r.FiveHour != nil && *r.FiveHour < cfg.FloorPercent {
		return Decision{State: StateFiveHourLow, Detail: "5-hour window " + pct(*r.FiveHour) + " left, floor " + pct(cfg.FloorPercent), Day: prev}
	}
	if r.Weekly == nil {
		return Decision{State: StateOK, Allow: true, Detail: "5-hour " + pct(*r.FiveHour) + " left, weekly not reported", Day: prev}
	}
	if *r.Weekly < cfg.FloorPercent {
		return Decision{State: StateWeeklyLow, Detail: "weekly window " + pct(*r.Weekly) + " left, floor " + pct(cfg.FloorPercent), Day: prev}
	}
	today := now.Format("2006-01-02")
	day := prev
	// A new day, or a weekly reset (remaining went up), starts a fresh baseline.
	if day.Date != today || *r.Weekly > day.StartPct {
		day = Day{Date: today, StartPct: *r.Weekly}
		if cfg.DailyShare > 0 {
			day.ShareLimit = cfg.DailyShare
		} else {
			day.ShareLimit = *r.Weekly / daysLeft(now, r.WeeklyResetsAt)
		}
	}
	spent := day.StartPct - *r.Weekly
	if spent >= day.ShareLimit {
		return Decision{State: StateDailySpent, Day: day, Detail: "today's share spent: used " + pct(spent) + " of " + pct(day.ShareLimit) + " weekly allowance"}
	}
	d := "weekly " + pct(*r.Weekly) + " left, today used " + pct(spent) + " of " + pct(day.ShareLimit)
	if r.FiveHour != nil {
		d = "5-hour " + pct(*r.FiveHour) + " left, " + d
	}
	return Decision{State: StateOK, Allow: true, Detail: d, Day: day}
}
