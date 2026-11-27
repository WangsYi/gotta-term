package i18n

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestEnglishFallback(t *testing.T) {
	Set("en")
	if got := T("terminal.menu.copy"); got != "Copy" {
		t.Fatalf("en: %q", got)
	}
	if got := T("terminal.menu.copy_output"); got != "Copy output" {
		t.Fatalf("en: %q", got)
	}
}

func TestChineseLookup(t *testing.T) {
	Set("zh-CN")
	defer Set("en")
	got := T("terminal.menu.copy")
	if got != "复制" {
		t.Fatalf("zh: %q", got)
	}
	// empty zh translation falls back to English
	if got := T("gotta.block.filter_case"); got != "Aa" {
		t.Fatalf("fallback: %q", got)
	}
}

func TestPlaceholders(t *testing.T) {
	Set("en")
	if got := T("terminal.bookmarks.lines_omitted", 4); got != "(4 lines omitted)..." {
		t.Fatalf("ph: %q", got)
	}
	Set("zh-CN")
	defer Set("en")
	if got := T("terminal.bookmarks.lines_omitted", 1); got != "（已省略 1 行）..." {
		t.Fatalf("zh ph: %q", got)
	}
}

func TestUnknownKeyReturnsKey(t *testing.T) {
	if got := T("no.such.key.ever"); got != "no.such.key.ever" {
		t.Fatalf("unknown: %q", got)
	}
}

// Every i18n.T("literal") call in the source must resolve to a table
// entry — a miss renders the raw key.
func TestAllLookupKeysExist(t *testing.T) {
	seen := map[string]string{}
	err := filepath.Walk("..", func(path string, fi os.FileInfo, err error) error {
		if err != nil || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "T" {
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if ok && lit.Kind == token.STRING {
				key := strings.Trim(lit.Value, `"`)
				seen[key] = path
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var missing []string
	for k, path := range seen {
		if _, ok := messages[k]; !ok {
			missing = append(missing, k+" ("+path+")")
		}
	}
	if len(missing) > 0 {
		t.Fatalf("%d keys missing: %v", len(missing), missing)
	}
}

// Keymap I18N keys (binding descriptions in menus/settings) must all
// resolve too — they are referenced by field, not an i18n.T call site.
func TestKeymapKeysExist(t *testing.T) {
	data, err := os.ReadFile("../keymap/keymap.go")
	if err != nil {
		t.Skip(err)
	}
	re := regexp.MustCompile(`I18N:\s*"([^"]+)"`)
	var missing []string
	for _, m := range re.FindAllStringSubmatch(string(data), -1) {
		if _, ok := messages[m[1]]; !ok {
			missing = append(missing, m[1])
		}
	}
	if len(missing) > 0 {
		t.Fatalf("keymap keys missing: %v", missing)
	}
}

// Every entry needs an English string; Chinese may be empty (falls
// back) but not accidentally English-quoted.
func TestTableSanity(t *testing.T) {
	for k, v := range messages {
		if v[0] == "" {
			t.Fatalf("%s: empty English", k)
		}
	}
}
