package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorkspaceDownloadRemoteHTMLQuickOpensInDefaultBrowser(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	gotCh := make(chan string, 1)
	w.onOpenLocalFile = func(p string) {
		gotCh <- p
	}

	body := "<!doctype html><html><body><h1>Report</h1></body></html>"
	w.downloadRemoteFile(nil, "/srv/app/report.html", []byte(body), false, true)

	select {
	case dst := <-gotCh:
		if !strings.Contains(filepath.ToSlash(dst), "gotta-html-preview/") || filepath.Ext(dst) != ".html" {
			t.Fatalf("unexpected temp preview path: %q", dst)
		}
		b, err := os.ReadFile(dst)
		if err != nil {
			t.Fatalf("read downloaded preview: %v", err)
		}
		if string(b) != body {
			t.Fatalf("downloaded content = %q, want %q", string(b), body)
		}
		_ = os.Remove(dst)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for onOpenLocalFile callback")
	}
}
