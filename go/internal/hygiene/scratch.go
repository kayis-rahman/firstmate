package hygiene

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// ---- worker scratch folders ----

// scratchRoot is where worker sessions keep scratch: the configured root, else
// /private/tmp/claude-<uid>/s on macOS and /tmp/claude-<uid>/s elsewhere.
func scratchRoot(configured string) string {
	if configured != "" {
		return configured
	}
	base := fmt.Sprintf("claude-%d", os.Getuid())
	if p := filepath.Join("/private/tmp", base, "s"); exists(p) {
		return p
	}
	return filepath.Join("/tmp", base, "s")
}

// liveProcessText is every process command line and working directory, read once
// per sweep. An error means it cannot be told which sessions are live.
func liveProcessText() (string, error) {
	out, err := run(30*time.Second, "/", "ps", "-axo", "command=")
	if err != nil {
		return "", fmt.Errorf("ps failed: %w", err)
	}
	// lsof only adds working directories; the recent-change guard still covers
	// a session it cannot see.
	cwds, _ := run(time.Minute, "/", "lsof", "-nP", "-w", "-d", "cwd", "-Fn")
	return out + "\n" + cwds, nil
}

// ScratchVerdict returns why a worker scratch folder must stay, or "" when its
// session is no longer live: no process names it, nothing in it changed within
// idle, and the sweep is not running from it.
func ScratchVerdict(dir, live string, lastChange time.Time, idle time.Duration, now time.Time, runningFrom ...string) string {
	for _, from := range runningFrom {
		if from != "" && under(from, dir) {
			return "running from it"
		}
	}
	if strings.Contains(live, dir) {
		return "live session (a process uses it)"
	}
	if now.Sub(lastChange) < idle {
		return fmt.Sprintf("changed within %d min", int(idle.Minutes()))
	}
	return ""
}

func (e *env) sweepScratch() {
	root := scratchRoot(e.settings.ScratchRoot)
	names := entries(root)
	if len(names) == 0 {
		return
	}
	live, err := liveProcessText()
	if err != nil {
		fmt.Fprintf(e.out, "skip scratch %s: %v\n", root, err)
		return
	}
	idle := time.Duration(e.settings.ScratchIdleMin) * time.Minute
	for _, name := range names {
		p := filepath.Join(root, name)
		why := ""
		if e.keep.Blocks(p) {
			why = "kept by keep list"
		} else {
			why = ScratchVerdict(p, live, newest(p), idle, time.Now(), e.cwd, e.root)
		}
		if why != "" {
			fmt.Fprintf(e.out, "skip scratch %s: %s\n", p, why)
			continue
		}
		e.drop("scratch", p, filepath.Join(e.settings.ArchiveDir, "videos", "scratch", name))
	}
}

// ---- regenerable tool caches ----

type toolCache struct {
	name  string
	tool  string                 // "" when the cache has no tool to run
	where func() (string, error) // the cache folder, asked from the tool itself
	clean []string               // the tool's own clean command; nil means remove the folder
	busy  *regexp.Regexp         // a process line that means the cache is in use
}

func toolOutput(tool string, args ...string) func() (string, error) {
	return func() (string, error) {
		out, err := run(time.Minute, "/", tool, args...)
		return strings.TrimSpace(out), err
	}
}

func (e *env) toolCaches() []toolCache {
	return []toolCache{
		{"npm", "npm", func() (string, error) {
			p, err := toolOutput("npm", "config", "get", "cache")()
			if p == "" || err != nil {
				return "", err
			}
			return filepath.Join(p, "_cacache"), nil
		}, []string{"npm", "cache", "clean", "--force"}, nil},
		{"go", "go", toolOutput("go", "env", "GOCACHE"), []string{"go", "clean", "-cache"}, nil},
		{"brew", "brew", toolOutput("brew", "--cache"), []string{"brew", "cleanup", "--prune=all"}, nil},
		{"uv", "uv", toolOutput("uv", "cache", "dir"), []string{"uv", "cache", "clean"}, nil},
		// SwiftPM's purge command only runs inside a package, so its cache folder is removed.
		{"swiftpm", "", func() (string, error) {
			return filepath.Join(e.userHome, "Library", "Caches", "org.swift.swiftpm"), nil
		}, nil, swiftProc},
	}
}

func (e *env) sweepToolCaches() {
	live, liveErr := liveProcessText()
	for _, c := range e.toolCaches() {
		name := c.name
		if c.tool != "" {
			if _, err := exec.LookPath(c.tool); err != nil {
				fmt.Fprintf(e.out, "skip cache %s: %s is not installed\n", name, c.tool)
				continue
			}
		}
		p, err := c.where()
		if err != nil || !filepath.IsAbs(p) || !exists(p) {
			fmt.Fprintf(e.out, "skip cache %s: no cache folder found\n", name)
			continue
		}
		if e.keep.Blocks(p) {
			fmt.Fprintf(e.out, "skip cache %s %s: kept by keep list\n", name, p)
			continue
		}
		if c.busy != nil {
			if liveErr != nil {
				fmt.Fprintf(e.out, "skip cache %s %s: %v\n", name, p, liveErr)
				continue
			}
			if c.busy.MatchString(live) {
				fmt.Fprintf(e.out, "skip cache %s %s: a swift or xcode build is running\n", name, p)
				continue
			}
		}
		size := diskBytes(p)
		how := "remove the folder"
		if c.clean != nil {
			how = strings.Join(c.clean, " ")
		}
		if !e.yes {
			fmt.Fprintf(e.out, "would clean cache %s %s size=%s [%s]\n", name, p, human(size), how)
			e.freed += size
			continue
		}
		if c.clean == nil {
			if err := os.RemoveAll(p); err != nil {
				fmt.Fprintf(e.out, "skip cache %s %s: %v\n", name, p, err)
				continue
			}
			fmt.Fprintf(e.out, "cleaned cache %s %s size=%s\n", name, p, human(size))
			e.freed += size
			continue
		}
		out, err := run(10*time.Minute, "/", c.clean[0], c.clean[1:]...)
		if err != nil {
			lines := strings.Split(strings.TrimSpace(out), "\n")
			fmt.Fprintf(e.out, "skip cache %s %s: %s failed: %s\n", name, p, strings.Join(c.clean, " "), strings.TrimSpace(lines[len(lines)-1]))
			continue
		}
		freed := size - diskBytes(p)
		fmt.Fprintf(e.out, "cleaned cache %s %s size=%s\n", name, p, human(freed))
		e.freed += freed
	}
}
