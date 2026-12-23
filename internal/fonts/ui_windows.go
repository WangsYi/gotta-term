//go:build windows

package fonts

// PlatformUIFallback is the native Windows UI & CJK fallback stack used
// behind the bundled UI Latin face and behind any user-selected UI font.
// Prefer refined CJK sans faces (PingFang SC, HarmonyOS Sans SC, MiSans, Noto Sans SC)
// when present on the system before Microsoft YaHei UI.
const PlatformUIFallback = "Segoe UI Variable Text, Segoe UI Variable, Segoe UI, PingFang SC, HarmonyOS Sans SC, MiSans, Noto Sans SC, Microsoft YaHei UI, Microsoft YaHei, system-ui"

// DefaultUIFamily is the default Windows UI font stack: bundled Geist
// (clean SF-Pro-inspired neo-grotesque) for crisp Latin/numeric UI typography,
// falling back to refined CJK sans faces and Microsoft YaHei UI.
const DefaultUIFamily = UIPrimary + ", " + PlatformUIFallback

// GDIUIFamily is a Win32 GDI-safe single face name (CreateFontW takes one
// face up to 31 characters with no CSS-style fallback list).
const GDIUIFamily = "Segoe UI"
