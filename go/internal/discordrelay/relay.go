package discordrelay

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var alertKinds = map[string]bool{"decision": true, "review-ready": true, "login": true, "blocker": true}
var idRe = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,120}$`)

// EventIn is the input to emit.
type EventIn struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Text string `json:"text"`
	Ref  string `json:"ref,omitempty"`
	// Resolves cancels the reminder of earlier alerts carrying this Ref.
	Resolves string `json:"resolves,omitempty"`
}

type queuedEvent struct {
	Scope Scope `json:"scope"`
	EventIn
}

func eventFilename(id string) string {
	return hex.EncodeToString([]byte(id)) + ".json"
}

func (e EventIn) validate() error {
	if !idRe.MatchString(e.ID) {
		return errors.New("event id must match " + idRe.String())
	}
	if !alertKinds[e.Kind] && e.Kind != "routine" {
		return fmt.Errorf("unknown event kind %q", e.Kind)
	}
	if strings.TrimSpace(e.Text) == "" {
		return errors.New("event text is empty")
	}
	return nil
}

// WriteEvent queues an event for an already bound relay.
func WriteEvent(dir string, scope Scope, e EventIn) error {
	if _, err := loadBoundState(dir, scope, &State{}); err != nil {
		if os.IsNotExist(err) {
			return errors.New("state directory is unbound; start the relay before emitting events")
		}
		return err
	}
	if err := e.validate(); err != nil {
		return err
	}
	eventsDir := filepath.Join(dir, "events")
	b, _ := json.Marshal(queuedEvent{Scope: scope, EventIn: e})
	f, err := os.CreateTemp(eventsDir, ".emit-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	return publish(f, filepath.Join(eventsDir, eventFilename(e.ID)), b)
}

// Relay wires transport, inbox and durable state.
type Relay struct {
	Chat              Chat
	Box               Inbox
	St                *Store
	Now               func() time.Time
	Logf              func(format string, args ...any)
	DigestEvery       time.Duration // 0 means defaultDigest
	RemindEvery       time.Duration // gap between reminders; 0 means one minute
	MaxReminders      int           // reminders per alert; 0 means one
	MentionOwner      bool          // alerts and reminders mention the owner so a phone pushes
	baselineHoldUntil time.Time
	unsent            map[string]*unsent
}

// unsent tracks one reply Discord keeps refusing.
type unsent struct {
	since    time.Time
	reported bool
}

func (r *Relay) logf(f string, a ...any) {
	if r.Logf != nil {
		r.Logf(f, a...)
	}
}

const (
	presenceWindow = 2 * time.Minute
	defaultDigest  = 10 * time.Minute
	unsentAfter    = 5 * time.Minute
	// digestKeep is how long a sent routine event still deduplicates a replay.
	digestKeep = 24 * time.Hour
)

func (r *Relay) active(now time.Time) bool {
	return !r.St.S.LastOwnerAt.IsZero() && now.Sub(r.St.S.LastOwnerAt) < presenceWindow
}

func snowLess(a, b string) bool {
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	return a < b
}

// Tick runs one full pass. Each stage persists before it advances, so a crash
// anywhere is repaired by the next pass. Stage errors are joined, not fatal.
func (r *Relay) Tick() error {
	caughtUp, inboundErr := r.pollInbound()
	err := errors.Join(inboundErr, r.markSeen(), r.enqueue(), r.markHandled(), r.pollReplies(), r.ingestEvents())
	if r.St.S.Cursor != "" {
		err = errors.Join(err, r.dispatchEvents(), r.digest())
	}
	if caughtUp {
		err = errors.Join(err, r.remind())
	}
	return err
}

func (r *Relay) pollInbound() (bool, error) {
	const pageSize = 100
	s := &r.St.S
	first := s.Cursor == ""
	for {
		before := s.Cursor
		msgs, err := r.Chat.Fetch(before, pageSize)
		if err != nil {
			return false, err
		}
		if !first && len(msgs) == 0 {
			return true, nil
		}
		sort.Slice(msgs, func(i, j int) bool { return snowLess(msgs[i].ID, msgs[j].ID) })
		if first {
			s.Cursor = "0"
		}
		for _, m := range msgs {
			if !snowLess(s.Cursor, m.ID) {
				continue
			}
			s.Cursor = m.ID
			if m.ChannelID != r.St.S.Scope.ChannelID || m.Bot || m.AuthorID != r.St.S.Scope.OwnerID {
				continue
			}
			if m.At.After(s.LastOwnerAt) {
				s.LastOwnerAt = m.At
			}
			if _, seen := s.Messages[m.ID]; first || seen || strings.TrimSpace(m.Content) == "" {
				continue
			}
			s.Messages[m.ID] = &InMsg{Text: m.Content}
			if m.ReplyTo == "" {
				continue
			}
			for _, e := range s.Events {
				if alertKinds[e.Kind] && e.Posted && e.MsgID == m.ReplyTo && snowLess(e.MsgID, m.ID) {
					e.Answered, e.Text = true, ""
				}
			}
		}
		if s.Cursor == before {
			return false, errors.New("Discord inbound page did not advance the cursor")
		}
		if err := r.St.Save(); err != nil {
			return false, err
		}
		if first && len(msgs) >= pageSize {
			r.baselineHoldUntil = r.Now().Add(presenceWindow)
			return false, nil
		}
		if len(msgs) < pageSize {
			return true, nil
		}
	}
}

func (r *Relay) markSeen() error {
	var ids []string
	for id, m := range r.St.S.Messages {
		if !m.Receipted {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return snowLess(ids[i], ids[j]) })
	var errs []error
	for _, id := range ids {
		if err := r.Chat.React(id, "👀"); err != nil {
			errs = append(errs, fmt.Errorf("receipt %s: %w", id, err))
			continue
		}
		r.St.S.Messages[id].Receipted = true
		if err := r.St.Save(); err != nil {
			return err
		}
	}
	return errors.Join(errs...)
}

func (r *Relay) enqueue() error {
	s := &r.St.S
	var ids []string
	for id, m := range s.Messages {
		if !m.Enqueued {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return snowLess(ids[i], ids[j]) })
	for _, id := range ids {
		m := s.Messages[id]
		noteID, announced, err := r.Box.Note("discord-"+id, m.Text)
		if err != nil {
			return fmt.Errorf("enqueue %s: %w", id, err)
		}
		m.NoteID = noteID
		if announced {
			m.Enqueued, m.Text = true, ""
		}
		if err := r.St.Save(); err != nil {
			return err
		}
		if !announced {
			return fmt.Errorf("enqueue %s: saved, wake not announced yet", id)
		}
	}
	return nil
}

// markHandled puts the acknowledged mark on every captured message whose note
// firstmate has handled. If Discord accepts the mark before the checkpoint is
// saved, a retry uses the same idempotent reaction PUT.
func (r *Relay) markHandled() error {
	s := &r.St.S
	var ids []string
	for id, m := range s.Messages {
		if !m.Acked && m.NoteID != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	handled, err := r.Box.Handled()
	if err != nil {
		return err
	}
	sort.Slice(ids, func(i, j int) bool { return snowLess(ids[i], ids[j]) })
	var errs []error
	for _, id := range ids {
		m := s.Messages[id]
		if !handled[m.NoteID] {
			continue
		}
		if err := r.Chat.React(id, "✅"); err != nil {
			errs = append(errs, fmt.Errorf("ack %s: %w", id, err))
			continue
		}
		m.Acked = true
		if err := r.St.Save(); err != nil {
			return err
		}
	}
	return errors.Join(errs...)
}

func (r *Relay) pollReplies() error {
	s := &r.St.S
	byNote := map[string]string{}
	for id, m := range s.Messages {
		if m.NoteID != "" {
			byNote[m.NoteID] = id
		}
	}
	// Every reply is read each pass and SentReplies alone decides what is new:
	// a saved cursor would skip every answer once the numbering restarted.
	reps, err := r.Box.Replies()
	if err != nil {
		return err
	}
	sort.Slice(reps, func(i, j int) bool { return reps[i].Cursor < reps[j].Cursor })
	var errs []error
	for _, rep := range reps {
		origin, mapped := byNote[rep.NoteID]
		if !mapped || s.SentReplies[rep.NoteID] {
			continue
		}
		if _, err := r.Chat.Post(rep.Body, origin, false, rep.NoteID); err != nil {
			errs = append(errs, fmt.Errorf("reply %s: %w", rep.NoteID, err), r.reportUnsent(rep.NoteID, err))
			continue
		}
		delete(r.unsent, rep.NoteID)
		s.SentReplies[rep.NoteID] = true
		if err := r.St.Save(); err != nil {
			return errors.Join(errors.Join(errs...), err)
		}
	}
	return errors.Join(errs...)
}

// reportUnsent tells firstmate, once and through its own inbox rather than
// Discord, about a reply that has kept failing for unsentAfter. The request id
// makes a restart replay the same note instead of adding another.
func (r *Relay) reportUnsent(noteID string, cause error) error {
	now := r.Now()
	u := r.unsent[noteID]
	if u == nil {
		if r.unsent == nil {
			r.unsent = map[string]*unsent{}
		}
		r.unsent[noteID] = &unsent{since: now}
		return nil
	}
	if u.reported || now.Sub(u.since) < unsentAfter {
		return nil
	}
	_, announced, err := r.Box.Note("discord-unsent-"+noteID, fmt.Sprintf(
		"Automatic notice from the Discord relay, not a captain message: the reply to note %s has not reached Discord for %s and is still being retried. Last error: %s",
		noteID, unsentAfter, Redact(cause.Error())))
	if err != nil {
		return fmt.Errorf("report unsent reply %s: %w", noteID, err)
	}
	u.reported = announced
	return nil
}

func (r *Relay) ingestEvents() error {
	dir := r.St.eventsDir()
	files, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, file := range files {
		if !file.Type().IsRegular() || !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		f := filepath.Join(dir, file.Name())
		var e queuedEvent
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		if json.Unmarshal(b, &e) != nil || e.Scope != r.St.S.Scope || e.validate() != nil || file.Name() != eventFilename(e.ID) {
			r.logf("rejecting malformed event file %s", filepath.Base(f))
			if err := os.Remove(f); err != nil {
				return err
			}
			continue
		}
		if _, dup := r.St.S.Events[e.ID]; !dup {
			r.St.S.Events[e.ID] = &Event{Kind: e.Kind, Text: e.Text, Ref: e.Ref}
			if e.Resolves != "" {
				r.close(e.Resolves) // saved together with the event, so applied once
			}
			if err := r.St.Save(); err != nil {
				return err
			}
		}
		_ = os.Remove(f) // only after the event is durable in state
	}
	return nil
}

// close settles every alert for ref: one not yet sent is dropped as stale, and a
// sent one gets no reminder. The producer's ids keep a task's lines in order, so
// an alert is read before the line that resolves it.
func (r *Relay) close(ref string) {
	for _, e := range r.St.S.Events {
		if alertKinds[e.Kind] && e.Ref == ref {
			e.Posted, e.Answered, e.Text = true, true, ""
		}
	}
}

func (r *Relay) dispatchEvents() error {
	s := &r.St.S
	ids := make([]string, 0)
	for id, e := range s.Events {
		if alertKinds[e.Kind] && !e.Posted {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	var errs []error
	for _, id := range ids {
		e := s.Events[id]
		silent := r.active(r.Now())
		msg := r.mention(silent) + "🔔 " + e.Kind + " - " + e.Text
		mid, err := r.Chat.Post(msg, "", silent, "")
		if err != nil {
			errs = append(errs, fmt.Errorf("alert %s: %w", id, err))
			continue
		}
		e.Posted, e.PostedAt, e.MsgID = true, r.Now(), mid
		if err := r.St.Save(); err != nil {
			return err
		}
	}
	return errors.Join(errs...)
}

// mention is the owner mention an alert or reminder starts with; a silent post
// skips it because it must not push.
func (r *Relay) mention(silent bool) string {
	if !r.MentionOwner || silent {
		return ""
	}
	return "<@" + r.St.S.Scope.OwnerID + "> "
}

func (r *Relay) remind() error {
	s := &r.St.S
	now := r.Now()
	every, limit := r.RemindEvery, r.MaxReminders
	if every <= 0 {
		every = time.Minute
	}
	if limit <= 0 {
		limit = 1
	}
	if now.Before(r.baselineHoldUntil) || r.active(now) {
		return nil // suppressed while he is in the chat; re-evaluated next tick
	}
	ids := make([]string, 0)
	for id, e := range s.Events {
		last := e.PostedAt
		if !e.RemindedAt.IsZero() {
			last = e.RemindedAt
		}
		if alertKinds[e.Kind] && e.Posted && !e.Answered && !e.Reminded && now.Sub(last) >= every {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	var errs []error
	for _, id := range ids {
		e := s.Events[id]
		if _, err := r.Chat.Post(r.mention(false)+"Still waiting on you: "+e.Kind+" - "+e.Text, e.MsgID, false, ""); err != nil {
			errs = append(errs, fmt.Errorf("reminder %s: %w", id, err))
			continue
		}
		e.Reminders++
		e.RemindedAt = now
		if e.Reminders >= limit {
			e.Reminded, e.Text = true, ""
		}
		if err := r.St.Save(); err != nil {
			return err
		}
	}
	return errors.Join(errs...)
}
