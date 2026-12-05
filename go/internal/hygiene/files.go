package hygiene

import (
	"archive/tar"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
)

var videoExt = map[string]bool{
	".mp4": true, ".mov": true, ".m4v": true, ".webm": true, ".mkv": true, ".avi": true,
	".mpg": true, ".mpeg": true, ".wmv": true, ".flv": true, ".3gp": true, ".m2ts": true, ".mts": true,
}

func isVideo(name string) bool { return videoExt[strings.ToLower(filepath.Ext(name))] }

// diskBytes is the space a tree occupies, as du counts it.
func diskBytes(root string) (n int64) {
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if info, err := d.Info(); err == nil {
			if st, ok := info.Sys().(*syscall.Stat_t); ok {
				n += int64(st.Blocks) * 512
			}
		}
		return nil
	})
	return n
}

// videos lists the video files in a tree. A walk error is returned, because an
// unread folder might hold one.
func videos(root string) (out []string, err error) {
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && isVideo(d.Name()) {
			out = append(out, p)
		}
		return nil
	})
	return out, err
}

// archiveReady refuses an archive whose volume is not mounted, so nothing is
// ever "archived" into a stray folder on the internal disk.
func archiveReady(dir string) error {
	if err := volumeMounted(dir); err != nil {
		return err
	}
	if info, err := os.Stat(filepath.Dir(dir)); err != nil || !info.IsDir() {
		return fmt.Errorf("archive parent %s is missing", filepath.Dir(dir))
	}
	return os.MkdirAll(dir, 0o755)
}

// volumeMounted refuses a path under /Volumes whose volume is not mounted.
func volumeMounted(p string) error {
	if parts := strings.SplitN(p, "/", 4); len(parts) >= 3 && parts[1] == "Volumes" {
		var vol, root syscall.Stat_t
		if syscall.Stat("/Volumes/"+parts[2], &vol) != nil || syscall.Stat("/Volumes", &root) != nil || vol.Dev == root.Dev {
			return fmt.Errorf("archive volume /Volumes/%s is not mounted", parts[2])
		}
	}
	return nil
}

func hashFile(p string) ([32]byte, error) {
	var sum [32]byte
	f, err := os.Open(p)
	if err != nil {
		return sum, err
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	copy(sum[:], h.Sum(nil))
	return sum, err
}

// freeName returns base+ext, or base-N+ext, whichever does not exist yet.
func freeName(base, ext string) string {
	p := base + ext
	for n := 2; exists(p); n++ {
		p = fmt.Sprintf("%s-%d%s", base, n, ext)
	}
	return p
}

// moveFile moves src to dst (made unique), verifying a cross-volume copy before
// the original goes away.
func moveFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	ext := filepath.Ext(dst)
	dst = freeName(strings.TrimSuffix(dst, ext), ext)
	err := os.Rename(src, dst)
	if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		link, err := os.Readlink(src)
		if err != nil {
			return err
		}
		if err := os.Symlink(link, dst); err != nil {
			return err
		}
		return os.Remove(src)
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(out, h), in)
	err = errors.Join(err, out.Sync(), out.Close())
	if err == nil {
		var got [32]byte
		if got, err = hashFile(dst); err == nil && string(got[:]) != string(h.Sum(nil)) {
			err = fmt.Errorf("copy of %s does not match", src)
		}
	}
	if err != nil {
		_ = os.Remove(dst)
		return err
	}
	_ = os.Chtimes(dst, info.ModTime(), info.ModTime())
	return os.Remove(src)
}

// removeTree deletes a rebuildable or expired tree. Videos inside are first
// moved to videoDir inside the archive; if that fails the tree stays.
func removeTree(root, archive, videoDir string) error {
	found, err := videos(root)
	if err != nil {
		// Go module caches are read-only but still readable, so an unreadable
		// folder is unexpected.
		return fmt.Errorf("cannot read it all: %w", err)
	}
	if len(found) > 0 {
		if err := archiveReady(archive); err != nil {
			return fmt.Errorf("holds video and %w", err)
		}
		for _, v := range found {
			rel, err := filepath.Rel(root, v)
			if err != nil {
				return err
			}
			if err := moveFile(v, filepath.Join(videoDir, rel)); err != nil {
				return fmt.Errorf("could not move video %s: %w", v, err)
			}
		}
	}
	// Go module caches are written read-only.
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			if info, err := d.Info(); err == nil && info.Mode().Perm()&0o700 != 0o700 {
				_ = os.Chmod(p, info.Mode().Perm()|0o700)
			}
		}
		return nil
	})
	return os.RemoveAll(root)
}

// packEntry is one thing a finished task's data folder gives to the tar.
type packEntry struct {
	rel  string
	info fs.FileInfo
	link string
	sum  [32]byte
}

// packPlan splits a data folder into tar entries and videos. Top-level .md
// files and kept paths stay where they are.
func packPlan(dir string, keep KeepList) (entries []packEntry, vids []string, err error) {
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == dir {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		if keep.Covers(p) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		mode := info.Mode()
		switch {
		case !mode.IsRegular() && !mode.IsDir() && mode&fs.ModeSymlink == 0:
			return fmt.Errorf("%s is not a file, folder, or link", rel)
		case rel == d.Name() && mode.IsRegular() && strings.EqualFold(filepath.Ext(rel), ".md"):
		case !mode.IsDir() && isVideo(d.Name()):
			vids = append(vids, rel)
		default:
			e := packEntry{rel: filepath.ToSlash(rel), info: info}
			if mode&fs.ModeSymlink != 0 {
				if e.link, err = os.Readlink(p); err != nil {
					return err
				}
			}
			entries = append(entries, e)
		}
		return nil
	})
	return entries, vids, err
}

// hasContent reports a packable file or link; empty folders alone are not
// worth a tar.
func hasContent(entries []packEntry) bool {
	for _, e := range entries {
		if !e.info.IsDir() {
			return true
		}
	}
	return false
}

func writeTar(path, dir string, entries []packEntry) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	w := tar.NewWriter(f)
	for i := range entries {
		e := &entries[i]
		h, err := tar.FileInfoHeader(e.info, e.link)
		if err != nil {
			return err
		}
		h.Name, h.Format = e.rel, tar.FormatPAX
		if e.info.IsDir() {
			h.Name += "/"
		}
		if err := w.WriteHeader(h); err != nil {
			return err
		}
		if !e.info.Mode().IsRegular() {
			continue
		}
		in, err := os.Open(filepath.Join(dir, filepath.FromSlash(e.rel)))
		if err != nil {
			return err
		}
		sum := sha256.New()
		_, err = io.Copy(io.MultiWriter(w, sum), in)
		in.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", e.rel, err)
		}
		copy(e.sum[:], sum.Sum(nil))
	}
	return errors.Join(w.Close(), f.Sync(), f.Close())
}

// verifyTar reads the tar back and requires every entry with its content.
func verifyTar(path string, entries []packEntry) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	want := map[string]packEntry{}
	for _, e := range entries {
		want[e.rel] = e
	}
	r := tar.NewReader(f)
	for {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := strings.TrimSuffix(h.Name, "/")
		e, ok := want[name]
		if !ok {
			return fmt.Errorf("unexpected entry %s", name)
		}
		if e.info.Mode().IsRegular() {
			sum := sha256.New()
			if _, err := io.Copy(sum, r); err != nil {
				return err
			}
			if string(sum.Sum(nil)) != string(e.sum[:]) {
				return fmt.Errorf("content mismatch for %s", name)
			}
		} else if h.Linkname != e.link {
			return fmt.Errorf("link mismatch for %s", name)
		}
		delete(want, name)
	}
	if len(want) > 0 {
		return fmt.Errorf("%d entries missing from the archive", len(want))
	}
	return nil
}

// removePacked removes only what was packed and has not changed since. Folders
// go deepest first and only when empty.
func removePacked(dir string, entries []packEntry) (freed int64, left int) {
	sort.Slice(entries, func(i, j int) bool { return entries[i].rel > entries[j].rel })
	for _, e := range entries {
		p := filepath.Join(dir, filepath.FromSlash(e.rel))
		now, err := os.Lstat(p)
		if err != nil {
			continue
		}
		size := int64(0)
		if st, ok := now.Sys().(*syscall.Stat_t); ok {
			size = int64(st.Blocks) * 512
		}
		parent := filepath.Dir(p)
		if info, err := os.Stat(parent); err == nil && info.Mode().Perm()&0o200 == 0 {
			_ = os.Chmod(parent, info.Mode().Perm()|0o700)
		}
		if e.info.IsDir() {
			if os.Remove(p) == nil {
				freed += size
			}
			continue
		}
		if now.Size() != e.info.Size() || !now.ModTime().Equal(e.info.ModTime()) {
			left++
			continue
		}
		if os.Remove(p) == nil {
			freed += size
		} else {
			left++
		}
	}
	return freed, left
}
