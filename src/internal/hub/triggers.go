package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/Boodya/mcp-agent-memory/internal/store"
)

// Trigger kinds.
const (
	// KindRoutine starts a Claude Code cloud session through the API trigger of a
	// scheduled task (routine): POST .../routines/trig_.../fire with its own token.
	KindRoutine = "claude_routine"
	// KindWebhook posts signed JSON to any URL (Standard Webhooks headers).
	KindWebhook = "webhook"
)

// AnyAgent as Trigger.Agent matches every agent except the human.
const AnyAgent = "*"

// Trigger wakes an agent from outside when it has unread events and is not active.
type Trigger struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	URL         string `json:"url"`
	Agent       string `json:"agent"`
	Enabled     bool   `json:"enabled"`
	IdleAfter   int64  `json:"idleAfter"`   // seconds an agent must be silent before it is woken
	MinInterval int64  `json:"minInterval"` // seconds between two fires for the same agent
	MaxPerHour  int64  `json:"maxPerHour"`
	CreatedAt   int64  `json:"created"`
	HasSecret   bool   `json:"hasSecret"`
}

// Delivery is one attempt to wake an agent.
type Delivery struct {
	ID        int64  `json:"id"`
	TriggerID string `json:"trigger"`
	Agent     string `json:"agent"`
	EventID   int64  `json:"event"`
	Status    string `json:"status"` // pending, sending, sent, skipped, failed
	Attempts  int64  `json:"attempts"`
	DueAt     int64  `json:"due"`
	SentAt    int64  `json:"sent"`
	Detail    string `json:"detail"`
	Session   string `json:"session"` // URL of the started session, if any
}

var routineRe = regexp.MustCompile(`^https://api\.anthropic\.com/v1/claude_code/routines/trig_[A-Za-z0-9]+/fire$`)

func hasTrigger(ctx context.Context, q queryer, agent string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM hub_triggers WHERE enabled=1 AND (agent=? OR (agent='*' AND ?<>'human' AND EXISTS(SELECT 1 FROM hub_agents WHERE name=?)))`,
		agent, agent, agent).Scan(&n)
	return n > 0, err
}

// arm schedules a delivery for every trigger that covers the agent. A delivery
// that is still pending is reused, so a burst of events wakes an agent once.
func (h *Hub) arm(ctx context.Context, tx *sql.Tx, agent string, eventID int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO hub_deliveries(trigger_id, agent, event_id, status, due_at)
		SELECT t.id, ?1, ?2, 'pending', max(?3, COALESCE((SELECT max(d.sent_at) FROM hub_deliveries d WHERE d.trigger_id=t.id AND d.agent=?1 AND d.status='sent'), 0) + t.min_interval)
		FROM hub_triggers t WHERE t.enabled=1 AND (t.agent=?1 OR (t.agent='*' AND ?1<>'human'))
		ON CONFLICT DO NOTHING`, agent, eventID, h.now().Unix())
	return err
}

// Triggers lists the configured triggers.
func (h *Hub) Triggers(ctx context.Context) ([]Trigger, error) {
	rows, err := h.db.QueryContext(ctx, `SELECT id, name, kind, url, agent, enabled, idle_after, min_interval, max_per_hour, created_at FROM hub_triggers ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Trigger{}
	for rows.Next() {
		var t Trigger
		if err := rows.Scan(&t.ID, &t.Name, &t.Kind, &t.URL, &t.Agent, &t.Enabled, &t.IdleAfter, &t.MinInterval, &t.MaxPerHour, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SaveTrigger creates (empty ID) or updates a trigger.
func (h *Hub) SaveTrigger(ctx context.Context, t Trigger) (*Trigger, error) {
	t.Name = strings.Join(strings.Fields(t.Name), " ")
	t.URL = strings.TrimSpace(t.URL)
	if t.Name == "" || len([]rune(t.Name)) > 80 {
		return nil, store.UserError("name must have 1 to 80 characters")
	}
	if t.Agent != AnyAgent {
		n, err := cleanName(t.Agent)
		if err != nil {
			return nil, err
		}
		if n == "all" || n == "system" {
			return nil, store.UserError("choose an agent name, \"human\" or *")
		}
		t.Agent = n
	}
	maxHour := int64(600)
	switch t.Kind {
	case KindRoutine:
		if !routineRe.MatchString(t.URL) {
			return nil, store.UserError("the fire URL looks like https://api.anthropic.com/v1/claude_code/routines/trig_.../fire: copy it from the API trigger of the scheduled task")
		}
		if t.Agent == Human {
			return nil, store.UserError("a Claude session cannot act as the human: use a webhook to notify yourself")
		}
		maxHour = 30 // the documented limit of the endpoint
	case KindWebhook:
		u, err := url.Parse(t.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
			return nil, store.UserError("the URL must be a plain http(s) address without credentials in it")
		}
	default:
		return nil, store.UserError("kind must be claude_routine or webhook")
	}
	if t.IdleAfter < 0 || t.IdleAfter > 86400 || t.MinInterval < 0 || t.MinInterval > 86400 {
		return nil, store.UserError("idle and interval must be between 0 and 86400 seconds")
	}
	if t.MaxPerHour < 1 || t.MaxPerHour > maxHour {
		return nil, store.UserError(fmt.Sprintf("max per hour must be between 1 and %d", maxHour))
	}
	err := h.tx(ctx, func(tx *sql.Tx) error {
		if t.ID == "" {
			t.ID, t.CreatedAt = "t"+randHex(6), h.now().Unix()
			_, err := tx.ExecContext(ctx, `INSERT INTO hub_triggers(id,name,kind,url,agent,enabled,idle_after,min_interval,max_per_hour,created_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
				t.ID, t.Name, t.Kind, t.URL, t.Agent, t.Enabled, t.IdleAfter, t.MinInterval, t.MaxPerHour, t.CreatedAt)
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE hub_triggers SET name=?, kind=?, url=?, agent=?, enabled=?, idle_after=?, min_interval=?, max_per_hour=? WHERE id=?`,
			t.Name, t.Kind, t.URL, t.Agent, t.Enabled, t.IdleAfter, t.MinInterval, t.MaxPerHour, t.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return store.UserError("this trigger no longer exists")
		}
		_, err = tx.ExecContext(ctx, `UPDATE hub_deliveries SET status='skipped', detail='trigger changed' WHERE trigger_id=? AND status='pending'`, t.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// DeleteTrigger removes a trigger and its delivery log.
func (h *Hub) DeleteTrigger(ctx context.Context, id string) error {
	return h.tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM hub_triggers WHERE id=?`, id)
		return err
	})
}

// Deliveries returns the newest deliveries, newest first.
func (h *Hub) Deliveries(ctx context.Context, limit int) ([]Delivery, error) {
	rows, err := h.db.QueryContext(ctx, `SELECT id, trigger_id, agent, event_id, status, attempts, due_at, sent_at, detail, session FROM hub_deliveries ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Delivery{}
	for rows.Next() {
		var d Delivery
		if err := rows.Scan(&d.ID, &d.TriggerID, &d.Agent, &d.EventID, &d.Status, &d.Attempts, &d.DueAt, &d.SentAt, &d.Detail, &d.Session); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// SecretsFile holds trigger tokens in the data directory. They are kept out of
// the database so that a backup or a copy of memory.db never carries them.
const SecretsFile = "hub-secrets.json"

// Secrets stores trigger tokens by trigger id.
type Secrets struct {
	mu   sync.Mutex
	path string
}

// NewSecrets uses dir/hub-secrets.json.
func NewSecrets(dir string) *Secrets { return &Secrets{path: filepath.Join(dir, SecretsFile)} }

func (s *Secrets) load() (map[string]string, error) {
	m := map[string]string{}
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	return m, json.Unmarshal(b, &m)
}

// Get returns the token of a trigger, or "".
func (s *Secrets) Get(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.load()
	if err != nil {
		return ""
	}
	return m[id]
}

// Set stores a token; an empty one removes it.
func (s *Secrets) Set(id, secret string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.load()
	if err != nil {
		return err
	}
	if secret == "" {
		if _, ok := m[id]; !ok {
			return nil
		}
		delete(m, id)
	} else {
		m[id] = secret
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
