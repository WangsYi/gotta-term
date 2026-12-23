package workspace

import (
	"image/png"
	"os"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/theme"
)

func TestMarkdownTableLayoutNoDeadPaddingOrClip(t *testing.T) {
	fonts.Register()
	mdSrc := "### 测试表格\n\n" +
		"| 模块 | 协议 | 说明（多行换行测试） | 状态 | 备注 |\n" +
		"| --- | --- | --- | --- | --- |\n" +
		"| `driver_codex.go` | **Codex RPC** | 支持 `/btw` 临时分叉、子代理与原生权限审批流程，这里故意写得很长看看换行会不会被上下裁剪 | Ready | 正常 |\n" +
		"| `driver_acp.go` | ACP JSON-RPC | 第二行包含 `code_span` 与中文混合文本 gjpqy | Running | 进行中 |\n" +
		"| `driver_pi.go` | Pi RPC | 第三行最后一行测试底部裁剪问题 gjpqy | Done | 完成 |\n"

	tt := ui.NewTester(func(c *ui.Context) {
		th := theme.Dark.UI()
		c.SetTheme(th)
		ui.Scroll(c).Fill().Background(th.Background).Padding(16).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(520).Gap(8).Selectable().Children(func() {
				renderMarkdown(c, th, mdSrc, nil, mdCallbacks{})
			})
		})
	}, 580, 420)
	tt.Frame()

	hdr, okH := tt.Find("测试表格")
	col0, okC := tt.Find("模块")
	if !okH || !okC {
		t.Fatalf("missing table heading or header cell: okH=%v okC=%v texts=%v", okH, okC, tt.Texts())
	}
	// Heading bottom + 8px gap + 1px border + 7px padY = 16px expected (allow small tolerance).
	gap := col0.Y - (hdr.Y + hdr.H)
	if gap < 13 || gap > 20 {
		t.Fatalf("unexpected top padding gap above table header: %.2f (hdr=%+v col0=%+v)", gap, hdr, col0)
	}
	if col0.W > 140 {
		t.Fatalf("narrow header column stretched abnormally wide: %.2f", col0.W)
	}
	if os.Getenv("GOTTA_PROBE_SHOT") == "1" {
		if f, err := os.Create("../../build/scenes/probe-chat-md-table.png"); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
	}
}
