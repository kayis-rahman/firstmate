package discordrelay

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// digest posts the routine events collected over DigestEvery as one silent
// message, one line per task. Nothing is sent when nothing is waiting. Events
// that do not fit stay queued for the next one. The start of the batch is saved,
// so a restart neither drops it nor restarts its clock.
func (r *Relay) digest() error {
	s := &r.St.S
	now := r.Now()
	var ids []string
	pruned := false
	for id, e := range s.Events {
		switch {
		case e.Kind != "routine":
		case !e.Posted:
			ids = append(ids, id)
		case now.Sub(e.PostedAt) > digestKeep:
			delete(s.Events, id)
			pruned = true
		}
	}
	if pruned {
		if err := r.St.Save(); err != nil {
			return err
		}
	}
	if len(ids) == 0 {
		return nil
	}
	if s.DigestSince.IsZero() {
		s.DigestSince = now
		return r.St.Save()
	}
	every := r.DigestEvery
	if every <= 0 {
		every = defaultDigest
	}
	if now.Sub(s.DigestSince) < every {
		return nil
	}
	sort.Strings(ids) // producer ids sort in the order the lines were written
	var tasks []string
	byTask := map[string][]string{}
	for _, id := range ids {
		task, _, _ := strings.Cut(s.Events[id].Ref, "/")
		if task == "" {
			task = id
		}
		if byTask[task] == nil {
			tasks = append(tasks, task)
		}
		byTask[task] = append(byTask[task], id)
	}
	sort.Strings(tasks)
	var body strings.Builder
	var sent []string
	for _, task := range tasks {
		group := byTask[task]
		last := s.Events[group[len(group)-1]]
		line := "\n• " + last.Text
		if last.Ref != "" {
			line = "\n• " + task + " - " + last.Text
		}
		if len(group) > 1 {
			line += fmt.Sprintf(" (+%d earlier)", len(group)-1)
		}
		line = clip(Redact(line), messageLimit/2)
		if textUnits(body.String()+line) > messageLimit-100 {
			break
		}
		body.WriteString(line)
		sent = append(sent, group...)
	}
	head := fmt.Sprintf("🗞 Digest - %d routine update(s)", len(sent))
	if left := len(ids) - len(sent); left > 0 {
		head += fmt.Sprintf(", %d more next time", left)
	}
	if _, err := r.Chat.Post(head+body.String(), "", true, ""); err != nil {
		return fmt.Errorf("digest: %w", err)
	}
	for _, id := range sent {
		e := s.Events[id]
		e.Posted, e.PostedAt, e.Text = true, now, ""
	}
	s.DigestSince = now
	if len(sent) == len(ids) {
		s.DigestSince = time.Time{}
	}
	return r.St.Save()
}
