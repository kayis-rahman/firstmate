package hygiene

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	gradleDaemonCmd = "/Library/Java/bin/java -Xmx2g -cp /g/launcher.jar " + gradleDaemonClass + " 8.7"
	kotlinDaemonCmd = "/Library/Java/bin/java -cp /k/kotlin-compiler.jar " + kotlinDaemonClass + " --daemon"
)

func TestClassifyGradle(t *testing.T) {
	procs := []psProc{
		{pid: 1, cmd: gradleDaemonCmd},
		{pid: 2, cmd: kotlinDaemonCmd},
		{pid: 3, cmd: "/java -cp gradle-wrapper.jar org.gradle.wrapper.GradleWrapperMain assembleDebug"},
		{pid: 4, cmd: "/opt/gradle/bin/gradle --stop"},
		{pid: 5, cmd: "claude --prompt gradle assemble"},
		{pid: 6, cmd: "/p/gradlew test"},
	}
	g := ClassifyGradle(procs)
	pids := func(ps []psProc) (out []int) {
		for _, p := range ps {
			out = append(out, p.pid)
		}
		return out
	}
	if !reflect.DeepEqual(pids(g.daemons), []int{1}) || !reflect.DeepEqual(pids(g.kotlin), []int{2}) || !reflect.DeepEqual(pids(g.clients), []int{3, 4, 6}) {
		t.Fatalf("got %+v", g)
	}
	if GradleDaemonVersion(gradleDaemonCmd) != "8.7" || GradleDaemonVersion("java -jar x") != "" {
		t.Error("daemon version")
	}
}

func TestDaemonIdleFor(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	min := func(n int) int64 { return now.Add(-time.Duration(n) * time.Minute).Unix() }
	start := func(ageMin int) int64 { return min(ageMin) }
	p := func(pid int, cpu string) psProc { return psProc{pid: pid, age: 5 * time.Hour, cpu: cpu} }
	mark := func(pid int, rs ...cpuReading) idleMark { return idleMark{pid, start(300), rs} }
	prev := []idleMark{
		mark(1, cpuReading{min(40), "0:10.00"}), // same CPU for 40 minutes
		mark(2, cpuReading{min(40), "1:00.00"}), // grows 30s over 40 minutes
		mark(3, cpuReading{min(5), "0:01.00"}),  // no reading 30 minutes old
		mark(6, cpuReading{min(40), "2:00.00"}), // 0.2s of noise in 40 minutes
		mark(7, cpuReading{min(600), "10:00.00"}, cpuReading{min(35), "10:30.00"}, cpuReading{min(1), "10:30.00"}), // idle for hours, then a 3 minute burst just now
		mark(8, cpuReading{min(600), "10:00.00"}, cpuReading{min(35), "10:30.00"}, cpuReading{min(1), "10:30.00"}), // idle for hours, still idle
		mark(9, cpuReading{min(1440), "10:00.00"}), // last sweep a day ago, build finished a minute ago
	}
	idle, marks := DaemonIdleFor(prev, []psProc{
		p(1, "0:10.00"), p(2, "1:30.00"), p(3, "0:01.00"), p(5, "0:02.00"), p(6, "2:00.20"),
		p(7, "13:30.00"), p(8, "10:30.50"), p(9, "20:00.00"),
	}, now)
	want := map[int]time.Duration{1: 40 * time.Minute, 2: 0, 3: 0, 5: 0, 6: 40 * time.Minute, 7: 0, 8: 35 * time.Minute, 9: 0}
	for pid, d := range want {
		if idle[pid] != d {
			t.Errorf("pid %d idle for %s, want %s", pid, idle[pid], d)
		}
	}
	if len(marks) != 8 {
		t.Errorf("marks %+v: only the processes read now are kept", marks)
	}
	for _, m := range marks {
		if m.PID == 8 && len(m.Readings) != 3 {
			t.Errorf("pid 8 readings %+v: the 10 hour old one goes, the judging one and the new one stay", m.Readings)
		}
	}
}

// gradleTable writes a process table with a Gradle daemon (100), a Kotlin daemon
// (200) and an unrelated process, all of the given age; gradleCPU is the Gradle
// daemon's CPU time.
func gradleTable(t *testing.T, age, gradleCPU, extra string) string {
	t.Helper()
	row := func(pid int, cpu, cmd string) string {
		return "  " + strconv.Itoa(pid) + "     1   " + age + " " + cpu + " " + cmd + "\n"
	}
	return fakeTools(t, row(100, gradleCPU, gradleDaemonCmd)+row(200, "0:20.00", kotlinDaemonCmd)+row(300, "0:01.00", "bash")+extra, "", "bash\n", "")
}

// sweepsApart runs a first sweep reading, then moves the clock 31 minutes on and
// lays out the second table; the daemons are 31 minutes older and unchanged
// unless gradleCPU moved.
func sweepsApart(t *testing.T, e *env, extra, gradleCPU string) string {
	t.Helper()
	old := clockNow
	t.Cleanup(func() { clockNow = old })
	base := time.Now()
	clockNow = func() time.Time { return base }
	e.state = t.TempDir()
	gradleTable(t, "03:00:00", "0:30.00", "")
	if _, _, err := e.gradleReading(); err != nil {
		t.Fatal(err)
	}
	clockNow = func() time.Time { return base.Add(31 * time.Minute) }
	return gradleTable(t, "03:31:00", gradleCPU, extra)
}

// stopStub installs a gradle 8.7 distribution whose --stop records itself in a marker file.
func stopStub(t *testing.T, e *env) (marker string) {
	t.Helper()
	marker = filepath.Join(e.userHome, "stopped")
	bin := filepath.Join(e.userHome, ".gradle", "wrapper", "dists", "gradle-8.7-bin", "h", "gradle-8.7", "bin", "gradle")
	put(t, bin, "#!/bin/sh\n[ \"$1\" = --stop ] && echo stop >> '"+marker+"'\n")
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	return marker
}

func TestSweepGradleDaemonsStopsIdleOnes(t *testing.T) {
	e, out := testEnv(t, true)
	sweepsApart(t, e, "", "0:30.00")
	marker := stopStub(t, e)
	var sent *[][2]int
	sent = quick(t, func(pid int) bool { return pid == 100 && exists(marker) || pid == 200 && len(*sent) > 0 })
	e.sweepGradleDaemons()
	s := out.String()
	if !strings.Contains(s, "stopped gradle daemon pid=100 version=8.7") || !strings.Contains(s, "stopped kotlin daemon pid=200") {
		t.Fatalf("daemons not stopped:\n%s", s)
	}
	if b, _ := os.ReadFile(marker); string(b) != "stop\n" {
		t.Errorf("gradle --stop calls: %q", b)
	}
	if len(*sent) != 1 || (*sent)[0] != [2]int{200, 15} {
		t.Errorf("signals: %v (only the Kotlin daemon gets SIGTERM, and nothing SIGKILL)", *sent)
	}
}

func TestSweepGradleDaemonsFirstSightingAndMovedCPUStay(t *testing.T) {
	e, out := testEnv(t, true)
	marker := stopStub(t, e)
	sent := quick(t, func(int) bool { return true })
	gradleTable(t, "03:00:00", "0:30.00", "")
	e.state = t.TempDir()
	e.sweepGradleDaemons() // the first sweep only starts the clock
	if !strings.Contains(out.String(), "skip gradle daemon pid=100 version=8.7 age=3h0m0s: not idle for 30m0s yet") || exists(marker) || len(*sent) != 0 {
		t.Fatalf("a daemon seen once was stopped:\n%s", out)
	}
	out.Reset()
	e2, out2 := testEnv(t, false)
	stopStub(t, e2)
	sweepsApart(t, e2, "", "9:99.99") // the Gradle daemon worked in between; the Kotlin daemon did not
	e2.sweepGradleDaemons()
	s := out2.String()
	if !strings.Contains(s, "skip gradle daemon pid=100 version=8.7") || !strings.Contains(s, "not idle for 30m0s yet (CPU time barely moved for 0s)") {
		t.Errorf("busy gradle daemon not kept:\n%s", s)
	}
	if !strings.Contains(s, "would stop kotlin daemon pid=200") {
		t.Errorf("dry run:\n%s", s)
	}
}

func TestSweepGradleDaemonsKeepsAVersionWithABusySibling(t *testing.T) {
	e, out := testEnv(t, true)
	marker := stopStub(t, e)
	sent := quick(t, func(int) bool { return true })
	old := clockNow
	t.Cleanup(func() { clockNow = old })
	base := time.Now()
	clockNow = func() time.Time { return base }
	e.state = t.TempDir()
	table := func(age, cpuB string) {
		row := func(pid int, cpu string) string {
			return "  " + strconv.Itoa(pid) + "     1   " + age + " " + cpu + " " + gradleDaemonCmd + "\n"
		}
		fakeTools(t, row(100, "0:30.00")+row(101, cpuB), "", "bash\n", "")
	}
	table("03:00:00", "0:10.00")
	if _, _, err := e.gradleReading(); err != nil {
		t.Fatal(err)
	}
	clockNow = func() time.Time { return base.Add(31 * time.Minute) }
	table("03:31:00", "0:55.00") // 101 worked since; 100 did not
	e.sweepGradleDaemons()
	s := out.String()
	if !strings.Contains(s, "skip gradle daemon pid=100 version=8.7") || !strings.Contains(s, "would also stop the busy daemon pid=101") {
		t.Fatalf("idle daemon stopped together with its busy sibling:\n%s", s)
	}
	if exists(marker) || len(*sent) != 0 {
		t.Fatalf("gradle --stop ran with a busy daemon of that version:\n%s", s)
	}
}

func TestSweepGradleDaemonsKeptWhileAnIDEOrABuildRuns(t *testing.T) {
	for name, tc := range map[string]struct{ extra, want string }{
		"build": {"  400     1   00:30   1:00.00 /java -cp w.jar org.gradle.wrapper.GradleWrapperMain assembleDebug\n", "skip gradle daemons: a gradle build is running (pid 400)"},
		"ide":   {"  400     1   05:30:00 9:00.00 /Applications/Android Studio.app/Contents/MacOS/studio\n", "skip gradle daemons: an IDE may be driving them (pid 400)"},
	} {
		t.Run(name, func(t *testing.T) {
			e, out := testEnv(t, true)
			sweepsApart(t, e, tc.extra, "0:30.00")
			marker := stopStub(t, e)
			sent := quick(t, func(int) bool { return true })
			e.sweepGradleDaemons()
			if !strings.Contains(out.String(), tc.want) || exists(marker) || len(*sent) != 0 {
				t.Fatalf("daemons touched:\n%s", out)
			}
		})
	}
}

func TestSweepGradleDaemonsNeedsACleanStop(t *testing.T) {
	e, out := testEnv(t, true) // no gradle 8.7 distribution anywhere, and none on the PATH
	d := sweepsApart(t, e, "", "0:30.00")
	t.Setenv("PATH", d+"/bin:/usr/bin:/bin")
	sent := quick(t, func(int) bool { return false })
	e.sweepGradleDaemons()
	if !strings.Contains(out.String(), "skip gradle daemon pid=100 version=8.7 age=3h31m0s: no gradle 8.7 distribution found to stop it cleanly") {
		t.Errorf("no reason for the unstoppable daemon:\n%s", out)
	}
	for _, s := range *sent {
		if s[0] == 100 {
			t.Errorf("the gradle daemon was signalled: %v", *sent)
		}
	}
}

func TestSweepGradleCaches(t *testing.T) {
	fakeTools(t, "", "", "bash\n", "")
	e, out := testEnv(t, true)
	c := filepath.Join(e.userHome, ".gradle", "caches")
	put(t, c+"/build-cache-1/old", "x")
	put(t, c+"/build-cache-1/new", "x")
	put(t, c+"/transforms-3/oldhash/f", "x")
	put(t, c+"/transforms-3/newhash/f", "x")
	put(t, c+"/jars-9/oldjar/f", "x")
	put(t, c+"/8.5/generated/f", "x")
	put(t, c+"/modules-2/files-2.1/dep/f", "x")
	put(t, e.userHome+"/.gradle/wrapper/dists/gradle-8.7-bin/h/gradle-8.7/bin/gradle", "x")
	for _, p := range []string{c + "/build-cache-1/old", c + "/transforms-3/oldhash", c + "/transforms-3/oldhash/f", c + "/jars-9/oldjar", c + "/jars-9/oldjar/f",
		c + "/8.5", c + "/8.5/generated", c + "/8.5/generated/f", c + "/modules-2/files-2.1/dep/f", e.userHome + "/.gradle/wrapper/dists/gradle-8.7-bin/h/gradle-8.7/bin/gradle"} {
		age(t, p, 60)
	}
	e.sweepGradleCaches()
	s := out.String()
	for p, gone := range map[string]bool{
		"build-cache-1/old": true, "build-cache-1/new": false, "transforms-3/oldhash": true, "transforms-3/newhash": false,
		"jars-9/oldjar": true, "8.5": true, "modules-2/files-2.1/dep/f": false,
	} {
		if exists(c+"/"+p) == gone {
			t.Errorf("%s: gone=%v, want %v\n%s", p, !exists(c+"/"+p), gone, s)
		}
	}
	if !exists(e.userHome + "/.gradle/wrapper/dists/gradle-8.7-bin/h/gradle-8.7/bin/gradle") {
		t.Error("a wrapper distribution was removed")
	}
}

func TestSweepGradleCachesDeepAgeAndBusy(t *testing.T) {
	fakeTools(t, "", "", "bash\n", "")
	e, out := testEnv(t, false)
	c := filepath.Join(e.userHome, ".gradle", "caches")
	put(t, c+"/transforms-3/ten/f", "x")
	age(t, c+"/transforms-3/ten/f", 10)
	age(t, c+"/transforms-3/ten", 10)
	e.sweepGradleCaches()
	if strings.Contains(out.String(), "would remove gradle cache") {
		t.Fatalf("a 10 day old entry went at the normal 30 day limit:\n%s", out)
	}
	e.level = levelDeep
	e.sweepGradleCaches()
	if !strings.Contains(out.String(), "would remove gradle cache "+c+"/transforms-3/ten size=") {
		t.Fatalf("deep pressure keeps the 10 day old entry:\n%s", out)
	}
	fakeTools(t, "  400     1   00:30   1:00.00 /java org.gradle.wrapper.GradleWrapperMain build\n", "", "bash\n", "")
	out.Reset()
	e.sweepGradleCaches()
	if !strings.Contains(out.String(), "skip gradle caches "+c+": a gradle build is running (pid 400)") {
		t.Fatalf("caches swept during a build:\n%s", out)
	}
	fakeTools(t, "  401     1 05:30:00 9:00.00 /Applications/IntelliJ IDEA.app/Contents/MacOS/idea\n", "", "bash\n", "")
	out.Reset()
	e.sweepGradleCaches()
	if !strings.Contains(out.String(), "skip gradle caches "+c+": an IDE may be running a build (pid 401)") {
		t.Fatalf("caches swept under an IDE:\n%s", out)
	}
	// a daemon seen for the first time has not been idle for the window
	gradleTable(t, "03:00:00", "0:30.00", "")
	e.state = t.TempDir()
	out.Reset()
	e.sweepGradleCaches()
	if !strings.Contains(out.String(), "skip gradle caches "+c+": a gradle or kotlin daemon is busy (pid 100)") {
		t.Fatalf("caches swept under a daemon that may be working:\n%s", out)
	}
}

func TestSweepGradleCachesOutsideTheHome(t *testing.T) {
	fakeTools(t, "", "", "bash\n", "")
	e, out := testEnv(t, true)
	e.userHome = ""
	e.sweepGradleCaches()
	if out.Len() != 0 {
		t.Fatalf("no home, yet:\n%s", out)
	}
}
