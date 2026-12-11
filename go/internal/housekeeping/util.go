package housekeeping

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// cksumTable is the CRC table of POSIX cksum (polynomial 0x04C11DB7, MSB first).
var cksumTable = func() (t [256]uint32) {
	for i := range t {
		c := uint32(i) << 24
		for j := 0; j < 8; j++ {
			if c&0x80000000 != 0 {
				c = c<<1 ^ 0x04C11DB7
			} else {
				c <<= 1
			}
		}
		t[i] = c
	}
	return
}()

// cksum is the first field of cksum(1): the POSIX CRC of the bytes and their length.
func cksum(s string) uint32 {
	var crc uint32
	for i := 0; i < len(s); i++ {
		crc = crc<<8 ^ cksumTable[byte(crc>>24)^s[i]]
	}
	for n := uint64(len(s)); n != 0; n >>= 8 {
		crc = crc<<8 ^ cksumTable[byte(crc>>24)^byte(n)]
	}
	return ^crc
}

func itemID(s string) string { return strconv.FormatUint(uint64(cksum(s)), 10) }

// glob expands a pattern whose wildcards are the shell's * in a non-hidden
// name, returning matches in byte order like bash does under LC_ALL=C.
func glob(pattern string) []string {
	segs := strings.Split(pattern, "/")
	cur := []string{""}
	if strings.HasPrefix(pattern, "/") {
		cur = []string{"/"}
		segs = segs[1:]
	}
	for _, seg := range segs {
		var next []string
		for _, base := range cur {
			if !strings.Contains(seg, "*") {
				next = append(next, joinPath(base, seg))
				continue
			}
			dir := base
			if dir == "" {
				dir = "."
			}
			ents, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			var names []string
			for _, e := range ents {
				n := e.Name()
				if strings.HasPrefix(n, ".") && !strings.HasPrefix(seg, ".") {
					continue
				}
				if wildMatch(seg, n) {
					names = append(names, n)
				}
			}
			sort.Strings(names)
			for _, n := range names {
				next = append(next, joinPath(base, n))
			}
		}
		cur = next
	}
	return cur
}

func joinPath(base, name string) string {
	switch base {
	case "":
		return name
	case "/":
		return "/" + name
	}
	return base + "/" + name
}

// wildMatch matches name against a pattern that only uses * as a wildcard.
func wildMatch(pat, name string) bool {
	parts := strings.Split(pat, "*")
	if len(parts) == 1 {
		return pat == name
	}
	if !strings.HasPrefix(name, parts[0]) {
		return false
	}
	name = name[len(parts[0]):]
	last := parts[len(parts)-1]
	for _, p := range parts[1 : len(parts)-1] {
		i := strings.Index(name, p)
		if i < 0 {
			return false
		}
		name = name[i+len(p):]
	}
	return strings.HasSuffix(name, last) && len(name) >= len(last)
}

// exists is the shell's [ -e path ].
func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func isDir(p string) bool { fi, err := os.Stat(p); return err == nil && fi.IsDir() }

func isFile(p string) bool { fi, err := os.Stat(p); return err == nil && fi.Mode().IsRegular() }

func isLink(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.Mode()&os.ModeSymlink != 0
}

// olderThanDays is find PATH -prune -mtime +N: the path's own mtime, whole days
// (rounded down) strictly greater than N.
func olderThanDays(p string, days int64, now time.Time) bool {
	fi, err := os.Lstat(p)
	if err != nil {
		return false
	}
	return int64(now.Sub(fi.ModTime())/time.Second)/86400 > days
}

// lookPath is command -v for an external tool.
func lookPath(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// output runs a command and returns its standard output, with the exit status
// (-1 when it could not start).
func output(stdin *os.File, name string, args ...string) (string, int) {
	cmd := exec.Command(name, args...)
	cmd.Stdin = stdin
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return out.String(), exitCode(err)
}

// combined runs a command with standard error merged into standard output.
func combined(name string, args ...string) (string, int) {
	cmd := exec.Command(name, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return out.String(), exitCode(err)
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	if ee, ok := err.(*exec.ExitError); ok {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal())
		}
		return ee.ExitCode()
	}
	return 127
}

// trimNL is $(...): trailing newlines are dropped.
func trimNL(s string) string { return strings.TrimRight(s, "\n") }

// lines splits text the way a read loop sees it: a final newline ends the last
// line rather than starting another.
func lines(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, "\n")
	if parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

func hasLine(text, want string) bool {
	for _, l := range lines(text) {
		if l == want {
			return true
		}
	}
	return false
}

func absDir(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}
