package hygiene

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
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

// sampled lays out the process table with the given extra rows and makes the
// pause inside the sweep's CPU sample switch the Gradle daemon to laterCPU.
func sampled(t *testing.T, extra, laterCPU string) string {
	t.Helper()
	old := sampleWait
	t.Cleanup(func() { sampleWait = old })
	d := gradleTable(t, "03:00:00", "0:30.00", extra)
	sampleWait = func() { gradleTable(t, "03:00:02", laterCPU, extra) }
	return d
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
	sampled(t, "", "0:30.00")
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

func TestSweepGradleDaemonsMovedCPUStays(t *testing.T) {
	e, out := testEnv(t, false)
	stopStub(t, e)
	sampled(t, "", "9:99.99") // the Gradle daemon worked during the sample; the Kotlin daemon did not
	e.sweepGradleDaemons()
	s := out.String()
	if !strings.Contains(s, "skip gradle daemon pid=100 version=8.7 age=3h0m0s: not idle (its CPU time moved during the sample)") {
		t.Errorf("busy gradle daemon not kept:\n%s", s)
	}
	if !strings.Contains(s, "would stop kotlin daemon pid=200") {
		t.Errorf("dry run:\n%s", s)
	}
}

func TestSweepGradleDaemonsToleratesTickNoise(t *testing.T) {
	e, out := testEnv(t, false)
	stopStub(t, e)
	sampled(t, "", "0:30.01") // one 10ms tick of JIT noise
	e.sweepGradleDaemons()
	if !strings.Contains(out.String(), "would stop gradle daemon pid=100 version=8.7") {
		t.Fatalf("a daemon with tick noise only was kept:\n%s", out)
	}
}

func TestSweepGradleDaemonsKeepsAVersionWithABusySibling(t *testing.T) {
	e, out := testEnv(t, true)
	marker := stopStub(t, e)
	sent := quick(t, func(int) bool { return true })
	old := sampleWait
	t.Cleanup(func() { sampleWait = old })
	table := func(age, cpuB string) {
		row := func(pid int, cpu string) string {
			return "  " + strconv.Itoa(pid) + "     1   " + age + " " + cpu + " " + gradleDaemonCmd + "\n"
		}
		fakeTools(t, row(100, "0:30.00")+row(101, cpuB), "", "bash\n", "")
	}
	table("03:00:00", "0:10.00")
	sampleWait = func() { table("03:00:02", "0:55.00") } // 101 worked during the sample; 100 did not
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
			sampled(t, tc.extra, "0:30.00")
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
	d := sampled(t, "", "0:30.00")
	t.Setenv("PATH", d+"/bin:/usr/bin:/bin")
	sent := quick(t, func(int) bool { return false })
	e.sweepGradleDaemons()
	if !strings.Contains(out.String(), "skip gradle daemon pid=100 version=8.7 age=3h0m0s: no gradle 8.7 distribution found to stop it cleanly") {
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
	sampled(t, "", "9:99.99")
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
