// Package calls renders the open captain calls of a Bearings snapshot.
package calls

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

const questionRunes = 240

// parked matches the wording of a call the captain parked or deferred.
var parked = regexp.MustCompile(`(?i)\b(later|park|parked|defer|deferred|deffer|revisit|superseded|after (ios|testflight|the|iphone))\b`)

// Render writes the calls in snapshot (fm-bearings-snapshot.sh --json) to w:
// live calls first, then parked ones when all is set, each group in snapshot
// order, followed by the count line.
func Render(w io.Writer, snapshot []byte, all bool) error {
	var model struct {
		Decisions []struct {
			ID       string `json:"id"`
			Owner    string `json:"owner"`
			Question string `json:"question"`
		} `json:"decisions_open"`
	}
	if err := json.Unmarshal(snapshot, &model); err != nil {
		return fmt.Errorf("invalid bearings snapshot: %w", err)
	}
	if model.Decisions == nil {
		return errors.New("invalid bearings snapshot: no decisions_open")
	}
	var live, later []string
	for _, d := range model.Decisions {
		question := strings.Join(strings.Fields(d.Question), " ")
		// Match before cutting, so wording past the cut still parks the call.
		isParked := parked.MatchString(question)
		if r := []rune(question); len(r) > questionRunes {
			question = string(r[:questionRunes])
		}
		line := d.Owner + "|" + d.ID + "|" + question
		if isParked {
			later = append(later, line)
		} else {
			live = append(live, line)
		}
	}
	hidden := len(later)
	if all {
		live = append(live, later...)
		hidden = 0
	}
	var out strings.Builder
	for i, line := range live {
		fmt.Fprintf(&out, "%d|%s\n", i+1, line)
	}
	fmt.Fprintf(&out, "# open=%d shown=%d parked_hidden=%d\n", len(model.Decisions), len(live), hidden)
	_, err := io.WriteString(w, out.String())
	return err
}
