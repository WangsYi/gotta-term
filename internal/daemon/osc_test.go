package daemon

import "testing"

func TestParseOSC7CwdStripsGottaSuffix(t *testing.T) {
	tests := []struct {
		name string
		uri  string
		want string
	}{
		{
			name: "windows_with_nonce",
			uri:  "file://HOST/C:/Users/wangs;gotta=abc123",
			want: "C:/Users/wangs",
		},
		{
			name: "windows_empty_nonce",
			uri:  "file://HOST/C:/Users/wangs;gotta=",
			want: "C:/Users/wangs",
		},
		{
			name: "posix_with_nonce",
			uri:  "file://host/home/wangs;gotta=xyz",
			want: "/home/wangs",
		},
		{
			name: "windows_without_suffix",
			uri:  "file://HOST/C:/Users/wangs",
			want: "C:/Users/wangs",
		},
		{
			name: "posix_escaped_space_with_nonce",
			uri:  "file://host/home/wangs/my%20repo;gotta=nonce42",
			want: "/home/wangs/my repo",
		},
		{
			name: "non_file_scheme_ignored",
			uri:  "https://example.com/C:/Users/wangs;gotta=abc",
			want: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseOSC7Cwd(tc.uri); got != tc.want {
				t.Fatalf("parseOSC7Cwd(%q) = %q, want %q", tc.uri, got, tc.want)
			}
		})
	}
}

func TestOSCScannerOSC7StripsGottaSuffix(t *testing.T) {
	var cwds []string
	sc := newOSCScanner(oscCallbacks{
		onCwd: func(cwd string) {
			cwds = append(cwds, cwd)
		},
	})
	sc.Feed([]byte("\x1b]7;file://HOST/C:/Users/wangs;gotta=abc123\x07"))
	sc.Feed([]byte("\x1b]7;file://HOST/C:/Users/wangs;gotta=\x1b\\"))
	sc.Feed([]byte("\x1b]7;file://host/home/wangs;gotta=xyz\x07"))

	want := []string{"C:/Users/wangs", "C:/Users/wangs", "/home/wangs"}
	if len(cwds) != len(want) {
		t.Fatalf("onCwd calls = %q, want %q", cwds, want)
	}
	for i := range want {
		if cwds[i] != want[i] {
			t.Fatalf("onCwd[%d] = %q, want %q", i, cwds[i], want[i])
		}
	}
}
