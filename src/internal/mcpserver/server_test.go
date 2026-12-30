package mcpserver

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Boodya/mcp-agent-memory/internal/store"
)

func connect(t *testing.T) *mcp.ClientSession {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return connectTo(t, New(st, Config{Canary: "ЖИРАФ-17"}))
}

func connectTo(t *testing.T, srv *mcp.Server) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	ct, stp := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, stp, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, tool string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	return sb.String(), res.IsError
}

func TestToolsAndInstructions(t *testing.T) {
	cs := connect(t)
	ctx := context.Background()

	if instr := cs.InitializeResult().Instructions; !strings.Contains(instr, "ЖИРАФ-17") || len(instr) > 2000 {
		t.Fatalf("instructions (%d chars): %s", len(instr), instr)
	}
	tools, err := cs.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 12 {
		t.Fatalf("tools: %v %v", len(tools.Tools), err)
	}
	schemaChars := 0
	for _, tl := range tools.Tools {
		schemaChars += len(tl.Description)
		if b, err := json.Marshal(tl.InputSchema); err == nil {
			schemaChars += len(b)
		}
	}
	t.Logf("tool schemas: %d chars (~%d tokens)", schemaChars, schemaChars/4)
	if schemaChars/4 > 1400 {
		t.Fatalf("tool schemas exceed the 1400 token budget: ~%d", schemaChars/4)
	}
}

func TestWorkflow(t *testing.T) {
	cs := connect(t)
	body := "# Azure Functions\n\n## Plans\n\n- consumption: cheap, cold start\n\n## Notes\n\n- use Key Vault\n"
	out, isErr := call(t, cs, "memory_write", map[string]any{
		"path": "/topics/azure-functions.md", "body": body, "summary": "Azure Functions hosting plans", "if_version": "new",
		"aliases": []string{"функции азур"},
	})
	if isErr || !strings.HasPrefix(out, "ok v1 (created)") || !strings.Contains(out, "get_instructions") {
		t.Fatalf("write: %q err=%v", out, isErr)
	}

	out, _ = call(t, cs, "memory_search", map[string]any{"q": "функции азур"})
	if !strings.Contains(out, "/topics/azure-functions.md") || !strings.HasPrefix(out, "1 results") {
		t.Fatalf("search by alias: %q", out)
	}
	out, _ = call(t, cs, "memory_search", map[string]any{"q": "zzzzqqq"})
	if !strings.HasPrefix(out, "0 results") {
		t.Fatalf("miss: %q", out)
	}
	out, _ = call(t, cs, "memory_search", map[string]any{})
	if !strings.HasPrefix(out, "1 notes") {
		t.Fatalf("list: %q", out)
	}

	out, _ = call(t, cs, "memory_read", map[string]any{"path": "/topics/azure-functions.md#notes"})
	if !strings.Contains(out, "Key Vault") || strings.Contains(out, "consumption") || !strings.Contains(out, "v1") {
		t.Fatalf("section read: %q", out)
	}

	out, isErr = call(t, cs, "memory_append", map[string]any{"path": "/topics/azure-functions.md", "text": "- flex: fast start", "section": "plans", "if_version": 1})
	if isErr || strings.HasPrefix(out, "ok v2") == false {
		t.Fatalf("append: %q", out)
	}
	out, _ = call(t, cs, "memory_read", map[string]any{"path": "/topics/azure-functions.md"})
	if !strings.Contains(out, "- consumption: cheap, cold start\n- flex: fast start\n\n## Notes") {
		t.Fatalf("append placement: %q", out)
	}

	// stale version → conflict with current content
	out, isErr = call(t, cs, "memory_edit", map[string]any{"path": "/topics/azure-functions.md", "old": "cheap", "new": "cheapest", "if_version": 1})
	if !isErr || !strings.Contains(out, "CONFLICT") || !strings.Contains(out, "flex: fast start") {
		t.Fatalf("conflict: %q", out)
	}
	out, isErr = call(t, cs, "memory_edit", map[string]any{"path": "/topics/azure-functions.md", "old": "cheap", "new": "cheapest", "if_version": "2"})
	if isErr || !strings.HasPrefix(out, "ok v3") {
		t.Fatalf("edit: %q", out)
	}
	out, isErr = call(t, cs, "memory_edit", map[string]any{"path": "/topics/azure-functions.md", "old": "- ", "new": "* ", "if_version": 3})
	if !isErr || !strings.Contains(out, "occurs") {
		t.Fatalf("ambiguous edit: %q", out)
	}

	// after get_instructions the reminder disappears
	if out, _ = call(t, cs, "get_instructions", map[string]any{"topic": "search"}); !strings.Contains(out, "keywords") {
		t.Fatalf("instructions: %q", out)
	}
	out, _ = call(t, cs, "memory_edit", map[string]any{"path": "/topics/azure-functions.md", "old": "cheapest", "new": "cheap", "if_version": 3})
	if strings.Contains(out, "get_instructions") {
		t.Fatalf("reminder still shown: %q", out)
	}

	out, isErr = call(t, cs, "memory_write", map[string]any{"path": "/x.md", "body": "token ghp_abcdefghijklmnopqrstuvwxyz0123456789", "summary": "s", "if_version": "new"})
	if !isErr || !strings.Contains(out, "secret") {
		t.Fatalf("secret: %q", out)
	}
	out, isErr = call(t, cs, "memory_read", map[string]any{"path": "/topics/azure-function.md"})
	if !isErr || !strings.Contains(out, "not found") || !strings.Contains(out, "/topics/azure-functions.md") {
		t.Fatalf("not found: %q", out)
	}
	out, isErr = call(t, cs, "memory_delete", map[string]any{"path": "/topics/azure-functions.md", "if_version": 4})
	if isErr || !strings.HasPrefix(out, "ok deleted") {
		t.Fatalf("delete: %q", out)
	}
}

func TestReadTruncation(t *testing.T) {
	cs := connect(t)
	var sb strings.Builder
	sb.WriteString("# Big\n")
	for i := 0; i < 40; i++ {
		sb.WriteString("## Part" + string(rune('A'+i%26)) + string(rune('a'+i/26)) + "\n- line of text number that fills the space\n")
	}
	call(t, cs, "memory_write", map[string]any{"path": "/big.md", "body": sb.String(), "summary": "big", "if_version": "new"})
	out, _ := call(t, cs, "memory_read", map[string]any{"path": "/big.md", "max_chars": 500})
	if !strings.Contains(out, "[truncated:") || !strings.Contains(out, "sections:") {
		t.Fatalf("no truncation marker: %q", out)
	}
}

func TestParseVersionAndSince(t *testing.T) {
	for _, v := range []any{2.5, -1.0, true, "x"} {
		if _, err := parseVersion(v); err == nil {
			t.Errorf("parseVersion(%v) should fail", v)
		}
	}
	for v, want := range map[any]int{"new": 0, float64(0): 0, float64(7): 7, "v3": 3, "4": 4} {
		if got, err := parseVersion(v); err != nil || got != want {
			t.Errorf("parseVersion(%v) = %d, %v", v, got, err)
		}
	}
	if _, err := parseSince("9999999999999999d", time.Now()); err == nil {
		t.Error("absurd since should fail")
	}
}
