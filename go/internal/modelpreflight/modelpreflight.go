// Package modelpreflight is the pre-launch model health gate backed by
// free-model-axi. bin/fm-model-preflight.sh owns the decision rules.
package modelpreflight

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
)

type row map[string]json.RawMessage

// text renders a field the way jq string interpolation does.
func text(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "null"
	}
	var s string
	if raw[0] == '"' && json.Unmarshal(raw, &s) == nil {
		return s
	}
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return string(raw)
	}
	return b.String()
}

// orElse is jq's "//": null and false take the alternative.
func orElse(raw json.RawMessage, alt string) string {
	if v := text(raw); v != "null" && string(raw) != "false" {
		return v
	}
	return alt
}

func value(raw json.RawMessage) any {
	var v any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &v)
	}
	return v
}

// order compares two values in jq's sort order for scalar types.
func order(a, b any) int {
	rank := func(v any) int {
		switch t := v.(type) {
		case nil:
			return 0
		case bool:
			if t {
				return 2
			}
			return 1
		case float64:
			return 3
		case string:
			return 4
		}
		return 5
	}
	if c := cmp.Compare(rank(a), rank(b)); c != 0 {
		return c
	}
	switch t := a.(type) {
	case float64:
		return cmp.Compare(t, b.(float64))
	case string:
		return cmp.Compare(t, b.(string))
	}
	return 0
}

func alternative(models []row, model, provider string) string {
	var ready []row
	for _, m := range models {
		if value(m["model"]) != model && value(m["ready"]) == true {
			ready = append(ready, m)
		}
	}
	latency := func(m row) any {
		if v := value(m["latency_ms"]); v != nil && v != false {
			return v
		}
		return float64(1000000)
	}
	healthy := slices.DeleteFunc(slices.Clone(ready), func(m row) bool { return value(m["healthy"]) != true })
	if len(healthy) > 0 {
		slices.SortStableFunc(healthy, func(a, b row) int { return order(latency(a), latency(b)) })
		h := healthy[0]
		return fmt.Sprintf("healthiest alternative: %s (last probe healthy %s, %s)",
			text(h["model"]), text(h["checked_age"]), text(h["latency_display"]))
	}
	near := slices.DeleteFunc(slices.Clone(ready), func(m row) bool { return value(m["health_status"]) == "unhealthy" })
	if len(near) == 0 {
		return "no other model in this snapshot has a healthy probe; every alternative is recorded unhealthy"
	}
	other := func(m row) int {
		if value(m["provider"]) == provider {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(near, func(a, b row) int {
		return cmp.Or(cmp.Compare(other(a), other(b)), order(value(a["model"]), value(b["model"])))
	})
	return fmt.Sprintf("nearest alternative with no unhealthy probe recorded: %s (never probed - health unknown, not known-good)", text(near[0]["model"]))
}

// Check judges model against one `free-model-axi models --json` snapshot and
// returns the exit status: 0 proceed, 1 refused.
func Check(model string, snapshot []byte, now int64, maxAge string, stderr io.Writer) int {
	var doc struct {
		Models []json.RawMessage `json:"models"`
		AsOf   json.RawMessage   `json:"as_of"`
	}
	if json.Unmarshal(snapshot, &doc) != nil || doc.Models == nil {
		fmt.Fprintf(stderr, "model health: free-model-axi returned no readable model snapshot; '%s' launches unvalidated (run 'free-model-axi sync' to restore it)\n", model)
		return 0
	}
	models := make([]row, len(doc.Models))
	for i, raw := range doc.Models {
		// A non-object entry makes the whole lookup unreadable, so it tolerates.
		if json.Unmarshal(raw, &models[i]) != nil {
			return 0
		}
	}
	at := slices.IndexFunc(models, func(m row) bool { return value(m["model"]) == model })
	if at < 0 {
		return 0
	}
	hit := models[at]

	bound := maxAge
	if bound == "" || bound == "0" || strings.Trim(bound, "0123456789") != "" {
		bound = "86400"
	}
	newest := math.Inf(-1)
	for _, m := range models {
		if v, ok := value(m["synced_at"]).(float64); ok {
			newest = max(newest, v)
		}
	}
	age, stale := "", true
	if !math.IsInf(newest, -1) {
		age = strconv.FormatFloat(float64(now)-newest, 'f', -1, 64)
		n, errAge := strconv.ParseInt(age, 10, 64)
		limit, errBound := strconv.ParseInt(bound, 10, 64)
		stale = errAge != nil || errBound != nil || n > limit
	}
	staleFlag := ""
	var asOf row
	if len(doc.AsOf) == 0 || json.Unmarshal(doc.AsOf, &asOf) == nil {
		staleFlag = orElse(asOf["stale"], "false")
	}
	stale = stale || staleFlag == "true"

	if string(hit["healthy"]) == "false" || value(hit["health_status"]) == "unhealthy" {
		fmt.Fprintf(stderr, "model health: REFUSED for %s: last probe was unhealthy (health_status=%s checked_age=%s evidence=%s rate_limit_event=%s auth_error=%s)\n",
			model, text(hit["health_status"]), text(hit["checked_age"]), text(hit["evidence"]),
			orElse(hit["rate_limit_event"], "none"), orElse(hit["auth_error"], "none"))
		if stale {
			fmt.Fprintf(stderr, "model health: the free-model-axi snapshot is %ss old (bound %ss, as_of.stale=%s), so that probe is also the newest evidence available; run 'free-model-axi sync' and probe again\n", age, bound, staleFlag)
		}
		fmt.Fprintf(stderr, "model health: %s\n", alternative(models, model, text(hit["provider"])))
		fmt.Fprintln(stderr, "model health: only the captain chooses models; re-dispatch with a different --model or ask the captain")
		return 1
	}
	if stale {
		fmt.Fprintf(stderr, "model health: warning: free-model-axi snapshot is %ss old (bound %ss, as_of.stale=%s); '%s' has no fresh probe evidence (health_status=%s); run 'free-model-axi sync'\n", age, bound, staleFlag, model, text(hit["health_status"]))
	}
	return 0
}
