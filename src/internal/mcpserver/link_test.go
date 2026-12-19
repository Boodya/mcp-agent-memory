package mcpserver

import (
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestNoteURL(t *testing.T) {
	cases := []struct{ base, path, slug, want string }{
		{"https://m.example.com", "/reports/weekly.md", "", "https://m.example.com/ui/note/reports/weekly.md"},
		{"https://m.example.com/", "/a b/ч.md", "итоги", "https://m.example.com/ui/note/a%20b/%D1%87.md#%D0%B8%D1%82%D0%BE%D0%B3%D0%B8"},
		{"http://h:8765", "/x.md", "s-1", "http://h:8765/ui/note/x.md#s-1"},
	}
	for _, c := range cases {
		if got := noteURL(c.base, c.path, c.slug); got != c.want {
			t.Errorf("noteURL(%q,%q,%q) = %q, want %q", c.base, c.path, c.slug, got, c.want)
		}
	}
}

func TestCleanBase(t *testing.T) {
	good := map[string]string{
		"https://m.example.com":   "https://m.example.com",
		" https://m.example.com/": "https://m.example.com",
		"http://localhost:8765":   "http://localhost:8765",
	}
	for in, want := range good {
		if got := cleanBase(in); got != want {
			t.Errorf("cleanBase(%q) = %q, want %q", in, got, want)
		}
	}
	for _, bad := range []string{"", "javascript:alert(1)", "ftp://x", "//x", "https://u:p@x", "https://x?q=1", "https://x#f", "m.example.com"} {
		if got := cleanBase(bad); got != "" {
			t.Errorf("cleanBase(%q) = %q, want empty", bad, got)
		}
	}
}

func TestGetLink(t *testing.T) {
	cs := connect(t) // no PublicURL, in-memory transport: no headers
	call(t, cs, "memory_write", map[string]any{
		"path": "/reports/weekly.md", "body": "# Weekly\n\n## Итоги недели\n\n- done\n", "summary": "weekly report", "if_version": "new"})

	out, isErr := call(t, cs, "get_link", map[string]any{"path": "/reports/weekly.md"})
	if !isErr || !strings.Contains(out, "--public-url") {
		t.Fatalf("without a public URL want a configuration error, got %v %q", isErr, out)
	}
	if out, isErr = call(t, cs, "get_link", map[string]any{"path": "/nope.md"}); !isErr {
		t.Fatalf("missing note must be an error: %q", out)
	}
}

func TestPublicBase(t *testing.T) {
	mk := func(h map[string]string) *mcp.CallToolRequest {
		hd := http.Header{}
		for k, v := range h {
			hd.Set(k, v)
		}
		return &mcp.CallToolRequest{Extra: &mcp.RequestExtra{Header: hd}}
	}
	s := &server{}
	if got := s.publicBase(mk(map[string]string{"Host": "memory.example.com", "X-Forwarded-Proto": "https"})); got != "https://memory.example.com" {
		t.Errorf("proxied: %q", got)
	}
	if got := s.publicBase(mk(map[string]string{"Host": "127.0.0.1:8765"})); got != "http://127.0.0.1:8765" {
		t.Errorf("direct: %q", got)
	}
	if got := s.publicBase(mk(map[string]string{"Host": "evil.com/x?y", "X-Forwarded-Proto": "https"})); got != "" {
		t.Errorf("hostile Host must be rejected, got %q", got)
	}
	if got := s.publicBase(&mcp.CallToolRequest{}); got != "" {
		t.Errorf("no headers: %q", got)
	}
	s.cfg.PublicURL = "https://fixed.example.com/"
	if got := s.publicBase(mk(map[string]string{"Host": "other.com"})); got != "https://fixed.example.com" {
		t.Errorf("configured URL must win: %q", got)
	}
}
