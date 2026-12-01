package search

import (
	"context"
	"sort"
	"strings"

	"github.com/Boodya/mcp-agent-memory/internal/analyzer"
	"github.com/Boodya/mcp-agent-memory/internal/store"
)

// SimilarNote is an existing note that overlaps with a note being written.
type SimilarNote struct {
	Path    string
	Summary string
	Overlap float64
}

// Similar finds up to 3 other notes whose title, summary, path or aliases overlap with n
// by at least threshold (share of n's key terms).
func (e *Engine) Similar(ctx context.Context, n *store.Note, threshold float64) ([]SimilarNote, error) {
	words := strings.NewReplacer("/", " ", "-", " ", "_", " ").Replace(strings.TrimSuffix(n.Path, ".md"))
	mine := analyzer.Terms(n.Title + " " + n.Summary + " " + strings.Join(n.Aliases, " ") + " " + words)
	if len(mine) > 10 {
		mine = mine[:10]
	}
	if len(mine) == 0 {
		return nil, nil
	}
	parts := make([]string, len(mine))
	for i, t := range mine {
		parts[i] = quote(t)
	}
	rows, err := e.db.QueryContext(ctx,
		`SELECT DISTINCT n.path, n.title, n.summary, n.aliases FROM chunks_fts
		 JOIN chunks c ON c.id=chunks_fts.rowid JOIN notes n ON n.id=c.note_id
		 WHERE chunks_fts MATCH ? AND n.deleted_at IS NULL AND n.id<>? LIMIT 30`,
		"{title_s summary_s aliases_s} : ("+strings.Join(parts, " OR ")+")", n.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SimilarNote
	for rows.Next() {
		var path, title, summary, aliases string
		if err := rows.Scan(&path, &title, &summary, &aliases); err != nil {
			return nil, err
		}
		other := stemSet(title + " " + summary + " " + aliasText(aliases) + " " +
			strings.NewReplacer("/", " ", "-", " ", "_", " ").Replace(strings.TrimSuffix(path, ".md")))
		hit := 0
		for _, t := range mine {
			if other[t] {
				hit++
			}
		}
		if ov := float64(hit) / float64(len(mine)); ov >= threshold {
			out = append(out, SimilarNote{Path: path, Summary: summary, Overlap: ov})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Overlap > out[j].Overlap })
	if len(out) > 3 {
		out = out[:3]
	}
	return out, nil
}
