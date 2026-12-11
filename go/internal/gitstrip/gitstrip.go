// Package gitstrip ports bin/fm-git-strip-ai-trailers.sh: the commit-msg strip of
// AI co-author trailers, the per-launch hooks directory installer, and the
// env-file writer. The shell script stays the entry point installed hooks call
// and the fallback route, so the hooks this package writes name the shell
// script, never a Go binary.
package gitstrip

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

// ClientHooks mirrors FM_GIT_CLIENT_HOOKS in the shell script: every
// client-side hook name that gets a chaining wrapper, minus commit-msg and the
// two deliberately excluded names (reference-transaction, post-index-change).
var ClientHooks = []string{
	"applypatch-msg", "pre-applypatch", "post-applypatch", "pre-commit",
	"pre-merge-commit", "prepare-commit-msg", "post-commit", "pre-rebase", "post-checkout",
	"post-merge", "pre-push", "post-rewrite", "pre-auto-gc", "sendemail-validate",
}

const usageText = "usage:\n" +
	"  fm-git-strip-ai-trailers.sh <msgfile>\n" +
	"  fm-git-strip-ai-trailers.sh install [--no-strip] [--push-guard <guard-file>] <hooks-dir> <worktree>\n" +
	"  fm-git-strip-ai-trailers.sh env-file <hooks-dir> <out-file>\n"

// utf8Locale reports whether bash would run in a UTF-8 locale, which decides
// whether [[:space:]] also matches the non-ASCII spaces (no-break space, the
// U+2000 block and so on).
func utf8Locale() bool {
	for _, k := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if v := os.Getenv(k); v != "" {
			v = strings.ToLower(v)
			return strings.Contains(v, "utf-8") || strings.Contains(v, "utf8")
		}
	}
	return false
}

// trimSpace trims shell [:space:]: ASCII white space, plus in a UTF-8 locale
// the Unicode spaces macOS reports (not U+0085, U+180E, U+200B or U+FEFF).
func trimSpace(s string) string {
	if !utf8Locale() {
		return strings.Trim(s, " \t\n\v\f\r")
	}
	return strings.TrimFunc(s, func(r rune) bool { return r != 0x85 && unicode.IsSpace(r) })
}

func lowerASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

// IsAIAttributionLine reports whether the line is an AI Co-Authored-By trailer
// (or a known generated-with line) that must not reach a commit object. It
// matches known product names and exact observed bot addresses only, never a
// vendor domain, so a human co-author at a vendor is kept.
func IsAIAttributionLine(raw string) bool {
	raw = strings.TrimSuffix(raw, "\r")
	raw = trimSpace(raw)
	if raw == "" {
		return false
	}
	lowered := lowerASCII(raw)
	for _, prefix := range []string{
		"generated with [snowflake coco](https://docs.snowflake.com/",
		"generated with [cortex code](https://docs.snowflake.com/",
	} {
		if strings.HasPrefix(lowered, prefix) && strings.HasSuffix(lowered[len(prefix):], ")") {
			return true
		}
	}
	if !strings.HasPrefix(lowered, "co-authored-by:") {
		return false
	}
	rest := trimSpace(raw[strings.IndexByte(raw, ':')+1:])
	name, email := rest, ""
	if lt := strings.IndexByte(rest, '<'); lt >= 0 && strings.IndexByte(rest[lt:], '>') >= 0 {
		email = lowerASCII(rest[lt+1:])
		email = email[:strings.IndexByte(email, '>')]
		name = trimSpace(rest[:lt])
	}
	name = lowerASCII(name)
	switch email {
	case "noreply@anthropic.com", "noreply@openai.com", "copilot@github.com", "noreply@commandcode.ai", "noreply@snowflake.com":
		return true
	}
	if strings.HasPrefix(email, "cursoragent@") {
		return true
	}
	switch name {
	case "cursor", "cursor agent", "claude", "claude code", "github copilot", "copilot", "codex", "chatgpt",
		"gemini", "google gemini", "grok", "openai", "commandcodebot", "snowflake coco", "cortex code":
		return true
	}
	return false
}

// StripMessage drops every AI attribution line from msg. Like the shell loop it
// ends every kept line with a newline, including an unterminated last line, and
// ends a line at its first NUL byte the way macOS bash's read does.
func StripMessage(msg []byte) []byte {
	var out bytes.Buffer
	for len(msg) > 0 {
		var line []byte
		if i := bytes.IndexByte(msg, '\n'); i >= 0 {
			line, msg = msg[:i], msg[i+1:]
		} else {
			line, msg = msg, nil
		}
		if nul := bytes.IndexByte(line, 0); nul >= 0 {
			line = line[:nul]
		}
		if IsAIAttributionLine(string(line)) {
			continue
		}
		out.Write(line)
		out.WriteByte('\n')
	}
	return out.Bytes()
}

// StripFile rewrites the commit message file in place. The replacement is a
// 0600 file renamed over the original, as the shell's mktemp and mv do.
func StripFile(path string, stderr io.Writer) error {
	if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
		return report(stderr, "error: commit message file not found: %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	stripped := StripMessage(data)
	tmpDir := os.Getenv("TMPDIR")
	if tmpDir == "" {
		tmpDir = "/tmp"
	}
	if err := replaceFile(tmpDir, path, stripped); err != nil {
		// The temp directory may be on another device: stage beside the target.
		return replaceFile(filepath.Dir(path), path, stripped)
	}
	return nil
}

// replaceFile writes data to a new 0600 file in dir and renames it over path.
func replaceFile(dir, path string, data []byte) error {
	tmp, err := os.CreateTemp(dir, "fm-git-strip-ai-trailers.")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}

// QuoteForHook single-quotes s for a shell script.
func QuoteForHook(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

// The shared wrapper body: see runtime_chain_body in the shell script for why
// each step exists. @OURS@ is replaced by the quoted hooks directory.
const chainBody = `ours=@OURS@
case ${GIT_CONFIG_COUNT:-} in
'' | *[!0-9]*) ;;
*)
  count=$((10#$GIT_CONFIG_COUNT)) i=0 kept=0
  while [ "$i" -lt "$count" ]; do
    key=GIT_CONFIG_KEY_$i value=GIT_CONFIG_VALUE_$i
    if [ "${!key-}" != core.hooksPath ] || [ "${!value-}" != "$ours" ]; then
      [ "$i" = "$kept" ] || export "GIT_CONFIG_KEY_$kept=${!key-}" "GIT_CONFIG_VALUE_$kept=${!value-}"
      kept=$((kept + 1))
    fi
    i=$((i + 1))
  done
  export GIT_CONFIG_COUNT=$kept
  ;;
esac
name=${0##*/}
orig=$(unset GIT_CONFIG_PARAMETERS; git rev-parse --path-format=absolute --git-path hooks 2>/dev/null) || {
  if hooks_path=$(unset GIT_CONFIG_PARAMETERS; git config --get --type=path core.hooksPath 2>/dev/null) && [ -z "$hooks_path" ]; then
    exit 0
  fi
  (unset GIT_CONFIG_PARAMETERS; git rev-parse --path-format=absolute --git-path hooks >/dev/null)
  echo "fm-git-strip-ai-trailers: cannot resolve this repository's hooks directory; refusing to skip its $name hook" >&2
  exit 1
}
if [ "$orig" = "$ours" ]; then
  exit 0
fi
if [ -x "$orig/$name" ]; then
  exec "$orig/$name" "$@"
fi
`

func runtimeChainBody(ours string) string {
	return strings.Replace(chainBody, "@OURS@", QuoteForHook(ours), 1)
}

func writeExecutable(dest, content string) error {
	if err := os.WriteFile(dest, []byte(content), 0o600); err != nil {
		return err
	}
	return os.Chmod(dest, 0o500)
}

// InstallOptions are the install subcommand's inputs. Self is the path of the
// shell entry point the hooks call; the strip and push guard hooks must name
// it so an installed hook keeps working whichever route the dispatcher picks.
type InstallOptions struct {
	HooksDir  string
	Worktree  string
	NoStrip   bool
	PushGuard string
	Self      string
}

// Install recreates HooksDir as the launch's core.hooksPath.
func Install(o InstallOptions, stderr io.Writer) error {
	hooksDir := o.HooksDir
	if o.PushGuard != "" {
		if st, err := os.Stat(o.PushGuard); err != nil || !st.Mode().IsRegular() || !readable(o.PushGuard) {
			return report(stderr, "error: push guard file is not a readable regular file: %s", o.PushGuard)
		}
	}
	if st, err := os.Stat(o.Worktree); err != nil || !st.IsDir() {
		return report(stderr, "error: worktree is not a directory: %s", o.Worktree)
	}
	git := exec.Command("git", "-C", o.Worktree, "rev-parse", "--is-inside-work-tree")
	git.Stderr = stderr
	if err := git.Run(); err != nil {
		return report(stderr, "error: not a git worktree: %s", o.Worktree)
	}
	if st, err := os.Stat(hooksDir); err == nil {
		os.Chmod(hooksDir, st.Mode().Perm()|0o200)
	}
	if b := filepath.Base(hooksDir); b == "." || b == ".." {
		fmt.Fprintln(stderr, "rm: \".\" and \"..\" may not be removed")
	}
	// Like the shell's unchecked rm -rf, a failed removal (such as ".") is not
	// an error by itself; the mkdir -p after it decides.
	_ = os.RemoveAll(hooksDir)
	if err := os.MkdirAll(hooksDir, 0o777); err != nil {
		return err
	}
	os.Chmod(hooksDir, 0o700)
	resolved, err := physicalPath(hooksDir)
	if err != nil {
		return err
	}
	hooksDir = resolved

	stripLine := ""
	if !o.NoStrip {
		stripLine = QuoteForHook(o.Self) + " \"$1\" || exit $?"
	}
	chain := strings.TrimRight(runtimeChainBody(hooksDir), "\n")
	// Only commit-msg and pre-push carry a line between the header and the
	// chain; commit-msg keeps its (possibly empty) strip line as a blank line.
	wrap := func(pre string) string {
		return "#!/usr/bin/env bash\nset -u\n" + pre + chain + "\n"
	}
	if err := writeExecutable(filepath.Join(hooksDir, "commit-msg"), wrap(stripLine+"\n")); err != nil {
		return err
	}
	if o.PushGuard != "" {
		guardFile := filepath.Join(hooksDir, "fm-push-guard")
		data, err := os.ReadFile(o.PushGuard)
		if err != nil {
			return err
		}
		if err := os.WriteFile(guardFile, data, 0o600); err != nil {
			return err
		}
		if err := os.Chmod(guardFile, 0o400); err != nil {
			return err
		}
		guardCmd := QuoteForHook(filepath.Join(filepath.Dir(o.Self), "fm-git-push-guard.sh")) + " " + QuoteForHook(guardFile)
		pre := "refs=$(cat)\n" +
			"if [ -n \"$refs\" ]; then\n" +
			"  printf '%s\\n' \"$refs\" | " + guardCmd + " \"$@\" || exit 1\n" +
			"  exec 0<<<\"$refs\"\n" +
			"else\n" +
			"  " + guardCmd + " \"$@\" </dev/null || exit 1\n" +
			"  exec 0</dev/null\n" +
			"fi\n"
		if err := writeExecutable(filepath.Join(hooksDir, "pre-push"), wrap(pre)); err != nil {
			return err
		}
	}
	for _, name := range ClientHooks {
		if o.PushGuard != "" && name == "pre-push" {
			continue
		}
		if err := writeExecutable(filepath.Join(hooksDir, name), wrap("")); err != nil {
			return err
		}
	}
	return os.Chmod(hooksDir, 0o500)
}

func readable(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	f.Close()
	return true
}

// physicalPath is cd -- dir && pwd -P.
func physicalPath(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	if st, err := os.Stat(real); err != nil || !st.IsDir() {
		return "", errors.New("not a directory: " + dir)
	}
	return real, nil
}

// moveFile is mv -f: a destination that is a directory receives the file under
// its temp name instead of being replaced.
func moveFile(src, dest string) error {
	if st, err := os.Stat(dest); err == nil && st.IsDir() {
		dest = filepath.Join(dest, filepath.Base(src))
	}
	return os.Rename(src, dest)
}

// WriteEnvFile writes outFile as the one export statement that appends
// core.hooksPath=<hooksDir> after the inherited GIT_CONFIG_COUNT entries.
func WriteEnvFile(hooksDirArg, outFile, count string, stderr io.Writer) error {
	hooksDir, err := physicalPath(hooksDirArg)
	if err != nil {
		return report(stderr, "error: cannot resolve hooks directory %s", hooksDirArg)
	}
	if count == "" {
		count = "0"
	}
	if strings.Trim(count, "0123456789") != "" {
		return report(stderr, "error: invalid inherited GIT_CONFIG_COUNT")
	}
	count = strings.TrimLeft(count, "0")
	if count == "" {
		count = "0"
	}
	n, perr := strconv.ParseInt(count, 10, 64)
	if len(count) > 10 || perr != nil || n >= 2147483647 {
		return report(stderr, "error: inherited GIT_CONFIG_COUNT cannot be extended")
	}
	tmp, err := os.CreateTemp(filepath.Dir(outFile), filepath.Base(outFile)+".")
	if err != nil {
		return err
	}
	line := fmt.Sprintf("export GIT_CONFIG_KEY_%s=core.hooksPath GIT_CONFIG_VALUE_%s=%s GIT_CONFIG_COUNT=%d\n",
		count, count, QuoteForHook(hooksDir), n+1)
	_, werr := tmp.WriteString(line)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := moveFile(tmp.Name(), outFile); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}

// Run is the command entry point; self is the shell script path hooks name.
// It returns the process exit status.
func Run(args []string, self string, stderr io.Writer) int {
	return run(args, self, stderr)
}

// reported marks an error whose message the shell script prints itself.
type reported struct{ error }

func report(stderr io.Writer, format string, a ...any) error {
	fmt.Fprintf(stderr, format+"\n", a...)
	return reported{errors.New("reported")}
}

func fail(stderr io.Writer, err error) int {
	var r reported
	if !errors.As(err, &r) {
		fmt.Fprintf(stderr, "fm-git-strip-ai-trailers: %v\n", err)
	}
	return 1
}

func run(args []string, self string, stderr io.Writer) int {
	usage := func() int {
		io.WriteString(stderr, usageText)
		return 2
	}
	cmd := ""
	if len(args) > 0 {
		cmd = args[0]
	}
	switch cmd {
	case "install":
		rest := args[1:]
		o := InstallOptions{Self: self}
		for len(rest) > 2 {
			switch rest[0] {
			case "--no-strip":
				o.NoStrip = true
				rest = rest[1:]
			case "--push-guard":
				if len(rest) <= 3 {
					return usage()
				}
				o.PushGuard = rest[1]
				rest = rest[2:]
			default:
				return usage()
			}
		}
		if len(rest) != 2 || rest[0] == "" || rest[1] == "" {
			return usage()
		}
		o.HooksDir, o.Worktree = rest[0], rest[1]
		for _, k := range []string{"GIT_CONFIG_COUNT", "GIT_CONFIG_KEY_0", "GIT_CONFIG_VALUE_0"} {
			os.Unsetenv(k)
		}
		if err := Install(o, stderr); err != nil {
			return fail(stderr, err)
		}
		return 0
	case "env-file":
		if len(args) != 3 || args[1] == "" || args[2] == "" {
			return usage()
		}
		if err := WriteEnvFile(args[1], args[2], os.Getenv("GIT_CONFIG_COUNT"), stderr); err != nil {
			return fail(stderr, err)
		}
		return 0
	case "", "-h", "--help":
		return usage()
	}
	if !strings.HasPrefix(cmd, "-") {
		if err := StripFile(cmd, stderr); err != nil {
			return fail(stderr, err)
		}
		return 0
	}
	return usage()
}
