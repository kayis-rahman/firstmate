package hygiene

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// ---- macOS gaps: Xcode DerivedData, build folders in the temp folder, mounted images ----

// tmpRoot is the shared temp folder: the configured root, else /private/tmp on
// macOS and /tmp elsewhere.
func tmpRoot(configured string) string {
	if configured != "" {
		return configured
	}
	if exists("/private/tmp") {
		return "/private/tmp"
	}
	return "/tmp"
}

func resolved(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

var (
	// Xcode names a DerivedData project folder <Name>-<28 lowercase letters>.
	derivedProject = regexp.MustCompile("^.+-[a-z]{28}$")
	workspaceKey   = regexp.MustCompile("<key>WorkspacePath</key>\\s*<string>([^<]*)</string>")
	xcodebuildProc = regexp.MustCompile("(^|[\\s/])xcodebuild(\\s|$)")
	swiftProc      = regexp.MustCompile("(^|[\\s/])(xcodebuild|swift|swift-build|swift-package|swift-test|swift-run)(\\s|$)")
	mountLine      = regexp.MustCompile("^\\S+ on (.+?) (?:\\(|type )")
)

// WorkspacePath reads the workspace an Xcode DerivedData info.plist records, or
// "" when it records none.
func WorkspacePath(plist string) string {
	m := workspaceKey.FindStringSubmatch(plist)
	if m == nil {
		return ""
	}
	return strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">").Replace(m[1])
}

func readWorkspace(dir string) string {
	plist := filepath.Join(dir, "info.plist")
	data, err := os.ReadFile(plist)
	if err != nil {
		return ""
	}
	if ws := WorkspacePath(string(data)); ws != "" {
		return ws
	}
	// A binary plist: let plutil read it.
	out, err := run(30*time.Second, "/", "plutil", "-extract", "WorkspacePath", "raw", "-o", "-", plist)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// RunCopyID returns the no-mistakes run id when p is inside a run copy under
// worktrees (<worktrees>/<repo>/<run>/...), else "".
func RunCopyID(worktrees, p string) string {
	if worktrees == "" || !under(p, worktrees) {
		return ""
	}
	rel, err := filepath.Rel(worktrees, p)
	if err != nil {
		return ""
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) < 2 {
		return ""
	}
	return parts[1]
}

// DerivedDataVerdict returns why a DerivedData project folder must stay, or ""
// when it is leftover: its workspace is gone, or is a no-mistakes run copy whose
// run has ended. runWhy is RunFinished's answer for the run copy, "" when the
// workspace is not one.
func DerivedDataVerdict(workspace string, workspaceExists, runCopy bool, runWhy string) string {
	switch {
	case workspace == "":
		return ""
	case !workspaceExists:
		return ""
	case runCopy && runWhy == "":
		return ""
	case runCopy:
		return "its no-mistakes run is still going: " + runWhy
	}
	return "its workspace still exists"
}

func (e *env) sweepDerivedData() {
	root := e.settings.DerivedDataDir
	var names []string
	for _, n := range entries(root) {
		if derivedProject.MatchString(n) {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return
	}
	live, err := liveProcessText()
	if err != nil {
		fmt.Fprintf(e.out, "skip derived data %s: %v\n", root, err)
		return
	}
	if xcodebuildProc.MatchString(live) {
		fmt.Fprintf(e.out, "skip derived data %s: xcodebuild is running\n", root)
		return
	}
	idle := time.Duration(e.settings.ScratchIdleMin) * time.Minute
	for _, name := range names {
		p := filepath.Join(root, name)
		why := ""
		ws := readWorkspace(p)
		switch {
		case e.keep.Blocks(p):
			why = "kept by keep list"
		case strings.Contains(live, p):
			why = "live session (a process uses it)"
		case time.Since(newest(p)) < idle:
			why = fmt.Sprintf("changed within %d min", int(idle.Minutes()))
		case ws != "" && volumeMounted(ws) != nil:
			why = "its volume is not mounted"
		default:
			runID := RunCopyID(e.settings.WorktreesDir, ws)
			runWhy := ""
			if runID != "" && exists(ws) {
				out, err := run(time.Minute, "/", "no-mistakes", "axi", "status", "--run", runID)
				runWhy = RunFinished(out, runID)
				if err != nil {
					runWhy = "no-mistakes could not confirm the run"
				}
			}
			why = DerivedDataVerdict(ws, exists(ws), runID != "", runWhy)
		}
		if why != "" {
			fmt.Fprintf(e.out, "skip derived data %s: %s\n", p, why)
			continue
		}
		e.drop("derived data", p, filepath.Join(e.settings.ArchiveDir, "videos", "derived-data", name))
	}
}

// ---- build folders left in the temp folder ----

func fileHas(p, sub string) bool {
	data, err := os.ReadFile(p)
	return err == nil && strings.Contains(string(data), sub)
}

// BuildFolderKind says what build output a folder in the temp folder holds, or
// "" when it is not recognisably build output.
func BuildFolderKind(dir string) string {
	has := func(rel string) bool { return exists(filepath.Join(dir, rel)) }
	switch {
	case strings.HasPrefix(filepath.Base(dir), "puppeteer_dev_chrome_profile-"):
		return "puppeteer profile"
	case has("Build/Products"), has("Build/Intermediates.noindex"), has("Index.noindex"), has("ModuleCache.noindex"), has("SourcePackages"):
		return "xcode"
	case has(".gradle"), has("build/intermediates"), has("build/outputs"), has("intermediates") && has("outputs"):
		return "gradle"
	case has(".rustc_info.json"), fileHas(filepath.Join(dir, "CACHEDIR.TAG"), "8a477f597d28d172789f06886806bc55") && (has("debug") || has("release")):
		return "cargo"
	}
	return ""
}

// mountPoints lists where filesystems are mounted, from mount(8).
func mountPoints() ([]string, error) {
	out, err := run(30*time.Second, "/", "mount")
	if err != nil {
		return nil, fmt.Errorf("mount failed: %w", err)
	}
	var mounts []string
	for _, line := range strings.Split(out, "\n") {
		if m := mountLine.FindStringSubmatch(line); m != nil {
			mounts = append(mounts, m[1])
		}
	}
	return mounts, nil
}

// TmpBuildVerdict returns why a build folder must stay, or "" when it is
// leftover: not a mount point or holding one, no process names it, nothing in it
// changed within idle, and the sweep is not running from it.
func TmpBuildVerdict(dir string, mounts []string, live string, lastChange time.Time, idle time.Duration, now time.Time, runningFrom ...string) string {
	for _, m := range mounts {
		if m == dir || under(m, dir) {
			return "a volume is mounted on it"
		}
	}
	return ScratchVerdict(dir, live, lastChange, idle, now, runningFrom...)
}

func (e *env) sweepTmpBuilds() {
	root := tmpRoot(e.settings.TmpRoot)
	type cand struct{ path, kind string }
	var cands []cand
	for _, n := range entries(root) {
		p := filepath.Join(root, n)
		if kind := BuildFolderKind(p); kind != "" {
			cands = append(cands, cand{p, kind})
		}
	}
	if len(cands) == 0 {
		return
	}
	live, err := liveProcessText()
	if err != nil {
		fmt.Fprintf(e.out, "skip temp build folders %s: %v\n", root, err)
		return
	}
	mounts, err := mountPoints()
	if err != nil {
		fmt.Fprintf(e.out, "skip temp build folders %s: %v\n", root, err)
		return
	}
	for i, m := range mounts {
		mounts[i] = resolved(m)
	}
	idle := time.Duration(e.settings.ScratchIdleMin) * time.Minute
	for _, c := range cands {
		why := ""
		if e.keep.Blocks(c.path) {
			why = "kept by keep list"
		} else if why = TmpBuildVerdict(resolved(c.path), mounts, live, time.Time{}, 0, time.Now(), e.cwd, e.root); why == "" {
			// The mount check passed, so reading the folder's age is safe.
			why = TmpBuildVerdict(c.path, nil, live, newest(c.path), idle, time.Now(), e.cwd, e.root)
		}
		if why != "" {
			fmt.Fprintf(e.out, "skip %s folder %s: %s\n", c.kind, c.path, why)
			continue
		}
		e.drop(c.kind+" folder", c.path, filepath.Join(e.settings.ArchiveDir, "videos", "tmp", filepath.Base(c.path)))
	}
}

// ---- disk images mounted under the temp folders ----

type mountedImage struct {
	Image  string
	Mounts []string
}

// ParseHdiutil reads "hdiutil info": each image's backing file and where its
// volumes are mounted.
func ParseHdiutil(out string) (images []mountedImage) {
	var cur *mountedImage
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "===="):
			cur = nil
		case strings.HasPrefix(line, "image-path"):
			if i := strings.Index(line, ":"); i >= 0 {
				images = append(images, mountedImage{Image: strings.TrimSpace(line[i+1:])})
				cur = &images[len(images)-1]
			}
		case cur != nil && strings.HasPrefix(line, "/dev/"):
			if f := strings.Split(line, "\t"); len(f) >= 3 && strings.HasPrefix(strings.TrimSpace(f[2]), "/") {
				cur.Mounts = append(cur.Mounts, strings.TrimSpace(f[2]))
			}
		}
	}
	return images
}

// openOnVolume reports why the files open on a volume cannot be ruled out.
func openOnVolume(mount string) string {
	out, err := run(time.Minute, "/", "lsof", "-nP", "-w", mount)
	if strings.TrimSpace(out) != "" {
		return "files are open on it"
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return "lsof could not check it"
	}
	return ""
}

func (e *env) sweepImages() {
	roots := []string{resolved(tmpRoot(e.settings.TmpRoot)), resolved(scratchRoot(e.settings.ScratchRoot))}
	inRoots := func(p string) bool {
		for _, r := range roots {
			if under(p, r) {
				return true
			}
		}
		return false
	}
	out, err := run(time.Minute, "/", "hdiutil", "info")
	if err != nil {
		fmt.Fprintf(e.out, "skip images: hdiutil info failed: %v\n", err)
		return
	}
	var cands []mountedImage
	for _, img := range ParseHdiutil(out) {
		for _, m := range img.Mounts {
			if inRoots(resolved(m)) {
				cands = append(cands, img)
				break
			}
		}
	}
	if len(cands) == 0 {
		return
	}
	live, err := liveProcessText()
	if err != nil {
		fmt.Fprintf(e.out, "skip images: %v\n", err)
		return
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].Mounts[0] < cands[j].Mounts[0] })
	idle := time.Duration(e.settings.ScratchIdleMin) * time.Minute
	scratch := roots[1]
	for _, img := range cands {
		size := diskBytes(img.Image)
		label := fmt.Sprintf("image %s image=%s size=%s", strings.Join(img.Mounts, ","), img.Image, human(size))
		why := ""
		for _, m := range img.Mounts {
			rm := resolved(m)
			session := rm
			if under(rm, scratch) && rm != scratch {
				rel, _ := filepath.Rel(scratch, rm)
				session = filepath.Join(scratch, strings.Split(rel, string(filepath.Separator))[0])
			}
			switch {
			case !inRoots(rm):
				why = "also mounted outside the temp folders"
			case e.keep.Blocks(m) || e.keep.Blocks(img.Image):
				why = "kept by keep list"
			case under(e.cwd, rm) || under(e.root, rm):
				why = "running from it"
			default:
				why = ScratchVerdict(session, live, newest(img.Image), idle, time.Now(), e.cwd, e.root)
				if why == "" {
					why = openOnVolume(m)
				}
			}
			if why != "" {
				break
			}
		}
		if why != "" {
			fmt.Fprintf(e.out, "skip %s: %s\n", label, why)
			continue
		}
		removable := inRoots(resolved(img.Image))
		if !e.yes {
			note := "the image stays: outside the temp folders"
			if removable {
				note = "then remove the image"
			}
			fmt.Fprintf(e.out, "would detach %s (%s)\n", label, note)
			if removable {
				e.freed += size
			}
			continue
		}
		if out, err := run(5*time.Minute, "/", "hdiutil", "detach", img.Mounts[0]); err != nil {
			lines := strings.Split(strings.TrimSpace(out), "\n")
			fmt.Fprintf(e.out, "skip %s: detach failed: %s\n", label, strings.TrimSpace(lines[len(lines)-1]))
			continue
		}
		for _, m := range img.Mounts[1:] {
			_, _ = run(5*time.Minute, "/", "hdiutil", "detach", m)
		}
		for _, m := range img.Mounts {
			_ = os.Remove(m) // an empty mount folder only
		}
		if !removable {
			fmt.Fprintf(e.out, "detached %s (the image stays: outside the temp folders)\n", label)
			continue
		}
		if err := os.RemoveAll(img.Image); err != nil {
			fmt.Fprintf(e.out, "detached %s but could not remove the image: %v\n", label, err)
			continue
		}
		fmt.Fprintf(e.out, "detached and removed %s\n", label)
		e.freed += size
	}
}
