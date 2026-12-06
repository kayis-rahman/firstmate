package hygiene

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// defaultOldSlotDays is how long a slot must sit unchanged before the sweep
	// treats its unlanded work as abandoned and preserves it on the archive drive.
	defaultOldSlotDays = 3
	// archiveFloorGB is the free space the archive volume must keep after a
	// preservation; a larger configured threshold for that mount wins.
	archiveFloorGB int64 = 10
)

// oldSlotKind reports whether treehouse's own tag is one this sweep may clear
// once the slot is old: only work that is unmerged or dirty. Leased, in-use and
// unverified slots stay as they are.
func oldSlotKind(why string) bool { return why == "unmerged" || why == "dirty" }

// lastChange is the latest change in a slot: its working files plus the git
// bookkeeping that moves when someone commits, checks out or stages (the .git
// folder itself is skipped because objects and packs are rewritten by gc). It
// stops as soon as it finds a change newer than cutoff, since that settles it.
func lastChange(path string, cutoff time.Time) (t time.Time) {
	note := func(info fs.FileInfo) bool {
		if info.ModTime().After(t) {
			t = info.ModTime()
		}
		return t.After(cutoff)
	}
	if gitDir, err := run(time.Minute, path, "git", "rev-parse", "--absolute-git-dir"); err == nil {
		gitDir = strings.TrimSpace(gitDir)
		for _, f := range []string{"HEAD", "index", filepath.Join("logs", "HEAD")} {
			if info, err := os.Lstat(filepath.Join(gitDir, f)); err == nil && note(info) {
				return t
			}
		}
	}
	_ = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Name() == ".git" && p != path {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if info, err := d.Info(); err == nil && note(info) {
			return fs.SkipAll
		}
		return nil
	})
	return t
}

// slotInUse reports whether any process has its working folder inside the slot.
func (e *env) slotInUse(path string) (bool, error) {
	if e.cwds == nil {
		out, err := run(time.Minute, "/", "lsof", "-nP", "-w", "-d", "cwd", "-Fn")
		if err != nil && out == "" {
			return true, fmt.Errorf("lsof could not check it")
		}
		e.cwds = []string{}
		for _, l := range strings.Split(out, "\n") {
			if p, ok := strings.CutPrefix(l, "n"); ok && filepath.IsAbs(p) {
				e.cwds = append(e.cwds, p)
			}
		}
	}
	for _, s := range spellings(path) {
		for _, c := range e.cwds {
			if under(c, s) {
				return true, nil
			}
		}
	}
	return false, nil
}

// archiveFloor is the free space the archive volume must keep.
func (e *env) archiveFloor() int64 {
	if e.floorBytes != 0 {
		return e.floorBytes
	}
	floor, best := archiveFloorGB, -1
	for _, t := range e.thresholds {
		if under(e.settings.ArchiveDir, t.Mount) && len(t.Mount) > best {
			best = len(t.Mount)
			floor = max(archiveFloorGB, t.GB)
		}
	}
	return floor * gb
}

// archiveRoom refuses when writing need more bytes would leave the archive
// volume below its floor, or when its free space cannot be read.
func (e *env) archiveRoom(need int64) error {
	dir := e.settings.ArchiveDir
	for !exists(dir) && dir != filepath.Dir(dir) {
		dir = filepath.Dir(dir)
	}
	free, ok := freeBytes(dir)
	if !ok {
		return fmt.Errorf("archive free space is unreadable")
	}
	if free-need < e.archiveFloor() {
		return fmt.Errorf("archive would drop below %s free (%s free, %s needed)", human(e.archiveFloor()), human(free), human(need))
	}
	return nil
}

// oldSlotCheck decides whether an unlanded slot is old and safe to preserve and
// remove. It returns "" when it is, else why it stays. It writes nothing.
func (e *env) oldSlotCheck(s slot) (idle time.Duration, reason string) {
	if e.oldDays <= 0 {
		return 0, "old-slot cleanup is off"
	}
	if s.lease != "" {
		return 0, "leased"
	}
	if busy, err := e.slotInUse(s.path); busy || err != nil {
		if err != nil {
			return 0, err.Error()
		}
		return 0, "a process runs in it"
	}
	window := time.Duration(e.oldDays) * 24 * time.Hour
	last := lastChange(s.path, time.Now().Add(-window))
	if last.IsZero() {
		return 0, "cannot read its age"
	}
	idle = time.Since(last)
	if idle < window {
		return idle, fmt.Sprintf("changed %s ago, under %dd", idleText(idle), e.oldDays)
	}
	if e.settings.ArchiveDir == "" {
		return idle, "no archive folder is configured"
	}
	if err := volumeMounted(e.settings.ArchiveDir); err != nil {
		return idle, err.Error()
	}
	if err := e.archiveRoom(0); err != nil {
		return idle, err.Error()
	}
	return idle, ""
}

func idleText(d time.Duration) string {
	if d >= 48*time.Hour {
		return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
	}
	return fmt.Sprintf("%dh", int(d/time.Hour))
}

// uncommitted lists the slot's modified, staged and untracked files (never
// ignored ones) and leaves out untracked videos, which move to the archive by
// the existing video rule.
func uncommitted(path string) (files []string, err error) {
	out, err := run(2*time.Minute, path, "git", "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	parts := strings.Split(out, "\x00")
	for i := 0; i < len(parts); i++ {
		p := parts[i]
		if len(p) < 4 {
			continue
		}
		xy, rel := p[:2], p[3:]
		if xy[0] == 'R' || xy[0] == 'C' || xy[1] == 'R' || xy[1] == 'C' {
			i++ // the next entry is the original name
		}
		if xy == "??" && isVideo(rel) {
			continue
		}
		if info, err := os.Lstat(filepath.Join(path, rel)); err == nil && !info.IsDir() {
			files = append(files, rel)
		}
	}
	return files, nil
}

// preserveSlot writes everything a slot holds that is not on a remote into a new
// folder on the archive drive and verifies it before returning: a git bundle of
// every commit not reachable from a remote ref, the tracked diff, and a tar of
// the uncommitted and untracked files. Nothing is left behind on failure.
func (e *env) preserveSlot(s slot) (dest, branch string, err error) {
	final := filepath.Join(e.settings.ArchiveDir, "treehouse-slots", s.pool, s.name+"-"+time.Now().Format("20060102-150405"))
	dest = final + ".partial"
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dest)
		}
	}()
	files, err := uncommitted(s.path)
	if err != nil {
		return "", "", fmt.Errorf("could not list uncommitted files: %w", err)
	}
	var need int64
	for _, f := range files {
		if info, err := os.Lstat(filepath.Join(s.path, f)); err == nil {
			need += info.Size()
		}
	}
	if err = e.archiveRoom(need); err != nil {
		return "", "", err
	}
	if err = archiveReady(e.settings.ArchiveDir); err != nil {
		return "", "", err
	}
	if err = os.MkdirAll(dest, 0o755); err != nil {
		return "", "", err
	}
	branch = "(detached)"
	if b, berr := run(time.Minute, s.path, "git", "symbolic-ref", "--short", "-q", "HEAD"); berr == nil && strings.TrimSpace(b) != "" {
		branch = strings.TrimSpace(b)
	}
	head, _ := run(time.Minute, s.path, "git", "rev-parse", "HEAD")
	notes := []string{"pool=" + s.pool, "slot=" + s.name, "path=" + s.path, "branch=" + branch, "head=" + strings.TrimSpace(head), "archived=" + time.Now().Format(time.RFC3339)}

	// Commits not on any remote. Zero means nothing is unlanded in history.
	ahead, err := run(2*time.Minute, s.path, "git", "rev-list", "--count", "HEAD", "--branches", "--not", "--remotes")
	if err != nil {
		return "", "", fmt.Errorf("could not count unlanded commits: %w", err)
	}
	if strings.TrimSpace(ahead) != "0" {
		bundle := filepath.Join(dest, "unlanded.bundle")
		if out, berr := run(10*time.Minute, s.path, "git", "bundle", "create", bundle, "HEAD", "--branches", "--not", "--remotes"); berr != nil {
			return "", "", fmt.Errorf("git bundle failed: %s", lastLine(out))
		}
		if out, berr := run(5*time.Minute, s.path, "git", "bundle", "verify", bundle); berr != nil {
			return "", "", fmt.Errorf("git bundle did not verify: %s", lastLine(out))
		}
		notes = append(notes, "bundle=unlanded.bundle commits="+strings.TrimSpace(ahead))
	}
	if patch, perr := run(5*time.Minute, s.path, "git", "diff", "HEAD", "--binary"); perr == nil && patch != "" {
		if err = os.WriteFile(filepath.Join(dest, "tracked.patch"), []byte(patch), 0o644); err != nil {
			return "", "", err
		}
		notes = append(notes, "patch=tracked.patch")
	}
	if len(files) > 0 {
		if err = writeSlotTar(filepath.Join(dest, "uncommitted.tar.gz"), s.path, files); err != nil {
			return "", "", err
		}
		if err = verifySlotTar(filepath.Join(dest, "uncommitted.tar.gz"), s.path, files); err != nil {
			return "", "", fmt.Errorf("tar did not verify: %w", err)
		}
		notes = append(notes, fmt.Sprintf("tar=uncommitted.tar.gz files=%d", len(files)))
	}
	if err = e.archiveRoom(0); err != nil {
		return "", "", err
	}
	if err = os.WriteFile(filepath.Join(dest, "manifest.txt"), []byte(strings.Join(notes, "\n")+"\n"), 0o644); err != nil {
		return "", "", err
	}
	if err = os.Rename(dest, final); err != nil {
		return "", "", err
	}
	return final, branch, nil
}

func lastLine(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

func writeSlotTar(tarPath, root string, files []string) error {
	f, err := os.Create(tarPath)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, rel := range files {
		if err = addTarEntry(tw, root, rel); err != nil {
			break
		}
	}
	for _, closeIt := range []func() error{tw.Close, gz.Close, f.Close} {
		if cerr := closeIt(); err == nil {
			err = cerr
		}
	}
	return err
}

func addTarEntry(tw *tar.Writer, root, rel string) error {
	full := filepath.Join(root, rel)
	info, err := os.Lstat(full)
	if err != nil {
		return err
	}
	link := ""
	if info.Mode()&fs.ModeSymlink != 0 {
		if link, err = os.Readlink(full); err != nil {
			return err
		}
	}
	hdr, err := tar.FileInfoHeader(info, link)
	if err != nil {
		return err
	}
	hdr.Name = filepath.ToSlash(rel)
	if err = tw.WriteHeader(hdr); err != nil {
		return err
	}
	if hdr.Typeflag != tar.TypeReg {
		return nil
	}
	src, err := os.Open(full)
	if err != nil {
		return err
	}
	defer src.Close()
	_, err = io.Copy(tw, src)
	return err
}

// verifyTar reads the tar back and checks it holds exactly the listed files with
// the content they have on disk.
func verifySlotTar(tarPath, root string, files []string) error {
	f, err := os.Open(tarPath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	want := map[string]bool{}
	for _, rel := range files {
		want[filepath.ToSlash(rel)] = true
	}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if !want[hdr.Name] {
			return fmt.Errorf("unexpected entry %s", hdr.Name)
		}
		delete(want, hdr.Name)
		full := filepath.Join(root, filepath.FromSlash(hdr.Name))
		if hdr.Typeflag == tar.TypeSymlink {
			if got, err := os.Readlink(full); err != nil || got != hdr.Linkname {
				return fmt.Errorf("link %s differs", hdr.Name)
			}
			continue
		}
		in := sha256.New()
		if _, err := io.Copy(in, tr); err != nil {
			return err
		}
		src, err := os.Open(full)
		if err != nil {
			return err
		}
		out := sha256.New()
		_, err = io.Copy(out, src)
		src.Close()
		if err != nil || string(in.Sum(nil)) != string(out.Sum(nil)) {
			return fmt.Errorf("content of %s differs", hdr.Name)
		}
	}
	if len(want) > 0 {
		return fmt.Errorf("%d file(s) missing from the tar", len(want))
	}
	return nil
}
