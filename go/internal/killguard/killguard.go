// Package killguard decides whether a shell command kills processes by name
// or pattern, which on a machine running the fleet can stop every other
// worker's agent at once.
//
// It is the single owner of the block/allow decision behind
// bin/fm-kill-guard.sh. The analysis is lexical: it splits the command into
// simple commands and inspects command positions only, so the words pkill or
// kill inside quoted text, a commit message, an echo argument or a heredoc body
// never match. It never evaluates, expands, or runs any byte of the command.
//
// Denied shapes:
//   - pkill and killall in a command position (also behind sudo, env, ...);
//   - kill whose PID list is a command substitution running ps, pgrep, pidof or
//     grep, or a variable assigned from one, or a loop variable fed by one;
//   - xargs running kill, pkill or killall (directly or through sh -c) when the
//     same pipeline started with ps, pgrep, pidof or grep;
//   - bash/sh/zsh -c payloads, sourced files, and scripts the command runs,
//     when their own content matches one of the shapes above.
//
// Allowed: kill with a literal PID, a job spec (%1), $! or a plain variable
// the command did not take from a process search.
package killguard

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Reason is the deny message: the rule and the exact-PID alternative.
const Reason = "Blocked: do not kill processes by name or pattern (pkill, killall, or kill/xargs kill fed by ps, pgrep, pidof or grep). " +
	"This machine runs the whole fleet, and a name or pattern match stops other workers' agents, the supervising session and second mates. " +
	"Stop only exact PIDs that you started yourself and recorded: capture $! when you launch the process (or write its PID to a file) and run kill <that-pid>. " +
	"A proof that must kill processes must seed its own processes, record their PIDs, and kill only those."

const (
	maxDepth    = 4
	maxFileSize = 256 << 10
	backtick    = '\x60'
)

var (
	selectors = set("ps", "pgrep", "pidof", "grep", "egrep", "fgrep", "rg")
	killAll   = set("pkill", "killall", "killall5")
	shells    = set("bash", "sh", "zsh", "dash", "ksh")
	reserved  = set("do", "then", "else", "elif", "if", "while", "until", "!", "{", "time")
	declares  = set("export", "local", "declare", "typeset", "readonly")
	readers   = set("read", "mapfile", "readarray")
	assignRe  = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]*=")
	nameRe    = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]*$")
	redirect  = regexp.MustCompile("^[0-9]*(>>?|<)[&|]?")

	// wrappers run the next command; the value lists their options that take an argument.
	wrappers = map[string][]string{
		"sudo": {"-u", "-g", "-h", "-p", "-C", "-D", "-R", "-T"}, "env": {"-u", "-C", "-S"},
		"command": nil, "exec": nil, "nohup": nil, "builtin": nil, "setsid": nil, "stdbuf": nil,
		"nice": {"-n"}, "timeout": {"-k", "-s"}, "gtimeout": {"-k", "-s"}, "caffeinate": nil,
	}
	xargsOptArg = set("-I", "-n", "-P", "-L", "-l", "-s", "-d", "-E", "-a", "-R", "-S")
)

func set(v ...string) map[string]bool {
	m := make(map[string]bool, len(v))
	for _, s := range v {
		m[s] = true
	}
	return m
}

// Check reports whether command kills processes by name or pattern. cwd, when
// set, resolves relative script paths the command runs.
func Check(command, cwd string) bool {
	a := &analyzer{cwd: cwd}
	return a.run(command, false, 0)
}

type analyzer struct{ cwd string }

type word struct {
	text string
	raw  string
	subs []string
}

type segment struct {
	words []word
	sep   string
}

func isPipe(sep string) bool { return sep == "|" || sep == "|&" }

func (a *analyzer) run(src string, fed bool, depth int) bool {
	if depth > maxDepth {
		return false
	}
	tainted := map[string]bool{}
	selUp, prevPipe := false, false
	for _, seg := range lex(src) {
		if !prevPipe {
			selUp = false
		}
		prevPipe = isPipe(seg.sep)
		deny, isSel := a.segment(seg, selUp, fed, tainted, depth)
		if deny {
			return true
		}
		if isSel {
			selUp = true
		}
	}
	return false
}

// command strips redirects, assignments, reserved words and wrappers and
// returns the assignments seen and the words from the command word onward.
func command(words []word) (assigns, cmd []word) {
	var ws []word
	for i := 0; i < len(words); i++ {
		w := words[i]
		if redirect.MatchString(w.text) {
			if redirect.FindString(w.text) == w.text {
				i++
			}
			continue
		}
		ws = append(ws, w)
	}
	i := 0
	for i < len(ws) {
		if assignRe.MatchString(ws[i].text) {
			assigns = append(assigns, ws[i])
			i++
			continue
		}
		if reserved[ws[i].text] {
			i++
			continue
		}
		opts, ok := wrappers[ws[i].text]
		if !ok {
			return assigns, ws[i:]
		}
		name := ws[i].text
		i++
		for i < len(ws) {
			t := ws[i].text
			if strings.HasPrefix(t, "-") {
				i++
				for _, o := range opts {
					if t == o && i < len(ws) {
						i++
					}
				}
				continue
			}
			if name == "env" && assignRe.MatchString(t) {
				assigns = append(assigns, ws[i])
				i++
				continue
			}
			if name == "timeout" || name == "gtimeout" {
				i++ // the duration
			}
			break
		}
	}
	return assigns, nil
}

func (a *analyzer) segment(seg segment, selUp, fed bool, tainted map[string]bool, depth int) (deny, isSel bool) {
	for _, w := range seg.words {
		for _, sub := range w.subs {
			if a.run(sub, fed, depth+1) {
				return true, false
			}
		}
	}
	// for VAR in LIST: the loop variable is as tainted as its list.
	if len(seg.words) > 2 && seg.words[0].text == "for" && seg.words[2].text == "in" {
		for _, w := range seg.words[3:] {
			if tainting(w, tainted) {
				tainted[seg.words[1].text] = true
			}
		}
		return false, false
	}
	assigns, cmd := command(seg.words)
	for _, w := range assigns {
		if i := strings.IndexByte(w.text, '='); i > 0 && tainting(w, tainted) {
			tainted[w.text[:i]] = true
		}
	}
	if len(cmd) == 0 {
		return false, false
	}
	base := filepath.Base(cmd[0].text)
	args := cmd[1:]
	switch {
	case killAll[base]:
		return true, false
	case base == "kill":
		if fed {
			return true, false
		}
		for _, w := range args {
			if tainting(w, tainted) {
				return true, false
			}
		}
	case declares[base]:
		for _, w := range args {
			if i := strings.IndexByte(w.text, '='); i > 0 && tainting(w, tainted) {
				tainted[w.text[:i]] = true
			}
		}
	case readers[base]:
		if selUp || fed {
			for _, w := range args {
				if nameRe.MatchString(w.text) {
					tainted[w.text] = true
				}
			}
		}
	case base == "xargs":
		if selUp || fed {
			return a.xargs(args, depth), false
		}
	case shells[base]:
		return a.shell(args, fed, depth), false
	case base == "source" || base == ".":
		if len(args) > 0 {
			return a.file(args[0].text, fed, depth), false
		}
	case strings.Contains(cmd[0].text, "/"):
		return a.file(cmd[0].text, fed, depth), selectors[base]
	}
	return false, selectors[base]
}

// tainting reports whether a word's value comes from a process search: a
// command substitution running ps/pgrep/pidof/grep, or an already tainted variable.
func tainting(w word, tainted map[string]bool) bool {
	for _, sub := range w.subs {
		for _, seg := range lex(sub) {
			_, cmd := command(seg.words)
			if len(cmd) == 0 {
				continue
			}
			if b := filepath.Base(cmd[0].text); selectors[b] || killAll[b] {
				return true
			}
		}
	}
	for name := range tainted {
		if regexp.MustCompile("\\$\\{?" + regexp.QuoteMeta(name) + "\\b").MatchString(w.raw) {
			return true
		}
	}
	return false
}

func (a *analyzer) xargs(args []word, depth int) bool {
	i := 0
	for i < len(args) && strings.HasPrefix(args[i].text, "-") {
		if xargsOptArg[args[i].text] {
			i++
		}
		i++
	}
	if i >= len(args) {
		return false
	}
	base := filepath.Base(args[i].text)
	if base == "kill" || killAll[base] {
		return true
	}
	if shells[base] {
		return a.shell(args[i+1:], true, depth)
	}
	return false
}

// shell analyzes a sh -c payload or a script file the shell runs.
func (a *analyzer) shell(args []word, fed bool, depth int) bool {
	for i := 0; i < len(args); i++ {
		t := args[i].text
		if strings.HasPrefix(t, "-") && !strings.HasPrefix(t, "--") && strings.Contains(t, "c") {
			if i+1 < len(args) {
				return a.run(args[i+1].text, fed, depth+1)
			}
			return false
		}
		if !strings.HasPrefix(t, "-") {
			return a.file(t, fed, depth)
		}
	}
	return false
}

func (a *analyzer) file(path string, fed bool, depth int) bool {
	if depth >= maxDepth || path == "" {
		return false
	}
	if !filepath.IsAbs(path) && a.cwd != "" {
		path = filepath.Join(a.cwd, path)
	}
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxFileSize {
		return false
	}
	b, err := os.ReadFile(path)
	if err != nil || strings.IndexByte(string(b), 0) >= 0 {
		return false
	}
	return a.run(string(b), fed, depth+1)
}

// lex splits src into simple commands with the separator that follows each.
// Quotes are removed from word text, raw keeps the source spelling, subs
// collects command substitution bodies outside single quotes, and heredoc
// bodies are skipped.
func lex(s string) []segment {
	var (
		segs     []segment
		cur      []word
		heredocs []string
		tb, rb   strings.Builder
		subs     []string
		inWord   bool
	)
	endWord := func() {
		if inWord {
			cur = append(cur, word{text: tb.String(), raw: rb.String(), subs: subs})
		}
		tb.Reset()
		rb.Reset()
		subs = nil
		inWord = false
	}
	endSeg := func(sep string) {
		endWord()
		if len(cur) > 0 {
			segs = append(segs, segment{words: cur, sep: sep})
		} else if len(segs) > 0 && isPipe(sep) {
			segs[len(segs)-1].sep = sep
		}
		cur = nil
	}
	// sub consumes a command substitution that starts at st with its body at
	// body, and returns the index after it.
	sub := func(st, body int, open, closer byte) int {
		text, next := scan(s, body, open, closer)
		subs = append(subs, text)
		tb.WriteString(s[st:next])
		rb.WriteString(s[st:next])
		inWord = true
		return next
	}
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\r':
			endWord()
			i++
		case c == '\n':
			endSeg("\n")
			i++
			for len(heredocs) > 0 {
				delim := heredocs[0]
				heredocs = heredocs[1:]
				for i < len(s) {
					line := s[i:]
					if j := strings.IndexByte(line, '\n'); j >= 0 {
						line = line[:j]
						i += j + 1
					} else {
						i = len(s)
					}
					if strings.TrimSpace(line) == delim {
						break
					}
				}
			}
		case c == '\\':
			if i+1 < len(s) && s[i+1] == '\n' {
				i += 2
				continue
			}
			inWord = true
			rb.WriteByte(c)
			if i+1 < len(s) {
				tb.WriteByte(s[i+1])
				rb.WriteByte(s[i+1])
				i++
			}
			i++
		case c == '\'':
			end := len(s)
			if j := strings.IndexByte(s[i+1:], '\''); j >= 0 {
				end = i + 1 + j
			}
			tb.WriteString(s[i+1 : end])
			rb.WriteString(s[i:min(end+1, len(s))])
			inWord = true
			i = min(end+1, len(s))
		case c == '"':
			inWord = true
			rb.WriteByte(c)
			i++
			for i < len(s) && s[i] != '"' {
				switch {
				case s[i] == '\\' && i+1 < len(s):
					tb.WriteByte(s[i+1])
					rb.WriteString(s[i : i+2])
					i += 2
				case s[i] == '$' && i+1 < len(s) && s[i+1] == '(':
					i = sub(i, i+2, '(', ')')
				case s[i] == backtick:
					i = sub(i, i+1, backtick, backtick)
				default:
					tb.WriteByte(s[i])
					rb.WriteByte(s[i])
					i++
				}
			}
			rb.WriteByte('"')
			i++
		case c == '$' && i+1 < len(s) && s[i+1] == '(':
			i = sub(i, i+2, '(', ')')
		case c == backtick:
			i = sub(i, i+1, backtick, backtick)
		case c == '#' && !inWord:
			for i < len(s) && s[i] != '\n' {
				i++
			}
		case c == '|':
			sep := "|"
			if i+1 < len(s) && s[i+1] == '|' {
				sep = "||"
				i++
			} else if i+1 < len(s) && s[i+1] == '&' {
				sep = "|&"
				i++
			}
			endSeg(sep)
			i++
		case c == '&':
			cooked := tb.String()
			switch {
			case i+1 < len(s) && s[i+1] == '&':
				endSeg("&&")
				i += 2
			case strings.HasSuffix(cooked, ">") || strings.HasSuffix(cooked, "<") || (i+1 < len(s) && s[i+1] == '>'):
				tb.WriteByte(c)
				rb.WriteByte(c)
				inWord = true
				i++
			default:
				endSeg("&")
				i++
			}
		case c == ';' || c == '(' || c == ')':
			endSeg(";")
			i++
		case c == '<' && i+1 < len(s) && s[i+1] == '<' && !(i+2 < len(s) && s[i+2] == '<'):
			endWord()
			i += 2
			if i < len(s) && s[i] == '-' {
				i++
			}
			for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
				i++
			}
			var d strings.Builder
			for i < len(s) && !strings.ContainsRune(" \t\n;&|()<>", rune(s[i])) {
				if s[i] != '\'' && s[i] != '"' && s[i] != '\\' {
					d.WriteByte(s[i])
				}
				i++
			}
			heredocs = append(heredocs, d.String())
		default:
			tb.WriteByte(c)
			rb.WriteByte(c)
			inWord = true
			i++
		}
	}
	endSeg(";")
	return segs
}

// scan returns the body of a substitution whose body starts at start, and the
// index after its closer. Parenthesised bodies nest and honour quotes.
func scan(s string, start int, open, closer byte) (string, int) {
	if open == closer {
		for j := start; j < len(s); j++ {
			if s[j] == '\\' {
				j++
			} else if s[j] == closer {
				return s[start:j], j + 1
			}
		}
		return s[min(start, len(s)):], len(s)
	}
	depth := 1
	for j := start; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case '\'', '"':
			q := s[j]
			for j++; j < len(s) && s[j] != q; j++ {
				if s[j] == '\\' && q == '"' {
					j++
				}
			}
		case open:
			depth++
		case closer:
			depth--
			if depth == 0 {
				return s[start:j], j + 1
			}
		}
	}
	return s[min(start, len(s)):], len(s)
}
