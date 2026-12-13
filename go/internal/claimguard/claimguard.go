// Package claimguard keeps captain-facing pull request claims tied to a live
// read. Proof reads a pull request once and leaves a receipt; Reviewed records
// that the screenshots in its body were looked at for one head; StopReason
// judges a turn's final message against those records.
package claimguard

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Env is the home the guard works for. Root holds bin/, Home holds config/.
type Env struct {
	Root, Home, State string
	MaxAge            time.Duration
	Now               func() time.Time
}

// receipt is the last live read of one pull request.
type receipt struct {
	Time     int64  `json:"time"`
	Readable bool   `json:"readable"`
	State    string `json:"state,omitempty"`
	Head     string `json:"head,omitempty"`
	Visual   bool   `json:"visual,omitempty"`
	Images   string `json:"images,omitempty"`  // hash of the body's image set
	AtHead   bool   `json:"at_head,omitempty"` // a screenshot line names Head
}

// review is the screenshot verdict recorded for one head.
type review struct {
	Head      string `json:"head"`
	Images    string `json:"images,omitempty"`
	NotVisual string `json:"not_visual,omitempty"` // why no screenshots are needed
}

type pull struct {
	State, Mergeable, MergeState, Head, Body string
	Draft                                    bool
	Files                                    string // the pull request's API path
}

var (
	urlRe = regexp.MustCompile(`https://[A-Za-z0-9.-]+/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/pull/[0-9]+`)
	// Changed paths that can change what a user sees. Deliberately wide: a
	// logic-only change is cleared with not-visual.
	visualRe = regexp.MustCompile(`(?i)(\.(tscn|tres|gd|gdshader|swift|storyboard|xib|xcstrings|strings|po|kt|dart|tsx|jsx|vue|svelte|css|scss|less|html|png|jpe?g|webp|svg|ttf|otf)$|(^|/)res/(layout|drawable|values|font|mipmap)[^/]*/)`)
	imageRe  = regexp.MustCompile(`!\[[^\]]*\]\(\s*<?([^)\s>]+)|<img[^>]*\ssrc=["']([^"']+)`)
	offerRe  = regexp.MustCompile(`(?i)\bmerge\b|\bready (for|to)\b`)
	claimRe  = regexp.MustCompile(`(?i)\bmerge\b|\bready (for|to)\b|\b(green|passing|passed|mergeable)\b`)

	sentenceRe = regexp.MustCompile(`\n|[.!?]+(\s|$)`)
	clauseRe   = regexp.MustCompile(`(?i)[,;()]|:\s| [-–—] | (and|but|so) `)
	// A negation governs an offer word only across these filler words.
	negationRe = regexp.MustCompile(`(?i)(\b(not|no|nothing|never|cannot|without)|n['’]t)(\s+(yet|quite|be|been|being|is|are|going|need|safe|ready|to|for|a|an|the|here|there|PR|pull request|offer(ed|ing)?|ask(ed|ing)?|propos(ed|ing)|recommend(ed|ing)?))*\s*$`)
	whyNotRe   = regexp.MustCompile(`(?i)\bwhy not\b`)
	issueRe    = regexp.MustCompile(`(?i)\b(close[sd]?|fix(es|ed)?|resolve[sd]?|issues?)(\s*(,|and)?\s*#[0-9]+)+`)
	numberRe   = regexp.MustCompile(`(?i)(?:#|\bPR )([0-9]+)`)
	// An offer that names no pull request but can only mean one already named.
	backRefRe = regexp.MustCompile(`(?i)\bmerge\s+(it|this|that|these|those|them|both|the (PR|pull request|change|fix)(es)?)\b|\b(merge|ready (for|to)( your)?( (review|merge))?)(\s+(now|today|(to|into) main|(whenever|when|once)\b.*))*\W*$`)
)

func key(url string) string {
	return strings.NewReplacer("https://", "", "/", "_").Replace(url)
}

func (e Env) path(url, suffix string) string {
	return filepath.Join(e.State, "claim-guard", key(url)+suffix)
}

func load(path string, v any) bool {
	b, err := os.ReadFile(path)
	return err == nil && json.Unmarshal(b, v) == nil
}

func save(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d", path, os.Getpid())
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func command(env []string, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, name, args...)
	c.Env = append(os.Environ(), env...)
	c.WaitDelay = 5 * time.Second
	out, err := c.Output()
	if ee, ok := err.(*exec.ExitError); ok {
		// gh-axi prints its errors on stdout.
		if why := strings.TrimSpace(string(ee.Stderr) + " " + string(out)); why != "" {
			err = fmt.Errorf("%s", strings.ReplaceAll(why, "\n", " "))
		}
	}
	return strings.TrimRight(string(out), "\n"), err
}

// api reads one GitHub REST path through gh-axi, as the lines jq printed.
func api(host, path, jq string) ([]string, error) {
	out, err := command([]string{"GH_HOST=" + host}, "gh-axi", "api", path, "--paginate", "--full", "--jq", jq)
	if err != nil {
		return nil, err
	}
	if out == "" {
		return nil, nil
	}
	return strings.Split(out, "\n"), nil
}

func split(url string) (host, path string) {
	f := strings.Split(strings.TrimPrefix(url, "https://"), "/")
	return f[0], "/repos/" + f[1] + "/" + f[2] + "/pulls/" + f[4]
}

func readPull(url string) (pull, error) {
	var p pull
	host, path := split(url)
	out, err := api(host, path, `[.state, .merged, .draft, .mergeable, .mergeable_state, .head.sha, (.body // "" | @base64)] | @tsv`)
	if err != nil {
		return p, err
	}
	var f []string
	if len(out) == 1 {
		f = strings.Split(out[0], "\t")
	}
	if len(f) != 7 || f[0] == "" || f[5] == "" {
		return p, fmt.Errorf("unreadable gh-axi answer")
	}
	body, err := base64.StdEncoding.DecodeString(f[6])
	if err != nil {
		return p, fmt.Errorf("unreadable body: %w", err)
	}
	p = pull{State: strings.ToUpper(f[0]), Draft: f[2] == "true", Mergeable: f[3], MergeState: f[4], Head: f[5], Body: string(body), Files: path}
	if f[1] == "true" {
		p.State = "MERGED"
	}
	if p.Mergeable == "" {
		p.Mergeable = "unknown"
	}
	return p, nil
}

// visual reports whether the pull request can change what a user sees. An
// unreadable file list counts as visual.
func visual(url string) bool {
	host, path := split(url)
	files, err := api(host, path+"/files", ".[].filename")
	if err != nil {
		return true
	}
	for _, f := range files {
		if visualRe.MatchString(strings.TrimSpace(f)) {
			return true
		}
	}
	return false
}

// images returns a hash of the body's image set, "" when it has none.
func images(body string) (hash string, n int) {
	var urls []string
	for _, m := range imageRe.FindAllStringSubmatch(body, -1) {
		urls = append(urls, m[1]+m[2])
	}
	if len(urls) == 0 {
		return "", 0
	}
	sort.Strings(urls)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(urls, "\n")))), len(urls)
}

// namesHead reports whether a screenshot line in the body names this head.
func namesHead(body, head string) bool {
	if len(head) < 7 {
		return false
	}
	for _, line := range strings.Split(strings.ToLower(body), "\n") {
		if strings.Contains(line, "screenshot") && strings.Contains(line, strings.ToLower(head[:7])) {
			return true
		}
	}
	return false
}

// pictures is "" when a merge may be offered as far as screenshots go.
func (e Env) pictures(url string, r receipt) string {
	var v review
	reviewed := load(e.path(url, ".review.json"), &v) && v.Head == r.Head
	switch {
	case reviewed && v.NotVisual != "":
		return ""
	case !r.Visual:
		return ""
	case r.Images == "":
		return "no screenshots in the PR body"
	case !r.AtHead:
		return staleWhy(r.Head)
	case !reviewed:
		return "screenshots not reviewed at head " + short(r.Head)
	case v.Images != r.Images:
		return "screenshots changed since they were reviewed"
	}
	return ""
}

func short(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

// checks summarises the check runs and commit statuses reported at the head.
func checks(url, head string) string {
	host, path := split(url)
	commit := path[:strings.Index(path, "/pulls/")] + "/commits/" + head
	runs, err := api(host, commit+"/check-runs", `.check_runs[] | [.name, .status, .conclusion] | @tsv`)
	if err != nil {
		return "unreadable (" + err.Error() + ")"
	}
	statuses, err := api(host, commit+"/status", `.statuses[] | [.context, "completed", .state] | @tsv`)
	if err != nil {
		return "unreadable (" + err.Error() + ")"
	}
	lines := append(runs, statuses...)
	if len(lines) == 0 {
		return "none reported"
	}
	pass := 0
	var failing, pending []string
	for _, l := range lines {
		f := append(strings.Split(l, "\t"), "", "")
		name, verdict := f[0], f[2]
		if f[1] != "completed" {
			verdict = "pending"
		}
		switch verdict {
		case "success", "neutral", "skipped":
			pass++
		case "pending", "":
			pending = append(pending, name)
		default:
			failing = append(failing, name)
		}
	}
	s := fmt.Sprintf("%d passed, %d failing, %d pending", pass, len(failing), len(pending))
	if len(failing) > 0 {
		s += "; failing: " + strings.Join(failing, ", ")
	}
	if len(pending) > 0 {
		s += "; pending: " + strings.Join(pending, ", ")
	}
	return s
}

// workers prints the current state of every task that recorded this PR.
func (e Env) workers(w io.Writer, url string) {
	metas, _ := filepath.Glob(filepath.Join(e.State, "*.meta"))
	found := false
	for _, m := range metas {
		b, err := os.ReadFile(m)
		if err != nil || !strings.Contains("\n"+string(b)+"\n", "\npr="+url+"\n") {
			continue
		}
		found = true
		id := strings.TrimSuffix(filepath.Base(m), ".meta")
		out, err := command([]string{"FM_HOME=" + e.Home}, filepath.Join(e.Root, "bin", "fm-crew-state.sh"), id)
		if err != nil {
			out = "unavailable (" + err.Error() + ")"
		}
		fmt.Fprintf(w, "worker %s: %s\n", id, out)
	}
	if !found {
		fmt.Fprintln(w, "worker: none recorded for this PR")
	}
}

// reviewerQuota prints quota-axi's reading, covering the home's extra Claude
// logins because a review may run on any of them.
func (e Env) reviewerQuota(w io.Writer) {
	var env []string
	if b, err := os.ReadFile(filepath.Join(e.Home, "config", "claude-accounts")); err == nil && os.Getenv("QUOTA_AXI_CLAUDE_PROFILES") == "" {
		var dirs []string
		for _, l := range strings.Split(string(b), "\n") {
			if l = strings.TrimSpace(l); strings.HasPrefix(l, "/") {
				dirs = append(dirs, l)
			}
		}
		if len(dirs) > 0 {
			env = append(env, "QUOTA_AXI_CLAUDE_PROFILES="+strings.Join(dirs, string(os.PathListSeparator)))
		}
	}
	out, err := command(env, "quota-axi", "--no-credential-refresh")
	if err != nil {
		fmt.Fprintf(w, "reviewer quota: unavailable (%v)\n", err)
		return
	}
	fmt.Fprintf(w, "reviewer quota:\n%s\n", out)
}

// Proof reads each pull request live, prints it and records a receipt. The
// result is false when any pull request could not be read.
func (e Env) Proof(w io.Writer, urls []string) (bool, error) {
	ok := true
	for _, url := range urls {
		if urlRe.FindString(url) != url {
			return false, fmt.Errorf("not a pull request URL: %s", url)
		}
		r := receipt{Time: e.Now().Unix()}
		fmt.Fprintf(w, "pr: %s\n", url)
		p, err := readPull(url)
		if err != nil {
			ok = false
			fmt.Fprintf(w, "unreadable: %v\n", err)
		} else {
			r.Readable, r.State, r.Head = true, p.State, p.Head
			var n int
			r.Images, n = images(p.Body)
			r.AtHead = namesHead(p.Body, p.Head)
			if p.State == "OPEN" {
				r.Visual = visual(url)
			}
			fmt.Fprintf(w, "state: %s draft=%t\nmergeable: %s (%s)\nhead: %s\nchecks: %s\n",
				p.State, p.Draft, p.Mergeable, p.MergeState, p.Head, checks(url, p.Head))
			if p.State == "OPEN" {
				why := e.pictures(url, r)
				switch {
				case why != "":
					fmt.Fprintf(w, "screenshots: NOT OK, do not offer a merge: %s\n", why)
				case r.Visual:
					fmt.Fprintf(w, "screenshots: ok (%d in the body)\n", n)
				default:
					fmt.Fprintln(w, "screenshots: not needed")
				}
			}
		}
		e.workers(w, url)
		if err := save(e.path(url, ".json"), r); err != nil {
			return false, err
		}
	}
	e.reviewerQuota(w)
	return ok, nil
}

func staleWhy(head string) string {
	return "no screenshot line in the PR body names head " + short(head) + " (add \"Screenshots: " + short(head) + "\" with images taken at it)"
}

// Reviewed records the screenshot verdict for head, which must still be the
// pull request's head. A non-empty notVisual records that none are needed.
func (e Env) Reviewed(url, head, notVisual string) error {
	if len(head) < 7 {
		return fmt.Errorf("--head needs at least 7 characters of the reviewed commit")
	}
	p, err := readPull(url)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(p.Head, head) {
		return fmt.Errorf("head is now %s, not %s; review the current head", short(p.Head), head)
	}
	v := review{Head: p.Head, NotVisual: notVisual}
	if notVisual == "" {
		v.Images, _ = images(p.Body)
		if v.Images == "" {
			return fmt.Errorf("the PR body has no screenshots")
		}
		if !namesHead(p.Body, p.Head) {
			return fmt.Errorf("%s", staleWhy(p.Head))
		}
	}
	return save(e.path(url, ".review.json"), v)
}

// offers reports whether a sentence offers or asks for a merge: an offer word
// that no negation governs.
func offers(sentence string) bool {
	for _, clause := range clauseRe.Split(sentence, -1) {
		clause = whyNotRe.ReplaceAllString(clause, "why")
		if m := offerRe.FindStringIndex(clause); m != nil && !negationRe.MatchString(clause[:m[0]]) {
			return true
		}
	}
	return false
}

// offered returns the pull requests a message offers to merge. An offer belongs
// to those its own sentence names by URL or number. One naming none counts only
// when it points back ("merge it?"), for those on its line, else every one.
func offered(message string) map[string]bool {
	all := urlRe.FindAllString(message, -1)
	out := map[string]bool{}
	add := func(urls []string) {
		for _, u := range urls {
			out[u] = true
		}
	}
	for _, line := range strings.Split(message, "\n") {
		for _, s := range sentenceRe.Split(line, -1) {
			if !offers(s) {
				continue
			}
			named := urlRe.FindAllString(s, -1)
			numbers := numberRe.FindAllStringSubmatch(issueRe.ReplaceAllString(s, ""), -1)
			for _, n := range numbers {
				for _, u := range all {
					if strings.HasSuffix(u, "/pull/"+n[1]) {
						named = append(named, u)
					}
				}
			}
			switch {
			case len(named) > 0 || len(numbers) > 0:
				add(named)
			case !backRefRe.MatchString(s):
			case urlRe.MatchString(line):
				add(urlRe.FindAllString(line, -1))
			default:
				add(all)
			}
		}
	}
	return out
}

// StopReason returns why a final message may not stand, or "".
func (e Env) StopReason(message string) string {
	var unproved, unpictured []string
	seen := map[string]bool{}
	offer := offered(message)
	for _, url := range urlRe.FindAllString(message, -1) {
		if seen[url] {
			continue
		}
		seen[url] = true
		var r receipt
		have := load(e.path(url, ".json"), &r)
		// A merged or closed reading stays true; anything else ages out.
		settled := r.State == "MERGED" || r.State == "CLOSED"
		switch {
		case !have || (!settled && e.Now().Sub(time.Unix(r.Time, 0)) > e.MaxAge):
			unproved = append(unproved, url)
		case !r.Readable:
			if claimRe.MatchString(message) {
				unproved = append(unproved, url)
			}
		case r.State == "OPEN" && offer[url]:
			if why := e.pictures(url, r); why != "" {
				unpictured = append(unpictured, url+" ("+why+")")
			}
		}
	}
	var out []string
	script := filepath.Join(e.Root, "bin", "fm-claim-guard.sh")
	if len(unproved) > 0 {
		out = append(out, fmt.Sprintf("That message reports on a pull request with no successful live read in the last %s minutes. Run %s proof %s, then send the message again corrected to what it prints; if the read fails, say the PR could not be checked and claim nothing about it.",
			strconv.Itoa(int(e.MaxAge.Minutes())), script, strings.Join(unproved, " ")))
	}
	if len(unpictured) > 0 {
		out = append(out, fmt.Sprintf("Do not offer a merge for %s. Look at the screenshots for the current head, record it with %s reviewed <url> --head <sha>, run proof again; until then withdraw the merge offer.",
			strings.Join(unpictured, ", "), script))
	}
	if len(out) == 0 {
		return ""
	}
	return "fm-claim-guard: " + strings.Join(out, " ")
}
