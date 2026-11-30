// Package projectmode resolves a project's registered delivery posture from
// data/projects.md. bin/fm-project-mode.sh owns the registry grammar.
package projectmode

import (
	"fmt"
	"io"
	"os"
	"strings"
)

type posture struct {
	mode, yolo, forge, pr, branch string
}

// splitFields splits the way awk splits on " ": runs of space, tab, newline.
func splitFields(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == '\t' || r == '\n' })
}

func distance(x, y string) int {
	a, b := []rune(x), []rune(y)
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}

// parse returns the first registry row for name, with the keyed tokens that
// nearly spell "forge".
func parse(registry, name string) (p posture, near []string, found bool) {
	prefix := "- " + name
	for _, line := range strings.Split(strings.TrimSuffix(registry, "\n"), "\n") {
		after, ok := strings.CutPrefix(line, prefix)
		if !ok || (after != "" && !strings.HasPrefix(after, " [") && !strings.HasPrefix(after, " - ")) {
			continue
		}
		p = posture{mode: "no-mistakes", yolo: "off", forge: "none", pr: "auto", branch: "fm/"}
		if !strings.HasPrefix(after, " [") {
			return p, nil, true
		}
		var head []string
		for _, token := range splitFields(after) {
			head = append(head, token)
			if strings.HasSuffix(token, "]") {
				break
			}
		}
		annotation := strings.TrimSuffix(strings.TrimPrefix(strings.Join(head, " "), "["), "]")
		modeSet := false
		for _, token := range splitFields(annotation) {
			switch {
			case token == "+yolo":
				p.yolo = "on"
				continue
			case strings.HasPrefix(token, "branch="):
				p.branch = strings.TrimPrefix(token, "branch=")
				continue
			case strings.HasPrefix(token, "forge="):
				p.forge = token
				continue
			case strings.HasPrefix(token, "pr="):
				p.pr = token
				continue
			}
			if key, _, keyed := strings.Cut(token, "="); keyed && key != "" {
				if d := distance(key, "forge"); d >= 1 && d <= 2 {
					near = append(near, token)
				}
			}
			if !modeSet {
				p.mode, modeSet = token, true
			}
		}
		return p, near, true
	}
	return posture{}, nil, false
}

// Run mirrors bin/fm-project-mode.sh and returns its exit status. registry is
// the path to projects.md, used verbatim in messages.
func Run(args []string, registry string, stdout, stderr io.Writer) int {
	query := ""
	if len(args) > 0 {
		switch args[0] {
		case "--raw", "--branch-prefix", "--forge", "--pr":
			query, args = args[0], args[1:]
		}
	}
	if len(args) == 0 || args[0] == "" {
		fmt.Fprintln(stderr, "fm-project-mode.sh: 1: usage: fm-project-mode.sh [--raw|--branch-prefix|--forge|--pr] <project-name>")
		return 1
	}
	name := args[0]

	fallback := func() int {
		switch query {
		case "--branch-prefix":
			fmt.Fprintln(stdout, "fm/")
		case "--forge":
			fmt.Fprintln(stdout, "none")
		case "--pr":
			fmt.Fprintln(stdout, "auto")
		default:
			fmt.Fprintln(stdout, "no-mistakes off")
		}
		return 0
	}

	if info, err := os.Stat(registry); err != nil || !info.Mode().IsRegular() {
		fmt.Fprintf(stderr, "warn: no registry at %s; defaulting %s to no-mistakes off\n", registry, name)
		return fallback()
	}
	data, err := os.ReadFile(registry)
	if err != nil {
		fmt.Fprintln(stderr, "fm-project-mode.sh:", err)
		return 2
	}
	p, near, found := parse(string(data), name)
	if !found {
		fmt.Fprintf(stderr, "warn: project \"%s\" not in registry; defaulting to no-mistakes off\n", name)
		return fallback()
	}
	for _, token := range near {
		fmt.Fprintf(stderr, "warn: ignoring \"%s\" registered for %s in %s; it is not a forge binding, and the forge binding is spelled forge=gerrit, forge=forgejo, or forge=external\n", token, name, registry)
	}
	switch p.mode {
	case "no-mistakes", "direct-PR", "local-only", "no-mistakes-prod-only":
	default:
		fmt.Fprintf(stderr, "warn: unknown mode \"%s\" for %s; defaulting to no-mistakes off\n", p.mode, name)
		p.mode, p.yolo, p.branch = "no-mistakes", "off", "fm/"
	}
	if query == "--branch-prefix" {
		fmt.Fprintln(stdout, p.branch)
		return 0
	}

	forge := p.forge
	switch forge {
	case "none", "forge=gerrit", "forge=forgejo", "forge=external":
		forge = strings.TrimPrefix(forge, "forge=")
	case "forge=":
		fmt.Fprintf(stderr, "refused: empty forge binding \"forge=\" registered for %s in %s; the accepted values are forge=gerrit, forge=forgejo, and forge=external, or no forge token at all for a forge whose pull requests no-mistakes already drives; correct the registry entry\n", name, registry)
		return 3
	default:
		fmt.Fprintf(stderr, "refused: unknown forge \"%s\" registered for %s in %s; the accepted values are forge=gerrit, forge=forgejo, and forge=external, or no forge token at all for a forge whose pull requests no-mistakes already drives; correct the registry entry\n", strings.TrimPrefix(forge, "forge="), name, registry)
		return 3
	}
	if forge != "none" && p.mode == "local-only" {
		fmt.Fprintf(stderr, "refused: %s is registered local-only with forge=%s in %s; local-only publishes nothing, so a forge has no meaning there, and its landing would fast-forward local main with content the review server has never seen; register no-mistakes or direct-PR to publish through the forge, or drop the forge token to keep the project local\n", name, forge, registry)
		return 3
	}
	if query == "--forge" {
		fmt.Fprintln(stdout, forge)
		return 0
	}

	pr := p.pr
	switch pr {
	case "auto", "pr=manual":
		pr = strings.TrimPrefix(pr, "pr=")
	case "pr=":
		fmt.Fprintf(stderr, "refused: empty PR-text binding \"pr=\" registered for %s in %s; the only accepted value is pr=manual, or no pr token at all for the pipeline's own PR text; correct the registry entry\n", name, registry)
		return 3
	default:
		fmt.Fprintf(stderr, "refused: unknown PR-text binding \"%s\" registered for %s in %s; the only accepted value is pr=manual, or no pr token at all for the pipeline's own PR text; correct the registry entry\n", pr, name, registry)
		return 3
	}
	if pr == "manual" {
		if p.mode != "no-mistakes" && p.mode != "no-mistakes-prod-only" {
			fmt.Fprintf(stderr, "refused: %s is registered %s with pr=manual in %s; only a no-mistakes ship takes it, because direct-PR already leaves the PR text to the worker and local-only opens no PR; register no-mistakes, or drop the pr token\n", name, p.mode, registry)
			return 3
		}
		if forge != "none" {
			fmt.Fprintf(stderr, "refused: %s is registered with pr=manual and forge=%s in %s; pr=manual ships a project with no forge binding only; drop the pr token\n", name, forge, registry)
			return 3
		}
	}
	if query == "--pr" {
		fmt.Fprintln(stdout, pr)
		return 0
	}
	if forge == "gerrit" && p.yolo == "on" {
		fmt.Fprintf(stderr, "refused: +yolo is registered for %s but yolo is inactive for forge=gerrit, so this reports yolo=off: a Gerrit Code-Review+2 is a positive attributed claim that a named human approved, and firstmate must not manufacture one (captain's decision 2026-09-15)\n", name)
		p.yolo = "off"
	}
	if forge == "external" && p.yolo == "on" {
		fmt.Fprintf(stderr, "refused: +yolo is registered for %s but yolo is inactive for forge=external, so this reports yolo=off: firstmate can neither observe nor perform the review tool's approval or merge, so every review escalates\n", name)
		p.yolo = "off"
	}
	if query != "--raw" && p.mode == "no-mistakes-prod-only" {
		p.mode = "no-mistakes"
	}
	fmt.Fprintln(stdout, p.mode, p.yolo)
	return 0
}
