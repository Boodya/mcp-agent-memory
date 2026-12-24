// Package hub is the coordination domain of the server: a registry of agents
// (LLM sessions), their messages and shared tasks, and the triggers that wake
// an agent which is not running.
//
// It is separate from the notes on purpose. Notes are long-term knowledge about
// the user; hub data is short-lived coordination between sessions. The two share
// the SQLite file and nothing else: hub tables start with hub_ and no note code
// reads them.
package hub

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Boodya/mcp-agent-memory/internal/secrets"
	"github.com/Boodya/mcp-agent-memory/internal/store"
)

// Human is the reserved name of the user. Only the signed-in web UI acts as it.
const Human = "human"

// Limits and timings.
const (
	MaxText      = 8 * 1024
	MaxTitle     = 160
	MaxWait      = 50 * time.Second
	liveFor      = 15 * time.Minute // a name used within this time belongs to a running session
	staleAfter   = 2 * time.Hour    // a task of an agent silent for longer may be taken over
	sendWindow   = 10 * time.Minute
	maxPerWindow = 40 // messages one agent may send per sendWindow: stops two agents thanking each other forever
)

const schema = `
CREATE TABLE IF NOT EXISTS hub_agents(
  name       TEXT PRIMARY KEY,
  key        TEXT NOT NULL,
  role       TEXT NOT NULL DEFAULT '',
  status     TEXT NOT NULL DEFAULT '',
  channels   TEXT NOT NULL DEFAULT '[]',
  client     TEXT NOT NULL DEFAULT '',
  session    TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  seen_at    INTEGER NOT NULL,
  listen_to  INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS hub_events(
  id       INTEGER PRIMARY KEY AUTOINCREMENT,
  ts       INTEGER NOT NULL,
  kind     TEXT NOT NULL,
  actor    TEXT NOT NULL,
  target   TEXT NOT NULL DEFAULT '',
  task_id  INTEGER NOT NULL DEFAULT 0,
  reply_to INTEGER NOT NULL DEFAULT 0,
  text     TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS hub_events_task ON hub_events(task_id, id);
CREATE INDEX IF NOT EXISTS hub_events_actor ON hub_events(actor, ts);
CREATE TABLE IF NOT EXISTS hub_inbox(
  agent    TEXT NOT NULL,
  event_id INTEGER NOT NULL REFERENCES hub_events(id) ON DELETE CASCADE,
  read_at  INTEGER,
  PRIMARY KEY(agent, event_id)
);
CREATE INDEX IF NOT EXISTS hub_inbox_unread ON hub_inbox(agent) WHERE read_at IS NULL;
CREATE TABLE IF NOT EXISTS hub_tasks(
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  title      TEXT NOT NULL,
  body       TEXT NOT NULL DEFAULT '',
  channel    TEXT NOT NULL DEFAULT '',
  status     TEXT NOT NULL,
  assignee   TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL,
  depends_on TEXT NOT NULL DEFAULT '[]',
  result     TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS hub_tasks_status ON hub_tasks(status, updated_at);
CREATE TABLE IF NOT EXISTS hub_triggers(
  id           TEXT PRIMARY KEY,
  name         TEXT NOT NULL,
  kind         TEXT NOT NULL,
  url          TEXT NOT NULL,
  agent        TEXT NOT NULL,
  enabled      INTEGER NOT NULL DEFAULT 1,
  idle_after   INTEGER NOT NULL,
  min_interval INTEGER NOT NULL,
  max_per_hour INTEGER NOT NULL,
  created_at   INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS hub_deliveries(
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  trigger_id TEXT NOT NULL REFERENCES hub_triggers(id) ON DELETE CASCADE,
  agent      TEXT NOT NULL,
  event_id   INTEGER NOT NULL,
  status     TEXT NOT NULL,
  attempts   INTEGER NOT NULL DEFAULT 0,
  due_at     INTEGER NOT NULL,
  sent_at    INTEGER NOT NULL DEFAULT 0,
  detail     TEXT NOT NULL DEFAULT '',
  session    TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS hub_deliveries_pending ON hub_deliveries(trigger_id, agent) WHERE status='pending';
CREATE INDEX IF NOT EXISTS hub_deliveries_due ON hub_deliveries(status, due_at);
CREATE TABLE IF NOT EXISTS hub_meta(id INTEGER PRIMARY KEY CHECK(id=1), rev INTEGER NOT NULL);
INSERT OR IGNORE INTO hub_meta(id, rev) VALUES(1, 1);
`

// Hub is the coordination store. It is safe for concurrent use, and several
// processes may share one database file.
type Hub struct {
	db  *sql.DB
	now func() time.Time

	mu   sync.Mutex
	wake chan struct{} // closed and replaced on every change made by this process
}

// New creates the hub tables if needed.
func New(st *store.Store) (*Hub, error) {
	h := &Hub{db: st.DB(), now: time.Now, wake: make(chan struct{})}
	if _, err := h.db.Exec(schema); err != nil {
		return nil, fmt.Errorf("hub: %w", err)
	}
	return h, nil
}

// changed is closed on the next change made by this process. Changes made by
// other processes are only seen by polling, so waiters also use a ticker.
func (h *Hub) changed() <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.wake
}

func (h *Hub) broadcast() {
	h.mu.Lock()
	close(h.wake)
	h.wake = make(chan struct{})
	h.mu.Unlock()
}

// tx runs f in a write transaction, bumps the revision and wakes the waiters.
func (h *Hub) tx(ctx context.Context, f func(*sql.Tx) error) error {
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := f(tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE hub_meta SET rev=rev+1`); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	h.broadcast()
	return nil
}

// Rev is a counter that grows with every hub change, in any process.
func (h *Hub) Rev(ctx context.Context) (int64, error) {
	var r int64
	return r, h.db.QueryRowContext(ctx, `SELECT rev FROM hub_meta`).Scan(&r)
}

// WaitRev blocks until the revision differs from rev, or for at most d.
func (h *Hub) WaitRev(ctx context.Context, rev int64, d time.Duration) (int64, error) {
	var cur int64
	err := h.poll(ctx, d, func() (bool, error) {
		var err error
		cur, err = h.Rev(ctx)
		return cur != rev, err
	})
	return cur, err
}

// poll calls f until it reports done, an error, or d has passed.
func (h *Hub) poll(ctx context.Context, d time.Duration, f func() (bool, error)) error {
	deadline := time.NewTimer(max(d, 0))
	defer deadline.Stop()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		ch := h.changed() // before the check, so a change in between is not missed
		done, err := f()
		if done || err != nil {
			return err
		}
		select {
		case <-ch:
		case <-tick.C:
		case <-deadline.C:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Agent is one participant: usually an LLM session, or the human.
type Agent struct {
	Name      string   `json:"name"`
	Role      string   `json:"role"`
	Status    string   `json:"status"`
	Channels  []string `json:"channels"`
	Client    string   `json:"client"`
	Session   string   `json:"session"`
	CreatedAt int64    `json:"created"`
	SeenAt    int64    `json:"seen"`
	Listening bool     `json:"listening"`
	Live      bool     `json:"live"`
	Unread    int      `json:"unread"`
	key       string
}

var (
	nameRe    = regexp.MustCompile(`^[\p{Ll}\p{Lo}\p{N}][\p{Ll}\p{Lo}\p{N}._-]{0,39}$`)
	sessionRe = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,120}$`)
)

func cleanName(s string) (string, error) {
	n := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(s), "@"))
	if !nameRe.MatchString(n) {
		return "", store.UserError(fmt.Sprintf("invalid name %q: use lowercase letters, digits, '-', '_', '.' (max 40)", s))
	}
	return n, nil
}

// agentName validates the name of an acting agent. The human's name is refused:
// a tool call must never be able to speak for the user.
func agentName(s string) (string, error) {
	n, err := cleanName(s)
	if err != nil {
		return "", err
	}
	if n == Human || n == "all" || n == "system" {
		return "", store.UserError(fmt.Sprintf("the name %q is reserved", n))
	}
	return n, nil
}

func cleanChannel(s string) (string, error) {
	n, err := cleanName(strings.TrimPrefix(strings.TrimSpace(s), "#"))
	if err != nil {
		return "", store.UserError(fmt.Sprintf("invalid channel %q", s))
	}
	return n, nil
}

func cleanText(field, s string, maxBytes int) (string, error) {
	s = strings.TrimSpace(s)
	if len(s) > maxBytes {
		return "", store.UserError(fmt.Sprintf("%s is %d bytes, the limit is %d: put long content in a note and send its path", field, len(s), maxBytes))
	}
	if !utf8.ValidString(s) {
		return "", store.UserError(field + " is not valid UTF-8")
	}
	if k := secrets.Find(s); k != "" {
		return "", store.UserError(fmt.Sprintf("%s looks like it contains a secret (%s); never send secrets", field, k))
	}
	return s, nil
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

type queryer interface {
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
}

const agentCols = `a.name, a.key, a.role, a.status, a.channels, a.client, a.session, a.created_at, a.seen_at, a.listen_to,
  (SELECT count(*) FROM hub_inbox i WHERE i.agent=a.name AND i.read_at IS NULL)`

func (h *Hub) scanAgent(scan func(...any) error) (*Agent, error) {
	var a Agent
	var ch string
	var listen int64
	if err := scan(&a.Name, &a.key, &a.Role, &a.Status, &ch, &a.Client, &a.Session, &a.CreatedAt, &a.SeenAt, &listen, &a.Unread); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(ch), &a.Channels)
	if a.Channels == nil {
		a.Channels = []string{}
	}
	now := h.now()
	a.Listening = listen > now.Unix()
	a.Live = a.Listening || now.Sub(time.Unix(a.SeenAt, 0)) < liveFor
	return &a, nil
}

func (h *Hub) getAgent(ctx context.Context, q queryer, name string) (*Agent, error) {
	a, err := h.scanAgent(q.QueryRowContext(ctx, `SELECT `+agentCols+` FROM hub_agents a WHERE a.name=?`, name).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return a, err
}

func (h *Hub) listAgents(ctx context.Context, q queryer) ([]Agent, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+agentCols+` FROM hub_agents a ORDER BY a.seen_at DESC, a.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Agent{}
	for rows.Next() {
		a, err := h.scanAgent(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// Agents lists every agent, most recently seen first.
func (h *Hub) Agents(ctx context.Context) ([]Agent, error) { return h.listAgents(ctx, h.db) }

// Checkin describes a registration or a heartbeat. Empty fields keep their value.
type Checkin struct {
	Name     string
	Key      string
	Takeover bool
	Role     string
	Status   string
	Channels []string // nil keeps, empty clears
	Session  string   // the client's own session id, so that others can find or link to it
	Client   string
}

// CheckIn registers an agent or refreshes it, and returns it with its key.
// A name in use by a running session is protected: without the key it can only
// be taken with Takeover, so two sessions never share an inbox by accident.
func (h *Hub) CheckIn(ctx context.Context, c Checkin) (a *Agent, key string, created bool, err error) {
	name, err := agentName(c.Name)
	if err != nil {
		return nil, "", false, err
	}
	role, err := cleanText("role", c.Role, 200)
	if err != nil {
		return nil, "", false, err
	}
	status, err := cleanText("status", c.Status, 300)
	if err != nil {
		return nil, "", false, err
	}
	if c.Session != "" && !sessionRe.MatchString(c.Session) {
		return nil, "", false, store.UserError("invalid session id")
	}
	var channels []string
	for _, x := range c.Channels {
		ch, err := cleanChannel(x)
		if err != nil {
			return nil, "", false, err
		}
		if !contains(channels, ch) {
			channels = append(channels, ch)
		}
	}
	if len(channels) > 10 {
		return nil, "", false, store.UserError("at most 10 channels")
	}
	now := h.now().Unix()
	err = h.tx(ctx, func(tx *sql.Tx) error {
		old, err := h.getAgent(ctx, tx, name)
		if err != nil {
			return err
		}
		if old == nil {
			created, key = true, randHex(4)
			_, err = tx.ExecContext(ctx, `INSERT INTO hub_agents(name,key,role,status,channels,client,session,created_at,seen_at) VALUES(?,?,?,?,?,?,?,?,?)`,
				name, key, role, status, mustJSON(channels), c.Client, c.Session, now, now)
			if err == nil {
				_, err = h.event(ctx, tx, Event{Kind: "joined", Actor: name, Text: role})
			}
			return err
		}
		key = old.key
		if c.Key != old.key {
			if old.Live && !c.Takeover {
				return store.UserError(fmt.Sprintf("the name %q is in use (seen %s ago, %s). If that was you, pass takeover=true; otherwise choose another name",
					name, ago(now-old.SeenAt), orDash(old.Client)))
			}
			key = randHex(4)
		}
		if role == "" {
			role = old.Role
		}
		if status == "" {
			status = old.Status
		}
		if c.Channels == nil {
			channels = old.Channels
		}
		session := c.Session
		if session == "" && c.Key == old.key {
			session = old.Session
		}
		_, err = tx.ExecContext(ctx, `UPDATE hub_agents SET key=?, role=?, status=?, channels=?, client=?, session=?, seen_at=? WHERE name=?`,
			key, role, status, mustJSON(channels), c.Client, session, now, name)
		return err
	})
	if err != nil {
		return nil, "", false, err
	}
	a, err = h.getAgent(ctx, h.db, name)
	return a, key, created, err
}

// touch records activity of a registered agent and returns its canonical name.
func (h *Hub) touch(ctx context.Context, q queryer, name string) (string, error) {
	n, err := agentName(name)
	if err != nil {
		return "", err
	}
	res, err := q.ExecContext(ctx, `UPDATE hub_agents SET seen_at=? WHERE name=?`, h.now().Unix(), n)
	if err != nil {
		return "", err
	}
	if c, _ := res.RowsAffected(); c == 0 {
		return "", store.UserError(fmt.Sprintf("unknown agent %q: call agent_checkin first", n))
	}
	return n, nil
}

// RemoveAgent forgets an agent and its inbox. Its events and tasks stay.
func (h *Hub) RemoveAgent(ctx context.Context, name string) error {
	return h.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM hub_inbox WHERE agent=?`, name); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM hub_agents WHERE name=?`, name)
		return err
	})
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func mustJSON[T any](l []T) string {
	if l == nil {
		return "[]"
	}
	b, _ := json.Marshal(l)
	return string(b)
}

func orDash(s string) string {
	if s == "" {
		return "unknown client"
	}
	return s
}

// ago formats a number of seconds like 40s, 5m, 3h, 2d.
func ago(s int64) string {
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", max(s, 0))
	case s < 3600:
		return fmt.Sprintf("%dm", s/60)
	case s < 86400:
		return fmt.Sprintf("%dh", s/3600)
	default:
		return fmt.Sprintf("%dd", s/86400)
	}
}

// Ago is the age of a unix time as short text.
func (h *Hub) Ago(ts int64) string { return ago(h.now().Unix() - ts) }
