package memory

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Boodya/mcp-agent-memory/internal/store"
)

var ctx = context.Background()
var now = time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

func open(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func put(t *testing.T, st *store.Store, path, body string, tags ...string) *store.Note {
	t.Helper()
	n, _, err := st.Put(ctx, store.PutParams{Path: path, Body: body, Summary: "about " + path, Tags: tags})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func logIt(t *testing.T, st *store.Store, e Entry) *store.Note {
	t.Helper()
	e.Now = now
	n, err := Log(ctx, st, e)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestLogGroupsByDay(t *testing.T) {
	st := open(t)
	n := logIt(t, st, Entry{Path: "/projects/foo-log", Text: "started", Source: "user"})
	if n.Type != "project" || !strings.Contains(n.Body, "## 2026-12-30\n- started (user)\n") {
		t.Fatalf("%s %q", n.Type, n.Body)
	}
	n = logIt(t, st, Entry{Path: n.Path, Text: "- found it\nin the cache", Source: "agent"})
	if strings.Count(n.Body, "## 2026-12-30") != 1 || !strings.Contains(n.Body, "- started (user)\n- found it (inferred)\nin the cache\n") {
		t.Fatalf("%q", n.Body)
	}
	n = logIt(t, st, Entry{Path: n.Path, Text: "older", Date: "2026-12-01"})
	if !strings.HasSuffix(n.Body, "## 2026-12-01\n- older\n") {
		t.Fatalf("%q", n.Body)
	}
	for _, bad := range []Entry{{Path: n.Path, Text: " "}, {Path: n.Path, Text: "x", Date: "soon"}, {Path: n.Path, Text: "x", Source: "me"}, {Path: n.Path, Text: "ghp_abcdefghijklmnopqrstuvwxyz0123456789"}} {
		if _, err := Log(ctx, st, bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}

func TestLogRollsOver(t *testing.T) {
	st := open(t)
	big := strings.Repeat("x", 9000)
	var n *store.Note
	for range 3 {
		n = logIt(t, st, Entry{Path: "/projects/foo.md", Text: big})
	}
	if n.Path != "/projects/foo-2.md" || !strings.Contains(n.Body, "# foo (part 2)") || !strings.Contains(n.Body, "](/projects/foo.md)") {
		t.Fatalf("%s %.200q", n.Path, n.Body)
	}
	for range 2 {
		// any part of the series, or its base, leads to the newest one
		n = logIt(t, st, Entry{Path: "/projects/foo-2.md", Text: big})
	}
	if n.Path != "/projects/foo-3.md" || !strings.HasPrefix(n.Body, "# foo (part 3)") || !strings.HasPrefix(n.Summary, "Part 3: Journal") {
		t.Fatalf("%s %q %.60q", n.Path, n.Summary, n.Body)
	}
	if _, err := Log(ctx, st, Entry{Path: "/projects/foo.md", Text: strings.Repeat("y", 30000)}); err == nil {
		t.Fatal("an entry larger than a note was accepted")
	}
	// a number in a name is not a part when there is no base note
	if n = logIt(t, st, Entry{Path: "/topics/gpt-5.md", Text: "a"}); n.Path != "/topics/gpt-5.md" {
		t.Fatal(n.Path)
	}
}

func TestDueAndMark(t *testing.T) {
	st := open(t)
	put(t, st, "/lists/todo.md", "# T\n\n- [ ] renew due:2027-01-05\n- [x] done due:2027-01-01\n- pay due:2026-12-01\n```\nx due:2026-01-01\n```\n- bad due:2026-13-40\n")
	put(t, st, "/topics/new.md", "# New")
	all, _ := st.All(ctx)
	d := Due(all)
	if len(d) != 2 || d[0].Text != "pay" || d[1].Text != "renew" {
		t.Fatalf("%+v", d)
	}
	n, err := Mark(ctx, st, "/lists/todo.md", true, "/topics/new.md", now)
	if err != nil || !Outdated(n) || !strings.HasPrefix(n.Body, "# T\n\n> Outdated since 2026-12-30. See [/topics/new.md](/topics/new.md).\n\n- [ ]") {
		t.Fatalf("%v %q", err, n.Body)
	}
	all, _ = st.All(ctx)
	if len(Due(all)) != 0 {
		t.Fatal("an outdated note still reminds")
	}
	n, err = Mark(ctx, st, "/lists/todo.md", false, "", now)
	if err != nil || Outdated(n) || !strings.HasPrefix(n.Body, "# T\n\n- [ ]") {
		t.Fatalf("%v %q", err, n.Body)
	}
	if _, err := Mark(ctx, st, "/lists/todo.md", true, "/nope.md", now); err == nil {
		t.Fatal("unknown replacement accepted")
	}
}

func TestBrief(t *testing.T) {
	st := open(t)
	put(t, st, "/profile.md", "# Me\n\n- likes short answers")
	put(t, st, "/projects/foo/overview.md", "# Foo\n\nthe overview")
	put(t, st, "/projects/foo/todo.md", "# Todo\n\n- [ ] ship it due:2027-01-02\n- [x] old")
	put(t, st, "/projects/foo-results.md", "# R\n\n## 2026-12-01\n- first\n\n## 2026-12-20 night\n- second\n")
	put(t, st, "/topics/tagged.md", "# Tagged", "foo")
	put(t, st, "/projects/bar.md", "# Bar\n\n- [ ] unrelated")
	logIt(t, st, Entry{Path: InboxPath, Text: "- [ ] idea"})

	out, err := Brief(ctx, st, "Foo", 0, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"likes short answers", "the overview", "2027-01-02 ship it", "- [ ] ship it", "1 captured items", "- second", "/topics/tagged.md"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, "unrelated") || strings.Index(out, "- second") > strings.Index(out, "- first") {
		t.Errorf("wrong content or order:\n%s", out)
	}
	for i := range 40 {
		put(t, st, "/projects/foo/n"+strings.Repeat("a", i+1)+".md", "# N\n\n## 2026-11-01\n"+strings.Repeat("- long line\n", 200))
	}
	if out, _ = Brief(ctx, st, "foo", 3000, now); len([]rune(out)) > 3300 || !strings.Contains(out, "more") {
		t.Errorf("budget: %d chars\n%s", len([]rune(out)), out)
	}
	if _, err := Brief(ctx, st, "nothing", 0, now); err == nil || !strings.Contains(err.Error(), "foo") {
		t.Errorf("unknown project: %v", err)
	}
	if out, _ = Brief(ctx, st, "", 0, now); !strings.Contains(out, "Recently updated") {
		t.Errorf("general brief:\n%s", out)
	}
}

func TestHistoryAndRevert(t *testing.T) {
	st := open(t)
	put(t, st, "/a.md", "# A\n\none\ntwo\n", "t1")
	_, _, err := st.Put(store.WithAuthor(ctx, "bot"), store.PutParams{Path: "/a.md", Body: "# A\n\none\n", Summary: "s2", Tags: []string{}, IfVersion: 1})
	if err != nil {
		t.Fatal(err)
	}
	h, err := st.History(ctx, "/a.md")
	if err != nil || len(h) != 2 || h[0].Author != "bot" || h[1].Version != 1 || len(h[1].Tags) != 1 {
		t.Fatalf("%v %+v", err, h)
	}
	if d := Diff(h[1].Body, h[0].Body); d != "…\n one\n-two" {
		t.Fatalf("diff: %q", d)
	}
	if _, err := st.Revert(ctx, "/a.md", 1, 1); err == nil {
		t.Fatal("stale revert accepted")
	}
	n, err := st.Revert(ctx, "/a.md", 1, 2)
	if err != nil || n.Version != 3 || n.Body != "# A\n\none\ntwo\n" || n.Summary != "about /a.md" || len(n.Tags) != 1 {
		t.Fatalf("%v %+v", err, n)
	}
	for v := 3; v < 3+store.MaxRevisions+5; v++ {
		if _, err := st.Mutate(ctx, "/a.md", v, func(b string) (string, error) { return b + "x\n", nil }); err != nil {
			t.Fatal(err)
		}
	}
	if h, _ = st.History(ctx, "/a.md"); len(h) != store.MaxRevisions+1 {
		t.Fatalf("kept %d", len(h))
	}
}

// Real projects have long overviews, many open items and many notes with long
// summaries: the newest journal entry must still make it into the brief.
func TestBriefKeepsLatestEntriesWhenCrowded(t *testing.T) {
	st := open(t)
	put(t, st, "/profile.md", "# Me\n\n"+strings.Repeat("- preference line\n", 80))
	put(t, st, "/projects/foo-aaa.md", "# First by name\n\n"+strings.Repeat("- detail\n", 600)+strings.Repeat("- [ ] open item with a fairly long description of the work\n", 20))
	for i := range 14 {
		_, _, err := st.Put(ctx, store.PutParams{Path: "/projects/foo-n" + strings.Repeat("x", i+1) + ".md", Body: "# N", Summary: strings.Repeat("long summary ", 11)})
		if err != nil {
			t.Fatal(err)
		}
	}
	put(t, st, "/projects/foo-log.md", "# Log\n\n## 2026-12-28\n- earlier\n\n## 2026-12-29\n"+strings.Repeat("- the newest finding\n", 120))
	put(t, st, "/projects/foo-path.md", "# Path\n\nwhere the project stands")
	out, err := Brief(ctx, st, "foo", 0, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"## Latest entries", "the newest finding", "## Overview: /projects/foo-path.md", "/projects/foo-nx.md"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	if n := len([]rune(out)); n > DefaultBrief+300 {
		t.Errorf("%d chars", n)
	}
}

// Hand-written journals put the date anywhere in a heading, or not at all.
func TestBriefReadsLooselyDatedJournals(t *testing.T) {
	st := open(t)
	put(t, st, "/projects/foo.md", "# Foo")
	put(t, st, "/projects/foo-results.md", "# R\n\n## 2026-12-10\n- oldest\n")
	put(t, st, "/projects/foo-results-2.md", "# R2\n\n## Direction W (docs/a.md, 2026-12-13)\n- middle\n\n## Direction X\n- undated follower\n")
	put(t, st, "/projects/foo-notes.md", "# N\n\n## How it works\n- not a journal\n")
	out, err := Brief(ctx, st, "foo", 0, now)
	if err != nil {
		t.Fatal(err)
	}
	latest, _, _ := strings.Cut(out[strings.Index(out, "## Latest entries")+1:], "\n## ")
	x, w, old := strings.Index(latest, "undated follower"), strings.Index(latest, "middle"), strings.Index(latest, "oldest")
	if x < 0 || w < x || old < w || strings.Contains(latest, "not a journal") {
		t.Fatalf("%d %d %d\n%s", x, w, old, out)
	}
}
