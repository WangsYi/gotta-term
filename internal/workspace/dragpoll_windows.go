//go:build windows

package workspace

import (
	"syscall"
	"unsafe"
)

// pointerDown polls the real left-button state — the authoritative
// drag-end signal that survives source-leaf unmounts and
// outside-the-window releases, where element input never arrives.
var (
	user32              = syscall.NewLazyDLL("user32.dll")
	getAsyncKeyState    = user32.NewProc("GetAsyncKeyState")
	procGetCursorPos    = user32.NewProc("GetCursorPos")
	procGetWindowRect   = user32.NewProc("GetWindowRect")
	procGetTopWindow    = user32.NewProc("GetTopWindow")
	procGetWindow       = user32.NewProc("GetWindow")
	procIsWindowVisible = user32.NewProc("IsWindowVisible")
	procGetAncestor     = user32.NewProc("GetAncestor")
)

func pointerDown() bool {
	r, _, _ := getAsyncKeyState.Call(0x01 /* VK_LBUTTON */)
	return r&0x8000 != 0
}

// pollCursorInside reports whether the real OS cursor is inside the
// window's rect — ground truth for "released off-window", which
// element PointerPosition alone can't prove (WM_MOUSELEAVE is held
// back while the surface owns the drag capture, and on some paths the
// over flag lags).
func pollCursorInside(hwnd uintptr) (inside, ok bool) {
	if hwnd == 0 {
		return true, false
	}
	var pt struct{ X, Y int32 }
	r, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	if r == 0 {
		return true, false
	}
	var rc struct{ Left, Top, Right, Bottom int32 }
	procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	return pt.X >= rc.Left && pt.Y >= rc.Top && pt.X < rc.Right && pt.Y < rc.Bottom, true
}

// cursorScreenPos is the real pointer in screen pixels: a drag released
// over another window still reports where, though this window's surface
// pointer stopped updating when the cursor left it.
func cursorScreenPos() (x, y int32, ok bool) {
	var pt struct{ X, Y int32 }
	if r, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); r == 0 {
		return 0, 0, false
	}
	return pt.X, pt.Y, true
}

// WindowsTopDown lists the top-level windows from the top of the z-order
// down — how a drop finds the window a dragged tab was released over
// among the app's own, front-most first. WindowFromPoint answers 0 for
// our layered surfaces, so the caller hit-tests rects along this order
// instead.
func WindowsTopDown() []uintptr {
	var out []uintptr
	h, _, _ := procGetTopWindow.Call(0)
	for i := 0; h != 0 && i < 512; i++ {
		if vis, _, _ := procIsWindowVisible.Call(h); vis != 0 {
			out = append(out, h)
		}
		h, _, _ = procGetWindow.Call(h, 2 /* GW_HWNDNEXT */)
	}
	return out
}

// WindowRectOf reports a window's frame in screen pixels — the region a
// released tab counts as dropped on.
func WindowRectOf(h uintptr) (x, y, w, h2 int32, ok bool) {
	if h == 0 {
		return 0, 0, 0, 0, false
	}
	var rc struct{ Left, Top, Right, Bottom int32 }
	if r, _, _ := procGetWindowRect.Call(h, uintptr(unsafe.Pointer(&rc))); r == 0 {
		return 0, 0, 0, 0, false
	}
	if rc.Right <= rc.Left || rc.Bottom <= rc.Top {
		return 0, 0, 0, 0, false
	}
	return rc.Left, rc.Top, rc.Right - rc.Left, rc.Bottom - rc.Top, true
}
