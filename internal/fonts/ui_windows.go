//go:build windows

package fonts

// DefaultUIFamily is the native Windows UI font stack (WinUI 3 / Windows
// Terminal): Segoe UI Variable Text on Windows 11, Segoe UI on Windows 10,
// Microsoft YaHei UI / Microsoft YaHei for CJK, and system-ui fallback.
const DefaultUIFamily = "Segoe UI Variable Text, Segoe UI Variable, Segoe UI, Microsoft YaHei UI, Microsoft YaHei, system-ui"

// GDIUIFamily is a Win32 GDI-safe single face name (CreateFontW takes one
// face up to 31 characters with no CSS-style fallback list).
const GDIUIFamily = "Segoe UI"
