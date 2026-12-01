package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestNormalizePath(t *testing.T) {
	cases := map[string]string{
		"Projects/MCP Memory": "/projects/mcp-memory.md",
		`\a\b.md`:             "/a/b.md",
		"/x//y.md":            "/x/y.md",
	}
	for in, want := range cases {
		got, err := NormalizePath(in)
		if err != nil || got != want {
			t.Errorf("%q → %q, %v (want %q)", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "../x", "a/../b", "a*b"} {
		if _, err := NormalizePath(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestPutVersioning(t *testing.T) {
	s, ctx := open(t), context.Background()
	n, created, err := s.Put(ctx, PutParams{Path: "/a", Body: "# A\nhello", Summary: "s", Tags: []string{"X", "x", "y"}})
	if err != nil || !created || n.Version != 1 || len(n.Tags) != 2 {
		t.Fatalf("%+v %v %v", n, created, err)
	}
	// creating again with "new" conflicts
	_, _, err = s.Put(ctx, PutParams{Path: "/a", Body: "x", Summary: "s"})
	var ce *ConflictError
	if !errors.As(err, &ce) || ce.Current.Version != 1 {
		t.Fatalf("want conflict, got %v", err)
	}
	n2, created, err := s.Put(ctx, PutParams{Path: "/a", Body: "# A\nbye", Summary: "s2", IfVersion: 1})
	if err != nil || created || n2.Version != 2 || len(n2.Tags) != 2 {
		t.Fatalf("%+v %v", n2, err)
	}
	if _, _, err = s.Put(ctx, PutParams{Path: "/a", Body: "x", Summary: "s", IfVersion: 1}); !errors.As(err, &ce) {
		t.Fatalf("stale version accepted: %v", err)
	}
	if err := s.Delete(ctx, "/a", 2); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "/a"); !errors.Is(err, ErrNotFound) {
		t.Fatal("deleted note still visible")
	}
	if _, created, err := s.Put(ctx, PutParams{Path: "/a", Body: "again", Summary: "s"}); err != nil || !created {
		t.Fatalf("recreate: %v", err)
	}
}

func TestMutateAndValidation(t *testing.T) {
	s, ctx := open(t), context.Background()
	if _, _, err := s.Put(ctx, PutParams{Path: "/l", Body: "- a", Summary: "list", Type: "list"}); err != nil {
		t.Fatal(err)
	}
	n, err := s.Mutate(ctx, "/l", 1, func(b string) (string, error) { return b + "\n- b", nil })
	if err != nil || n.Version != 2 || !strings.Contains(n.Body, "- b") {
		t.Fatalf("%+v %v", n, err)
	}
	checks := []PutParams{
		{Path: "/s", Body: "password: hunter2hunter2", Summary: "s"},
		{Path: "/s", Body: "x", Summary: strings.Repeat("a", 151)},
		{Path: "/s", Body: "x", Summary: ""},
		{Path: "/s", Body: strings.Repeat("a", MaxBodyBytes+1), Summary: "s"},
		{Path: "/s", Body: "x", Summary: "s", Type: "nope"},
		{Path: "/s", Body: strings.Repeat("w ", 301), Summary: "s", Type: "profile"},
	}
	for i, c := range checks {
		var ue UserError
		if _, _, err := s.Put(ctx, c); !errors.As(err, &ue) {
			t.Errorf("case %d: want UserError, got %v", i, err)
		}
	}
}

func TestOpenPathWithURISpecialChars(t *testing.T) {
	for _, name := range []string{"a#b", "a%41b", "C# проекты"} {
		dir := filepath.Join(t.TempDir(), name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, "m.db")
		s, err := Open(p)
		if err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		s.Close()
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%q: database not created at the requested path: %v", name, err)
		}
	}
}
