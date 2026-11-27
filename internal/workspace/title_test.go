package workspace

import "testing"

// A shell names its tab after its working directory: the strip and the
// navigator show the last segment, not a path whose prompt already says
// where it is.
func TestTabTitleShortensPaths(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{`C:\Users\dev\AppData\Local\Programs\gotta`, "gotta"},
		{`C:/Users/dev`, "dev"},
		{"/home/dev", "dev"},
		{"~/work/gotta/", "gotta"},
		{`\\server\share\dir`, "dir"},
		{`C:\`, `C:\`},
		{"/", "/"},
		{"pwsh", "pwsh"},
		{"vim notes.md", "vim notes.md"},
		{`Administrator: C:\Windows\System32`, `Administrator: C:\Windows\System32`},
		{"", ""},
	} {
		if got := tabTitle(tc.in); got != tc.want {
			t.Errorf("tabTitle(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
