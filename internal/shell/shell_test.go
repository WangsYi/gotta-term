package shell

import "testing"

func TestParseWSLList(t *testing.T) {
	// `wsl -l -q` writes UTF-16LE without a BOM.
	utf16 := func(s string) []byte {
		var b []byte
		for _, r := range s {
			b = append(b, byte(r), byte(r>>8))
		}
		return b
	}
	got := ParseWSLList(utf16("archlinux\r\nUbuntu (Default)\r\n"))
	if len(got) != 2 || got[0] != "archlinux" || got[1] != "Ubuntu" {
		t.Fatalf("%v", got)
	}
	if got := ParseWSLList([]byte("archlinux\n")); len(got) != 1 || got[0] != "archlinux" {
		t.Fatalf("utf8: %v", got)
	}
	if got := ParseWSLList(utf16("\r\n")); len(got) != 0 {
		t.Fatalf("empty: %v", got)
	}
}

func TestAvailable(t *testing.T) {
	for _, s := range Available() {
		t.Logf("%s %s %s", s.ID, s.Name, s.Path)
	}
}
