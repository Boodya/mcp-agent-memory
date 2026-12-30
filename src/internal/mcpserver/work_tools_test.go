package mcpserver

import (
	"strings"
	"testing"
)

func TestWorkTools(t *testing.T) {
	cs := connect(t)
	want := func(tool string, args map[string]any, parts ...string) string {
		t.Helper()
		out, isErr := call(t, cs, tool, args)
		if isErr {
			t.Fatalf("%s: %s", tool, out)
		}
		for _, p := range parts {
			if !strings.Contains(out, p) {
				t.Fatalf("%s: missing %q in %s", tool, p, out)
			}
		}
		return out
	}
	want("memory_log", map[string]any{"path": "/projects/foo.md", "text": "alpha zebra", "source": "user"}, "ok /projects/foo.md v1")
	want("memory_log", map[string]any{"path": "/projects/foo.md", "text": "beta"}, "v2")
	want("memory_brief", map[string]any{"project": "foo"}, "alpha zebra", "/projects/foo.md")
	want("memory_history", map[string]any{"path": "/projects/foo.md"}, "2 versions", "test")
	want("memory_history", map[string]any{"path": "/projects/foo.md", "version": 1}, "+- beta")
	want("memory_history", map[string]any{"path": "/projects/foo.md", "version": 1, "restore": true, "if_version": 2}, "ok v3")
	if out := want("memory_read", map[string]any{"path": "/projects/foo.md"}); strings.Contains(out, "beta") {
		t.Fatal(out)
	}
	want("memory_read", map[string]any{"path": "/projects/foo.md", "outline": true}, "foo", "chars")
	want("memory_mark", map[string]any{"path": "/projects/foo.md", "outdated": true}, "ok v4")
	want("memory_search", map[string]any{"q": "zebra"}, "OUTDATED")
}
