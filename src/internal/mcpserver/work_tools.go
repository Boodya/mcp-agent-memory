package mcpserver

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Boodya/mcp-agent-memory/internal/memory"
	"github.com/Boodya/mcp-agent-memory/internal/store"
)

type logIn struct {
	Path   string `json:"path" jsonschema:"e.g. /projects/foo-log.md"`
	Text   string `json:"text"`
	Source string `json:"source,omitempty" jsonschema:"user or agent: who the fact is from"`
	Date   string `json:"date,omitempty" jsonschema:"YYYY-MM-DD, default today"`
}

type briefIn struct {
	Project  string `json:"project,omitempty" jsonschema:"name, e.g. foo; omit for an overview"`
	MaxChars int    `json:"max_chars,omitempty" jsonschema:"default 8000, max 20000"`
}

type historyIn struct {
	Path      string `json:"path"`
	Version   int    `json:"version,omitempty" jsonschema:"show changes since it"`
	Text      bool   `json:"text,omitempty" jsonschema:"full text of it instead"`
	Restore   bool   `json:"restore,omitempty" jsonschema:"write it back; needs if_version"`
	IfVersion any    `json:"if_version,omitempty" `
}

type markIn struct {
	Path       string `json:"path"`
	Outdated   bool   `json:"outdated" jsonschema:"false clears the mark"`
	ReplacedBy string `json:"replaced_by,omitempty" `
}

func (s *server) registerWork(srv *mcp.Server) {
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: ptr(false)}
	rw := &mcp.ToolAnnotations{DestructiveHint: ptr(false), OpenWorldHint: ptr(false)}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "memory_brief",
		Description: "Start work on a project: preferences, overview, reminders, open items, latest entries and its notes, in one call.",
		Annotations: ro,
	}, s.memoryBrief)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "memory_log",
		Description: "Add a dated journal entry (progress, results, decisions). No read or version needed; splits full notes itself. due:YYYY-MM-DD in a line is a reminder.",
		Annotations: rw,
	}, s.memoryLog)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "memory_history",
		Description: "Earlier versions of a note: list, diff, restore.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(true), OpenWorldHint: ptr(false)},
	}, s.memoryHistory)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "memory_mark",
		Description: "Mark a note outdated instead of deleting it.",
		Annotations: rw,
	}, s.memoryMark)
}

func author(ctx context.Context, req *mcp.CallToolRequest) context.Context {
	return store.WithAuthor(ctx, clientName(req.Session))
}

func (s *server) memoryBrief(ctx context.Context, req *mcp.CallToolRequest, in briefIn) (*mcp.CallToolResult, any, error) {
	out, err := memory.Brief(ctx, s.st, in.Project, in.MaxChars, time.Now())
	if err != nil {
		return s.fail(ctx, req, "memory_brief", in.Project, err), nil, nil
	}
	return s.finish(ctx, req, store.Event{Tool: "memory_brief", Query: in.Project}, out, false), nil, nil
}

func (s *server) memoryLog(ctx context.Context, req *mcp.CallToolRequest, in logIn) (*mcp.CallToolResult, any, error) {
	n, err := memory.Log(author(ctx, req), s.st, memory.Entry{Path: in.Path, Text: in.Text, Source: in.Source, Date: in.Date})
	if err != nil {
		return s.fail(ctx, req, "memory_log", in.Path, err), nil, nil
	}
	return s.done(ctx, req, "memory_log", n.Path, fmt.Sprintf("ok %s v%d", n.Path, n.Version)), nil, nil
}

func (s *server) memoryMark(ctx context.Context, req *mcp.CallToolRequest, in markIn) (*mcp.CallToolResult, any, error) {
	n, err := memory.Mark(author(ctx, req), s.st, in.Path, in.Outdated, in.ReplacedBy, time.Now())
	if err != nil {
		return s.fail(ctx, req, "memory_mark", in.Path, err), nil, nil
	}
	return s.done(ctx, req, "memory_mark", n.Path, fmt.Sprintf("ok v%d", n.Version)), nil, nil
}

func (s *server) memoryHistory(ctx context.Context, req *mcp.CallToolRequest, in historyIn) (*mcp.CallToolResult, any, error) {
	failed := func(err error) (*mcp.CallToolResult, any, error) {
		return s.fail(ctx, req, "memory_history", in.Path, err), nil, nil
	}
	all, err := s.st.History(ctx, in.Path)
	if err != nil {
		return failed(err)
	}
	cur := all[0]
	ev := store.Event{Tool: "memory_history", Path: cur.Path}
	if in.Version == 0 {
		var sb strings.Builder
		fmt.Fprintf(&sb, "%s: %d versions kept", cur.Path, len(all))
		for i, r := range all {
			if i == 20 {
				fmt.Fprintf(&sb, "\n… %d older", len(all)-i)
				break
			}
			fmt.Fprintf(&sb, "\nv%d  %s  %s  %d chars", r.Version, r.SavedAt.Format("2006-01-02 15:04"), r.Author, utf8.RuneCountInString(r.Body))
			if i == 0 {
				sb.WriteString("  (current)")
			}
		}
		return s.finish(ctx, req, ev, sb.String(), false), nil, nil
	}
	if in.Restore {
		ver, err := parseVersion(in.IfVersion)
		if err != nil {
			return failed(err)
		}
		n, err := s.st.Revert(author(ctx, req), cur.Path, in.Version, ver)
		if err != nil {
			return failed(err)
		}
		return s.done(ctx, req, "memory_history", n.Path, fmt.Sprintf("ok v%d (restored v%d)", n.Version, in.Version)), nil, nil
	}
	old, err := s.st.Revision(ctx, cur.Path, in.Version)
	if err != nil {
		return failed(err)
	}
	out := old.Body
	if !in.Text {
		if out = memory.Diff(old.Body, cur.Body); out == "" {
			out = "(the text is the same)"
		}
	}
	return s.finish(ctx, req, ev, fmt.Sprintf("%s v%d -> current v%d\n\n%s", cur.Path, old.Version, cur.Version, out), false), nil, nil
}
