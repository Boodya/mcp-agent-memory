package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Boodya/mcp-agent-memory/internal/chunker"
	"github.com/Boodya/mcp-agent-memory/internal/memory"
	"github.com/Boodya/mcp-agent-memory/internal/search"
	"github.com/Boodya/mcp-agent-memory/internal/store"
)

type instructionsIn struct {
	Topic string `json:"topic,omitempty" jsonschema:"overview (default), writing, search, lists, types or agents"`
}

type searchIn struct {
	Q          string   `json:"q,omitempty" jsonschema:"2-5 keywords, not a question. Variants separated by |, \"phrase\" for exact, -word to exclude. Omit to list notes by filters"`
	Type       string   `json:"type,omitempty" jsonschema:"filter by note type"`
	Tags       []string `json:"tags,omitempty" jsonschema:"filter: note has all these tags"`
	PathPrefix string   `json:"path_prefix,omitempty" jsonschema:"filter, e.g. /projects"`
	Since      string   `json:"since,omitempty" jsonschema:"only notes updated since YYYY-MM-DD or 7d, 2w, 3m"`
	Limit      int      `json:"limit,omitempty" jsonschema:"default 5, max 15"`
}

type readIn struct {
	Path     string `json:"path" jsonschema:"note path, optionally with #section"`
	Section  string `json:"section,omitempty" jsonschema:"only these sections (titles or slugs, comma separated)"`
	Outline  bool   `json:"outline,omitempty" jsonschema:"list sections and sizes only"`
	MaxChars int    `json:"max_chars,omitempty" jsonschema:"default 4000, max 20000"`
}

type writeIn struct {
	Path      string   `json:"path" jsonschema:"e.g. /projects/foo.md"`
	Body      string   `json:"body" jsonschema:"markdown, starts with # Title, max 20 KB"`
	Summary   string   `json:"summary" jsonschema:"one line, max 150 chars"`
	Type      string   `json:"type,omitempty" jsonschema:"profile, project, area, topic (default), person, list or idea"`
	Tags      []string `json:"tags,omitempty" jsonschema:"up to 10 short labels"`
	Aliases   []string `json:"aliases,omitempty" jsonschema:"synonyms and other names to find the note by"`
	IfVersion any      `json:"if_version" jsonschema:"version from your last read, or \"new\" for a new note"`
}

type appendIn struct {
	Path      string `json:"path"`
	Text      string `json:"text" jsonschema:"markdown to add"`
	Section   string `json:"section,omitempty" jsonschema:"append to the end of this section instead of the note"`
	IfVersion any    `json:"if_version" jsonschema:"version from your last read"`
}

type editIn struct {
	Path      string `json:"path"`
	Old       string `json:"old" jsonschema:"exact existing text, must occur once"`
	New       string `json:"new" jsonschema:"replacement text (empty to delete)"`
	IfVersion any    `json:"if_version" jsonschema:"version from your last read"`
}

type deleteIn struct {
	Path      string `json:"path"`
	IfVersion any    `json:"if_version" jsonschema:"version from your last read"`
}

func ptr[T any](v T) *T { return &v }

func (s *server) register(srv *mcp.Server) {
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: ptr(false)}
	rw := &mcp.ToolAnnotations{DestructiveHint: ptr(false), OpenWorldHint: ptr(false)}

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_instructions",
		Description: "Detailed rules for using this memory. Call once at the start of a memory session. topic: overview, writing, search, lists, types, agents (the hub for several sessions).",
		Annotations: ro,
	}, s.getInstructions)
	mcp.AddTool(srv, &mcp.Tool{
		Name: "memory_search",
		Description: "Search the user's long-term notes. Pass 2-5 keywords (not a sentence); add alternatives after | (e.g. `azure functions | функции azure`). " +
			"Without q it lists notes by filters. Returns path#section and a snippet; call memory_read only if the snippet is not enough.",
		Annotations: ro,
	}, s.memorySearch)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "memory_read",
		Description: "Read a note or one section (path#section). Returns the text and its version, which writes require.",
		Annotations: ro,
	}, s.memoryRead)
	mcp.AddTool(srv, &mcp.Tool{
		Name: "memory_write",
		Description: "Create or fully replace a note. Search first: do not create duplicates. Write only facts the user stated; never secrets. " +
			"For small changes use memory_append or memory_edit.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(true), OpenWorldHint: ptr(false)},
	}, s.memoryWrite)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "memory_append",
		Description: "Add text at the end of a note, or of one section.",
		Annotations: rw,
	}, s.memoryAppend)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "memory_edit",
		Description: "Replace one exact text fragment in a note (it must occur exactly once).",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(true), OpenWorldHint: ptr(false)},
	}, s.memoryEdit)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "memory_delete",
		Description: "Soft-delete a note. Only when the user asks.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(true), OpenWorldHint: ptr(false)},
	}, s.memoryDelete)
	mcp.AddTool(srv, &mcp.Tool{
		Name: "get_link",
		Description: "Get the web UI link to a note (or one section) so the user can open it in a browser. " +
			"Use when the user asks for a link to a note, report or summary. Give the link as is.",
		Annotations: ro,
	}, s.getLink)
}

func (s *server) getInstructions(ctx context.Context, req *mcp.CallToolRequest, in instructionsIn) (*mcp.CallToolResult, any, error) {
	txt, err := instructionTopic(in.Topic)
	if err != nil {
		return textResult("error: "+err.Error(), true), nil, nil
	}
	s.markRead(req.Session)
	return s.finish(ctx, req, store.Event{Tool: "get_instructions", Query: in.Topic}, txt, false), nil, nil
}

func (s *server) memorySearch(ctx context.Context, req *mcp.CallToolRequest, in searchIn) (*mcp.CallToolResult, any, error) {
	limit := in.Limit
	if limit <= 0 {
		limit = search.DefaultLimit
	}
	limit = min(limit, search.MaxLimit)
	f := store.Filter{Type: in.Type, Tags: in.Tags, PathPrefix: in.PathPrefix}
	if in.Since != "" {
		t, err := parseSince(in.Since, time.Now())
		if err != nil {
			return s.finish(ctx, req, store.Event{Tool: "memory_search"}, "error: "+err.Error(), true), nil, nil
		}
		f.Since = t
	}
	if strings.TrimSpace(in.Q) == "" {
		infos, err := s.st.List(ctx, f, limit)
		if err != nil {
			return s.fail(ctx, req, "memory_search", "", err), nil, nil
		}
		return s.finish(ctx, req, store.Event{Tool: "memory_search", Results: len(infos)}, formatList(infos), false), nil, nil
	}
	res, err := s.eng.Search(ctx, search.Params{Query: in.Q, Filter: f, Limit: limit})
	if err != nil {
		return s.fail(ctx, req, "memory_search", "", err), nil, nil
	}
	stage := res.Stage
	if stage == 0 {
		stage = res.StagesRun
	}
	return s.finish(ctx, req, store.Event{Tool: "memory_search", Query: in.Q, Stage: stage, Results: len(res.Hits)},
		formatSearch(in.Q, res, s.outdated(ctx)), false), nil, nil
}

func (s *server) memoryRead(ctx context.Context, req *mcp.CallToolRequest, in readIn) (*mcp.CallToolResult, any, error) {
	path, section := in.Path, in.Section
	if i := strings.Index(path, "#"); i >= 0 {
		if section == "" {
			section = path[i+1:]
		}
		path = path[:i]
	}
	n, err := s.st.Get(ctx, path)
	if err != nil {
		return s.fail(ctx, req, "memory_read", path, err), nil, nil
	}
	var out string
	if in.Outline {
		out = formatOutline(n)
	} else {
		out, err = formatSections(n, section, in.MaxChars)
	}
	if err != nil {
		return s.fail(ctx, req, "memory_read", n.Path, err), nil, nil
	}
	return s.finish(ctx, req, store.Event{Tool: "memory_read", Path: n.Path}, out, false), nil, nil
}

func (s *server) memoryWrite(ctx context.Context, req *mcp.CallToolRequest, in writeIn) (*mcp.CallToolResult, any, error) {
	ver, err := parseVersion(in.IfVersion)
	if err != nil {
		return s.fail(ctx, req, "memory_write", in.Path, err), nil, nil
	}
	n, created, err := s.st.Put(author(ctx, req), store.PutParams{
		Path: in.Path, Body: in.Body, Summary: in.Summary, Type: in.Type, Tags: in.Tags, Aliases: in.Aliases, IfVersion: ver,
	})
	if err != nil {
		return s.fail(ctx, req, "memory_write", in.Path, err), nil, nil
	}
	out := fmt.Sprintf("ok v%d", n.Version)
	if created {
		out += " (created)"
	}
	threshold := 0.6
	if created {
		threshold = 0.34
	}
	if sim, err := s.eng.Similar(ctx, n, threshold); err == nil {
		for _, x := range sim {
			out += fmt.Sprintf("\nsimilar: %s (%s)", x.Path, x.Summary)
		}
	}
	return s.done(ctx, req, "memory_write", n.Path, out), nil, nil
}

func (s *server) memoryAppend(ctx context.Context, req *mcp.CallToolRequest, in appendIn) (*mcp.CallToolResult, any, error) {
	ver, err := parseVersion(in.IfVersion)
	if err != nil {
		return s.fail(ctx, req, "memory_append", in.Path, err), nil, nil
	}
	if strings.TrimSpace(in.Text) == "" {
		return s.fail(ctx, req, "memory_append", in.Path, store.UserError("text is empty")), nil, nil
	}
	n, err := s.st.Mutate(author(ctx, req), in.Path, ver, func(body string) (string, error) {
		return appendText(body, in.Text, in.Section)
	})
	if err != nil {
		return s.fail(ctx, req, "memory_append", in.Path, err), nil, nil
	}
	return s.done(ctx, req, "memory_append", n.Path, fmt.Sprintf("ok v%d", n.Version)), nil, nil
}

func (s *server) memoryEdit(ctx context.Context, req *mcp.CallToolRequest, in editIn) (*mcp.CallToolResult, any, error) {
	ver, err := parseVersion(in.IfVersion)
	if err != nil {
		return s.fail(ctx, req, "memory_edit", in.Path, err), nil, nil
	}
	n, err := s.st.Mutate(author(ctx, req), in.Path, ver, func(body string) (string, error) {
		if in.Old == "" {
			return "", store.UserError("old is empty")
		}
		switch c := strings.Count(body, in.Old); c {
		case 0:
			return "", store.UserError("old text not found: read the note again and copy the fragment exactly")
		case 1:
			return strings.Replace(body, in.Old, in.New, 1), nil
		default:
			return "", store.UserError(fmt.Sprintf("old text occurs %d times: include more surrounding text to make it unique", c))
		}
	})
	if err != nil {
		return s.fail(ctx, req, "memory_edit", in.Path, err), nil, nil
	}
	return s.done(ctx, req, "memory_edit", n.Path, fmt.Sprintf("ok v%d", n.Version)), nil, nil
}

func (s *server) memoryDelete(ctx context.Context, req *mcp.CallToolRequest, in deleteIn) (*mcp.CallToolResult, any, error) {
	ver, err := parseVersion(in.IfVersion)
	if err != nil {
		return s.fail(ctx, req, "memory_delete", in.Path, err), nil, nil
	}
	if err := s.st.Delete(ctx, in.Path, ver); err != nil {
		return s.fail(ctx, req, "memory_delete", in.Path, err), nil, nil
	}
	return s.done(ctx, req, "memory_delete", in.Path, "ok deleted"), nil, nil
}

// done finishes a successful write and adds the get_instructions reminder when needed.
func (s *server) done(ctx context.Context, req *mcp.CallToolRequest, tool, path, out string) *mcp.CallToolResult {
	if s.needsReminder(req.Session) {
		out += reminder
	}
	return s.finish(ctx, req, store.Event{Tool: tool, Path: path}, out, false)
}

// fail converts an error into a tool error result.
func (s *server) fail(ctx context.Context, req *mcp.CallToolRequest, tool, path string, err error) *mcp.CallToolResult {
	var ce *store.ConflictError
	var ue store.UserError
	var out string
	switch {
	case errors.As(err, &ce):
		head, _ := formatRead(ce.Current, "", 4000)
		out = fmt.Sprintf("CONFLICT: the note is now at v%d (your if_version did not match). Merge into the current content and retry with if_version=%d:\n%s",
			ce.Current.Version, ce.Current.Version, head)
	case errors.As(err, &ue):
		out = "error: " + ue.Error()
	case errors.Is(err, store.ErrNotFound):
		out = "not found: " + path + s.suggest(ctx, path)
	default:
		out = "internal error: " + err.Error()
	}
	return s.finish(ctx, req, store.Event{Tool: tool, Path: path}, out, true)
}

// suggest lists notes with similar paths to help after a miss.
func (s *server) suggest(ctx context.Context, path string) string {
	q := strings.NewReplacer("/", " ", "-", " ", "_", " ").Replace(strings.TrimSuffix(strings.ToLower(path), ".md"))
	res, err := s.eng.Search(ctx, search.Params{Query: q, Limit: 3})
	if err != nil || len(res.Hits) == 0 {
		return ". Use memory_search to find the right path."
	}
	seen := map[string]bool{}
	var paths []string
	for _, h := range res.Hits {
		if !seen[h.Path] {
			seen[h.Path] = true
			paths = append(paths, h.Path)
		}
	}
	return ". Similar paths: " + strings.Join(paths, ", ")
}

// formatSections reads one section, several (comma separated) or the whole note.
func formatSections(n *store.Note, section string, maxChars int) (string, error) {
	out, err := formatRead(n, section, maxChars)
	if err == nil || !strings.Contains(section, ",") {
		return out, err
	}
	var parts []string
	if maxChars <= 0 {
		maxChars = 8000
	}
	names := strings.Split(section, ",")
	for _, name := range names {
		if name = strings.TrimSpace(name); name == "" {
			continue
		}
		p, err := formatRead(n, name, maxChars/len(names))
		if err != nil {
			return "", err
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, "\n\n"), nil
}

func formatOutline(n *store.Note) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s  v%d  %d chars  upd %s\nsummary: %s", n.Path, n.Version, utf8.RuneCountInString(n.Body), n.UpdatedAt.Format("2006-01-02"), n.Summary)
	for _, s := range chunker.Sections(n.Body) {
		fmt.Fprintf(&sb, "\n%s%s  (%d chars)", strings.Repeat("  ", s.Level-1), s.Slug, utf8.RuneCountInString(n.Body[s.Start:s.End]))
	}
	return sb.String()
}

func appendText(body, text, section string) (string, error) {
	text = strings.TrimRight(text, "\n")
	if section == "" {
		return strings.TrimRight(body, "\n") + "\n" + text + "\n", nil
	}
	sec, ok := chunker.FindSection(chunker.Sections(body), section)
	if !ok {
		return "", store.UserError("section not found: " + section + sectionList(body))
	}
	before := strings.TrimRight(body[:sec.End], "\n")
	after := body[sec.End:]
	out := before + "\n" + text + "\n"
	if strings.TrimSpace(after) != "" {
		out += "\n" + strings.TrimLeft(after, "\n")
	}
	return out, nil
}

func sectionList(body string) string {
	secs := chunker.Sections(body)
	if len(secs) == 0 {
		return " (the note has no sections)"
	}
	var names []string
	for _, s := range secs {
		names = append(names, s.Slug)
	}
	return ". Sections: " + strings.Join(names, ", ")
}

func parseVersion(v any) (int, error) {
	switch x := v.(type) {
	case nil:
		return 0, store.UserError(`if_version is required: the version from your last read, or "new" for a new note`)
	case float64:
		if x < 0 || x != math.Trunc(x) || x > math.MaxInt32 {
			return 0, store.UserError(`if_version must be a number like 7 or "new"`)
		}
		return int(x), nil
	case string:
		s := strings.ToLower(strings.TrimSpace(x))
		if s == "new" || s == "" {
			return 0, nil
		}
		n, err := strconv.Atoi(strings.TrimPrefix(s, "v"))
		if err != nil || n < 0 {
			return 0, store.UserError(`if_version must be a number like 7 or "new"`)
		}
		return n, nil
	default:
		return 0, store.UserError(`if_version must be a number like 7 or "new"`)
	}
}

func parseSince(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	if t, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return t, nil
	}
	if len(s) >= 2 {
		if n, err := strconv.Atoi(s[:len(s)-1]); err == nil && n > 0 && n <= 10000 {
			days := map[byte]int{'d': 1, 'w': 7, 'm': 30, 'y': 365}[s[len(s)-1]]
			if days > 0 {
				return now.AddDate(0, 0, -n*days), nil
			}
		}
	}
	return time.Time{}, store.UserError(`since must be YYYY-MM-DD or like 7d, 2w, 3m`)
}

func formatList(infos []store.NoteInfo) string {
	if len(infos) == 0 {
		return "0 notes"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%d notes", len(infos))
	for _, i := range infos {
		fmt.Fprintf(&sb, "\n%s  [%s]  upd %s  ·  %s", i.Path, i.Type, i.UpdatedAt.Format("2006-01-02"), i.Summary)
	}
	return sb.String()
}

// outdated returns the paths of the notes marked as outdated.
func (s *server) outdated(ctx context.Context) map[string]bool {
	list, _ := s.st.List(ctx, store.Filter{Tags: []string{memory.OutdatedTag}}, 1000)
	out := map[string]bool{}
	for _, i := range list {
		out[i.Path] = true
	}
	return out
}

func formatSearch(q string, res search.Result, outdated map[string]bool) string {
	if len(res.Hits) == 0 {
		return "0 results. Try: other words or synonyms | fewer words | variants separated by | | no filters"
	}
	head := fmt.Sprintf("%d results (query: %q", len(res.Hits), q)
	if res.Approx {
		head += ", approx: no exact match"
	}
	head += ")"
	var sb strings.Builder
	sb.WriteString(head)
	// Outdated notes stay findable, but after everything that still holds.
	hits := slices.Clone(res.Hits)
	slices.SortStableFunc(hits, func(a, b search.Hit) int {
		switch {
		case outdated[a.Path] == outdated[b.Path]:
			return 0
		case outdated[a.Path]:
			return 1
		}
		return -1
	})
	for i, h := range hits {
		p := h.Path
		if h.Anchor != "" {
			p += "#" + h.Anchor
		}
		if outdated[h.Path] {
			p += " OUTDATED"
		}
		fmt.Fprintf(&sb, "\n%d. %s  [%s]  upd %s  ·  %s", i+1, p, h.Type, h.Updated.Format("2006-01-02"), h.Snippet)
	}
	if len(res.DidYouMean) > 0 {
		sb.WriteString("\ndid you mean: " + strings.Join(res.DidYouMean, ", "))
	}
	return sb.String()
}

func formatRead(n *store.Note, section string, maxChars int) (string, error) {
	if maxChars <= 0 {
		maxChars = 4000
	}
	maxChars = min(maxChars, 20000)
	text := n.Body
	label := n.Path
	if section != "" {
		sec, ok := chunker.FindSection(chunker.Sections(n.Body), section)
		if !ok {
			return "", store.UserError("section not found: " + section + sectionList(n.Body))
		}
		text = strings.TrimRight(n.Body[sec.Start:sec.End], "\n")
		label += "#" + sec.Slug
	}
	total := utf8.RuneCountInString(text)
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s  v%d  [%s]  %d chars", label, n.Version, n.Type, total)
	if section == "" {
		sb.WriteString("\nsummary: " + n.Summary)
		if len(n.Tags) > 0 {
			sb.WriteString("\ntags: " + strings.Join(n.Tags, ", "))
		}
		if len(n.Aliases) > 0 {
			sb.WriteString("\naliases: " + strings.Join(n.Aliases, ", "))
		}
	}
	sb.WriteString("\n\n")
	if total <= maxChars {
		sb.WriteString(text)
		return sb.String(), nil
	}
	r := []rune(text)
	cut := maxChars
	for k := cut; k > maxChars*3/4; k-- {
		if r[k-1] == '\n' {
			cut = k
			break
		}
	}
	sb.WriteString(strings.TrimRight(string(r[:cut]), "\n"))
	fmt.Fprintf(&sb, "\n[truncated: %d chars left", total-cut)
	if secs := chunker.Sections(n.Body); len(secs) > 0 {
		var names []string
		for _, s := range secs {
			names = append(names, s.Slug)
			if len(names) == 12 {
				break
			}
		}
		sb.WriteString("; read a part with section=\"" + names[0] + "\"; sections: " + strings.Join(names, ", "))
	}
	sb.WriteString("]")
	return sb.String(), nil
}
