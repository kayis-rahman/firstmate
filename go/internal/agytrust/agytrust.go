// Package agytrust pre-registers Antigravity CLI workspace trust for the
// isolated task worktree (or seeded secondmate home) a launch is about to
// start in. bin/fm-agy-trust.sh owns the contract; this is its Go port and must
// trust exactly the same scope and refuse exactly the same inputs.
package agytrust

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

const usageText = "usage: fm-agy-trust.sh <worktree> <project>\n" +
	"       fm-agy-trust.sh --secondmate-home <home> <id>\n"

// gitEnvUnset is the environment the shell script unsets before running git.
var gitEnvUnset = []string{
	"CDPATH",
	"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_INDEX_FILE",
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CEILING_DIRECTORIES", "GIT_NAMESPACE",
	"GIT_DISCOVERY_ACROSS_FILESYSTEM", "GIT_CONFIG", "GIT_CONFIG_GLOBAL",
	"GIT_CONFIG_SYSTEM", "GIT_CONFIG_NOSYSTEM", "GIT_CONFIG_COUNT",
}

// Run executes the helper with args (without the program name) and the caller's
// HOME, and returns its exit status.
func Run(args []string, home string, stdout, stderr io.Writer) int {
	for _, name := range gitEnvUnset {
		os.Unsetenv(name)
	}
	usage := func() int {
		io.WriteString(stderr, usageText)
		return 2
	}
	var secondmate bool
	var wtArg, projArg, subID, noun string
	first := ""
	if len(args) > 0 {
		first = args[0]
	}
	switch first {
	case "--secondmate-home":
		if len(args) != 3 {
			return usage()
		}
		secondmate, wtArg, subID, noun = true, args[1], args[2], "secondmate home"
	case "", "-h", "--help":
		return usage()
	default:
		if len(args) != 2 {
			return usage()
		}
		wtArg, projArg, noun = args[0], args[1], "worktree"
	}
	refuse := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "error: refusing to pre-register agy trust: %s\n", fmt.Sprintf(format, a...))
		return 1
	}

	wtReal := realDir(wtArg)
	if wtReal == "" {
		return refuse("%s '%s' is not an accessible directory", noun, wtArg)
	}
	wtLogical := logicalDir(wtArg)
	if wtLogical == "" {
		wtLogical = wtReal
	}
	var projReal string
	if !secondmate {
		projReal = realDir(projArg)
		if projReal == "" {
			return refuse("project '%s' is not an accessible directory", projArg)
		}
	}

	if home == "" {
		return refuse("HOME is not set, so agy's settings store cannot be located")
	}
	homeReal := realDir(home)
	if homeReal == "" {
		return refuse("HOME '%s' is not an accessible directory", home)
	}
	if wtReal == "/" {
		return refuse("'/' is the filesystem root, not a %s", noun)
	}
	if wtReal == homeReal {
		return refuse("'%s' is the home directory, not a %s", wtReal, noun)
	}

	if !secondmate {
		wtTop := gitOut(wtReal, "rev-parse", "--show-toplevel")
		if wtTop == "" {
			return refuse("'%s' is not inside a git repository", wtReal)
		}
		wtTopReal := realDir(wtTop)
		if wtTopReal != wtReal {
			shown := wtTopReal
			if shown == "" {
				shown = "unresolvable"
			}
			return refuse("'%s' is not a worktree root (its root is '%s')", wtReal, shown)
		}
		gitDir := gitOut(wtReal, "rev-parse", "--absolute-git-dir")
		if gitDir == "" {
			return refuse("'%s' has no resolvable git directory", wtReal)
		}
		gitDir = realDir(gitDir)
		if gitDir == "" {
			return refuse("'%s' has an unresolvable git directory", wtReal)
		}
		wtCommon := commonDirOf(wtReal)
		if wtCommon == "" {
			return refuse("'%s' has no resolvable git common directory", wtReal)
		}
		if gitDir == wtCommon {
			return refuse("'%s' is a primary checkout, not an isolated worktree", wtReal)
		}
		projCommon := commonDirOf(projReal)
		if projCommon == "" {
			return refuse("project '%s' is not inside a git repository", projReal)
		}
		if wtCommon != projCommon {
			return refuse("'%s' is not a worktree of project '%s'", wtReal, projReal)
		}
	} else {
		if subID == "" {
			return refuse("no secondmate id was supplied, so '%s' cannot be matched against its seed marker", wtReal)
		}
		marker := wtReal + "/.fm-secondmate-home"
		if fi, err := os.Lstat(marker); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
			return refuse("'%s' is a symlink; a seeded secondmate home carries the marker as a regular file", marker)
		}
		if fi, err := os.Stat(marker); err != nil || !fi.Mode().IsRegular() {
			return refuse("'%s' carries no .fm-secondmate-home marker, so it is not a seeded secondmate home", wtReal)
		}
		if !ownedByUser(marker) {
			return refuse("'%s' is not owned by this user", marker)
		}
		var markerID string
		if b, err := os.ReadFile(marker); err == nil {
			markerID = strings.TrimRight(string(b), "\n")
		}
		if markerID != subID {
			shown := markerID
			if shown == "" {
				shown = "unknown"
			}
			return refuse("'%s' is marked for secondmate '%s', not '%s'", wtReal, shown, subID)
		}
		if fi, err := os.Stat(wtReal + "/AGENTS.md"); err != nil || !fi.Mode().IsRegular() {
			return refuse("'%s' has no AGENTS.md, so it is not a firstmate home", wtReal)
		}
		if fi, err := os.Stat(wtReal + "/bin"); err != nil || !fi.IsDir() {
			return refuse("'%s' has no bin/, so it is not a firstmate home", wtReal)
		}
		for _, name := range []string{"data", "state", "config", "projects"} {
			sub := wtReal + "/" + name
			_, statErr := os.Stat(sub)
			if fi, err := os.Lstat(sub); err == nil && fi.Mode()&fs.ModeSymlink != 0 && statErr != nil {
				return refuse("'%s' is a broken symlink, so this home's %s directory cannot be shown to stay inside it", sub, name)
			}
			if statErr != nil {
				continue
			}
			if fi, _ := os.Stat(sub); !fi.IsDir() {
				return refuse("'%s' is not a directory, so '%s' is not a seeded secondmate home", sub, wtReal)
			}
			subReal := realDir(sub)
			if subReal == "" {
				return refuse("'%s' cannot be resolved", sub)
			}
			if !strings.HasPrefix(subReal, wtReal+"/") {
				return refuse("'%s' resolves to '%s', outside the home, so '%s' is not a safe secondmate home", sub, subReal, wtReal)
			}
		}
	}

	storeDir := homeReal + "/.gemini/antigravity-cli"
	os.MkdirAll(storeDir, 0o777)
	storeDirReal := realDir(storeDir)
	if storeDirReal == "" {
		return refuse("agy settings directory '%s' does not exist and could not be created", storeDir)
	}
	store := storeDirReal + "/settings.json"
	if fi, err := os.Lstat(store); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
		target, err := filepath.EvalSymlinks(store)
		if err != nil || target == "" {
			return refuse("'%s' is a symlink whose target cannot be resolved", store)
		}
		store = target
	}
	if fi, err := os.Stat(store); err == nil {
		if !fi.Mode().IsRegular() {
			return refuse("'%s' is not a regular file", store)
		}
		if !ownedByUser(store) {
			return refuse("'%s' is not owned by this user", store)
		}
		if f, err := os.OpenFile(store, os.O_WRONLY, 0); err != nil {
			return refuse("'%s' is not writable", store)
		} else {
			f.Close()
		}
	}

	paths := []string{jsString(wtLogical)}
	if w := jsString(wtReal); w != paths[0] {
		paths = append(paths, w)
	}
	if err := recordTrust(store, paths, stderr); err != nil {
		return refuse("could not record trust for '%s' in '%s'", wtLogical, store)
	}
	if wtLogical != wtReal {
		fmt.Fprintf(stdout, "trusted: %s (%s)\n", wtLogical, wtReal)
	} else {
		fmt.Fprintf(stdout, "trusted: %s\n", wtReal)
	}
	return 0
}

func ownedByUser(path string) bool {
	fi, err := os.Stat(path)
	if err != nil {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid()
}

// gitOut is $(git -C dir args... 2>/dev/null): empty on failure, trailing
// newlines stripped.
func gitOut(dir string, args ...string) string {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Stderr = nil
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(out), "\n")
}

// commonDirOf resolves dir's git common directory the way the script does:
// from inside the physical dir, so a relative answer is taken against it.
func commonDirOf(dir string) string {
	common := gitOut(dir, "rev-parse", "--git-common-dir")
	if common == "" {
		return ""
	}
	return withDir(dir, func() string { return realDir(common) })
}

// withDir runs fn from inside dir (cd -P) and restores the working directory.
func withDir(dir string, fn func() string) string {
	back := chdirBack()
	defer back()
	if os.Chdir(dir) != nil {
		return ""
	}
	return fn()
}

func chdirBack() func() {
	f, err := os.Open(".")
	if err != nil {
		return func() {}
	}
	return func() { f.Chdir(); f.Close() }
}

// realDir is (cd -P -- "$1" 2>/dev/null && pwd -P): empty when inaccessible.
func realDir(p string) string {
	pwdBefore := pwd()
	back := chdirBack()
	defer back()
	if os.Chdir(p) != nil {
		return ""
	}
	wd, err := syscall.Getwd()
	if err != nil {
		return ""
	}
	// bash keeps exactly two leading slashes of the spelled path in the
	// physical result as well, so such a spelling never equals a git root.
	abs := p
	if !strings.HasPrefix(p, "/") {
		abs = pwdBefore + "/" + p
	}
	if strings.HasPrefix(abs, "//") && !strings.HasPrefix(abs, "///") {
		return "/" + wd
	}
	return wd
}

// logicalDir is (cd -- "$1" 2>/dev/null && pwd -L): the path as the shell
// would spell it from $PWD, with symlinks left unresolved.
func logicalDir(p string) string {
	back := chdirBack()
	defer back()
	target := p
	if !strings.HasPrefix(p, "/") {
		target = pwd() + "/" + p
	}
	canon := canonPath(target)
	if os.Chdir(canon) == nil {
		return canon
	}
	if os.Chdir(p) == nil {
		wd, err := syscall.Getwd()
		if err == nil {
			return wd
		}
	}
	return ""
}

// pwd is the shell's $PWD: the inherited value when it still names the
// current directory, else the physical working directory.
func pwd() string {
	if env := os.Getenv("PWD"); strings.HasPrefix(env, "/") {
		a, errA := os.Stat(env)
		b, errB := os.Stat(".")
		if errA == nil && errB == nil && os.SameFile(a, b) {
			return env
		}
	}
	wd, _ := syscall.Getwd()
	return wd
}

// canonPath folds "." , ".." and repeated slashes lexically, keeping exactly
// two leading slashes as bash does.
func canonPath(p string) string {
	lead := "/"
	if strings.HasPrefix(p, "//") && !strings.HasPrefix(p, "///") {
		lead = "//"
	}
	var out []string
	for _, part := range strings.Split(p, "/") {
		switch part {
		case "", ".":
		case "..":
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
		default:
			out = append(out, part)
		}
	}
	return lead + strings.Join(out, "/")
}

// recordTrust is the script's node block: add every path to the store's
// trustedWorkspaces array with a fingerprint check before the atomic rename
// and a readback after it, retrying a moved store once.
func recordTrust(store string, paths []string, stderr io.Writer) error {
	for i := 0; i < 3; i++ {
		result, err := attempt(store, paths)
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return err
		}
		if result == "recorded" {
			return nil
		}
		if result == "moved" && i >= 1 {
			fmt.Fprintf(stderr, "error: %s was modified while trust was being recorded; refusing to overwrite it\n", store)
			return errors.New("moved")
		}
	}
	fmt.Fprintf(stderr, "error: %s did not retain trust for %s after 3 attempts\n", store, strings.Join(paths, ", "))
	return errors.New("dropped")
}

// Test seams for a store that changes while trust is being recorded: beforeRename
// runs once the replacement is written, afterRename once it is in place.
var beforeRename, afterRename = func() {}, func() {}

func readStore(store string) ([]byte, error) {
	b, err := os.ReadFile(store)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if b == nil && err == nil {
		b = []byte{}
	}
	return b, err
}

func fingerprint(b []byte) string {
	if b == nil {
		return "absent"
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func listed(root *jv, paths []string) bool {
	ws := root.get("trustedWorkspaces")
	if ws == nil || ws.k != kArr {
		return false
	}
	for _, p := range paths {
		if !slices.ContainsFunc(ws.arr, func(e *jv) bool { return e.k == kStr && e.s == p }) {
			return false
		}
	}
	return true
}

func attempt(store string, paths []string) (string, error) {
	original, err := readStore(store)
	if err != nil {
		return "", readError(err)
	}
	before := fingerprint(original)
	root := newObj()
	if original != nil {
		raw := jsDecode(original)
		if strings.TrimFunc(raw, isJSSpace) != "" {
			v, err := parseJSON(raw)
			if err != nil {
				return "", err
			}
			if v.k != kObj {
				return "", fmt.Errorf("%s is not a JSON object", store)
			}
			root = v
		}
	}
	ws := root.get("trustedWorkspaces")
	if ws == nil || ws.k == kNull {
		ws = &jv{k: kArr}
		root.set("trustedWorkspaces", ws)
	}
	if ws.k != kArr {
		return "", fmt.Errorf("%s has a non-array \"trustedWorkspaces\" value", store)
	}
	if listed(root, paths) {
		return "recorded", nil
	}
	for _, p := range paths {
		if !slices.ContainsFunc(ws.arr, func(e *jv) bool { return e.k == kStr && e.s == p }) {
			ws.arr = append(ws.arr, &jv{k: kStr, s: p})
		}
	}
	var suffix [8]byte
	rand.Read(suffix[:])
	tmp := filepath.Join(filepath.Dir(store), fmt.Sprintf(".settings.json.fm-trust.%d.%s", os.Getpid(), hex.EncodeToString(suffix[:])))
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", readError(err)
	}
	_, err = f.WriteString(stringify(root, "") + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return "", readError(err)
	}
	renamed := false
	defer func() {
		if !renamed {
			os.Remove(tmp)
		}
	}()
	beforeRename()
	now, err := readStore(store)
	if err != nil {
		return "", readError(err)
	}
	if fingerprint(now) != before {
		return "moved", nil
	}
	if err := os.Rename(tmp, store); err != nil {
		return "", readError(err)
	}
	renamed = true
	afterRename()
	back, err := os.ReadFile(store)
	if err != nil {
		return "", readError(err)
	}
	v, err := parseJSON(jsDecode(back))
	if err != nil {
		return "", err
	}
	if v.k == kObj && listed(v, paths) {
		return "recorded", nil
	}
	return "dropped", nil
}

// nodeErrno maps the errno values this helper can meet to the code and text
// Node prints for them.
var nodeErrno = map[syscall.Errno][2]string{
	syscall.EACCES:  {"EACCES", "permission denied"},
	syscall.ENOENT:  {"ENOENT", "no such file or directory"},
	syscall.EPERM:   {"EPERM", "operation not permitted"},
	syscall.EROFS:   {"EROFS", "read-only file system"},
	syscall.ENOSPC:  {"ENOSPC", "no space left on device"},
	syscall.EISDIR:  {"EISDIR", "illegal operation on a directory"},
	syscall.ENOTDIR: {"ENOTDIR", "not a directory"},
	syscall.EEXIST:  {"EEXIST", "file already exists"},
}

// readError words an I/O failure the way Node printed it, so the diagnostic
// line above the refusal reads the same as the shell script's.
func readError(err error) error {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return err
	}
	text, ok := nodeErrno[errno]
	if !ok {
		return err
	}
	var le *os.LinkError
	var pe *fs.PathError
	switch {
	case errors.As(err, &le):
		return fmt.Errorf("%s: %s, %s '%s' -> '%s'", text[0], text[1], le.Op, le.Old, le.New)
	case errors.As(err, &pe):
		return fmt.Errorf("%s: %s, %s '%s'", text[0], text[1], pe.Op, pe.Path)
	}
	return err
}
