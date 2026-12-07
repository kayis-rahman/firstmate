// fm-jev-quota-guard gates calls to Jev on the Command Code quota windows.
//
// Usage: fm-jev-quota-guard check
//
// Exit 0: the call may proceed (quota fine, or unknown and so unchanged).
// Exit 1: the call is refused; callers treat it like Jev being unavailable.
// A one-line notice goes to stderr only when the guard changes state.
// Environment: FM_HOME, FM_CONFIG_OVERRIDE, FM_STATE_OVERRIDE,
// FM_JEV_QUOTA_AXI_BIN, FM_JEV_NOW_OVERRIDE (epoch seconds, for tests).
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/firstmate/firstmate/internal/jevquota"
)

func main() {
	if len(os.Args) != 2 || os.Args[1] != "check" {
		fmt.Fprintln(os.Stderr, "usage: fm-jev-quota-guard check")
		os.Exit(2)
	}
	home := os.Getenv("FM_HOME")
	if home == "" {
		home, _ = os.Getwd()
	}
	env := jevquota.Env{
		ConfigDir: firstNonEmpty(os.Getenv("FM_CONFIG_OVERRIDE"), filepath.Join(home, "config")),
		StateDir:  firstNonEmpty(os.Getenv("FM_STATE_OVERRIDE"), filepath.Join(home, "state")),
		QuotaBin:  os.Getenv("FM_JEV_QUOTA_AXI_BIN"),
	}
	if n, err := strconv.ParseInt(os.Getenv("FM_JEV_NOW_OVERRIDE"), 10, 64); err == nil {
		env.Now = time.Unix(n, 0)
	}
	allow, notice := jevquota.Check(env)
	if notice != "" {
		fmt.Fprintln(os.Stderr, notice)
	}
	if !allow {
		os.Exit(1)
	}
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
