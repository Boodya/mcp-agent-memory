// Package graph derives the link graph of the memory from note bodies.
//
// Nothing here is stored: links are read from the markdown that agents and
// people already write ([text](/path.md#section) and [[wikilinks]]), so the
// memory keeps its freedom of form. A note that links to nothing is fine.
package graph

import (
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/Boodya/mcp-agent-memory/internal/store"
)

const (
	maxContexts   = 3
	maxContextLen = 180
)

// Node is a note as seen by the graph.
type Node struct {
	Path    string   `json:"path"`
	Title   string   `json:"title"`
	Type    string   `json:"type"`
	Summary string   `json:"summary"`
	Tags    []string `json:"tags"`
	Aliases []string `json:"aliases"`
	Created int64    `json:"created"`
	Updated int64    `json:"updated"`
	Version int      `json:"version"`
	Words   int      `json:"words"`
	In      int      `json:"in"`  // distinct notes linking here
	Out     int      `json:"out"` // distinct notes linked to
}

// Edge is a directed link between two notes. Several links between the same
// pair collapse into one edge.
type Edge struct {
	From     string   `json:"from"`
	To       string   `json:"to"`
	Count    int      `json:"count"`
	Anchors  []string `json:"anchors,omitempty"`
	Contexts []string `json:"contexts,omitempty"` // the lines the links sit on
}

// Broken is a link whose target does not resolve to exactly one note.
type Broken struct {
	From    string `json:"from"`
	Target  string `json:"target"`
	Context string `json:"context"`
}

// Graph is the derived link structure of all live notes.
type Graph struct {
	Nodes  []Node
	Edges  []Edge
	Broken []Broken

	index  map[string]int               // path -> Nodes index
	out    map[string][]int             // path -> Edges indices
	in     map[string][]int             // path -> Edges indices
	refs   map[string]map[string]string // note path -> raw target (with "w:" prefix for wikilinks) -> resolved path ("" = broken)
	broken map[string][]int             // path -> Broken indices
}

// Node returns the node for a path.
func (g *Graph) Node(p string) (Node, bool) {
	i, ok := g.index[p]
	if !ok {
		return Node{}, false
	}
	return g.Nodes[i], true
}

// Outgoing returns the edges leaving a note, ordered by target title.
func (g *Graph) Outgoing(p string) []Edge { return g.pick(g.out[p]) }

// Incoming returns the edges arriving at a note, ordered by source title.
func (g *Graph) Incoming(p string) []Edge { return g.pick(g.in[p]) }

// BrokenFrom returns the unresolved links written in a note.
func (g *Graph) BrokenFrom(p string) []Broken {
	var out []Broken
	for _, i := range g.broken[p] {
		out = append(out, g.Broken[i])
	}
	return out
}

// Refs maps every link target written in a note, exactly as written, to the
// note it resolves to ("" when it does not resolve). Wikilink targets carry a
// "w:" prefix so they cannot collide with markdown link targets.
func (g *Graph) Refs(p string) map[string]string { return g.refs[p] }

func (g *Graph) pick(idx []int) []Edge {
	out := make([]Edge, 0, len(idx))
	for _, i := range idx {
		out = append(out, g.Edges[i])
	}
	return out
}

var (
	fenceRe    = regexp.MustCompile("(?m)^[ \t]*(```|~~~)")
	inlineCode = regexp.MustCompile("`[^`\n]*`")
	mdLinkRe   = regexp.MustCompile(`(!?)\[[^\]\n]*\]\(\s*<?([^)\s>]+)>?(?:\s+"[^"\n]*")?\s*\)`)
	wikiRe     = regexp.MustCompile(`\[\[([^\]\|#\n]+)(?:#([^\]\|\n]+))?(?:\|[^\]\n]*)?\]\]`)
)

var schemeRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)

// fileExts are targets that are clearly files, not notes ([photo](img/a.png) is not a broken link).
var fileExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".svg": true, ".webp": true, ".pdf": true, ".txt": true,
	".json": true, ".yaml": true, ".yml": true, ".zip": true, ".csv": true, ".html": true, ".js": true, ".ts": true,
	".go": true, ".py": true, ".cs": true, ".sql": true, ".sh": true, ".docx": true, ".xlsx": true,
}

func isFileLike(target string) bool { return fileExts[strings.ToLower(path.Ext(target))] }

type found struct {
	raw     string // target as written, without "#anchor"
	wiki    bool
	anchor  string
	context string
}

// scan returns the links written in body, skipping code.
func scan(body string) []found {
	var out []found
	inFence := false
	for _, line := range strings.Split(body, "\n") {
		if fenceRe.MatchString(line) {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		clean := inlineCode.ReplaceAllString(line, "")
		ctx := ""
		context := func() string {
			if ctx == "" {
				ctx = contextOf(line)
			}
			return ctx
		}
		for _, m := range mdLinkRe.FindAllStringSubmatch(clean, -1) {
			if m[1] == "!" {
				continue // image
			}
			href := m[2]
			if schemeRe.MatchString(href) || strings.HasPrefix(href, "//") || strings.HasPrefix(href, "#") {
				continue // http:, mailto:, javascript:, ... are not notes
			}
			target, anchor, _ := strings.Cut(href, "#")
			if target == "" || isFileLike(target) {
				continue
			}
			out = append(out, found{raw: target, anchor: anchor, context: context()})
		}
		for _, m := range wikiRe.FindAllStringSubmatch(clean, -1) {
			out = append(out, found{raw: strings.TrimSpace(m[1]), wiki: true, anchor: strings.TrimSpace(m[2]), context: context()})
		}
	}
	return out
}

var (
	mdInline   = regexp.MustCompile(`\[([^\]\n]*)\]\([^)\n]*\)`)
	wikiInline = regexp.MustCompile(`\[\[([^\]\|#\n]+)(?:#[^\]\|\n]+)?(?:\|([^\]\n]*))?\]\]`)
)

// contextOf turns a line of markdown into a short plain-text context.
func contextOf(line string) string {
	s := mdInline.ReplaceAllString(line, "$1")
	s = wikiInline.ReplaceAllStringFunc(s, func(m string) string {
		sub := wikiInline.FindStringSubmatch(m)
		if sub[2] != "" {
			return sub[2]
		}
		return sub[1]
	})
	s = strings.NewReplacer("**", "", "__", "", "`", "").Replace(s)
	s = strings.TrimLeft(strings.Join(strings.Fields(s), " "), "-*>#+ ")
	if utf8.RuneCountInString(s) > maxContextLen {
		r := []rune(s)
		s = string(r[:maxContextLen-1]) + "…"
	}
	return s
}

type resolver struct {
	byPath  map[string]string
	byBase  map[string][]string
	byTitle map[string][]string
}

func newResolver(notes []*store.Note) *resolver {
	r := &resolver{byPath: map[string]string{}, byBase: map[string][]string{}, byTitle: map[string][]string{}}
	add := func(m map[string][]string, key, p string) {
		key = strings.ToLower(strings.Join(strings.Fields(key), " "))
		if key == "" {
			return
		}
		for _, x := range m[key] {
			if x == p {
				return
			}
		}
		m[key] = append(m[key], p)
	}
	for _, n := range notes {
		r.byPath[n.Path] = n.Path
		add(r.byBase, strings.TrimSuffix(path.Base(n.Path), ".md"), n.Path)
		add(r.byTitle, n.Title, n.Path)
		for _, a := range n.Aliases {
			add(r.byTitle, a, n.Path)
		}
	}
	return r
}

func (r *resolver) asPath(ref string) (string, bool) {
	p, err := store.NormalizePath(ref)
	if err != nil {
		return "", false
	}
	_, ok := r.byPath[p]
	return p, ok
}

// resolve returns the note a link written in note `from` points to.
func (r *resolver) resolve(from, raw string, wiki bool) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	if !wiki {
		if !strings.HasPrefix(raw, "/") {
			raw = path.Join(path.Dir(from), raw)
		}
		return r.asPath(raw)
	}
	if p, ok := r.asPath(raw); ok {
		return p, true
	}
	key := strings.ToLower(strings.Join(strings.Fields(raw), " "))
	for _, m := range []map[string][]string{r.byTitle, r.byBase} {
		if c := m[key]; len(c) == 1 {
			return c[0], true
		} else if len(c) > 1 {
			return "", false // ambiguous: never guess
		}
	}
	// "Some Title" may also be written the way file names are: some-title
	if c := r.byBase[strings.ReplaceAll(key, " ", "-")]; len(c) == 1 {
		return c[0], true
	}
	return "", false
}

// Build derives the graph from live notes.
func Build(notes []*store.Note) *Graph {
	g := &Graph{
		index:  map[string]int{},
		out:    map[string][]int{},
		in:     map[string][]int{},
		refs:   map[string]map[string]string{},
		broken: map[string][]int{},
	}
	sorted := append([]*store.Note(nil), notes...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })
	for _, n := range sorted {
		g.index[n.Path] = len(g.Nodes)
		g.Nodes = append(g.Nodes, Node{
			Path: n.Path, Title: n.Title, Type: n.Type, Summary: n.Summary,
			Tags: nonNil(n.Tags), Aliases: nonNil(n.Aliases),
			Created: n.CreatedAt.Unix(), Updated: n.UpdatedAt.Unix(), Version: n.Version,
			Words: len(strings.Fields(n.Body)),
		})
	}
	res := newResolver(sorted)
	edgeAt := map[[2]string]int{}
	for _, n := range sorted {
		refs := map[string]string{}
		for _, f := range scan(n.Body) {
			key := f.raw
			if f.wiki {
				key = "w:" + f.raw
			}
			target, ok := res.resolve(n.Path, f.raw, f.wiki)
			if !ok {
				refs[key] = ""
				g.broken[n.Path] = append(g.broken[n.Path], len(g.Broken))
				g.Broken = append(g.Broken, Broken{From: n.Path, Target: f.raw, Context: f.context})
				continue
			}
			refs[key] = target
			if target == n.Path {
				continue
			}
			k := [2]string{n.Path, target}
			i, seen := edgeAt[k]
			if !seen {
				i = len(g.Edges)
				edgeAt[k] = i
				g.Edges = append(g.Edges, Edge{From: n.Path, To: target})
				g.out[n.Path] = append(g.out[n.Path], i)
				g.in[target] = append(g.in[target], i)
			}
			e := &g.Edges[i]
			e.Count++
			if f.anchor != "" && !contains(e.Anchors, f.anchor) {
				e.Anchors = append(e.Anchors, f.anchor)
			}
			if f.context != "" && len(e.Contexts) < maxContexts && !contains(e.Contexts, f.context) {
				e.Contexts = append(e.Contexts, f.context)
			}
		}
		g.refs[n.Path] = refs
	}
	for p, idx := range g.out {
		g.Nodes[g.index[p]].Out = len(idx)
	}
	for p, idx := range g.in {
		g.Nodes[g.index[p]].In = len(idx)
	}
	title := func(p string) string { return strings.ToLower(g.Nodes[g.index[p]].Title) }
	for p := range g.out {
		idx := g.out[p]
		sort.Slice(idx, func(a, b int) bool { return title(g.Edges[idx[a]].To) < title(g.Edges[idx[b]].To) })
	}
	for p := range g.in {
		idx := g.in[p]
		sort.Slice(idx, func(a, b int) bool { return title(g.Edges[idx[a]].From) < title(g.Edges[idx[b]].From) })
	}
	return g
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// Related returns notes that share tags with p but are not linked to or from
// it, best first. Tags are the only "topic" signal that needs no extra data.
func (g *Graph) Related(p string, limit int) []Related {
	me, ok := g.Node(p)
	if !ok || len(me.Tags) == 0 {
		return nil
	}
	linked := map[string]bool{p: true}
	for _, i := range g.out[p] {
		linked[g.Edges[i].To] = true
	}
	for _, i := range g.in[p] {
		linked[g.Edges[i].From] = true
	}
	mine := map[string]bool{}
	for _, t := range me.Tags {
		mine[t] = true
	}
	var out []Related
	for _, n := range g.Nodes {
		if linked[n.Path] {
			continue
		}
		var shared []string
		for _, t := range n.Tags {
			if mine[t] {
				shared = append(shared, t)
			}
		}
		if len(shared) > 0 {
			out = append(out, Related{Node: n, Shared: shared})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if len(out[i].Shared) != len(out[j].Shared) {
			return len(out[i].Shared) > len(out[j].Shared)
		}
		return out[i].Updated > out[j].Updated
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// Related is a note that shares tags with another one.
type Related struct {
	Node
	Shared []string `json:"shared"`
}
