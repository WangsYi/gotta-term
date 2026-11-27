//go:build windows

package workspace

import (
	"syscall"
	"unsafe"
)

// Where a torn-out tab's window goes: under the pointer that let the tab
// go, inside the display it was let go on.

var (
	pMonitorFromPoint = u32.NewProc("MonitorFromPoint")
	pGetMonitorInfoW  = u32.NewProc("GetMonitorInfoW")
	shcore            = syscall.NewLazyDLL("shcore.dll")
	pGetDpiForMonitor = shcore.NewProc("GetDpiForMonitor")
)

type monRect struct{ Left, Top, Right, Bottom int32 }

type monitorInfo struct {
	Size    uint32
	Monitor monRect
	Work    monRect
	Flags   uint32
}

// monitorAt returns the display holding a screen point (nearest when it
// falls between them).
func monitorAt(x, y int32) uintptr {
	packed := uintptr(uint64(uint32(x)) | uint64(uint32(y))<<32)
	h, _, _ := pMonitorFromPoint.Call(packed, 2 /* MONITOR_DEFAULTTONEAREST */)
	return h
}

// monitorScale is the display's DPI over 96 — what pixels divide by to
// become the DIPs a window's placement takes.
func monitorScale(hmon uintptr) float64 {
	if hmon == 0 {
		return 1
	}
	var dx, dy uint32
	if r, _, _ := pGetDpiForMonitor.Call(hmon, 0 /* MDT_EFFECTIVE_DPI */,
		uintptr(unsafe.Pointer(&dx)), uintptr(unsafe.Pointer(&dy))); r != 0 || dx == 0 {
		return 1
	}
	return float64(dx) / 96
}

// DropWindowPos places a window of w x h DIPs so its tab strip lands
// under the screen point a tab was let go at, kept inside the work area
// of that display. The point is in pixels, the result in DIPs — what a
// window's placement takes.
func DropWindowPos(px, py int32, w, h int) (int, int) {
	mon := monitorAt(px, py)
	scale := monitorScale(mon)
	x := float64(px)/scale - 90 // the grabbed tab, into the strip
	y := float64(py)/scale - 16 // the strip's own height
	var mi monitorInfo
	mi.Size = uint32(unsafe.Sizeof(mi))
	if r, _, _ := pGetMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&mi))); r != 0 {
		l, t := float64(mi.Work.Left)/scale, float64(mi.Work.Top)/scale
		rr, rb := float64(mi.Work.Right)/scale, float64(mi.Work.Bottom)/scale
		if x+float64(w) > rr {
			x = rr - float64(w)
		}
		if y+float64(h) > rb {
			y = rb - float64(h)
		}
		if x < l {
			x = l
		}
		if y < t {
			y = t
		}
	}
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	// A window placed at exactly 0,0 is centred instead: nudge it.
	if x == 0 && y == 0 {
		y = 1
	}
	return int(x), int(y)
}
