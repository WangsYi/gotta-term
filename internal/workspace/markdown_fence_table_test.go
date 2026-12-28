package workspace

import (
	"strings"
	"testing"
)

func TestMarkdownTableAndNestedCodeFenceParsing(t *testing.T) {
	src := strings.Join([]string{
		"## 第一章",
		"",
		"| 语法 | 示例 | 说明 |",
		"| --- | :---: | ---: |",
		"| 管道符 | `a \\| b` | `a | b` |",
		"| 代码块 | ```go | 不会破坏后续 |",
		"",
		"## 第二章",
		"",
		"````markdown",
		"```go",
		"fmt.Println(\"nested\")",
		"```",
		"````",
		"",
		"## 第三章",
		"",
		"~~~sh",
		"echo ok",
		"```not-a-close",
		"~~~",
		"",
		"```inline code```",
		"",
		"## 第四章",
		"",
		"```go",
		"func ok() {}",
		"```",
	}, "\n")

	blks := parseMarkdownBlocksUncached(src)

	var headings []string
	var codes []mdBlock
	var tables []mdBlock
	for _, b := range blks {
		switch b.kind {
		case mdHeading:
			headings = append(headings, b.text)
		case mdCode:
			codes = append(codes, b)
		case mdTable:
			tables = append(tables, b)
		}
	}

	wantHeadings := []string{"第一章", "第二章", "第三章", "第四章"}
	if strings.Join(headings, ",") != strings.Join(wantHeadings, ",") {
		t.Fatalf("headings = %v, want %v (blocks=%+v)", headings, wantHeadings, blks)
	}
	if len(tables) != 1 || len(tables[0].rows) != 3 {
		t.Fatalf("expected 1 table with 3 rows, got %+v", tables)
	}
	if got := len(tables[0].rows[1]); got != 3 {
		t.Fatalf("expected 3 cells in row 1 with escaped/code pipes, got %d: %+v", got, tables[0].rows[1])
	}
	if len(codes) != 3 {
		t.Fatalf("expected 3 code blocks (4-tick, tilde, go), got %d: %+v", len(codes), codes)
	}
	if !strings.Contains(codes[0].text, "```go") || !strings.Contains(codes[0].text, "nested") {
		t.Fatalf("nested 3-backtick block was split prematurely: %+v", codes[0])
	}
	if !strings.Contains(codes[1].text, "```not-a-close") {
		t.Fatalf("tilde fence closed prematurely on backticks: %+v", codes[1])
	}
	if codes[2].lang != "go" || codes[2].text != "func ok() {}" {
		t.Fatalf("unexpected trailing go block: %+v", codes[2])
	}
}
