//go:build !windows

package workspace

// Non-Windows builds fall back to element-event delivery only.
func pointerDown() bool { return true }

func pollCursorInside(hwnd uintptr) (inside, ok bool) { return true, false }

// cursorScreenPos has no platform read here; a tab dropped on another
// window is not detected, so drags tear out or stay put.
func cursorScreenPos() (x, y int32, ok bool) { return 0, 0, false }

// WindowsTopDown has no platform z-order here: no window is ever under a
// dropped tab, so every off-window release tears out.
func WindowsTopDown() []uintptr { return nil }

// WindowRectOf has no platform rect read here.
func WindowRectOf(h uintptr) (x, y, w, h2 int32, ok bool) { return 0, 0, 0, 0, false }
