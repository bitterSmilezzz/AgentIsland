package layoutnative

/*
#cgo LDFLAGS: -framework ApplicationServices -framework CoreGraphics -framework CoreFoundation
#include <ApplicationServices/ApplicationServices.h>
#include <CoreGraphics/CoreGraphics.h>
#include <CoreGraphics/CGSession.h>
#include <sys/types.h>
#include <signal.h>
#include <libproc.h>
#include <string.h>
#include <stdlib.h>

static int axTrusted(void) { return AXIsProcessTrusted() ? 1 : 0; }

static int axSessionLocked(void) {
	CFDictionaryRef session = CGSessionCopyCurrentDictionary();
	if (!session) { return 0; }
	CFBooleanRef locked = (CFBooleanRef)CFDictionaryGetValue(session, CFSTR("CGSSessionScreenIsLocked"));
	int result = locked && CFBooleanGetValue(locked) ? 1 : 0;
	CFRelease(session);
	return result;
}

static int axDisplays(double *rects, double *scales, int *ids, int cap) {
	CGDirectDisplayID displayIDs[16];
	CGDisplayCount count = 0;
	if (CGGetActiveDisplayList(16, displayIDs, &count) != kCGErrorSuccess) { return -1; }
	int written = 0;
	for (int i = 0; i < (int)count && i < cap; i++) {
		CGRect bounds = CGDisplayBounds(displayIDs[i]);
		double pixels = (double)CGDisplayPixelsWide(displayIDs[i]);
		double scale = bounds.size.width > 0 ? pixels / bounds.size.width : 1.0;
		int offset = i * 5;
		ids[i] = (int)displayIDs[i];
		rects[offset] = bounds.origin.x;
		rects[offset + 1] = bounds.origin.y;
		rects[offset + 2] = bounds.size.width;
		rects[offset + 3] = bounds.size.height;
		scales[i] = scale;
		written++;
	}
	return written;
}

static void axReleaseArray(CFArrayRef array) { CFRelease(array); }

static void axRetainElement(const void *element) { CFRetain((CFTypeRef)element); }

static void axReleaseElement(const void *element) { CFRelease((CFTypeRef)element); }

static int axSetPosition(const void *element, double x, double y) {
	CFStringRef attr = CFStringCreateWithCString(NULL, "AXPosition", kCFStringEncodingUTF8);
	if (!attr) { return -1; }
	CGPoint point = CGPointMake(x, y);
	AXValueRef value = AXValueCreate(kAXValueCGPointType, &point);
	if (!value) { CFRelease(attr); return -1; }
	AXError code = AXUIElementSetAttributeValue((AXUIElementRef)element, attr, value);
	CFRelease(value);
	CFRelease(attr);
	return (int)code;
}

static int axSetSize(const void *element, double width, double height) {
	CFStringRef attr = CFStringCreateWithCString(NULL, "AXSize", kCFStringEncodingUTF8);
	if (!attr) { return -1; }
	CGSize extent = CGSizeMake(width, height);
	AXValueRef value = AXValueCreate(kAXValueCGSizeType, &extent);
	if (!value) { CFRelease(attr); return -1; }
	AXError code = AXUIElementSetAttributeValue((AXUIElementRef)element, attr, value);
	CFRelease(value);
	CFRelease(attr);
	return (int)code;
}

static int pidAlive(int pid) { return kill(pid, 0) == 0 ? 1 : 0; }

static int cgTopPid(void) {
	CFArrayRef list = CGWindowListCopyWindowInfo(kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements, kCGNullWindowID);
	if (!list) { return -1; }
	int pid = -1;
	CFIndex count = CFArrayGetCount(list);
	for (CFIndex i = 0; i < count; i++) {
		CFDictionaryRef item = (CFDictionaryRef)CFArrayGetValueAtIndex(list, i);
		CFNumberRef layer = (CFNumberRef)CFDictionaryGetValue(item, kCGWindowLayer);
		int value = 0;
		if (!layer || !CFNumberGetValue(layer, kCFNumberIntType, &value) || value != 0) { continue; }
		CFNumberRef owner = (CFNumberRef)CFDictionaryGetValue(item, kCGWindowOwnerPID);
		if (owner && CFNumberGetValue(owner, kCFNumberIntType, &pid)) { break; }
	}
	CFRelease(list);
	return pid;
}

static int cgWindowCountForPid(int pid) {
	CFArrayRef list = CGWindowListCopyWindowInfo(kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements, kCGNullWindowID);
	if (!list) { return -1; }
	int total = 0;
	CFIndex count = CFArrayGetCount(list);
	for (CFIndex i = 0; i < count; i++) {
		CFDictionaryRef item = (CFDictionaryRef)CFArrayGetValueAtIndex(list, i);
		CFNumberRef owner = (CFNumberRef)CFDictionaryGetValue(item, kCGWindowOwnerPID);
		int value = 0;
		if (owner && CFNumberGetValue(owner, kCFNumberIntType, &value) && value == pid) { total++; }
	}
	CFRelease(list);
	return total;
}

static int procNames(int *pids, char *names, int cap, int nameLen) {
	int count = proc_listallpids(NULL, 0);
	if (count <= 0) { return -1; }
	int *buffer = (int *)malloc(sizeof(int) * (size_t)count);
	if (!buffer) { return -1; }
	count = proc_listallpids(buffer, sizeof(int) * (size_t)count);
	int written = 0;
	for (int i = 0; i < count && written < cap; i++) {
		char name[64];
		int got = proc_name(buffer[i], name, sizeof(name));
		if (got <= 0) { continue; }
		pids[written] = buffer[i];
		strncpy(names + (size_t)written * (size_t)nameLen, name, (size_t)nameLen - 1);
		names[(size_t)written * (size_t)nameLen + (size_t)nameLen - 1] = 0;
		written++;
	}
	free(buffer);
	return written;
}

static CFArrayRef axWindows(int pid, int *status) {
	AXUIElementRef app = AXUIElementCreateApplication(pid);
	if (!app) { *status = -1; return NULL; }
	AXUIElementSetMessagingTimeout(app, 0.15f);
	CFStringRef attr = CFStringCreateWithCString(NULL, "AXWindows", kCFStringEncodingUTF8);
	if (!attr) { CFRelease(app); *status = -3; return NULL; }
	CFTypeRef value = NULL;
	AXError code = AXUIElementCopyAttributeValue(app, attr, &value);
	CFRelease(attr);
	CFRelease(app);
	if (code != kAXErrorSuccess || !value) { if (value) { CFRelease(value); } *status = (int)code; return NULL; }
	if (CFGetTypeID(value) != CFArrayGetTypeID()) { CFRelease(value); *status = -2; return NULL; }
	*status = 0;
	return (CFArrayRef)value;
}

static int axRect(const void *element, double *rect) {
	CFStringRef posAttr = CFStringCreateWithCString(NULL, "AXPosition", kCFStringEncodingUTF8);
	CFTypeRef pos = NULL;
	AXError posCode = AXUIElementCopyAttributeValue((AXUIElementRef)element, posAttr, &pos);
	CFRelease(posAttr);
	if (posCode != kAXErrorSuccess || !pos) { if (pos) { CFRelease(pos); } return -1; }
	CGPoint point;
	if (!AXValueGetValue((AXValueRef)pos, kAXValueCGPointType, &point)) { CFRelease(pos); return -2; }
	CFRelease(pos);
	CFStringRef sizeAttr = CFStringCreateWithCString(NULL, "AXSize", kCFStringEncodingUTF8);
	CFTypeRef size = NULL;
	AXError sizeCode = AXUIElementCopyAttributeValue((AXUIElementRef)element, sizeAttr, &size);
	CFRelease(sizeAttr);
	if (sizeCode != kAXErrorSuccess || !size) { if (size) { CFRelease(size); } return -1; }
	CGSize extent;
	if (!AXValueGetValue((AXValueRef)size, kAXValueCGSizeType, &extent)) { CFRelease(size); return -2; }
	CFRelease(size);
	rect[0] = point.x; rect[1] = point.y; rect[2] = extent.width; rect[3] = extent.height;
	return 0;
}

static int axFlag(const void *element, const char *attribute, int *value) {
	CFStringRef attr = CFStringCreateWithCString(NULL, attribute, kCFStringEncodingUTF8);
	CFTypeRef found = NULL;
	AXError code = AXUIElementCopyAttributeValue((AXUIElementRef)element, attr, &found);
	CFRelease(attr);
	if (code != kAXErrorSuccess || !found) { if (found) { CFRelease(found); } return -1; }
	if (CFGetTypeID(found) != CFBooleanGetTypeID()) { CFRelease(found); return -2; }
	*value = CFBooleanGetValue((CFBooleanRef)found) ? 1 : 0;
	CFRelease(found);
	return 0;
}

static int axSettable(const void *element, const char *attribute) {
	CFStringRef attr = CFStringCreateWithCString(NULL, attribute, kCFStringEncodingUTF8);
	Boolean yes = 0;
	AXError code = AXUIElementIsAttributeSettable((AXUIElementRef)element, attr, &yes);
	CFRelease(attr);
	if (code != kAXErrorSuccess) { return -1; }
	return yes ? 1 : 0;
}

static int axTitle(const void *element, char *out, int cap) {
	CFStringRef attr = CFStringCreateWithCString(NULL, "AXTitle", kCFStringEncodingUTF8);
	CFTypeRef found = NULL;
	AXError code = AXUIElementCopyAttributeValue((AXUIElementRef)element, attr, &found);
	CFRelease(attr);
	if (code != kAXErrorSuccess || !found) { if (found) { CFRelease(found); } return -1; }
	if (CFGetTypeID(found) != CFStringGetTypeID()) { CFRelease(found); return -2; }
	Boolean ok = CFStringGetCString((CFStringRef)found, out, cap, kCFStringEncodingUTF8);
	CFRelease(found);
	return ok ? 0 : -3;
}
*/
import "C"

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unsafe"

	"agentisland.local/core/agents"
	"agentisland.local/core/layout"
)

type Probe struct {
	Displays []layout.DisplayArea
	Windows  []layout.WindowCandidate
	Warnings []string
	Handles  map[string]layout.Handle
}

func Trusted() bool { return C.axTrusted() == 1 }

func randomID() string {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return ""
	}
	bytes[6] = bytes[6]&0x0f | 0x40
	bytes[8] = bytes[8]&0x3f | 0x80
	encoded := make([]byte, 36)
	hex.Encode(encoded[0:8], bytes[0:4])
	hex.Encode(encoded[9:13], bytes[4:6])
	hex.Encode(encoded[14:18], bytes[6:8])
	hex.Encode(encoded[19:23], bytes[8:10])
	hex.Encode(encoded[24:36], bytes[10:16])
	encoded[8], encoded[13], encoded[18], encoded[23] = '-', '-', '-', '-'
	return string(encoded)
}

// NativeHandle retains one accessibility window element and performs native
// reads and writes through the same checks the orchestration layer applies.
type NativeHandle struct {
	element     unsafe.Pointer
	pid         int32
	windowID    string
	agentID     string
	name        string
	restriction *string
}

func (h *NativeHandle) Close() {
	if h.element != nil {
		C.axReleaseElement(h.element)
		h.element = nil
	}
}

func (h *NativeHandle) CollisionDomain() (*layout.Domain, bool) {
	domain := layout.Domain{int64(h.pid), 0}
	return &domain, true
}

func axReason(code int) string {
	switch code {
	case -25204:
		return "工具未响应辅助功能读取"
	case -25202:
		return "窗口已失效"
	case -25205, -25208:
		return "工具未提供窗口读取能力"
	case -25211:
		return "辅助功能权限不可用"
	default:
		return "窗口列表读取失败"
	}
}

func (h *NativeHandle) read() (layout.Rect, error) {
	var rect [4]C.double
	if C.axRect(h.element, &rect[0]) != 0 {
		return layout.Rect{}, errors.New("窗口已失效")
	}
	value := layout.Rect{X: float64(rect[0]), Y: float64(rect[1]), Width: float64(rect[2]), Height: float64(rect[3])}
	if !value.Valid() {
		return layout.Rect{}, errors.New("窗口返回了无效尺寸")
	}
	return value, nil
}

func (h *NativeHandle) Inspect() (layout.WindowCandidate, layout.InspectError) {
	if C.pidAlive(C.int(h.pid)) != 1 {
		return layout.WindowCandidate{}, layout.InspectError{Reason: "工具已退出", Gone: true}
	}
	rect, err := h.read()
	if err != nil {
		return layout.WindowCandidate{}, layout.InspectError{Reason: err.Error(), Gone: true}
	}
	movable := int(C.axSettable(h.element, C.CString("AXPosition")))
	resizable := int(C.axSettable(h.element, C.CString("AXSize")))
	title := make([]C.char, 256)
	titleText := ""
	if C.axTitle(h.element, &title[0], 256) != 0 {
		titleText = "未命名窗口"
	} else {
		titleText = C.GoString(&title[0])
	}
	return layout.WindowCandidate{
		WindowID: h.windowID, AgentID: h.agentID, Application: h.name, Title: titleText,
		Rect: rect, Movable: movable == 1, Resizable: resizable == 1, Restriction: h.restriction,
	}, layout.InspectError{}
}

type nativeDriver struct{ handle *NativeHandle }

func (d nativeDriver) Read() (layout.Rect, error) { return d.handle.read() }

func (d nativeDriver) Resize(target layout.Rect) error {
	code := int(C.axSetSize(d.handle.element, C.double(target.Width), C.double(target.Height)))
	if code != 0 {
		return errors.New(axReason(code))
	}
	return nil
}

func (d nativeDriver) MoveTo(target layout.Rect) error {
	if target.X > math.MaxInt32 || target.Y > math.MaxInt32 {
		return errors.New("窗口位置超出可写范围")
	}
	code := int(C.axSetPosition(d.handle.element, C.double(target.X), C.double(target.Y)))
	if code != 0 {
		return errors.New(axReason(code))
	}
	return nil
}

func (d nativeDriver) Settle(target layout.Rect, part layout.Part) layout.Observation {
	start := time.Now()
	return layout.Settle(d.handle.read, func(rect layout.Rect) bool { return part.Accepts(rect, target) },
		func() time.Duration { return time.Since(start) }, func(duration time.Duration) { time.Sleep(duration) })
}

func (h *NativeHandle) Write(target layout.Rect) layout.WriteResult {
	candidate, failure := h.Inspect()
	if failure.Reason != "" {
		return layout.WriteResult{Error: &failure.Reason}
	}
	if err := layout.Verify(candidate, candidate.Rect, target); err != nil {
		text := err.Error()
		return layout.WriteResult{Error: &text}
	}
	if !target.Valid() {
		reason := "目标窗口尺寸无效"
		return layout.WriteResult{Error: &reason}
	}
	if err := layout.Adjust(nativeDriver{handle: h}, target); err != nil {
		text := err.Error()
		actual, readErr := h.read()
		if readErr != nil {
			return layout.WriteResult{Error: &text}
		}
		return layout.WriteResult{Actual: &actual, Error: &text}
	}
	observation := nativeDriver{handle: h}.Settle(target, layout.PartComplete)
	identity, failure := h.Inspect()
	if failure.Reason != "" {
		return layout.WriteResult{Actual: observation.Actual, Error: &failure.Reason}
	}
	actual := identity.Rect
	return layout.WriteResult{Actual: &actual, Error: observation.Error}
}

func topWindowPid() int32 { return int32(C.cgTopPid()) }

func windowTitlesForPID(pid int32) []string {
	var status C.int
	array := C.axWindows(C.int(pid), &status)
	if array == 0 {
		return nil
	}
	defer C.axReleaseArray(array)
	titles := make([]string, 0, 8)
	count := int(C.CFArrayGetCount(array))
	for index := 0; index < count && index < 8; index++ {
		element := C.CFArrayGetValueAtIndex(array, C.long(index))
		buffer := make([]C.char, 256)
		if C.axTitle(unsafe.Pointer(element), &buffer[0], 256) == 0 {
			titles = append(titles, C.GoString(&buffer[0]))
		} else {
			titles = append(titles, "")
		}
	}
	return titles
}

func sessionLocked() bool { return C.axSessionLocked() != 0 }

func Enumerate(profiles []agents.AgentProfile) (Probe, error) {
	if !Trusted() {
		return Probe{}, errors.New("需要辅助功能权限，用于调整你选择的工具窗口")
	}
	result := Probe{Handles: map[string]layout.Handle{}}
	var rects [16 * 5]C.double
	var scales [16]C.double
	var ids [16]C.int
	count := int(C.axDisplays(&rects[0], &scales[0], &ids[0], 16))
	if count < 0 {
		return Probe{}, errors.New("无法读取屏幕")
	}
	for index := 0; index < count; index++ {
		offset := index * 5
		result.Displays = append(result.Displays, layout.DisplayArea{
			ScreenID: fmt.Sprintf("display-%d", int(ids[index])),
			Rect: layout.Rect{
				X: float64(rects[offset]), Y: float64(rects[offset+1]),
				Width: float64(rects[offset+2]), Height: float64(rects[offset+3]),
			},
			Scale: float64(scales[index]),
		})
	}
	if len(profiles) == 0 {
		profiles = agents.BuiltinProfiles()
	}
	const cap = 4096
	const nameLen = 64
	pids := make([]C.int, cap)
	names := make([]C.char, cap*nameLen)
	listed := int(C.procNames(&pids[0], &names[0], cap, nameLen))
	if listed < 0 {
		return Probe{}, errors.New("无法读取进程列表")
	}
	deadline := time.Now().Add(2 * time.Second)
	seenPids := map[int32]bool{}
outer:
	for index := 0; index < listed; index++ {
		if time.Now().After(deadline) {
			result.Warnings = append(result.Warnings, "部分工具读取超时，可刷新重试")
			break
		}
		pid := int32(pids[index])
		if seenPids[pid] {
			continue
		}
		seenPids[pid] = true
		name := C.GoString((*C.char)(unsafe.Pointer(&names[index*nameLen])))
		var profile *agents.AgentProfile
		for candidateIndex := range profiles {
			matched := false
			for _, process := range profiles[candidateIndex].ProcessNames {
				if strings.EqualFold(name, process) {
					matched = true
					break
				}
			}
			if matched {
				if profile != nil {
					result.Warnings = append(result.Warnings, fmt.Sprintf("%s：多个档案同名进程无法区分", name))
					profile = nil
					break
				}
				profile = &profiles[candidateIndex]
			}
		}
		if profile == nil {
			continue
		}
		var status C.int
		array := C.axWindows(C.int(pid), &status)
		if array == 0 {
			continue
		}
		windowCount := int(C.CFArrayGetCount(array))
		if windowCount > 32 {
			result.Warnings = append(result.Warnings, fmt.Sprintf("%s：仅读取前 32 个窗口", profile.Name))
		}
		for windowIndex := 0; windowIndex < windowCount && windowIndex < 32; windowIndex++ {
			if time.Now().After(deadline) {
				C.axReleaseArray(array)
				result.Warnings = append(result.Warnings, "部分窗口读取超时，可刷新重试")
				break outer
			}
			element := C.CFArrayGetValueAtIndex(array, C.long(windowIndex))
			var rect [4]C.double
			if C.axRect(unsafe.Pointer(element), &rect[0]) != 0 {
				result.Warnings = append(result.Warnings, fmt.Sprintf("%s：窗口位置或尺寸不可读", profile.Name))
				continue
			}
			movable := int(C.axSettable(unsafe.Pointer(element), C.CString("AXPosition")))
			resizable := int(C.axSettable(unsafe.Pointer(element), C.CString("AXSize")))
			minimizedKnown := 0
			minimized := 0
			if C.axFlag(unsafe.Pointer(element), C.CString("AXMinimized"), (*C.int)(unsafe.Pointer(&minimized))) == 0 {
				minimizedKnown = 1
			}
			fullscreenKnown := 0
			fullscreen := 0
			if C.axFlag(unsafe.Pointer(element), C.CString("AXFullScreen"), (*C.int)(unsafe.Pointer(&fullscreen))) == 0 {
				fullscreenKnown = 1
			}
			title := make([]C.char, 256)
			titleText := ""
			if C.axTitle(unsafe.Pointer(element), &title[0], 256) != 0 {
				titleText = "未命名窗口"
			} else {
				titleText = C.GoString(&title[0])
			}
			var restriction *string
			setRestriction := func(text string) { value := text; restriction = &value }
			switch {
			case minimizedKnown == 1 && minimized == 1:
				setRestriction("窗口已最小化")
			case fullscreenKnown == 1 && fullscreen == 1:
				setRestriction("全屏窗口")
			case minimizedKnown == 0 || fullscreenKnown == 0:
				setRestriction("无法核实窗口最小化或全屏状态")
			case movable < 0 || resizable < 0:
				setRestriction("无法核实窗口调整能力")
			}
			candidate := layout.WindowCandidate{
				WindowID: randomID(), AgentID: profile.ID, Application: profile.Name,
				Title:   titleText,
				Rect:    layout.Rect{X: float64(rect[0]), Y: float64(rect[1]), Width: float64(rect[2]), Height: float64(rect[3])},
				Movable: movable == 1, Resizable: resizable == 1, Restriction: restriction,
			}
			C.axRetainElement(unsafe.Pointer(element))
			result.Handles[candidate.WindowID] = &NativeHandle{
				element: unsafe.Pointer(element), pid: pid, windowID: candidate.WindowID,
				agentID: profile.ID, name: profile.Name, restriction: restriction,
			}
			result.Windows = append(result.Windows, candidate)
		}
		C.axReleaseArray(array)
	}
	return result, nil
}
