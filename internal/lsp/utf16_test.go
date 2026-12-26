package lsp

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestUTF16Conversion_ASCII_CJK_Emoji_CRLF(t *testing.T) {
	// Line 0: "hi 世界\r\n" -> h(0), i(1), ' '(2), 世(3), 界(4), \r\n
	// Line 1: "a🚀b\n"     -> a(0), 🚀(1..2 UTF-16, 4 UTF-8 bytes), b(3)
	// Line 2: "end"
	text := "hi 世界\r\na🚀b\nend"

	// Verify UTF16Len helper.
	if got := UTF16Len("世界"); got != 2 {
		t.Fatalf("UTF16Len(世界) = %d, want 2", got)
	}
	if got := UTF16Len("🚀"); got != 2 {
		t.Fatalf("UTF16Len(🚀) = %d, want 2", got)
	}
	if got := UTF16Len("a🚀世"); got != 4 {
		t.Fatalf("UTF16Len(a🚀世) = %d, want 4", got)
	}

	// Byte offsets:
	// "hi " = 3 bytes
	// "世" = 3 bytes (3..6)
	// "界" = 3 bytes (6..9)
	// "\r\n" = 2 bytes (9..11)
	// "a" = 1 byte (11..12)
	// "🚀" = 4 bytes (12..16)
	// "b" = 1 byte (16..17)
	// "\n" = 1 byte (17..18)
	// "end" = 3 bytes (18..21)
	cases := []struct {
		off int
		pos Position
	}{
		{0, Position{0, 0}},
		{3, Position{0, 3}},  // before 世
		{6, Position{0, 4}},  // before 界
		{9, Position{0, 5}},  // end of line 0 (before \r\n)
		{11, Position{1, 0}}, // start of line 1 ('a')
		{12, Position{1, 1}}, // start of 🚀
		{16, Position{1, 3}}, // 'b' after 🚀 (surrogate pair = 2 UTF-16 units)
		{17, Position{1, 4}}, // end of line 1 (before \n)
		{18, Position{2, 0}}, // start of line 2 ('e')
		{21, Position{2, 3}}, // EOF
	}

	for _, tc := range cases {
		gotPos := UTF8OffsetToPosition(text, tc.off)
		if gotPos != tc.pos {
			t.Errorf("UTF8OffsetToPosition(%d) = %+v, want %+v", tc.off, gotPos, tc.pos)
		}
		gotOff := PositionToUTF8Offset(text, tc.pos)
		if gotOff != tc.off {
			t.Errorf("PositionToUTF8Offset(%+v) = %d, want %d", tc.pos, gotOff, tc.off)
		}
	}

	// Exhaustive round-trip over every rune boundary (excluding the '\n' byte
	// inside a '\r\n' pair which is part of the same line ending).
	for i := 0; i <= len(text); {
		if i > 0 && i < len(text) && text[i-1] == '\r' && text[i] == '\n' {
			i++
			continue
		}
		pos := UTF8OffsetToPosition(text, i)
		back := PositionToUTF8Offset(text, pos)
		if back != i {
			t.Errorf("round-trip failed at byte %d -> %+v -> %d", i, pos, back)
		}
		if i == len(text) {
			break
		}
		_, sz := utf8.DecodeRuneInString(text[i:])
		i += sz
	}
}

func TestUTF16Conversion_EdgeClamping(t *testing.T) {
	text := "a🚀b\r\ncd"

	// Negative offsets/positions clamp cleanly.
	if got := UTF8OffsetToPosition(text, -5); got != (Position{0, 0}) {
		t.Errorf("negative byteOff = %+v, want {0,0}", got)
	}
	if got := PositionToUTF8Offset(text, Position{-1, 5}); got != 0 {
		t.Errorf("negative line = %d, want 0", got)
	}
	if got := PositionToUTF8Offset(text, Position{1, -3}); got != 8 {
		t.Errorf("negative char on line 1 = %d, want 8", got)
	}

	// Mid-surrogate-pair UTF-16 character (char=2 is inside 🚀 spanning 1..3)
	// snaps safely to start of 🚀 (byte 1) so it never splits UTF-8.
	if got := PositionToUTF8Offset(text, Position{0, 2}); got != 1 {
		t.Errorf("mid-surrogate char=2 = %d, want 1", got)
	}

	// Mid-UTF-8 byte offset inside 🚀 (byte 3) snaps to start of 🚀 (char=1).
	if got := UTF8OffsetToPosition(text, 3); got != (Position{0, 1}) {
		t.Errorf("mid-rune byte 3 = %+v, want {0,1}", got)
	}

	// Character past EOL clamps to before \r\n (byte 6 = len("a🚀b")).
	if got := PositionToUTF8Offset(text, Position{0, 999}); got != 6 {
		t.Errorf("char past EOL = %d, want 6", got)
	}

	// Line past EOF clamps to len(text).
	if got := PositionToUTF8Offset(text, Position{99, 0}); got != len(text) {
		t.Errorf("line past EOF = %d, want %d", got, len(text))
	}

	// Standalone CR line endings.
	crText := "ab\rcd"
	if got := UTF8OffsetToPosition(crText, 3); got != (Position{1, 0}) {
		t.Errorf("standalone CR pos = %+v, want {1,0}", got)
	}
	if got := PositionToUTF8Offset(crText, Position{1, 1}); got != 4 {
		t.Errorf("standalone CR off = %d, want 4", got)
	}
}

func TestComputeIncrementalChange(t *testing.T) {
	pairs := [][2]string{
		{"hello world", "hello 世界 world"},
		{"line1\r\nline2\r\nline3", "line1\r\nline🚀two\r\nline3"},
		{"a🚀b", "a🎉b"},
		{"foo\nbar\nbaz", "foo\nbaz"},
		{"", "inserted"},
		{"deleted", ""},
		{"same text", "same text"},
		{"a\r\nb", "a\nb"},
		{"a\nb", "a\r\nb"},
		{"package a\n", "package a\nvar X = 1\n"},
		{"package a\nvar X = 1\n", "package a\n"},
		{"世", "中"},
		{"🚀", "🎉"},
		{"prefix", "prefix🚀suffix"},
	}

	for _, p := range pairs {
		oldText, newText := p[0], p[1]
		ev := ComputeIncrementalChange(oldText, newText)
		if ev.Range == nil {
			t.Fatalf("expected non-nil Range for %q -> %q", oldText, newText)
		}
		got, err := ApplyTextEdits(oldText, []TextEdit{{Range: *ev.Range, NewText: ev.Text}})
		if err != nil {
			t.Fatalf("ApplyTextEdits(%q -> %q): %v", oldText, newText, err)
		}
		if got != newText {
			t.Errorf("incremental apply(%q -> %q) = %q, want %q (range=%+v, text=%q)",
				oldText, newText, got, newText, *ev.Range, ev.Text)
		}
	}
}

func TestURIPathConversion(t *testing.T) {
	// Windows drive letter round-trip & space/special encoding.
	uri := PathToURI(`E:\work\my project\file#1.go`)
	wantURI := "file:///E:/work/my%20project/file%231.go"
	if uri != wantURI {
		t.Fatalf("PathToURI = %q, want %q", uri, wantURI)
	}

	back, err := ParseURI(uri)
	if err != nil {
		t.Fatalf("ParseURI(%q): %v", uri, err)
	}
	if runtime.GOOS == "windows" {
		if back != `E:\work\my project\file#1.go` {
			t.Errorf("ParseURI = %q, want Windows path", back)
		}
	}

	// Lowercase percent-encoded drive colon (common from OmniSharp / Pyright / Roslyn).
	p2, err := ParseURI("file:///c%3A/Users/dev/App%20Name/Program.cs")
	if err != nil {
		t.Fatalf("ParseURI percent-encoded drive: %v", err)
	}
	if runtime.GOOS == "windows" {
		if p2 != `C:\Users\dev\App Name\Program.cs` {
			t.Errorf("ParseURI percent-encoded drive = %q", p2)
		}
	} else {
		if p2 != "C:/Users/dev/App Name/Program.cs" {
			t.Errorf("ParseURI percent-encoded drive = %q", p2)
		}
	}

	// NormalizeURI matches variants of the same Windows path.
	if runtime.GOOS == "windows" {
		u1 := NormalizeURI("file:///E:/Proj/Main.cs")
		u2 := NormalizeURI("file:///e%3A/proj/main.cs")
		if u1 != u2 {
			t.Errorf("NormalizeURI mismatch: %q vs %q", u1, u2)
		}
	}

	// UNC path.
	uncURI := PathToURI(`\\filesrv\share\repo\lib.rs`)
	if uncURI != "file://filesrv/share/repo/lib.rs" {
		t.Errorf("UNC PathToURI = %q", uncURI)
	}
	uncBack, err := ParseURI(uncURI)
	if err != nil {
		t.Fatalf("UNC ParseURI: %v", err)
	}
	if runtime.GOOS == "windows" && uncBack != `\\filesrv\share\repo\lib.rs` {
		t.Errorf("UNC ParseURI = %q", uncBack)
	}

	// POSIX path.
	posixURI := PathToURI("/home/user/项目/main.py")
	if !strings.HasPrefix(posixURI, "file:///home/user/") {
		t.Errorf("POSIX PathToURI = %q", posixURI)
	}
	posixBack, err := ParseURI(posixURI)
	if err != nil {
		t.Fatalf("POSIX ParseURI: %v", err)
	}
	if !strings.HasSuffix(filepath.ToSlash(posixBack), "/home/user/项目/main.py") {
		t.Errorf("POSIX ParseURI = %q", posixBack)
	}
}

func TestApplyTextEditsAndWorkspaceEdit(t *testing.T) {
	// Reverse sorting + same-position multiple insertions preserve original order.
	src := "func foo(a int) {\r\n\treturn foo(a)\r\n}"
	edits := []TextEdit{
		{Range: Range{Start: Position{0, 5}, End: Position{0, 8}}, NewText: "bar"},
		{Range: Range{Start: Position{1, 8}, End: Position{1, 11}}, NewText: "bar"},
	}
	got, err := ApplyTextEdits(src, edits)
	if err != nil {
		t.Fatalf("ApplyTextEdits: %v", err)
	}
	want := "func bar(a int) {\r\n\treturn bar(a)\r\n}"
	if got != want {
		t.Fatalf("ApplyTextEdits = %q, want %q", got, want)
	}

	// Multiple zero-width insertions at identical offset keep slice order.
	ins, err := ApplyTextEdits("ab", []TextEdit{
		{Range: Range{Start: Position{0, 1}, End: Position{0, 1}}, NewText: "1"},
		{Range: Range{Start: Position{0, 1}, End: Position{0, 1}}, NewText: "2"},
	})
	if err != nil || ins != "a12b" {
		t.Fatalf("same-offset insertions = %q, err=%v, want a12b", ins, err)
	}

	// Overlapping edits fail cleanly instead of corrupting text.
	_, err = ApplyTextEdits("abcdef", []TextEdit{
		{Range: Range{Start: Position{0, 1}, End: Position{0, 4}}, NewText: "X"},
		{Range: Range{Start: Position{0, 3}, End: Position{0, 5}}, NewText: "Y"},
	})
	if err == nil {
		t.Fatal("expected error for overlapping edits")
	}

	// ApplyWorkspaceEdit across an open buffer, an on-disk file, and resource ops.
	dir := t.TempDir()
	openPath := filepath.Join(dir, "open.go")
	diskPath := filepath.Join(dir, "disk.go")
	createdPath := filepath.Join(dir, "sub", "new.go")
	renamedOld := filepath.Join(dir, "old.go")
	renamedNew := filepath.Join(dir, "moved.go")
	deletedPath := filepath.Join(dir, "obsolete.go")

	if err := os.WriteFile(openPath, []byte("disk oldFoo"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(diskPath, []byte("package p\r\nvar x = oldFoo\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(renamedOld, []byte("package p\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(deletedPath, []byte("bye"), 0o644); err != nil {
		t.Fatal(err)
	}

	we := WorkspaceEdit{
		DocumentChanges: []DocumentChange{
			{
				TextDocumentEdit: &TextDocumentEdit{
					TextDocument: OptionalVersionedTextDocumentIdentifier{URI: PathToURI(openPath)},
					Edits: []TextEdit{
						{Range: Range{Start: Position{0, 7}, End: Position{0, 13}}, NewText: "newFoo"},
					},
				},
			},
			{
				TextDocumentEdit: &TextDocumentEdit{
					TextDocument: OptionalVersionedTextDocumentIdentifier{URI: PathToURI(diskPath)},
					Edits: []TextEdit{
						{Range: Range{Start: Position{1, 8}, End: Position{1, 14}}, NewText: "newFoo"},
					},
				},
			},
			{CreateFile: &CreateFile{Kind: "create", URI: PathToURI(createdPath)}},
			{
				TextDocumentEdit: &TextDocumentEdit{
					TextDocument: OptionalVersionedTextDocumentIdentifier{URI: PathToURI(createdPath)},
					Edits: []TextEdit{
						{Range: Range{Start: Position{0, 0}, End: Position{0, 0}}, NewText: "package sub\n"},
					},
				},
			},
			{RenameFile: &RenameFile{Kind: "rename", OldURI: PathToURI(renamedOld), NewURI: PathToURI(renamedNew)}},
			{DeleteFile: &DeleteFile{Kind: "delete", URI: PathToURI(deletedPath)}},
		},
	}

	res, err := ApplyWorkspaceEdit(we, ApplyWorkspaceEditOptions{
		ReadBuffer: func(p string) (string, bool) {
			if NormalizePath(p) == NormalizePath(openPath) {
				return "buffer oldFoo", true
			}
			return "", false
		},
		WriteDisk: true,
	})
	if err != nil {
		t.Fatalf("ApplyWorkspaceEdit: %v", err)
	}

	if res.UpdatedBuffers[openPath] != "buffer newFoo" {
		t.Errorf("UpdatedBuffers[open] = %q, want %q", res.UpdatedBuffers[openPath], "buffer newFoo")
	}
	// Open file on disk should NOT have been overwritten (editor buffer owns it).
	rawOpen, _ := os.ReadFile(openPath)
	if string(rawOpen) != "disk oldFoo" {
		t.Errorf("open file on disk was overwritten: %q", string(rawOpen))
	}

	// Non-open disk file should be updated with CRLF preserved.
	rawDisk, _ := os.ReadFile(diskPath)
	if string(rawDisk) != "package p\r\nvar x = newFoo\r\n" {
		t.Errorf("disk file = %q", string(rawDisk))
	}

	// Created + edited file exists with content.
	rawNew, err := os.ReadFile(createdPath)
	if err != nil || string(rawNew) != "package sub\n" {
		t.Errorf("created file = %q, err=%v", string(rawNew), err)
	}

	// Renamed file moved.
	if _, err := os.Stat(renamedNew); err != nil {
		t.Errorf("renamed target missing: %v", err)
	}
	if _, err := os.Stat(renamedOld); !os.IsNotExist(err) {
		t.Errorf("renamed source still exists")
	}

	// Deleted file removed.
	if _, err := os.Stat(deletedPath); !os.IsNotExist(err) {
		t.Errorf("deleted file still exists")
	}
}
