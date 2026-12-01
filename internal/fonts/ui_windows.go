//go:build windows

package fonts

// PlatformUIFallback is the native Windows UI & CJK fallback stack used
// behind the bundled UI Latin face and behind any user-selected UI font.
const PlatformUIFallback = "Segoe UI Variable Text, Segoe UI Variable, Segoe UI, Microsoft YaHei UI, Microsoft YaHei, system-ui"

// DefaultUIFamily is the default Windows UI font stack: bundled Plus Jakarta Sans
// for crisp Latin/numeric UI typography, falling back to native Windows
// UI and Microsoft YaHei UI for CJK and extra symbols.
const DefaultUIFamily = UIPrimary + ", " + PlatformUIFallback

// GDIUIFamily is a Win32 GDI-safe single face name (CreateFontW takes one
// face up to 31 characters with no CSS-style fallback list).
const GDIUIFamily = "Segoe UI"
