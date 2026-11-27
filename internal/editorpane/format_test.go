package editorpane

import (
	"strings"
	"testing"
)

func TestFormatSource(t *testing.T) {
	if out, err := formatSource("a.json", `{"b":[1,2],"a":{"x":1}}`); err != nil || !strings.Contains(out, "\n  \"b\": [") {
		t.Fatalf("json format: %q %v", out, err)
	}
	if _, err := formatSource("a.json", `{bad`); err == nil {
		t.Fatal("invalid json accepted")
	}
	src := "package main\nfunc f(){\n}"
	out, err := formatSource("a.go", src)
	if err != nil || !strings.Contains(out, "func f() {\n}") {
		t.Fatalf("go format: %q %v", out, err)
	}
	if _, err := formatSource("a.toml", "x = 1"); err != errNoFormatter {
		t.Fatalf("toml: %v", err)
	}
	if !formattable("a.json") || !formattable("a.GO") || formattable("a.txt") || formattable("a.yaml") {
		t.Fatal("formattable gate wrong")
	}
}
