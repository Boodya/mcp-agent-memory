package export

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Boodya/mcp-agent-memory/internal/store"
)

func TestWriteAllowsDotDotPrefixedNames(t *testing.T) {
	dir := t.TempDir()
	n := &store.Note{Path: "/..foo/x.md", Title: "x", Summary: "s", Type: "topic", Body: "# x"}
	if c, err := Write([]*store.Note{n}, dir); err != nil || c != 1 {
		t.Fatalf("%d %v", c, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "..foo", "x.md")); err != nil {
		t.Fatal(err)
	}
}
