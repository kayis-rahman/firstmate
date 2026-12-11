package killguard

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCheck(t *testing.T) {
	dir := t.TempDir()
	killScript := filepath.Join(dir, "cleanup.sh")
	if err := os.WriteFile(killScript, []byte("#!/bin/bash\necho tidy\nps -axo pid=,command= | grep -E 'x' | awk '{print $1}' | xargs kill\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	okScript := filepath.Join(dir, "ok.sh")
	if err := os.WriteFile(okScript, []byte("#!/bin/bash\nsleep 100 &\necho $! > pid\nkill $!\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	deny := []string{
		// the 2026-12-11 incident, verbatim shape
		"/bin/ps -axo pid=,command= | grep -E \"foo|^ *[0-9]+ claude\" | grep -v grep | awk '{print $1}' | xargs kill",
		"/bin/ps -ax | awk '{print $1}' | xargs kill",
		"/usr/bin/pgrep -f claude | xargs kill",
		"pkill -f claude",
		"killall node",
		"sudo pkill -9 claude",
		"env FOO=1 killall claude",
		"/usr/bin/pkill claude",
		"echo $(pkill -f x)",
		"kill $(pgrep -f claude)",
		"kill -9 $(pidof node)",
		"kill \x60pgrep -f claude\x60",
		"kill \"$(ps aux | grep claude | awk '{print $2}')\"",
		"pgrep -f claude | xargs kill",
		"pgrep -f claude | xargs -r kill -9",
		"pgrep -f claude | xargs -I{} kill {}",
		"ps aux | grep claude | awk '{print $2}' | xargs -n1 kill -TERM",
		"ps -ef | grep foo | xargs sh -c 'kill $0'",
		"pgrep foo | xargs pkill",
		"pids=$(pgrep -f claude); kill $pids",
		"export pids=$(pgrep -f claude)\nkill -9 $" + "{pids}",
		"for p in $(pgrep -f claude); do kill $p; done",
		"ps aux | grep claude | while read p rest; do kill $p; done",
		"bash -c 'pkill -f claude'",
		"sh -lc \"pgrep x | xargs kill\"",
		"timeout 5 pkill -f claude",
		"cat > /dev/null; pkill claude",
		"true && (pkill -f claude)",
		"bash " + killScript,
		"source " + killScript,
		killScript,
	}
	allow := []string{
		"kill 12345",
		"kill -9 12345",
		"kill -TERM 12345 12346",
		"kill %1",
		"kill $!",
		"kill \"$pid\"",
		"kill $(cat /tmp/app.pid)",
		"kill $(cat \"$STATE/ps.pid\")",
		"kill -0 $PID 2>/dev/null",
		"sleep 100 & echo $! > pid; kill $!",
		"cat pids.txt | xargs kill",
		"echo 123 | xargs kill",
		"echo pkill claude",
		"echo \"killall is banned\"",
		"git commit -m \"never use pkill or xargs kill\"",
		"grep -rn pkill docs/",
		"rg 'xargs kill' bin/",
		"ps aux | grep claude",
		"pgrep -f claude",
		"pgrep -f claude | wc -l",
		"ps -p 12345 -o command=",
		"for f in a b; do echo $f; done",
		"while read l; do echo $l; done < file",
		"pids=$(cat pidfile); kill $pids",
		"cat <<'EOF'\npkill -f claude\nEOF\n",
		"cat > x.sh <<EOF\nps | grep a | xargs kill\nEOF\nls",
		"# pkill claude",
		"ls -la",
		"bash -c 'echo hi'",
		"bash " + okScript,
		"bash /nonexistent/script.sh",
		"kill",
		"",
	}
	for _, c := range deny {
		if !Check(c, dir) {
			t.Errorf("should deny: %q", c)
		}
	}
	for _, c := range allow {
		if Check(c, dir) {
			t.Errorf("should allow: %q", c)
		}
	}
}

func TestRelativeScriptUsesCwd(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "t.sh"), []byte("pkill -f claude\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !Check("bash t.sh", dir) {
		t.Error("relative script in cwd should be scanned")
	}
	if !Check("./t.sh", dir) {
		t.Error("./script in cwd should be scanned")
	}
	if Check("bash t.sh", t.TempDir()) {
		t.Error("script absent from cwd must not match")
	}
}
