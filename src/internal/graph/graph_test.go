package graph

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Boodya/mcp-agent-memory/internal/store"
)

func note(p, title, body string, tags ...string) *store.Note {
	return &store.Note{Path: p, Title: title, Type: "topic", Summary: "s", Body: body, Tags: tags, Version: 1,
		CreatedAt: time.Unix(1, 0), UpdatedAt: time.Unix(2, 0)}
}

func TestBuildLinks(t *testing.T) {
	notes := []*store.Note{
		note("/projects/alpha.md", "Alpha", "# Alpha\nSee [beta](/topics/beta.md#setup) and [[Gamma Notes]].\nAlso [again](/topics/beta.md) and [[beta]].\n", "go"),
		note("/topics/beta.md", "Beta", "# Beta\nBack to [alpha](../projects/alpha.md).\n", "go", "db"),
		note("/topics/gamma.md", "Gamma Notes", "# Gamma\nNothing here.\n", "db"),
		note("/topics/lonely.md", "Lonely", "# Lonely\n", "go"),
	}
	notes[2].Aliases = []string{"gamma alias"}
	g := Build(notes)

	if got := len(g.Edges); got != 3 {
		t.Fatalf("edges = %d, want 3: %+v", got, g.Edges)
	}
	a, _ := g.Node("/projects/alpha.md")
	if a.Out != 2 || a.In != 1 {
		t.Errorf("alpha out/in = %d/%d, want 2/1", a.Out, a.In)
	}
	out := g.Outgoing("/projects/alpha.md")
	var toBeta *Edge
	for i := range out {
		if out[i].To == "/topics/beta.md" {
			toBeta = &out[i]
		}
	}
	if toBeta == nil || toBeta.Count != 3 {
		t.Fatalf("alpha->beta should merge three links, got %+v", toBeta)
	}
	if len(toBeta.Anchors) != 1 || toBeta.Anchors[0] != "setup" {
		t.Errorf("anchors = %v", toBeta.Anchors)
	}
	if len(toBeta.Contexts) == 0 || toBeta.Contexts[0] == "" {
		t.Errorf("contexts missing: %+v", toBeta)
	}
	if in := g.Incoming("/projects/alpha.md"); len(in) != 1 || in[0].From != "/topics/beta.md" {
		t.Errorf("relative link not resolved: %+v", in)
	}
	l, _ := g.Node("/topics/lonely.md")
	if l.In != 0 || l.Out != 0 {
		t.Errorf("lonely should be an orphan: %+v", l)
	}
	if r := g.Refs("/projects/alpha.md"); r["w:Gamma Notes"] != "/topics/gamma.md" || r["/topics/beta.md"] != "/topics/beta.md" {
		t.Errorf("refs = %v", r)
	}
}

func TestIgnoresCodeImagesAndExternal(t *testing.T) {
	body := "# X\n```\n[no](/topics/b.md)\n[[b]]\n```\nInline `[no](/topics/b.md)` code.\n![img](/topics/b.md)\n[web](https://example.com/a.md)\n[mail](mailto:a@b.c)\n[self](#section)\n[self2](/x.md)\n[js](javascript:alert(1))\n[file](img/a.png)\n[scheme](obsidian://open?vault=x)\n"
	g := Build([]*store.Note{note("/x.md", "X", body), note("/topics/b.md", "B", "# B\n")})
	if len(g.Edges) != 0 || len(g.Broken) != 0 {
		t.Fatalf("expected nothing, got edges=%v broken=%v", g.Edges, g.Broken)
	}
}

func TestBrokenAndAmbiguous(t *testing.T) {
	notes := []*store.Note{
		note("/a.md", "A", "[x](/missing.md) [[Same]] [[Nothing]]"),
		note("/one/same.md", "Same", "# Same"),
		note("/two/same.md", "Same", "# Same"),
	}
	g := Build(notes)
	if len(g.Edges) != 0 {
		t.Fatalf("ambiguous wikilink must not be guessed: %+v", g.Edges)
	}
	if got := len(g.BrokenFrom("/a.md")); got != 3 {
		t.Fatalf("broken = %d, want 3: %+v", got, g.Broken)
	}
}

func TestRelatedByTags(t *testing.T) {
	notes := []*store.Note{
		note("/a.md", "A", "[b](/b.md)", "go", "db"),
		note("/b.md", "B", "x", "go", "db"),
		note("/c.md", "C", "x", "go", "db"),
		note("/d.md", "D", "x", "go"),
		note("/e.md", "E", "x", "other"),
	}
	rel := Build(notes).Related("/a.md", 5)
	if len(rel) != 2 || rel[0].Path != "/c.md" || rel[1].Path != "/d.md" {
		t.Fatalf("related = %+v", rel)
	}
}

func TestCacheRebuildsOnChange(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	if _, _, err := st.Put(ctx, store.PutParams{Path: "/a.md", Body: "# A\n", Summary: "a"}); err != nil {
		t.Fatal(err)
	}
	var c Cache
	g1, err := c.Get(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	g2, _ := c.Get(ctx, st)
	if g1 != g2 {
		t.Error("graph should be reused while nothing changed")
	}
	if _, _, err := st.Put(ctx, store.PutParams{Path: "/b.md", Body: "# B\n[a](/a.md)\n", Summary: "b"}); err != nil {
		t.Fatal(err)
	}
	g3, _ := c.Get(ctx, st)
	if g3 == g1 || len(g3.Edges) != 1 {
		t.Fatalf("graph should be rebuilt after a write: %+v", g3.Edges)
	}
	if err := st.Delete(ctx, "/b.md", 1); err != nil {
		t.Fatal(err)
	}
	g4, _ := c.Get(ctx, st)
	if len(g4.Nodes) != 1 || len(g4.Edges) != 0 {
		t.Fatalf("graph should drop deleted notes: %+v", g4.Nodes)
	}
}
