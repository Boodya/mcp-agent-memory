package webui

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Boodya/mcp-agent-memory/internal/graph"
	"github.com/Boodya/mcp-agent-memory/internal/search"
	"github.com/Boodya/mcp-agent-memory/internal/store"
)

var zeroTime time.Time

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func onlyGet(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return false
	}
	return true
}

// notes lists every live note without its body, with link counts.
func (s *Server) notes(w http.ResponseWriter, r *http.Request) {
	if !onlyGet(w, r) {
		return
	}
	g, err := s.cache.Get(r.Context(), s.st)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"notes":  g.Nodes,
		"types":  store.NoteTypes,
		"broken": g.Broken,
		"edges":  len(g.Edges),
	})
}

type linkOut struct {
	graph.Node
	Count    int      `json:"count"`
	Anchors  []string `json:"anchors,omitempty"`
	Contexts []string `json:"contexts,omitempty"`
}

// note returns one note with its body, links, backlinks and related notes.
func (s *Server) note(w http.ResponseWriter, r *http.Request) {
	if !onlyGet(w, r) {
		return
	}
	n, err := s.st.Get(r.Context(), r.URL.Query().Get("path"))
	if err != nil {
		var ue store.UserError
		switch {
		case errors.Is(err, store.ErrNotFound):
			fail(w, http.StatusNotFound, "note not found")
		case errors.As(err, &ue):
			fail(w, http.StatusBadRequest, ue.Error())
		default:
			fail(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	g, err := s.cache.Get(r.Context(), s.st)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	links := func(edges []graph.Edge, other func(graph.Edge) string) []linkOut {
		out := make([]linkOut, 0, len(edges))
		for _, e := range edges {
			if nd, ok := g.Node(other(e)); ok {
				out = append(out, linkOut{Node: nd, Count: e.Count, Anchors: e.Anchors, Contexts: e.Contexts})
			}
		}
		return out
	}
	refs := g.Refs(n.Path)
	if refs == nil {
		refs = map[string]string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path": n.Path, "title": n.Title, "type": n.Type, "summary": n.Summary,
		"tags": nonNil(n.Tags), "aliases": nonNil(n.Aliases), "body": n.Body, "version": n.Version,
		"created": n.CreatedAt.Unix(), "updated": n.UpdatedAt.Unix(), "words": len(strings.Fields(n.Body)),
		"links":     links(g.Outgoing(n.Path), func(e graph.Edge) string { return e.To }),
		"backlinks": links(g.Incoming(n.Path), func(e graph.Edge) string { return e.From }),
		"broken":    nonNilBroken(g.BrokenFrom(n.Path)),
		"related":   nonNilRelated(g.Related(n.Path, 8)),
		"refs":      refs,
	})
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nonNilBroken(b []graph.Broken) []graph.Broken {
	if b == nil {
		return []graph.Broken{}
	}
	return b
}

func nonNilRelated(r []graph.Related) []graph.Related {
	if r == nil {
		return []graph.Related{}
	}
	return r
}

// search runs the same staged search the agents use.
func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	if !onlyGet(w, r) {
		return
	}
	q := r.URL.Query()
	limit := search.DefaultLimit * 3
	if v, err := strconv.Atoi(q.Get("limit")); err == nil && v > 0 {
		limit = min(v, search.MaxLimit)
	}
	var tags []string
	for _, t := range q["tag"] {
		if t = strings.TrimSpace(t); t != "" {
			tags = append(tags, t)
		}
	}
	f := store.Filter{Type: q.Get("type"), Tags: tags, PathPrefix: q.Get("prefix")}
	query := strings.TrimSpace(q.Get("q"))
	if query == "" {
		writeJSON(w, http.StatusOK, map[string]any{"hits": []any{}})
		return
	}
	res, err := s.eng.Search(r.Context(), search.Params{Query: query, Filter: f, Limit: limit})
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	g, _ := s.cache.Get(r.Context(), s.st)
	type hit struct {
		Path    string  `json:"path"`
		Anchor  string  `json:"anchor,omitempty"`
		Title   string  `json:"title"`
		Type    string  `json:"type"`
		Summary string  `json:"summary"`
		Snippet string  `json:"snippet"`
		Updated int64   `json:"updated"`
		Score   float64 `json:"score"`
	}
	hits := make([]hit, 0, len(res.Hits))
	for _, h := range res.Hits {
		x := hit{Path: h.Path, Anchor: h.Anchor, Type: h.Type, Snippet: h.Snippet, Updated: h.Updated.Unix(), Score: h.Score}
		if g != nil {
			if nd, ok := g.Node(h.Path); ok {
				x.Title, x.Summary = nd.Title, nd.Summary
			}
		}
		if x.Title == "" {
			x.Title = h.Path
		}
		hits = append(hits, x)
	}
	writeJSON(w, http.StatusOK, map[string]any{"hits": hits, "approx": res.Approx, "didYouMean": res.DidYouMean})
}

// graph returns the whole link graph; the browser filters and lays it out.
func (s *Server) graph(w http.ResponseWriter, r *http.Request) {
	if !onlyGet(w, r) {
		return
	}
	g, err := s.cache.Get(r.Context(), s.st)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	type edge struct {
		From  string `json:"from"`
		To    string `json:"to"`
		Count int    `json:"count"`
	}
	edges := make([]edge, 0, len(g.Edges))
	for _, e := range g.Edges {
		edges = append(edges, edge{e.From, e.To, e.Count})
	}
	writeJSON(w, http.StatusOK, map[string]any{"nodes": g.Nodes, "edges": edges})
}
