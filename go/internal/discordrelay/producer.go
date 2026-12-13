package discordrelay

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

// The producer turns firstmate's durable status records (state/<task>.status)
// into relay events. It reads the files themselves, not hooks, and moves its
// cursor only after the events are in the spool, so a restart replays instead of
// dropping; stable event ids let the relay discard a replay.

type statusCursor struct {
	Ino uint64 `json:"ino"`
	Off int64  `json:"off"`
}

var (
	statusLineRe  = regexp.MustCompile(`^(working|needs-decision|blocked|paused|done|failed|captain-held|resolved)\b[^:\[]*(?:\[[^\]]*\][^:\[]*)*:\s*(.*)$`)
	statusKeyRe   = regexp.MustCompile(`\[key=([^\]]+)\]`)
	reviewReadyRe = regexp.MustCompile(`https://\S+/(?:pull|merge_requests)/\d+`)
	loginRe       = regexp.MustCompile(`(?i)\b(?:log[ -]?in|sign[ -]?in|credentials?|re-?auth\w*|oauth|unauthenticated|authenticat\w+|api key|password|2fa|mfa|token (?:is )?(?:expired|missing|invalid|revoked))\b`)
)

const (
	alertText  = 600
	digestText = 140
)

// statusEvent classifies one complete status line of a task.
func statusEvent(task, line string) (EventIn, bool) {
	m := statusLineRe.FindStringSubmatch(line)
	if m == nil {
		return EventIn{}, false
	}
	verb, note := m[1], strings.TrimSpace(m[2])
	key := "default"
	if k := statusKeyRe.FindStringSubmatch(line); k != nil {
		key = k[1]
		note = strings.TrimSpace(statusKeyRe.ReplaceAllString(note, ""))
	}
	e := EventIn{Kind: "routine", Ref: task + "/" + key}
	switch {
	case (verb == "needs-decision" || verb == "blocked") && loginRe.MatchString(note):
		e.Kind = "login"
	case verb == "needs-decision":
		e.Kind = "decision"
	case verb == "blocked":
		e.Kind = "blocker"
	case verb == "done" && reviewReadyRe.MatchString(note):
		e.Kind = "review-ready"
	case verb == "resolved":
		e.Resolves = e.Ref
	}
	// Redact before clipping so a cut can never leave part of a credential.
	note = Redact(note)
	if e.Kind == "routine" {
		e.Text = clip(verb+": "+note, digestText)
	} else {
		e.Text = clip(task+": "+note, alertText)
	}
	return e, true
}

func hash(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

// awayPosture reports whether home records the away posture, which a quiet
// record does not: the captain is present then.
func awayPosture(home string) bool {
	b, err := os.ReadFile(filepath.Join(home, "state", ".afk-contract"))
	if err != nil {
		return false
	}
	return !regexp.MustCompile(`(?m)^mode: quiet$`).Match(b)
}

// Feed queues an event for every status line of home written since the last
// call. inboxHome is the home the relay is bound to, which differs from home
// when the relay runs from a private home. It does nothing unless home's config
// enables the relay and either status_events or, while the away posture is
// recorded, away_alerts, which queues only urgent events and resolutions; the first enabled call only records
// where each file ends.
func Feed(home, inboxHome string) error {
	stateDir := filepath.Join(home, "state")
	if _, err := os.Stat(stateDir); err != nil {
		return nil // not a firstmate home, such as the relay's private home
	}
	cfg, err := LoadConfig(filepath.Join(home, "config", "discord-relay.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	cursorPath := filepath.Join(cfg.StateDir, "producer.json")
	away := cfg.AwayAlerts && awayPosture(home)
	if !cfg.Enabled || !(cfg.StatusEvents || away) {
		// Turning it on again starts from then, not from a stale position.
		if err := os.Remove(cursorPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	scope := Scope{ChannelID: cfg.ChannelID, OwnerID: cfg.OwnerID, InboxHome: inboxHome}
	if _, err := loadBoundState(cfg.StateDir, scope, &State{}); err != nil {
		return fmt.Errorf("status events wait for the relay to bind its state directory: %w", err)
	}
	cursors := map[string]statusCursor{}
	baseline := false
	b, err := os.ReadFile(cursorPath)
	switch {
	case errors.Is(err, os.ErrNotExist):
		baseline = true
	case err != nil:
		return err
	default:
		if err := json.Unmarshal(b, &cursors); err != nil {
			return fmt.Errorf("%s is corrupt: %w", cursorPath, err)
		}
	}
	entries, err := os.ReadDir(stateDir) // not Glob: the home path may hold [ or *
	if err != nil {
		return err
	}
	save := func() error {
		b, err := json.Marshal(cursors)
		if err != nil {
			return err
		}
		f, err := os.CreateTemp(cfg.StateDir, ".producer-*")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		return publish(f, cursorPath, b)
	}
	live := map[string]bool{}
	var errs []error
	changed := baseline
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".status") || !entry.Type().IsRegular() {
			continue
		}
		path := filepath.Join(stateDir, name)
		live[name] = true
		cur, next, err := feedFile(path, cursors[name], baseline, func(off int64, ino uint64, line string) error {
			task := strings.TrimSuffix(name, ".status")
			e, ok := statusEvent(task, line)
			if !ok || (!cfg.StatusEvents && e.Kind == "routine" && e.Resolves == "") {
				return nil // away alerts carry only what needs the captain
			}
			// Ids sort by file then position, and repeat for a replayed line.
			e.ID = fmt.Sprintf("st.%s.%012d.%s", hash(fmt.Sprintf("%s %d", name, ino))[:12], off, hash(line)[:8])
			return WriteEvent(cfg.StateDir, scope, e)
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
		if next != cur {
			cursors[name], changed = next, true
		}
	}
	for name := range cursors {
		if !live[name] {
			delete(cursors, name)
			changed = true
		}
	}
	if changed {
		errs = append(errs, save())
	}
	return errors.Join(errs...)
}

// feedFile passes each complete line after old to emit and returns the position
// reached, which stops before a line emit refused.
func feedFile(path string, old statusCursor, baseline bool, emit func(int64, uint64, string) error) (statusCursor, statusCursor, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return old, old, nil
	}
	if err != nil {
		return old, old, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return old, old, err
	}
	cur := statusCursor{Off: old.Off}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		cur.Ino = uint64(st.Ino)
	}
	if cur.Ino != old.Ino || info.Size() < old.Off {
		cur.Off = 0 // a new or rewritten file
	}
	if cur.Off == info.Size() {
		return old, cur, nil
	}
	if _, err := f.Seek(cur.Off, io.SeekStart); err != nil {
		return old, old, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return old, old, err
	}
	for {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			return old, cur, nil // an unfinished line waits for its newline
		}
		if !baseline {
			if err := emit(cur.Off, cur.Ino, string(data[:i])); err != nil {
				return old, cur, err
			}
		}
		cur.Off += int64(i + 1)
		data = data[i+1:]
	}
}
