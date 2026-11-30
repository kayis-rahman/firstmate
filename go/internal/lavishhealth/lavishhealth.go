// Package lavishhealth is the read-only Lavish server health report.
package lavishhealth

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// output returns a command's stdout without trailing newlines; a failed or
// absent command contributes whatever it printed.
func output(stderr io.Writer, name string, args ...string) string {
	cmd := exec.Command(name, args...)
	cmd.Stderr = stderr
	out, _ := cmd.Output()
	return strings.TrimRight(string(out), "\n")
}

func lanAddress(stderr io.Writer) string {
	iface := ""
	for _, line := range strings.Split(output(nil, "route", "-n", "get", "default"), "\n") {
		if strings.Contains(line, "interface:") {
			iface = ""
			if f := strings.Fields(line); len(f) > 1 {
				iface = f[1]
			}
		}
	}
	if iface == "" {
		return ""
	}
	lines := strings.Split(output(stderr, "ipconfig", "getifaddr", iface), "\n")
	return lines[len(lines)-1]
}

// shutdownsSince counts shutdown requests stamped at or after since.
func shutdownsSince(log io.Reader, since string) int {
	n := 0
	r := bufio.NewReader(log)
	for {
		line, err := r.ReadString('\n')
		if strings.Contains(line, "shutting down: shutdown-request") {
			if f := strings.Fields(line); len(f) > 0 && f[0] >= since {
				n++
			}
		}
		if err != nil {
			return n
		}
	}
}

// Run reports on the server at port with server log path logPath and returns 0
// when healthy, 1 otherwise.
func Run(port, logPath string, now time.Time, stdout, stderr io.Writer) int {
	lan := lanAddress(stderr)
	var problems []string
	if exec.Command("curl", "--max-time", "2", "-fsS", "http://127.0.0.1:"+port+"/").Run() != nil {
		problems = append(problems, "Lavish does not answer on loopback port "+port)
	}
	if lan != "" {
		pid, _, _ := strings.Cut(output(nil, "lsof", "-t", "-nP", "-iTCP@"+lan+":"+port, "-sTCP:LISTEN"), "\n")
		if pid == "" {
			problems = append(problems, "no listener bound to current LAN address "+lan+":"+port)
		} else if !strings.Contains(output(nil, "ps", "-p", pid, "-o", "args="), "lavish-axi") {
			problems = append(problems, fmt.Sprintf("another process holds LAN port %s:%s (pid %s)", lan, port, pid))
		}
	}
	if log, err := os.Open(logPath); err == nil {
		defer log.Close()
		if n := shutdownsSince(log, now.UTC().Add(-time.Hour).Format("2006-01-02T15:04:05")); n >= 3 {
			problems = append(problems, fmt.Sprintf("%d Lavish shutdown requests logged in the last hour", n))
		}
	} else {
		problems = append(problems, "Lavish server log is unavailable: "+logPath)
	}
	if len(problems) == 0 {
		fmt.Fprintln(stdout, "Lavish server health: OK")
		return 0
	}
	for _, p := range problems {
		fmt.Fprintf(stdout, "Lavish server problem: %s\n", p)
	}
	if lan == "" {
		lan = "<LAN-IP>"
	}
	fmt.Fprintf(stdout, "Remedy: restart bound to current LAN address %[1]s with LAVISH_AXI_HOST=%[1]s LAVISH_AXI_LINK_HOST=%[1]s LAVISH_AXI_ALLOWED_HOSTS=%[1]s.\n", lan)
	return 1
}
