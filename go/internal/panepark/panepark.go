// Package panepark closes the Rex pane of a worker whose agent has exited,
// keeping its isolated copy and saved changes, and brings the worker back in a
// fresh pane when its wait clears. bin/fm-pane-park.sh owns the contract.
package panepark

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ErrBusy means another lifecycle action holds the task, so this round skips it.
var ErrBusy = errors.New("another lifecycle action holds the task")

// Host is everything outside the state directory a decision needs.
type Host interface {
	// AgentState is the Rex adapter's alive|dead|missing|ambiguous|unreadable.
	AgentState(target string) string
	// BusyShell names a non-shell program still running under the pane's
	// foreground shell, or "" for a pane showing only a shell prompt.
	BusyShell(target string) (string, error)
	// Close closes the pane and proves it gone.
	Close(target, label string) error
	// SessionBlocks lists a Rex session's blocks, detached ones included.
	SessionBlocks(session string) ([]Block, error)
	GitStatus(worktree string) (dirty bool, head string, err error)
	// RunActive reports a validation run still working, or waiting at a gate,
	// for the task.
	RunActive(id string) (bool, error)
	// Lease durably reserves the task's pool slot; "no" means not a pool slot.
	Lease(id string) (string, error)
	// Triggers reads the PR's review activity since the given time against head;
	// an empty head means the PR's current head, which is returned.
	Triggers(pr, head string, since int64) (prHead string, open bool, triggers []string, err error)
	// CloseLocked runs Close for the task while holding its lifecycle locks.
	CloseLocked(id string) error
	// Wake starts a detached Resume.
	Wake(id, reason string) error
	// Relaunch brings the worker back through bin/fm-control.sh relaunch.
	Relaunch(id, noteFile string) (output string, err error)
	// ParkResume brings a review-parked worker back through bin/fm-park.sh
	// resume, which owns that lane's note, status line and record.
	ParkResume(id, trigger string) (output string, err error)
	// SpawnRunning reports a spawn under way in this home.
	SpawnRunning() bool
}

// Block is one Rex block of a session.
type Block struct{ ID, Label string }

// Lane carries one home's settings.
type Lane struct {
	State string
	Host  Host
	Now   func() time.Time
	// Grace is how long an agent must stay gone, and a record stay unchanged,
	// before its pane closes. ShellGrace is the same for an untasked shell.
	Grace, ShellGrace time.Duration
	// OwnSession and OwnBlock are never closed. MateID is this secondmate
	// home's own task id, empty in a main home.
	OwnSession, OwnBlock, MateID string
	Deadline                     time.Time
}

// --- records ----------------------------------------------------------------

func readKV(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	kv := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			kv[k] = v
		}
	}
	return kv, nil
}

func writeKV(path string, kv map[string]string) error {
	keys := make([]string, 0, len(kv))
	for k := range kv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "%s=%s\n", k, oneLine(kv[k]))
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".pane-park.tmp.*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(b.String())
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func oneLine(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' }), " ")
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

func (l *Lane) path(name string) string { return filepath.Join(l.State, name) }
func (l *Lane) record(id string) string { return l.path(id + ".pane-park") }
func (l *Lane) seen(id string) string   { return l.path(".pane-park-seen-" + id) }
func (l *Lane) meta(id string) string   { return l.path(id + ".meta") }
func (l *Lane) now() time.Time          { return l.Now() }
func (l *Lane) stamp() string           { return strconv.FormatInt(l.now().Unix(), 10) }
func (l *Lane) outOfTime() bool         { return !l.Deadline.IsZero() && time.Now().After(l.Deadline) }

// Report publishes one outcome line through the park tick's report channel
// (bin/fm-park.sh), which turns it into one supervisor wake.
func (l *Lane) Report(id, line string) error {
	f, err := os.CreateTemp(l.State, ".pane-park.tmp.*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = fmt.Fprintln(f, oneLine(line))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), l.path(fmt.Sprintf(".review-park-report-%s-%d-%d", id, l.now().UnixNano(), os.Getpid())))
}

func (l *Lane) ids(suffix string) []string {
	matches, _ := filepath.Glob(l.path("*" + suffix))
	var ids []string
	for _, m := range matches {
		if id := strings.TrimSuffix(filepath.Base(m), suffix); !strings.HasPrefix(id, ".") {
			ids = append(ids, id)
		}
	}
	return ids
}

func (l *Lane) unhandled(id string) bool {
	m, _ := filepath.Glob(filepath.Join(l.State, id+".inbox", "*.msg"))
	return len(m) > 0
}

// lastStatus is the task's newest status line.
func (l *Lane) lastStatus(id string) string {
	data, _ := os.ReadFile(l.path(id + ".status"))
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	last := lines[len(lines)-1]
	if r := []rune(last); len(r) > 200 {
		last = string(r[:200])
	}
	return last
}

// --- eligibility ------------------------------------------------------------

// task returns the record of a local Rex ship or scout, or false.
func (l *Lane) task(id string) (map[string]string, bool) {
	m, err := readKV(l.meta(id))
	if err != nil || m["backend"] != "rex" || m["window"] == "" || m["remote_host"] != "" {
		return nil, false
	}
	if k := m["kind"]; k != "" && k != "ship" && k != "scout" {
		return nil, false
	}
	return m, true
}

// settled reports whether no other owner is mid-transition on the task.
func (l *Lane) settled(id string) bool {
	if exists(l.path(id+".backlog-close")) || exists(l.path(id+".review-park-land")) {
		return false
	}
	review, err := readKV(l.path(id + ".review-park"))
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	return err == nil && review["pending"] == "" && review["resume_error"] == ""
}

// blocker names why an exited worker's pane must stay open, or "".
func (l *Lane) blocker(id string, m map[string]string) (reason, head string, err error) {
	if l.unhandled(id) {
		return "an instruction is waiting unread in its steering inbox", "", nil
	}
	busy, err := l.Host.BusyShell(m["window"])
	if err != nil {
		return "", "", err
	}
	if busy != "" {
		return "its pane still runs " + busy, "", nil
	}
	wt := m["worktree"]
	if wt == "" {
		return "no local copy is recorded", "", nil
	}
	dirty, head, err := l.Host.GitStatus(wt)
	if err != nil {
		return "its local copy " + wt + " could not be read", "", nil
	}
	if dirty {
		return "its local copy " + wt + " has uncommitted changes", head, nil
	}
	if owner := slotOwner(wt); owner != "" && owner != id {
		return "its local copy " + wt + " is now claimed by task " + owner, head, nil
	}
	return "", head, nil
}

// slotOwner is the task named by the pool slot's claim (bin/fm-wake-lib.sh).
func slotOwner(worktree string) string {
	real, err := filepath.EvalSymlinks(worktree)
	if err != nil {
		return ""
	}
	kv, err := readKV(filepath.Join(filepath.Dir(real), ".fm-slot-owner"))
	if err != nil {
		return ""
	}
	return kv["task"]
}

// observe tracks how long a condition has held under marker, restarting when
// the subject changes, and returns the marker once it is at least grace old.
func (l *Lane) observe(marker, subject string, grace time.Duration) (map[string]string, bool) {
	kv, err := readKV(marker)
	if err != nil || kv["subject"] != subject {
		_ = writeKV(marker, map[string]string{"subject": subject, "since": l.stamp()})
		return nil, false
	}
	since, err := strconv.ParseInt(kv["since"], 10, 64)
	return kv, err == nil && l.now().Sub(time.Unix(since, 0)) >= grace
}

// --- close ------------------------------------------------------------------

// Close closes one exited worker's pane. The caller holds the task's control,
// spawn and inbox-delivery locks. It re-checks everything itself.
func (l *Lane) Close(id string) error {
	m, ok := l.task(id)
	if !ok || exists(l.record(id)) || !l.settled(id) {
		return nil
	}
	target := m["window"]
	if l.Host.AgentState(target) != "dead" {
		return nil
	}
	if reason, _, err := l.blocker(id, m); err != nil || reason != "" {
		return err
	}
	lease, err := l.Host.Lease(id)
	if err != nil {
		return l.reportKept(id, target, "its pool slot could not be leased: "+err.Error())
	}
	// Read again after the lease, immediately before the close.
	reason, head, err := l.blocker(id, m)
	if err != nil || reason != "" || l.Host.AgentState(target) != "dead" {
		return err
	}
	rec := map[string]string{"target": target, "closed_at": l.stamp(), "head": head, "slot_leased": lease, "pending": "1"}
	if err := writeKV(l.record(id), rec); err != nil {
		return err
	}
	if err := l.Host.Close(target, "fm-"+id); err != nil {
		_ = os.Remove(l.record(id))
		return l.reportKept(id, target, "the pane could not be closed: "+err.Error())
	}
	delete(rec, "pending")
	if err := writeKV(l.record(id), rec); err != nil {
		return err
	}
	_ = os.Remove(l.seen(id))
	return l.Report(id, fmt.Sprintf("pane-closed %s: its agent had exited; the pane is closed and its saved work stays in %s at %s; a new instruction brings the worker back; last report: %s",
		id, m["worktree"], short(head), l.lastStatus(id)))
}

func short(head string) string {
	if len(head) > 12 {
		return head[:12]
	}
	return head
}

// reportKept reports once per reason why a dead pane was left open.
func (l *Lane) reportKept(id, target, reason string) error {
	kv, err := readKV(l.seen(id))
	if err != nil {
		kv = map[string]string{"subject": target, "since": l.stamp()}
	}
	if kv["reported"] == oneLine(reason) {
		return nil
	}
	if err := l.Report(id, fmt.Sprintf("pane-kept %s: its agent has exited but %s, so the pane stays open", id, reason)); err != nil {
		return err
	}
	kv["reported"] = reason
	return writeKV(l.seen(id), kv)
}

// --- sweep ------------------------------------------------------------------

// Sweep settles existing records, wakes parked workers whose wait cleared,
// closes exited workers' panes and closes untasked shells.
func (l *Lane) Sweep() error {
	var errs []error
	parked := l.ids(".pane-park")
	for _, id := range parked {
		if l.outOfTime() {
			break
		}
		errs = append(errs, l.watch(id))
	}
	for _, id := range l.ids(".meta") {
		if l.outOfTime() {
			break
		}
		errs = append(errs, l.visit(id))
	}
	errs = append(errs, l.sweepShells())
	return errors.Join(errs...)
}

func (l *Lane) visit(id string) error {
	m, ok := l.task(id)
	if !ok || exists(l.record(id)) || !l.settled(id) {
		return nil
	}
	target := m["window"]
	if l.Host.AgentState(target) != "dead" {
		_ = os.Remove(l.seen(id))
		return nil
	}
	info, err := os.Stat(l.meta(id))
	if err != nil {
		return nil
	}
	// A freshly published record may still be launching into a bare shell.
	if _, old := l.observe(l.seen(id), target, l.Grace); !old || l.now().Sub(info.ModTime()) < l.Grace {
		return nil
	}
	reason, _, err := l.blocker(id, m)
	if err != nil {
		return fmt.Errorf("%s: %w", id, err)
	}
	if reason != "" {
		return l.reportKept(id, target, reason)
	}
	// An active validation run is still supervised through the open pane. Read
	// before the locks, which the state reader may itself need.
	active, err := l.Host.RunActive(id)
	if err != nil {
		return fmt.Errorf("%s: %w", id, err)
	}
	if active {
		return l.reportKept(id, target, "its validation run is still active")
	}
	if err := l.Host.CloseLocked(id); err != nil && !errors.Is(err, ErrBusy) {
		return fmt.Errorf("%s: %w", id, err)
	}
	return nil
}

// watch settles one pane-park record and relaunches on a cleared wait.
func (l *Lane) watch(id string) error {
	rec, err := readKV(l.record(id))
	if err != nil {
		return nil
	}
	m, ok := l.task(id)
	if !ok || m["window"] != rec["target"] {
		// Torn down, or relaunched into another pane: the record is obsolete.
		return os.Remove(l.record(id))
	}
	if rec["pending"] != "" {
		// A close died part way: finish it if the pane is gone, else retry.
		switch l.Host.AgentState(rec["target"]) {
		case "missing":
			delete(rec, "pending")
			return writeKV(l.record(id), rec)
		case "alive", "dead":
			return os.Remove(l.record(id))
		}
		return nil
	}
	if rec["error"] != "" {
		return nil
	}
	if l.unhandled(id) {
		return l.Host.Wake(id, "an instruction is waiting in your steering inbox")
	}
	pr := m["pr"]
	// A review-parked lane's PR is watched by bin/fm-park.sh tick.
	if pr == "" || m["kind"] == "scout" || !exists(l.path(id+".check.sh")) || exists(l.path(id+".review-park")) {
		return nil
	}
	closed, err := strconv.ParseInt(rec["closed_at"], 10, 64)
	if err != nil {
		return nil
	}
	known := rec["pr"] == pr
	head := ""
	if known {
		head = rec["pr_head"]
	}
	prHead, open, triggers, err := l.Host.Triggers(pr, head, closed)
	if err != nil || !open {
		return nil // unreadable forge retries; merge and close are owned elsewhere
	}
	if !known {
		// A condition that already held when the pane closed is not new
		// activity. Comments are read since the close, so they always are.
		var held []string
		for _, t := range triggers {
			if !strings.HasPrefix(t, "new comments from ") {
				held = append(held, t)
			}
		}
		rec["pr"], rec["pr_head"], rec["baseline"] = pr, prHead, strings.Join(held, "; ")
		if err := writeKV(l.record(id), rec); err != nil {
			return err
		}
	}
	baseline := map[string]bool{}
	for _, t := range strings.Split(rec["baseline"], "; ") {
		baseline[t] = true
	}
	var fresh []string
	for _, t := range triggers {
		if !baseline[t] {
			fresh = append(fresh, t)
		}
	}
	if len(fresh) == 0 {
		return nil
	}
	return l.Host.Wake(id, "review activity on "+pr+": "+strings.Join(fresh, "; "))
}

// sweepShells closes a session this home created whose only pane is an idle
// shell no task record names.
func (l *Lane) sweepShells() error {
	owned, _ := filepath.Glob(l.path(".rex-session-owned-*"))
	if len(owned) == 0 {
		return nil
	}
	var recorded strings.Builder
	for _, id := range l.ids(".meta") {
		m, err := readKV(l.meta(id))
		if err != nil {
			return err // never judge a pane untasked past an unreadable record
		}
		recorded.WriteString(m["window"] + "\n" + m["rex_block_id"] + "\n")
	}
	var errs []error
	for _, path := range owned {
		uuid := strings.TrimPrefix(filepath.Base(path), ".rex-session-owned-")
		marker := l.path(".pane-park-shell-" + uuid)
		session := "session:" + uuid
		if l.outOfTime() || session == l.OwnSession {
			continue
		}
		blocks, err := l.Host.SessionBlocks(session)
		if err != nil || len(blocks) != 1 {
			_ = os.Remove(marker)
			continue
		}
		b := blocks[0]
		blockUUID := strings.TrimPrefix(b.ID, "block:")
		target := uuid + ":" + blockUUID
		ownMate := l.MateID != "" && strings.HasPrefix(b.Label, "fm-") && strings.HasSuffix(b.Label, "-"+l.MateID)
		if blockUUID == "" || b.ID == l.OwnBlock || ownMate || strings.Contains(recorded.String(), blockUUID) || !l.idleShell(target) {
			_ = os.Remove(marker)
			continue
		}
		if _, old := l.observe(marker, target, l.ShellGrace); !old || l.Host.SpawnRunning() {
			continue
		}
		if err := l.Host.Close(target, b.Label); err != nil {
			errs = append(errs, err)
			continue
		}
		_ = os.Remove(marker)
		errs = append(errs, l.Report("shell-"+uuid, fmt.Sprintf("pane-closed shell: an empty shell pane with no task (%s, %s) was closed", b.Label, b.ID)))
	}
	return errors.Join(errs...)
}

func (l *Lane) idleShell(target string) bool {
	if l.Host.AgentState(target) != "dead" {
		return false
	}
	busy, err := l.Host.BusyShell(target)
	return err == nil && busy == ""
}

// --- wake and resume --------------------------------------------------------

// Wake relaunches a parked worker in the background. auto is a repeating
// caller, which never retries a relaunch that already failed.
func (l *Lane) Wake(id, reason string, auto bool) error {
	rec, err := readKV(l.record(id))
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s has no closed pane", id)
	}
	if err != nil {
		return err
	}
	if auto && rec["error"] != "" {
		return nil
	}
	return l.Host.Wake(id, reason)
}

// Resume relaunches a parked worker now. The caller holds the task's resume
// lock.
func (l *Lane) Resume(id, reason string) error {
	rec, err := readKV(l.record(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil // already brought back
	}
	if err != nil {
		return err
	}
	if rec["pending"] != "" {
		return fmt.Errorf("%s: its pane close is not finished; the next sweep settles it", id)
	}
	var out string
	if exists(l.path(id + ".review-park")) {
		out, err = l.Host.ParkResume(id, reason)
	} else {
		out, err = l.relaunch(id, reason)
	}
	if err == nil {
		_ = os.Remove(l.record(id))
		_ = os.Remove(l.seen(id))
		return l.Report(id, fmt.Sprintf("relaunched %s in a fresh pane: %s", id, reason))
	}
	// The first error line names the cause; later ones summarize the rollback.
	lines := strings.Split(strings.TrimSpace(out), "\n")
	why := lines[len(lines)-1]
	for _, line := range lines {
		if strings.HasPrefix(line, "error:") {
			why = line
			break
		}
	}
	if strings.Contains(out, "another lifecycle action is already running") || strings.Contains(out, "another park action holds") {
		return fmt.Errorf("%s: %s", id, why) // the record stays; retry later
	}
	// A relaunch that published its new pane already removed the record.
	if exists(l.record(id)) {
		rec["error"] = l.stamp()
		if werr := writeKV(l.record(id), rec); werr != nil {
			return werr
		}
	}
	if rerr := l.Report(id, fmt.Sprintf("relaunch-failed %s (%s): %s", id, reason, why)); rerr != nil {
		return rerr
	}
	return fmt.Errorf("%s: relaunch failed: %s", id, why)
}

// relaunch writes the replacement's note and status line, then relaunches.
func (l *Lane) relaunch(id, reason string) (string, error) {
	note, err := os.CreateTemp("", "fm-pane-park-note.*")
	if err != nil {
		return "", err
	}
	defer os.Remove(note.Name())
	fmt.Fprintf(note, "Your previous agent exited, so its pane was closed. The local copy, branch and saved changes are exactly as it left them.\n")
	fmt.Fprintf(note, "You are a fresh agent relaunched because: %s.\n", oneLine(reason))
	fmt.Fprintf(note, "Read every waiting instruction first, then continue from your status log and instructions, and report as they define.\n")
	if err := note.Close(); err != nil {
		return "", err
	}
	// Written before the launch, so the fresh worker's own reports follow it.
	status, err := os.OpenFile(l.path(id+".status"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	_, err = fmt.Fprintf(status, "working [at=%s]: relaunched from closed pane: %s\n", l.stamp(), oneLine(reason))
	if cerr := status.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	return l.Host.Relaunch(id, note.Name())
}
