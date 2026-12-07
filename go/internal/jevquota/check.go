package jevquota

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	configName   = "jev-quota-guard"
	stateName    = "jev-quota-guard.json"
	cacheName    = "jev-quota-cache.json"
	logName      = "jev-quota-guard.log"
	lockName     = ".jev-quota-guard.lock"
	logKeepLines = 500
	quotaTimeout = 8 * time.Second
)

// Env locates everything one check touches; the zero fields fall back to defaults.
type Env struct {
	ConfigDir string
	StateDir  string
	QuotaBin  string // quota-axi command; tests point this at a fake
	Now       time.Time
}

type cacheFile struct {
	FetchedAt int64    `json:"fetched_at"`
	OK        bool     `json:"ok"`
	FiveHour  *float64 `json:"five_hour,omitempty"`
	Weekly    *float64 `json:"weekly,omitempty"`
	ResetsAt  string   `json:"resets_at,omitempty"`
	Error     string   `json:"error,omitempty"`
}

type stateFile struct {
	State  string `json:"state"`
	Detail string `json:"detail"`
	TS     int64  `json:"ts"`
	Day    Day    `json:"day"`
}

func readJSON(path string, v any) {
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, v)
	}
}

func writeJSON(path string, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	tmp := path + ".tmp"
	if os.WriteFile(tmp, append(b, '\n'), 0o644) == nil {
		_ = os.Rename(tmp, path)
	}
}

// reading returns the cached or freshly fetched quota. The failure is cached too,
// so a missing quota-axi is not re-run on every call.
func reading(env Env, cfg Config) (Reading, error) {
	cachePath := filepath.Join(env.StateDir, cacheName)
	var c cacheFile
	readJSON(cachePath, &c)
	if c.FetchedAt != 0 && env.Now.Unix()-c.FetchedAt < int64(cfg.CacheSeconds) && env.Now.Unix() >= c.FetchedAt {
		return fromCache(c)
	}
	c = cacheFile{FetchedAt: env.Now.Unix()}
	r, err := fetch(env.QuotaBin)
	if err != nil {
		c.Error = err.Error()
	} else {
		c.OK, c.FiveHour, c.Weekly = true, r.FiveHour, r.Weekly
		if !r.WeeklyResetsAt.IsZero() {
			c.ResetsAt = r.WeeklyResetsAt.Format(time.RFC3339)
		}
	}
	writeJSON(cachePath, c)
	return r, err
}

func fromCache(c cacheFile) (Reading, error) {
	if !c.OK {
		return Reading{}, fmt.Errorf("%s", c.Error)
	}
	r := Reading{FiveHour: c.FiveHour, Weekly: c.Weekly}
	if t, err := time.Parse(time.RFC3339, c.ResetsAt); err == nil {
		r.WeeklyResetsAt = t
	}
	return r, nil
}

func fetch(bin string) (Reading, error) {
	if bin == "" {
		bin = "quota-axi"
	}
	ctx, cancel := context.WithTimeout(context.Background(), quotaTimeout)
	defer cancel()
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, bin, "--provider", "commandcode", "--json")
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return Reading{}, fmt.Errorf("quota-axi unavailable: %v", err)
	}
	return ParseQuotaJSON(out.Bytes())
}

func appendLog(path string, line string) {
	prev, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimRight(string(prev), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		lines = nil
	}
	lines = append(lines, line)
	if len(lines) > logKeepLines {
		lines = lines[len(lines)-logKeepLines:]
	}
	_ = os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

// Check decides one Jev call. It returns whether the call may proceed and, only
// when the guard changed state, a one-line message for the operator. It never
// reads or handles any credential.
func Check(env Env) (allow bool, notice string) {
	if env.Now.IsZero() {
		env.Now = time.Now()
	}
	if err := os.MkdirAll(env.StateDir, 0o755); err != nil {
		return true, "" // cannot record state: keep today's behaviour
	}
	lock, err := os.OpenFile(filepath.Join(env.StateDir, lockName), os.O_CREATE|os.O_RDWR, 0o644)
	if err == nil {
		defer lock.Close()
		_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX)
	}

	cfg := DefaultConfig()
	if b, err := os.ReadFile(filepath.Join(env.ConfigDir, configName)); err == nil {
		cfg, _ = ParseConfig(string(b))
	}

	var st stateFile
	statePath := filepath.Join(env.StateDir, stateName)
	readJSON(statePath, &st)

	var d Decision
	r, rerr := reading(env, cfg)
	if rerr != nil {
		d = Decision{State: StateUnknown, Allow: true, Detail: rerr.Error(), Day: st.Day}
	} else {
		d = Evaluate(cfg, r, st.Day, env.Now)
	}

	if d.State != st.State {
		notice = fmt.Sprintf("jev-quota-guard: %s: %s", d.State, d.Detail)
		if d.State == StateUnknown {
			notice += " (quota unknown, calls continue)"
		}
		rec, _ := json.Marshal(map[string]any{"ts": env.Now.Unix(), "from": st.State, "to": d.State, "detail": d.Detail})
		appendLog(filepath.Join(env.StateDir, logName), string(rec))
	}
	writeJSON(statePath, stateFile{State: d.State, Detail: d.Detail, TS: env.Now.Unix(), Day: d.Day})
	return d.Allow, notice
}
