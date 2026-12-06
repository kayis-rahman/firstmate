//go:build darwin && cgo

package deskpad

/*
#cgo CFLAGS: -x objective-c -fno-objc-arc
#cgo LDFLAGS: -framework CoreGraphics -framework ApplicationServices -framework AppKit -framework Foundation
#import <AppKit/AppKit.h>
#import <ApplicationServices/ApplicationServices.h>

// Every function returns a malloc'd tab/newline-separated text blob the Go side
// parses, so no Objective-C object crosses the cgo boundary.

static char *dpdup(NSString *s) { return strdup([s UTF8String]); }
static NSString *clean(NSString *s) {
  if (!s) return @"";
  s = [s stringByReplacingOccurrencesOfString:@"\t" withString:@" "];
  return [s stringByReplacingOccurrencesOfString:@"\n" withString:@" "];
}

char *dpDisplays(void) {
  @autoreleasepool {
    NSMutableString *out = [NSMutableString string];
    for (NSScreen *s in [NSScreen screens]) {
      NSNumber *num = s.deviceDescription[@"NSScreenNumber"];
      CGRect b = CGDisplayBounds((CGDirectDisplayID)num.unsignedIntValue);
      [out appendFormat:@"%@\t%f\t%f\t%f\t%f\n", clean(s.localizedName), b.origin.x, b.origin.y, b.size.width, b.size.height];
    }
    return dpdup(out);
  }
}

char *dpWindows(void) {
  @autoreleasepool {
    NSMutableString *out = [NSMutableString string];
    CFArrayRef list = CGWindowListCopyWindowInfo(kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements, kCGNullWindowID);
    for (NSDictionary *w in (NSArray *)list) {
      if ([w[(id)kCGWindowLayer] intValue] != 0) continue;
      CGRect r; CGRectMakeWithDictionaryRepresentation((CFDictionaryRef)w[(id)kCGWindowBounds], &r);
      if (r.size.width < 50 || r.size.height < 50) continue;
      [out appendFormat:@"%d\t%d\t%@\t%@\t%f\t%f\t%f\t%f\n", [w[(id)kCGWindowNumber] intValue], [w[(id)kCGWindowOwnerPID] intValue],
        clean(w[(id)kCGWindowOwnerName]), clean(w[(id)kCGWindowName]), r.origin.x, r.origin.y, r.size.width, r.size.height];
    }
    CFRelease(list);
    return dpdup(out);
  }
}

int dpTrusted(void) { return AXIsProcessTrusted() ? 1 : 0; }

// dpMove positions the pid's window currently at (x,y,w,h) to (nx,ny) through
// the Accessibility API. Setting AXPosition does not activate the app, so the
// move never takes focus. Returns 0 on success, 1 when no window matched, 2 on
// an Accessibility error (usually: not trusted).
int dpMove(int pid, double x, double y, double w, double h, double nx, double ny) {
  @autoreleasepool {
    AXUIElementRef app = AXUIElementCreateApplication(pid);
    CFArrayRef wins = NULL;
    AXError e = AXUIElementCopyAttributeValue(app, kAXWindowsAttribute, (CFTypeRef *)&wins);
    if (e != kAXErrorSuccess || !wins) { CFRelease(app); return 2; }
    int rc = 1;
    for (CFIndex i = 0; i < CFArrayGetCount(wins); i++) {
      AXUIElementRef win = (AXUIElementRef)CFArrayGetValueAtIndex(wins, i);
      CFTypeRef pv = NULL, sv = NULL; CGPoint p; CGSize s;
      if (AXUIElementCopyAttributeValue(win, kAXPositionAttribute, &pv) != kAXErrorSuccess) continue;
      if (AXUIElementCopyAttributeValue(win, kAXSizeAttribute, &sv) != kAXErrorSuccess) { CFRelease(pv); continue; }
      AXValueGetValue(pv, kAXValueCGPointType, &p); AXValueGetValue(sv, kAXValueCGSizeType, &s);
      CFRelease(pv); CFRelease(sv);
      if (fabs(p.x - x) > 2 || fabs(p.y - y) > 2 || fabs(s.width - w) > 2 || fabs(s.height - h) > 2) continue;
      CGPoint np = CGPointMake(nx, ny);
      AXValueRef nv = AXValueCreate(kAXValueCGPointType, &np);
      e = AXUIElementSetAttributeValue(win, kAXPositionAttribute, nv);
      CFRelease(nv);
      rc = (e == kAXErrorSuccess) ? 0 : 2;
      break;
    }
    CFRelease(wins); CFRelease(app);
    return rc;
  }
}
*/
import "C"

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"unsafe"
)

func blob(p *C.char) string {
	s := C.GoString(p)
	C.free(unsafe.Pointer(p))
	return s
}

func f(s string) float64 { v, _ := strconv.ParseFloat(s, 64); return v }

// Displays lists the active displays by name.
func Displays() ([]Display, error) {
	var ds []Display
	for _, line := range strings.Split(blob(C.dpDisplays()), "\n") {
		c := strings.Split(line, "\t")
		if len(c) != 5 {
			continue
		}
		ds = append(ds, Display{Name: c[0], X: f(c[1]), Y: f(c[2]), W: f(c[3]), H: f(c[4])})
	}
	return ds, nil
}

// Windows lists on-screen normal windows with their owner's command line.
func Windows() ([]Window, error) {
	var ws []Window
	for _, line := range strings.Split(blob(C.dpWindows()), "\n") {
		c := strings.Split(line, "\t")
		if len(c) != 8 {
			continue
		}
		id, _ := strconv.Atoi(c[0])
		pid, _ := strconv.Atoi(c[1])
		ws = append(ws, Window{ID: id, PID: pid, Owner: c[2], Title: c[3], X: f(c[4]), Y: f(c[5]), W: f(c[6]), H: f(c[7])})
	}
	return ws, nil
}

// Trusted reports whether this process may drive the Accessibility API.
func Trusted() bool { return C.dpTrusted() == 1 }

// Move places w at (x, y) without activating its app.
func Move(w Window, x, y float64) error {
	switch C.dpMove(C.int(w.PID), C.double(w.X), C.double(w.Y), C.double(w.W), C.double(w.H), C.double(x), C.double(y)) {
	case 0:
		return nil
	case 1:
		return fmt.Errorf("no matching window in the app's accessibility tree")
	default:
		return fmt.Errorf("accessibility denied: grant Accessibility to the app running this command")
	}
}

// Ancestry returns the command lines of pid and its ancestors, nearest first.
func Ancestry(pid int) []string {
	var out []string
	for i := 0; i < 12 && pid > 1; i++ {
		b, err := exec.Command("ps", "-o", "ppid=,command=", "-p", strconv.Itoa(pid)).Output()
		if err != nil {
			break
		}
		line := strings.TrimSpace(string(b))
		pp, cmd, ok := strings.Cut(line, " ")
		if !ok {
			break
		}
		out = append(out, strings.TrimSpace(cmd))
		next, _ := strconv.Atoi(pp)
		if next == pid {
			break
		}
		pid = next
	}
	return out
}
