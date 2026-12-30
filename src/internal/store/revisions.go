package store

import (
	"context"
	"encoding/json"
	"time"
)

// MaxRevisions is how many earlier versions of each note are kept.
const MaxRevisions = 50

type authorKey struct{}

// WithAuthor names who is writing, so that versions can be told apart.
func WithAuthor(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, authorKey{}, name)
}

func authorFrom(ctx context.Context) string {
	s, _ := ctx.Value(authorKey{}).(string)
	return s
}

// Revision is one version of a note, the current one included.
type Revision struct {
	Version int
	Path    string
	Type    string
	Summary string
	Aliases []string
	Tags    []string
	Body    string
	Author  string
	SavedAt time.Time
}

// keepRevision copies the stored state of a note before it is overwritten.
func keepRevision(ctx context.Context, tx queryer, noteID string) error {
	_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO revisions(note_id, version, path, type, summary, aliases, tags, body, author, saved_at)
		SELECT id, version, path, type, summary, aliases,
		  (SELECT json_group_array(tag) FROM note_tags WHERE note_id=notes.id), body, author, updated_at
		FROM notes WHERE id=?`, noteID)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM revisions WHERE note_id=? AND version NOT IN
		(SELECT version FROM revisions WHERE note_id=? ORDER BY version DESC LIMIT ?)`, noteID, noteID, MaxRevisions)
	return err
}

// History returns the versions of a live note, newest (the current one) first.
func (s *Store) History(ctx context.Context, path string) ([]Revision, error) {
	n, err := s.Get(ctx, path)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT version, path, type, summary, aliases,
		  (SELECT json_group_array(tag) FROM note_tags WHERE note_id=notes.id), body, author, updated_at
		FROM notes WHERE id=?
		UNION ALL
		SELECT version, path, type, summary, aliases, tags, body, author, saved_at FROM revisions WHERE note_id=?
		ORDER BY 1 DESC`, n.ID, n.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Revision
	for rows.Next() {
		var r Revision
		var aliases, tags string
		var at int64
		if err := rows.Scan(&r.Version, &r.Path, &r.Type, &r.Summary, &aliases, &tags, &r.Body, &r.Author, &at); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(aliases), &r.Aliases)
		_ = json.Unmarshal([]byte(tags), &r.Tags)
		r.SavedAt = time.Unix(at, 0)
		out = append(out, r)
	}
	return out, rows.Err()
}

// Revision returns one version of a live note.
func (s *Store) Revision(ctx context.Context, path string, version int) (*Revision, error) {
	all, err := s.History(ctx, path)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].Version == version {
			return &all[i], nil
		}
	}
	return nil, UserError("that version is not kept: list the versions first")
}

// Revert writes an earlier version of a note as a new one. The path stays.
func (s *Store) Revert(ctx context.Context, path string, version, ifVersion int) (*Note, error) {
	r, err := s.Revision(ctx, path, version)
	if err != nil {
		return nil, err
	}
	if ifVersion == 0 {
		return nil, UserError("if_version is required: the current version")
	}
	n, _, err := s.Put(ctx, PutParams{
		Path: path, Body: r.Body, Summary: r.Summary, Type: r.Type, IfVersion: ifVersion,
		Tags: append([]string{}, r.Tags...), Aliases: append([]string{}, r.Aliases...),
	})
	return n, err
}
