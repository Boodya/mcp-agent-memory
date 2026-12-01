// Package export writes notes to markdown files with YAML front matter.
package export

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Boodya/mcp-agent-memory/internal/store"
)

func quoteList(in []string) string {
	b, _ := json.Marshal(append([]string{}, in...))
	return string(b)
}

func quote(s string) string {
	b, _ := json.Marshal(s) // JSON strings are valid YAML scalars
	return string(b)
}

// Render returns the exported file content of n.
func Render(n *store.Note) string {
	var sb strings.Builder
	sb.WriteString("---\n")
	fmt.Fprintf(&sb, "title: %s\n", quote(n.Title))
	fmt.Fprintf(&sb, "summary: %s\n", quote(n.Summary))
	fmt.Fprintf(&sb, "type: %s\n", n.Type)
	fmt.Fprintf(&sb, "tags: %s\n", quoteList(n.Tags))
	fmt.Fprintf(&sb, "aliases: %s\n", quoteList(n.Aliases))
	fmt.Fprintf(&sb, "version: %d\n", n.Version)
	fmt.Fprintf(&sb, "created: %s\n", n.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"))
	fmt.Fprintf(&sb, "updated: %s\n", n.UpdatedAt.UTC().Format("2006-01-02T15:04:05Z"))
	sb.WriteString("---\n\n")
	sb.WriteString(strings.TrimRight(n.Body, "\n"))
	sb.WriteString("\n")
	return sb.String()
}

// Write exports all notes under dir, mirroring note paths.
func Write(notes []*store.Note, dir string) (int, error) {
	root, err := filepath.Abs(dir)
	if err != nil {
		return 0, err
	}
	for _, n := range notes {
		target := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(n.Path, "/")))
		if rel, err := filepath.Rel(root, target); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return 0, fmt.Errorf("refusing to write outside %s: %s", root, n.Path)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return 0, err
		}
		if err := os.WriteFile(target, []byte(Render(n)), 0o644); err != nil {
			return 0, err
		}
	}
	return len(notes), nil
}
