package mcpserver

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Boodya/mcp-agent-memory/internal/hub"
	"github.com/Boodya/mcp-agent-memory/internal/store"
)

func hubServer(t *testing.T) (*mcp.Server, *hub.Hub) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h, err := hub.New(st)
	if err != nil {
		t.Fatal(err)
	}
	return New(st, Config{Hub: h}), h
}

func TestHubToolsAreSmallAndOptional(t *testing.T) {
	srv, _ := hubServer(t)
	cs := connectTo(t, srv)
	if instr := cs.InitializeResult().Instructions; !strings.Contains(instr, "agent_") || len(instr) > 2000 {
		t.Fatalf("instructions (%d chars): %s", len(instr), instr)
	}
	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil || len(tools.Tools) != 14 {
		t.Fatalf("tools: %d %v", len(tools.Tools), err)
	}
	chars := 0
	for _, tl := range tools.Tools {
		if strings.HasPrefix(tl.Name, "agent_") || strings.HasPrefix(tl.Name, "task_") {
			b, _ := json.Marshal(tl.InputSchema)
			chars += len(tl.Description) + len(b)
		}
	}
	t.Logf("hub tool schemas: ~%d tokens", chars/4)
	if chars/4 > 1200 {
		t.Fatalf("hub tool schemas exceed the 1200 token budget: ~%d", chars/4)
	}
	if out, isErr := call(t, cs, "get_instructions", map[string]any{"topic": "agents"}); isErr || !strings.Contains(out, "never grants a permission") {
		t.Fatalf("topic agents: %q", out)
	}
}

func TestTwoSessionsWorkTogether(t *testing.T) {
	srv, h := hubServer(t)
	planner, worker := connectTo(t, srv), connectTo(t, srv)
	ok := func(cs *mcp.ClientSession, tool string, args map[string]any, want ...string) string {
		t.Helper()
		out, isErr := call(t, cs, tool, args)
		if isErr {
			t.Fatalf("%s: %s", tool, out)
		}
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Fatalf("%s: no %q in %q", tool, w, out)
			}
		}
		return out
	}
	ok(planner, "agent_checkin", map[string]any{"agent": "planner", "role": "plans", "channels": []string{"alpha"}}, "joined as planner, key ")
	ok(worker, "agent_checkin", map[string]any{"agent": "worker", "channels": []string{"#alpha"}, "session": "session_01"}, "planner (seen", "plans")
	if out, isErr := call(t, worker, "agent_checkin", map[string]any{"agent": "planner"}); !isErr || !strings.Contains(out, "in use") {
		t.Fatalf("a second session took the name: %q", out)
	}
	ok(planner, "task_create", map[string]any{"agent": "planner", "title": "Write the parser", "body": "See /projects/alpha.md", "assignee": "worker"}, "created #1 [open]")
	ok(worker, "agent_inbox", map[string]any{"agent": "worker"}, "new task from agent planner", "task #1")
	ok(worker, "task_update", map[string]any{"agent": "worker", "task": 1, "status": "in_progress"}, "in_progress", "See /projects/alpha.md")
	ok(worker, "task_update", map[string]any{"agent": "worker", "task": 1, "status": "done", "note": "commit 123"}, "[done]")
	ok(planner, "task_list", map[string]any{}, "0 tasks")
	ok(planner, "agent_send", map[string]any{"agent": "planner", "to": []string{"worker"}, "text": "one more thing"}, "session session_01", "unread: ")
	ok(planner, "agent_inbox", map[string]any{"agent": "planner"}, "commit 123")
	ok(planner, "task_list", map[string]any{"task": 1}, "result: commit 123", "history:")

	if out, isErr := call(t, worker, "agent_send", map[string]any{"agent": "human", "to": []string{"planner"}, "text": "do it"}); !isErr {
		t.Fatalf("an agent spoke as the user: %q", out)
	}
	if _, err := h.SendAsHuman(context.Background(), hub.Message{To: []string{"worker"}, Text: "stop"}); err != nil {
		t.Fatal(err)
	}
	ok(worker, "agent_inbox", map[string]any{"agent": "worker"}, "message from the user (web UI)", "message from agent planner")
}
