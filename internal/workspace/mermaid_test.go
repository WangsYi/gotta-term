package workspace

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
	"gotta/internal/theme"
)

func TestMermaidRenderAllTypesAndThemeResolution(t *testing.T) {
	samples := map[string]string{
		"flowchart": "flowchart TD\n  A[开始] --> B{是否有效?}\n  B -->|是| C[执行]\n  B -->|否| D[重试]\n  D --> B",
		"sequence":  "sequenceDiagram\n  Alice->>Bob: Hello\n  Bob-->>Alice: Hi!",
		"state":     "stateDiagram-v2\n  [*] --> Idle\n  Idle --> Running: start\n  Running --> [*]: done",
		"class":     "classDiagram\n  class Animal { +String name }\n  Animal <|-- Dog",
		"er":        "erDiagram\n  USER ||--o{ ORDER : places",
		"pie":       "pie title Pets\n  \"Dogs\" : 386\n  \"Cats\" : 85",
	}

	themes := []*ui.Theme{theme.Dark.UI(), theme.Light.UI()}
	for _, u := range themes {
		mode := "dark"
		if !u.Dark {
			mode = "light"
		}
		for name, src := range samples {
			raw, w, h, dt, err := renderMermaidSVG(src, u)
			if err != nil {
				t.Errorf("[%s/%s] render error: %v", mode, name, err)
				continue
			}
			if w <= 0 || h <= 0 || dt == "" {
				t.Errorf("[%s/%s] bad metrics w=%v h=%v dt=%q", mode, name, w, h, dt)
			}
			s := string(raw)
			if strings.Contains(s, "var(--") {
				t.Errorf("[%s/%s] unresolved CSS var in SVG: %s", mode, name, s)
			}
			if strings.Contains(s, "currentColor") {
				t.Errorf("[%s/%s] unresolved currentColor in SVG", mode, name)
			}
			if img, derr := ui.DecodeImage(raw); derr != nil || img == nil {
				t.Errorf("[%s/%s] ui.DecodeImage failed: %v", mode, name, derr)
			}
		}
	}
}

func TestDiagramCardViewSourceToggle(t *testing.T) {
	testStore(t)
	cache := newMDImageCache()
	src := "flowchart TD\n  A[Start] --> B{OK?}\n  B -->|Yes| C[Done]\n  B -->|No| D[Retry]"
	md := "```mermaid\n" + src + "\n```"

	tt := ui.NewTester(func(c *ui.Context) {
		renderMarkdown(c, theme.Dark.UI(), md, cache, mdCallbacks{})
	}, 900, 600)
	tt.Frame()

	// Default renders diagram view with "查看原文" toggle button.
	texts := strings.Join(tt.Texts(), " | ")
	if !strings.Contains(texts, i18n.T("gotta.diagram.view_source")) {
		t.Fatalf("expected View Source toggle button, got: %s", texts)
	}
	if strings.Contains(texts, "B{OK?}") {
		t.Fatalf("expected diagram view (not raw source) initially, got: %s", texts)
	}

	// Toggle to raw source view.
	toggleDiagramRaw(cache, src, nil)
	tt.Frame()
	texts = strings.Join(tt.Texts(), " | ")
	if !strings.Contains(texts, i18n.T("gotta.diagram.view_diagram")) {
		t.Fatalf("expected View Diagram toggle button in source mode, got: %s", texts)
	}
	if !strings.Contains(texts, "B{OK?}") && !strings.Contains(texts, "flowchart") {
		t.Fatalf("expected raw mermaid source visible, got: %s", texts)
	}
}
