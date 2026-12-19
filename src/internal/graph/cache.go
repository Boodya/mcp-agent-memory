package graph

import (
	"context"
	"sync"

	"github.com/Boodya/mcp-agent-memory/internal/store"
)

// Cache keeps the last built graph and rebuilds it only when the notes table
// changed. The fingerprint also moves on soft deletes (they bump the version).
type Cache struct {
	mu  sync.Mutex
	fp  [3]int64
	cur *Graph
}

// Get returns the current graph of st.
func (c *Cache) Get(ctx context.Context, st *store.Store) (*Graph, error) {
	var fp [3]int64
	err := st.DB().QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(MAX(updated_at),0), COALESCE(SUM(version),0) FROM notes`).Scan(&fp[0], &fp[1], &fp[2])
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cur != nil && c.fp == fp {
		return c.cur, nil
	}
	notes, err := st.All(ctx)
	if err != nil {
		return nil, err
	}
	c.cur, c.fp = Build(notes), fp
	return c.cur, nil
}
