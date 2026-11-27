//go:build windows

package workspace

import (
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"gotta/internal/fonts"
)

// The drag chip is the preview that names what is being dragged while a
// tab leaves its window: the window itself cannot paint outside its
// frame, and its surface stops reporting pointer moves once the pointer
// crosses the edge, so the preview has to be a window of its own — a
// layered, never-activated popup that follows the OS cursor wherever it
// goes, as Windows Terminal's does.

const (
	chipClass = "GottaDragChip"

	chipPadX   = 10 // DIPs either side of the title
	chipPadY   = 4
	chipRadius = 6
	chipAlpha  = 235
)

// Window and paint constants (win32).
const (
	wsPopup      = 0x80000000
	wsExTopmost  = 0x00000008
	wsExTransp   = 0x00000020
	wsExToolWnd  = 0x00000080
	wsExLayered  = 0x00080000
	wsExNoActive = 0x08000000

	swHide = 0

	swpNoSize   = 0x0001
	swpNoZOrder = 0x0004
	swpNoActive = 0x0010
	swpShow     = 0x0040

	lwaAlpha = 0x00000002
	dtCenter = 0x00000001
	dtVCent  = 0x00000004
	dtSingle = 0x00000020
	dtEndEll = 0x00008000
	transpBk = 1

	fwNormal   = 400
	ansiChar   = 1
	outTTPrec  = 5
	clipDefPre = 2
	clearType  = 5
	psSolid    = 0

	wmPaint      = 0x000F
	wmEraseBkgnd = 0x0014
	csHRedraw    = 0x0001
	csVRedraw    = 0x0002
)

var (
	chipMu    sync.Mutex
	chipHwnd  uintptr
	chipDPI   int32
	chipW     int32 // pixels
	chipH     int32
	chipTitle string
	chipText  []uint16
	chipShown bool
	chipFont  uintptr

	u32 = syscall.NewLazyDLL("user32.dll")
	g32 = syscall.NewLazyDLL("gdi32.dll")
	k32 = syscall.NewLazyDLL("kernel32.dll")

	pRegisterClassExW = u32.NewProc("RegisterClassExW")
	pCreateWindowExW  = u32.NewProc("CreateWindowExW")
	pDefWindowProcW   = u32.NewProc("DefWindowProcW")
	pShowWindow       = u32.NewProc("ShowWindow")
	pSetWindowPos     = u32.NewProc("SetWindowPos")
	pBeginPaint       = u32.NewProc("BeginPaint")
	pEndPaint         = u32.NewProc("EndPaint")
	pInvalidateRect   = u32.NewProc("InvalidateRect")
	pGetDC            = u32.NewProc("GetDC")
	pReleaseDC        = u32.NewProc("ReleaseDC")
	pDrawTextW        = u32.NewProc("DrawTextW")
	pSetLayered       = u32.NewProc("SetLayeredWindowAttributes")
	pGetDpiForWindow  = u32.NewProc("GetDpiForWindow")
	pGetModuleHandleW = k32.NewProc("GetModuleHandleW")

	pRoundRect        = g32.NewProc("RoundRect")
	pCreateSolidBrush = g32.NewProc("CreateSolidBrush")
	pCreatePen        = g32.NewProc("CreatePen")
	pSelectObject     = g32.NewProc("SelectObject")
	pDeleteObject     = g32.NewProc("DeleteObject")
	pSetBkMode        = g32.NewProc("SetBkMode")
	pSetTextColor     = g32.NewProc("SetTextColor")
	pCreateFontW      = g32.NewProc("CreateFontW")
	pGetTextExtent    = g32.NewProc("GetTextExtentPoint32W")
)

type chipWndClass struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type chipRect struct{ Left, Top, Right, Bottom int32 }

type chipPaintStruct struct {
	Hdc       uintptr
	Erase     int32
	Paint     chipRect
	Restore   int32
	IncUpdate int32
	Reserved  [32]byte
}

func chipUTF16Ptr(s string) []uint16 {
	return append(utf16.Encode([]rune(s)), 0)
}

func chipScale(dpi int32, v int32) int32 { return v * dpi / 96 }

// chipProc paints the chip: a rounded dark chip with the dragged tab's
// title. It never takes input — the window is WS_EX_TRANSPARENT and
// WS_EX_NOACTIVATE — so a drag passes straight through it.
func chipProc(hwnd uintptr, msg uint32, wp, lp uintptr) uintptr {
	switch msg {
	case wmPaint:
		var ps chipPaintStruct
		hdc, _, _ := pBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		chipPaint(hdc)
		pEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case wmEraseBkgnd:
		return 1
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, uintptr(msg), wp, lp)
	return r
}

// chipPaint draws the chip into hdc: #1e1e22 fill, #38383f edge, #e6e6e6
// title — the tab strip's own palette.
func chipPaint(hdc uintptr) {
	chipMu.Lock()
	w, h, text, font := chipW, chipH, chipText, chipFont
	chipMu.Unlock()
	if hdc == 0 || w <= 0 || h <= 0 {
		return
	}
	brush, _, _ := pCreateSolidBrush.Call(0x00221e1e)
	pen, _, _ := pCreatePen.Call(psSolid, 1, 0x003f3838)
	oldBrush, _, _ := pSelectObject.Call(hdc, brush)
	oldPen, _, _ := pSelectObject.Call(hdc, pen)
	radius := uintptr(chipScale(chipDPI, chipRadius*2))
	pRoundRect.Call(hdc, 0, 0, uintptr(w), uintptr(h), radius, radius)
	pSelectObject.Call(hdc, oldBrush)
	pSelectObject.Call(hdc, oldPen)
	pDeleteObject.Call(brush)
	pDeleteObject.Call(pen)
	if len(text) <= 1 || font == 0 {
		return
	}
	pSetBkMode.Call(hdc, transpBk)
	pSetTextColor.Call(hdc, 0x00e6e6e6)
	oldFont, _, _ := pSelectObject.Call(hdc, font)
	pad := chipScale(chipDPI, chipPadX)
	r := chipRect{Left: pad, Top: 0, Right: w - pad, Bottom: h}
	pDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)-1),
		uintptr(unsafe.Pointer(&r)), uintptr(dtCenter|dtVCent|dtSingle|dtEndEll))
	pSelectObject.Call(hdc, oldFont)
}

// chipEnsure creates the popup on first use, at the DPI of anchor.
func chipEnsure(anchor uintptr) bool {
	dpi := int32(96)
	if anchor != 0 {
		if d, _, _ := pGetDpiForWindow.Call(anchor); d > 0 {
			dpi = int32(d)
		}
	}
	inst, _, _ := pGetModuleHandleW.Call(0)
	cls := chipUTF16Ptr(chipClass)
	wc := chipWndClass{
		Style:     csHRedraw | csVRedraw,
		WndProc:   syscall.NewCallback(chipProc),
		Instance:  inst,
		ClassName: &cls[0],
	}
	wc.Size = uint32(unsafe.Sizeof(wc))
	pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))) // fails only if it exists already
	ex := uintptr(wsExLayered | wsExToolWnd | wsExNoActive | wsExTransp | wsExTopmost)
	hwnd, _, _ := pCreateWindowExW.Call(ex, uintptr(unsafe.Pointer(&cls[0])), 0,
		wsPopup, 0, 0, 1, 1, 0, 0, inst, 0)
	if hwnd == 0 {
		return false
	}
	pSetLayered.Call(hwnd, 0, chipAlpha, lwaAlpha)
	face := chipUTF16Ptr(fonts.GDIUIFamily)
	font, _, _ := pCreateFontW.Call(
		uintptr(int32(-chipScale(dpi, int32(fonts.SizeItem)))), 0, 0, 0, fwNormal, 0, 0, 0,
		ansiChar, outTTPrec, clipDefPre, clearType, 0, uintptr(unsafe.Pointer(&face[0])))
	_ = face
	chipMu.Lock()
	chipHwnd, chipDPI, chipFont = hwnd, dpi, font
	chipMu.Unlock()
	return true
}

// chipMeasure sizes the chip to its title.
func chipMeasure(title string) (text []uint16, w, h int32) {
	chipMu.Lock()
	hwnd, dpi := chipHwnd, chipDPI
	chipMu.Unlock()
	text = chipUTF16Ptr(title)
	var sz struct{ W, H int32 }
	hdc, _, _ := pGetDC.Call(hwnd)
	if hdc != 0 {
		font, _, _ := pSelectObject.Call(hdc, mustChipFont())
		pGetTextExtent.Call(hdc, uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)-1),
			uintptr(unsafe.Pointer(&sz)))
		pSelectObject.Call(hdc, font)
		pReleaseDC.Call(hwnd, hdc)
	}
	w = sz.W + 2*chipScale(dpi, chipPadX)
	h = sz.H + 2*chipScale(dpi, chipPadY)
	if minW := chipScale(dpi, 48); w < minW {
		w = minW
	}
	return text, w, h
}

func mustChipFont() uintptr {
	chipMu.Lock()
	defer chipMu.Unlock()
	return chipFont
}

// dragChipFollow shows the chip with title at a screen point, and moves
// it there — the tab-drag preview, which has to keep up with the pointer
// past the source window's edge. An empty title keeps the current one.
func dragChipFollow(title string, sx, sy int32) {
	chipMu.Lock()
	hwnd, shown := chipHwnd, chipShown
	chipMu.Unlock()
	if title == "" && (!shown || hwnd == 0) {
		return // nothing on screen to move yet
	}
	if hwnd == 0 {
		if !chipEnsure(0) {
			return
		}
		chipMu.Lock()
		hwnd = chipHwnd
		chipMu.Unlock()
	}
	if title != "" {
		chipMu.Lock()
		changed := title != chipTitle
		chipMu.Unlock()
		if changed {
			if len(title) > 40 {
				title = title[:40] + "…"
			}
			text, w, h := chipMeasure(title)
			chipMu.Lock()
			chipTitle, chipText, chipW, chipH = title, text, w, h
			w2, h2 := chipW, chipH
			chipMu.Unlock()
			flags := uintptr(swpNoZOrder | swpNoActive | swpShow)
			pSetWindowPos.Call(hwnd, 0, uintptr(sx), uintptr(sy), uintptr(w2), uintptr(h2), flags)
		} else if !shown {
			chipMu.Lock()
			w2, h2 := chipW, chipH
			chipMu.Unlock()
			flags := uintptr(swpNoZOrder | swpNoActive | swpShow)
			pSetWindowPos.Call(hwnd, 0, uintptr(sx), uintptr(sy), uintptr(w2), uintptr(h2), flags)
		} else {
			pSetWindowPos.Call(hwnd, 0, uintptr(sx), uintptr(sy), 0, 0,
				uintptr(swpNoZOrder|swpNoActive|swpNoSize|swpShow))
		}
	} else {
		pSetWindowPos.Call(hwnd, 0, uintptr(sx), uintptr(sy), 0, 0,
			uintptr(swpNoZOrder|swpNoActive|swpNoSize|swpShow))
	}
	chipMu.Lock()
	chipShown = true
	chipMu.Unlock()
	pInvalidateRect.Call(hwnd, 0, 1)
	// Paint now as well: the chip is short-lived and may never see an
	// idle frame.
	if hdc, _, _ := pGetDC.Call(hwnd); hdc != 0 {
		chipPaint(hdc)
		pReleaseDC.Call(hwnd, hdc)
	}
}

// dragChipHide takes the preview off screen at the end of a drag.
func dragChipHide() {
	chipMu.Lock()
	hwnd, shown := chipHwnd, chipShown
	chipShown = false
	chipMu.Unlock()
	if hwnd != 0 && shown {
		pShowWindow.Call(hwnd, swHide)
	}
}
