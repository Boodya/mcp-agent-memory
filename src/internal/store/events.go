package store

import (
	"context"
	"time"
)

// Event is one audit record of a tool call.
type Event struct {
	Client  string
	Tool    string
	Path    string
	Query   string
	Stage   int
	Results int
	Bytes   int
}

// LogEvent records an audit event. Errors are ignored on purpose: auditing must not break tools.
func (s *Store) LogEvent(ctx context.Context, e Event) {
	_, _ = s.db.ExecContext(ctx,
		`INSERT INTO events(ts, client, tool, path, query, stage, results, bytes) VALUES(?,?,?,?,?,?,?,?)`,
		time.Now().Unix(), e.Client, e.Tool, e.Path, e.Query, e.Stage, e.Results, e.Bytes)
}

// Miss is a search that found nothing or only approximate matches.
type Miss struct {
	When    time.Time
	Query   string
	Stage   int
	Results int
}

// Misses lists recent searches with no results or that needed stage 4+.
func (s *Store) Misses(ctx context.Context, limit int) ([]Miss, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT ts, query, stage, results FROM events
		 WHERE tool='memory_search' AND query<>'' AND (results=0 OR stage>=4)
		 ORDER BY ts DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Miss
	for rows.Next() {
		var m Miss
		var ts int64
		if err := rows.Scan(&ts, &m.Query, &m.Stage, &m.Results); err != nil {
			return nil, err
		}
		m.When = time.Unix(ts, 0)
		out = append(out, m)
	}
	return out, rows.Err()
}
