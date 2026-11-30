// Package claudeaccount owns the soonest-reset choice between the Claude
// accounts a home declares, from one `quota-axi --provider claude --full --json`
// snapshot read with QUOTA_AXI_CLAUDE_PROFILES naming every declared root.
package claudeaccount

import (
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// defaultKeychain is the macOS item of the profile with CLAUDE_CONFIG_DIR unset.
// Any explicitly set directory, even ~/.claude, names a suffixed item.
const defaultKeychain = "Claude Code-credentials"

type snapshot struct {
	Providers []lane `json:"providers"`
}

type lane struct {
	Provider string `json:"provider"`
	Locator  struct {
		Path            string `json:"path"`
		KeychainService string `json:"keychainService"`
	} `json:"accountLocator"`
	State struct {
		Status string `json:"status"`
		Stale  bool   `json:"stale"`
		Error  string `json:"error"`
	} `json:"state"`
	Windows []struct {
		ID        string   `json:"id"`
		Remaining *float64 `json:"percentRemaining"`
		ResetsAt  string   `json:"resetsAt"`
	} `json:"windows"`
	Semantics struct {
		Availability []struct {
			Scope     string   `json:"scope"`
			Status    string   `json:"status"`
			Remaining *float64 `json:"effectivePercentRemaining"`
		} `json:"effectiveAvailability"`
	} `json:"quotaSemantics"`
}

type reading struct {
	week, usable float64
	reset        time.Time
}

// Choose returns the declared entry whose weekly window resets soonest among
// those with quota left for model, ties going to declared order. entries are
// config/claude-accounts lines. report always holds one line of evidence per
// entry. Any entry that cannot be read is an error: nothing is guessed.
func Choose(data []byte, entries []string, home, model string) (chosen string, report []string, err error) {
	var snap snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return "", nil, fmt.Errorf("quota-axi returned no readable JSON snapshot: %w", err)
	}
	var best time.Time
	unreadable := 0
	for _, entry := range entries {
		r, why := read(snap, entry, home, model)
		if why != "" {
			unreadable++
			report = append(report, fmt.Sprintf("account=%s unreadable: %s", entry, why))
			continue
		}
		line := fmt.Sprintf("account=%s week_remaining=%g%% week_resets=%s usable_remaining=%g%%",
			entry, r.week, r.reset.UTC().Format(time.RFC3339), r.usable)
		if r.usable <= 0 || r.week <= 0 {
			report = append(report, line+" (at its limit)")
			continue
		}
		report = append(report, line)
		if chosen == "" || r.reset.Before(best) {
			chosen, best = entry, r.reset
		}
	}
	switch {
	case unreadable > 0:
		return "", report, fmt.Errorf("quota is unreadable for %d of %d declared accounts", unreadable, len(entries))
	case chosen == "":
		return "", report, fmt.Errorf("every declared account is at its limit")
	}
	return chosen, report, nil
}

// read returns one entry's reading, or the reason it has none.
func read(snap snapshot, entry, home, model string) (reading, string) {
	var r reading
	var found *lane
	for i := range snap.Providers {
		l := &snap.Providers[i]
		if l.Provider != "claude" {
			continue
		}
		service := l.Locator.KeychainService
		if entry == "ordinary" {
			if l.Locator.Path != filepath.Join(home, ".claude") || (service != "" && service != defaultKeychain) {
				continue
			}
		} else if l.Locator.Path != entry || service == defaultKeychain {
			continue
		}
		found = l
		break
	}
	if found == nil {
		return r, "quota-axi reported no lane for this account"
	}
	if found.State.Status != "fresh" || found.State.Stale {
		why := fmt.Sprintf("state=%s stale=%t", found.State.Status, found.State.Stale)
		if found.State.Error != "" {
			why += " error=" + found.State.Error
		}
		return r, why
	}

	// Usable quota is the tightest of the account-wide scope and any scope for
	// this model (model:fable bounds claude-fable-5-2).
	name := model[strings.LastIndex(model, "/")+1:]
	r.usable = math.Inf(1)
	account := false
	for _, a := range found.Semantics.Availability {
		scoped, isModel := strings.CutPrefix(a.Scope, "model:")
		if a.Scope != "all_models" && !(isModel && name != "" && (scoped == name || slices.Contains(strings.Split(name, "-"), scoped))) {
			continue
		}
		if a.Status != "known" || a.Remaining == nil {
			return r, fmt.Sprintf("scope=%s status=%s has no remaining percentage", a.Scope, a.Status)
		}
		account = account || a.Scope == "all_models"
		r.usable = math.Min(r.usable, *a.Remaining)
	}
	if !account {
		return r, "no all_models quota scope"
	}

	for _, w := range found.Windows {
		if w.ID != "seven_day" {
			continue
		}
		reset, err := time.Parse(time.RFC3339, w.ResetsAt)
		if w.Remaining == nil || err != nil {
			remaining := "unknown"
			if w.Remaining != nil {
				remaining = fmt.Sprintf("%g%%", *w.Remaining)
			}
			return r, fmt.Sprintf("weekly window remaining=%s resetsAt=%q", remaining, w.ResetsAt)
		}
		r.week, r.reset = *w.Remaining, reset
		return r, ""
	}
	return r, "no weekly window"
}
