// Package frontdeskgate accepts only an explicit primary front-desk steer.
package frontdeskgate

import (
	"io"
	"strings"
)

// header reads the first line one byte at a time, leaving the rest of the
// stream unread. A NUL byte ends the header, as it does for macOS bash's read.
func header(r io.Reader) string {
	var line strings.Builder
	b := make([]byte, 1)
	for {
		n, err := r.Read(b)
		if n == 1 {
			if b[0] == '\n' {
				break
			}
			line.WriteByte(b[0])
		}
		if err != nil {
			break
		}
	}
	h, _, _ := strings.Cut(line.String(), "\x00")
	return h
}

// Delegated reports whether the first line of r starts with the delegation
// marker.
func Delegated(r io.Reader) bool {
	h := header(r)
	return h == "Front desk request" ||
		strings.HasPrefix(h, "Front desk request:") ||
		strings.HasPrefix(h, "Front desk request ")
}
