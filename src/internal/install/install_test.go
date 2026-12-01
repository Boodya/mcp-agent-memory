package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSnippetStdioAndHTTP(t *testing.T) {
	s := Spec{Name: "memory", Exe: `C:\Program Files\mcp-memory.exe`}
	got, err := Snippet("claude-code", s)
	if err != nil || !strings.Contains(got, `"C:\Program Files\mcp-memory.exe" stdio`) {
		t.Fatalf("%q %v", got, err)
	}
	s.HTTP, s.URL, s.Token = true, "http://127.0.0.1:8765/mcp", "tok"
	got, _ = Snippet("vscode", s)
	if !strings.Contains(got, `"type": "http"`) || !strings.Contains(got, "Bearer tok") {
		t.Fatal(got)
	}
	if _, err := Snippet("claude-desktop", s); err == nil {
		t.Fatal("claude-desktop must reject http")
	}
	if _, err := Snippet("nope", s); err == nil {
		t.Fatal("unknown client accepted")
	}
}

func TestApplyMergesExistingConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cfgPath := filepath.Join(home, ".cursor", "mcp.json")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte(`{"mcpServers":{"other":{"command":"x"}},"keep":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply("cursor", Spec{Name: "memory", Exe: "/bin/mcp-memory"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(cfgPath)
	for _, want := range []string{`"other"`, `"keep"`, `"memory"`, `"stdio"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("missing %s in %s", want, b)
		}
	}
	if _, err := os.Stat(cfgPath + ".bak"); err != nil {
		t.Error("no backup written")
	}
}
