package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// DeletedNote is a soft-deleted note as listed in the trash.
type DeletedNote struct {
	ID        string
	Path      string
	Type      string
	Title     string
	Summary   string
	DeletedAt time.Time
}

// Trash lists soft-deleted notes, the most recently deleted first.
func (s *Store) Trash(ctx context.Context, limit int) ([]DeletedNote, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, path, type, title, summary, deleted_at FROM notes
		 WHERE deleted_at IS NOT NULL ORDER BY deleted_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DeletedNote
	for rows.Next() {
		var d DeletedNote
		var at int64
		if err := rows.Scan(&d.ID, &d.Path, &d.Type, &d.Title, &d.Summary, &at); err != nil {
			return nil, err
		}
		d.DeletedAt = time.Unix(at, 0)
		out = append(out, d)
	}
	return out, rows.Err()
}

// Restore brings a soft-deleted note back, unless its path has been taken since.
func (s *Store) Restore(ctx context.Context, id string) (*Note, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var path string
	err = tx.QueryRowContext(ctx, `SELECT path FROM notes WHERE id=? AND deleted_at IS NOT NULL`, id).Scan(&path)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if _, err := getLive(ctx, tx, path); err == nil {
		return nil, UserError("another note now lives at " + path + ": move or delete it first")
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE notes SET deleted_at=NULL, updated_at=?, version=version+1 WHERE id=?`,
		time.Now().Unix(), id); err != nil {
		return nil, err
	}
	n, err := getLive(ctx, tx, path)
	if err != nil {
		return nil, err
	}
	if err := reindex(ctx, tx, n); err != nil {
		return nil, err
	}
	return n, tx.Commit()
}
