package hygiene

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// lowAlarms returns "mount<TAB>text" for every mount under its threshold.
func (e *env) lowAlarms() (out [][2]string) {
	for _, t := range e.thresholds {
		if free, ok := freeBytes(t.Mount); ok && free < t.GB*gb {
			out = append(out, [2]string{t.Mount, lowText(t, free)})
		}
	}
	return out
}

func lowText(t Threshold, free int64) string {
	return fmt.Sprintf("%s free %s, under %dGB", t.Mount, human(free), t.GB)
}

// notifyLowDisk queues one "check: disk low" wake for firstmate's existing
// monitoring when a mount is under its threshold. It shares state/.disk-warned
// with the watcher (bin/fm-watch.sh disk_warning_tick), so a mount already
// announced is not announced again until the watcher sees it clear. It only
// reports: nothing is stopped.
func (e *env) notifyLowDisk() {
	lows := e.lowAlarms()
	if len(lows) == 0 {
		return
	}
	marker := filepath.Join(e.state, ".disk-warned")
	prev, _ := os.ReadFile(marker)
	warned := map[string]bool{}
	for _, l := range strings.Split(string(prev), "\n") {
		warned[l] = true
	}
	var fresh []string
	keep := string(prev)
	for _, l := range lows {
		if !warned[l[0]] {
			fresh = append(fresh, l[1])
			keep += l[0] + "\n"
		}
	}
	if len(fresh) == 0 {
		fmt.Fprintln(e.out, "disk alarm: firstmate already notified")
		return
	}
	lib := filepath.Join(e.root, "bin", "fm-wake-lib.sh")
	script := ". \"$1\" && fm_wake_append check disk-low \"$2\""
	text := "check: disk low: " + strings.Join(fresh, "; ") + " - hold new heavy work until it clears"
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, "bash", "-c", script, "_", lib, text)
	// The queue must derive from this sweep's own home and state, never from
	// a stray inherited override that points at another home.
	var base []string
	for _, kv := range os.Environ() {
		switch strings.SplitN(kv, "=", 2)[0] {
		case "FM_WAKE_QUEUE", "FM_WAKE_QUEUE_LOCK", "STATE":
			continue
		}
		base = append(base, kv)
	}
	c.Env = append(base, "FM_HOME="+e.home, "FM_STATE_OVERRIDE="+e.state, "FM_ROOT_OVERRIDE="+e.root)
	if out, err := c.CombinedOutput(); err != nil {
		fmt.Fprintf(e.out, "disk alarm: could not notify firstmate: %s\n", strings.TrimSpace(string(out)))
		return
	}
	_ = os.WriteFile(marker, []byte(keep), 0o644)
	fmt.Fprintf(e.out, "disk alarm: notified firstmate (%s)\n", strings.Join(fresh, "; "))
}
