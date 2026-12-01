package importer

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Boodya/mcp-agent-memory/internal/store"
)

func write(t *testing.T, root, rel, text string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBuildAndApply(t *testing.T) {
	root := t.TempDir()
	write(t, root, "topics/azure-functions.md",
		"# Azure Functions\r\n\r\n**Last updated:** 2026-03-03  \r\n**Tags:** #Project, azure #Serverless\r\n\r\n## Summary\r\nHosting plans and cold start. Second sentence.\r\n\r\n## Plans\r\n- see [people](../people/maria-orlova.md) and topics/other.md\r\n")
	write(t, root, "topics/other.md", "# Other\n\n**Tags:** misc\n\nplain text without a summary section\n")
	write(t, root, "people/maria-orlova.md", "# Maria Orlova\n\n## Role\n\n| | |\n|--|--|\n| **Title** | Architect |\n| **Stream** | Alpha |\n\nSee [boss](<../topics/other.md#x>).\n")
	write(t, root, "index.md", "# Index\n- x\n")
	write(t, root, "memory.db", "binary")
	write(t, root, "scripts/run.ps1", "echo hi")
	write(t, root, "resources/keys.md", "# Keys\n\nconnect with password: hunter2hunter2 now\n")

	plan, err := Build(root, Config{Skip: []string{"index.md"}})
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]Item{}
	for _, it := range plan.Items {
		byPath[it.Path] = it
	}
	fn := byPath["/projects/azure-functions.md"]
	if fn.Type != "project" || fn.Summary != "Hosting plans and cold start. Second sentence." || len(fn.Tags) != 3 || fn.Tags[0] != "project" {
		t.Fatalf("%+v", fn)
	}
	if fn.At.Format("2006-01-02") != "2026-03-03" || strings.Contains(fn.Body, "Last updated") || strings.Contains(fn.Body, "\r") {
		t.Fatalf("metadata not stripped: %q at=%v", fn.Body, fn.At)
	}
	if !strings.Contains(fn.Body, "(/people/maria-orlova.md)") || !strings.Contains(fn.Body, " /topics/other.md") {
		t.Fatalf("links not rewritten: %q", fn.Body)
	}
	if p := byPath["/people/maria-orlova.md"]; p.Type != "person" || p.Summary != "Maria Orlova — Architect, Alpha" || len(p.Aliases) == 0 || !strings.Contains(p.Body, "[boss](/topics/other.md#x)") {
		t.Fatalf("%+v", p)
	}
	if byPath["/topics/other.md"].Summary != "plain text without a summary section" {
		t.Fatalf("%+v", byPath["/topics/other.md"])
	}
	if len(plan.Redacted) != 1 || strings.Contains(byPath["/resources/keys.md"].Body, "hunter2") {
		t.Fatalf("secret not redacted: %v", plan.Redacted)
	}
	if len(plan.Skipped) != 2 {
		t.Fatalf("skipped: %v", plan.Skipped)
	}

	st, err := store.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if res := Apply(context.Background(), st, plan, false); res.Created != len(plan.Items) || len(res.Errors) != 0 {
		t.Fatalf("%+v", res)
	}
	if res := Apply(context.Background(), st, plan, false); res.Existing != len(plan.Items) || res.Created != 0 {
		t.Fatalf("second run must not duplicate: %+v", res)
	}
	if res := Apply(context.Background(), st, plan, true); res.Unchanged != len(plan.Items) {
		t.Fatalf("overwrite of identical notes must be a no-op: %+v", res)
	}
}

func TestSplitLargeNote(t *testing.T) {
	root := t.TempDir()
	var sb strings.Builder
	sb.WriteString("# Big\n\n## Summary\nA big note.\n")
	for i := 0; i < 12; i++ {
		sb.WriteString("\n## Section " + string(rune('A'+i)) + "\n\n")
		sb.WriteString(strings.Repeat("слово и ещё слова. ", 130) + "\n")
	}
	sb.WriteString("\n## Wall\n\n" + strings.Repeat("x", 30000) + "\n")
	write(t, root, "topics/big.md", sb.String())

	plan, err := Build(root, Config{})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Items) < 3 || len(plan.Warnings) != 0 {
		t.Fatalf("parts=%d warnings=%v", len(plan.Items), plan.Warnings)
	}
	total := 0
	for i, it := range plan.Items {
		if len(it.Body) > store.MaxBodyBytes {
			t.Fatalf("part %d too big: %d", i, len(it.Body))
		}
		total += strings.Count(it.Body, "слово")
		if i > 0 && !strings.HasPrefix(it.Path, "/topics/big/") {
			t.Fatalf("part path %s", it.Path)
		}
	}
	if total != 12*130 || !strings.Contains(plan.Items[0].Body, "## Further parts") {
		t.Fatalf("content lost or no part list: %d", total)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if res := Apply(context.Background(), st, plan, false); len(res.Errors) != 0 {
		t.Fatalf("%v", res.Errors)
	}
}
