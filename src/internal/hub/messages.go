package hub

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Boodya/mcp-agent-memory/internal/store"
)

// Event is one entry of the append-only hub log: a message or a task change.
type Event struct {
	ID      int64  `json:"id"`
	TS      int64  `json:"ts"`
	Kind    string `json:"kind"` // message, joined, task_created, task_updated
	Actor   string `json:"actor"`
	Target  string `json:"target"`
	TaskID  int64  `json:"task,omitempty"`
	ReplyTo int64  `json:"replyTo,omitempty"`
	Text    string `json:"text"`
}

const eventCols = `e.id, e.ts, e.kind, e.actor, e.target, e.task_id, e.reply_to, e.text`

func scanEvents(rows *sql.Rows, err error) ([]Event, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.TS, &e.Kind, &e.Actor, &e.Target, &e.TaskID, &e.ReplyTo, &e.Text); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// event appends to the log and puts the event into the inboxes of the recipients.
func (h *Hub) event(ctx context.Context, tx *sql.Tx, e Event, recipients ...string) (int64, error) {
	res, err := tx.ExecContext(ctx, `INSERT INTO hub_events(ts, kind, actor, target, task_id, reply_to, text) VALUES(?,?,?,?,?,?,?)`,
		h.now().Unix(), e.Kind, e.Actor, e.Target, e.TaskID, e.ReplyTo, e.Text)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	seen := map[string]bool{"": true, e.Actor: true}
	for _, r := range recipients {
		if seen[r] {
			continue
		}
		seen[r] = true
		if _, err := tx.ExecContext(ctx, `INSERT INTO hub_inbox(agent, event_id) VALUES(?,?)`, r, id); err != nil {
			return 0, err
		}
		if err := h.arm(ctx, tx, r, id); err != nil {
			return 0, err
		}
	}
	return id, nil
}

// Events returns the newest events, oldest first.
func (h *Hub) Events(ctx context.Context, limit int) ([]Event, error) {
	return scanEvents(h.db.QueryContext(ctx, `SELECT * FROM (SELECT `+eventCols+` FROM hub_events e ORDER BY e.id DESC LIMIT ?) ORDER BY id`, limit))
}

// Message is what an agent or the human sends.
type Message struct {
	To      []string // agent names, #channels, "human" or "all"
	Text    string
	TaskID  int64
	ReplyTo int64
}

// SendResult says who got the message.
type SendResult struct {
	ID         int64
	Recipients []Agent // the human appears with only its name set
	Triggered  []string
}

// Send delivers a message from a registered agent.
func (h *Hub) Send(ctx context.Context, from string, m Message) (*SendResult, error) {
	return h.send(ctx, from, m, false)
}

// SendAsHuman delivers a message from the user. Only the authenticated web UI may call it.
func (h *Hub) SendAsHuman(ctx context.Context, m Message) (*SendResult, error) {
	return h.send(ctx, Human, m, true)
}

func (h *Hub) send(ctx context.Context, from string, m Message, human bool) (*SendResult, error) {
	text, err := cleanText("text", m.Text, MaxText)
	if err != nil {
		return nil, err
	}
	if text == "" {
		return nil, store.UserError("text is empty")
	}
	if len(m.To) == 0 {
		return nil, store.UserError(`to is empty: use agent names, "#channel", "human" or "all"`)
	}
	res := &SendResult{}
	err = h.tx(ctx, func(tx *sql.Tx) error {
		if !human {
			if from, err = h.touch(ctx, tx, from); err != nil {
				return err
			}
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM hub_events WHERE actor=? AND kind='message' AND ts>?`,
				from, h.now().Add(-sendWindow).Unix()).Scan(&n); err != nil {
				return err
			}
			if n >= maxPerWindow {
				return store.UserError(fmt.Sprintf("%d messages in %d minutes: this looks like a loop. Stop, and tell the user what is going on", n, int(sendWindow.Minutes())))
			}
		}
		if err := checkRef(ctx, tx, "hub_tasks", m.TaskID); err != nil {
			return err
		}
		if err := checkRef(ctx, tx, "hub_events", m.ReplyTo); err != nil {
			return err
		}
		names, labels, err := h.resolve(ctx, tx, from, m.To)
		if err != nil {
			return err
		}
		res.ID, err = h.event(ctx, tx, Event{Kind: "message", Actor: from, Target: strings.Join(labels, " "), TaskID: m.TaskID, ReplyTo: m.ReplyTo, Text: text}, names...)
		if err != nil {
			return err
		}
		for _, n := range names {
			a, err := h.getAgent(ctx, tx, n)
			if err != nil {
				return err
			}
			if a == nil {
				a = &Agent{Name: n}
			}
			res.Recipients = append(res.Recipients, *a)
			if ok, err := hasTrigger(ctx, tx, n); err != nil {
				return err
			} else if ok {
				res.Triggered = append(res.Triggered, n)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func checkRef(ctx context.Context, tx *sql.Tx, table string, id int64) error {
	if id == 0 {
		return nil
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM `+table+` WHERE id=?`, id).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return store.UserError(fmt.Sprintf("%s %d does not exist", map[string]string{"hub_tasks": "task", "hub_events": "message"}[table], id))
	}
	return nil
}

// resolve turns addresses into recipient names (without the sender) and labels for the log.
func (h *Hub) resolve(ctx context.Context, q queryer, from string, to []string) (names, labels []string, err error) {
	agents, err := h.listAgents(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	set := map[string]bool{}
	add := func(n string) {
		if n != from {
			set[n] = true
		}
	}
	for _, raw := range to {
		raw = strings.TrimSpace(raw)
		if strings.HasPrefix(raw, "#") {
			ch, err := cleanChannel(raw)
			if err != nil {
				return nil, nil, err
			}
			for _, a := range agents {
				if contains(a.Channels, ch) {
					add(a.Name)
				}
			}
			labels = append(labels, "#"+ch)
			continue
		}
		n, err := cleanName(raw)
		if err != nil {
			return nil, nil, err
		}
		labels = append(labels, n)
		if n == "all" {
			for _, a := range agents {
				if a.Live {
					add(a.Name)
				}
			}
			add(Human)
			continue
		}
		if err := h.known(ctx, q, n, agents); err != nil {
			return nil, nil, err
		}
		add(n)
	}
	for n := range set {
		names = append(names, n)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return nil, nil, store.UserError("nobody would receive this: the channel has no other members, or the only recipient is you. " + known(agents))
	}
	return names, labels, nil
}

// known reports an error unless n can receive events: a registered agent, the
// human, or a name that a trigger can start.
func (h *Hub) known(ctx context.Context, q queryer, n string, agents []Agent) error {
	if n == Human {
		return nil
	}
	for _, a := range agents {
		if a.Name == n {
			return nil
		}
	}
	if ok, err := hasTrigger(ctx, q, n); err != nil || ok {
		return err
	}
	return store.UserError(fmt.Sprintf("no agent named %q. %s", n, known(agents)))
}

func known(agents []Agent) string {
	var l []string
	for i, a := range agents {
		if i == 12 {
			l = append(l, "...")
			break
		}
		l = append(l, a.Name)
	}
	if len(l) == 0 {
		return "No agents are registered."
	}
	return "Known agents: " + strings.Join(l, ", ")
}

// InboxQuery selects what Inbox returns.
type InboxQuery struct {
	Wait  time.Duration // block until something arrives, at most MaxWait
	Peek  bool          // do not mark as read
	All   bool          // also return events that were read before
	Limit int
}

// Inbox returns the events addressed to an agent, oldest first, and marks them
// read. While it waits, the agent counts as listening, so triggers hold back.
func (h *Hub) Inbox(ctx context.Context, agent string, q InboxQuery) ([]Event, int, error) {
	name, err := h.touch(ctx, h.db, agent)
	if err != nil {
		return nil, 0, err
	}
	if q.Limit <= 0 || q.Limit > 50 {
		q.Limit = 20
	}
	fetch := func() ([]Event, error) { return h.unread(ctx, name, q.All, q.Limit) }
	ev, err := fetch()
	if err != nil {
		return nil, 0, err
	}
	if wait := min(q.Wait, MaxWait); len(ev) == 0 && wait > 0 {
		_, _ = h.db.ExecContext(ctx, `UPDATE hub_agents SET listen_to=? WHERE name=?`, h.now().Add(wait+5*time.Second).Unix(), name)
		err = h.poll(ctx, wait, func() (bool, error) {
			var err error
			ev, err = fetch()
			return len(ev) > 0, err
		})
		if len(ev) > 0 || ctx.Err() != nil {
			_, _ = h.db.ExecContext(context.WithoutCancel(ctx), `UPDATE hub_agents SET listen_to=0, seen_at=? WHERE name=?`, h.now().Unix(), name)
		}
		if err != nil {
			return nil, 0, err // the caller is gone: leave the events unread
		}
	}
	if len(ev) > 0 && !q.Peek {
		// Only what is returned here: with All or a limit there may be older unread events left.
		err := h.tx(ctx, func(tx *sql.Tx) error {
			for _, e := range ev {
				if _, err := tx.ExecContext(ctx, `UPDATE hub_inbox SET read_at=? WHERE agent=? AND event_id=? AND read_at IS NULL`, h.now().Unix(), name, e.ID); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return nil, 0, err
		}
	}
	var left int
	err = h.db.QueryRowContext(ctx, `SELECT count(*) FROM hub_inbox WHERE agent=? AND read_at IS NULL`, name).Scan(&left)
	return ev, left, err
}

func (h *Hub) unread(ctx context.Context, name string, all bool, limit int) ([]Event, error) {
	if all {
		return scanEvents(h.db.QueryContext(ctx, `SELECT * FROM (SELECT `+eventCols+` FROM hub_inbox i JOIN hub_events e ON e.id=i.event_id
			WHERE i.agent=? ORDER BY e.id DESC LIMIT ?) ORDER BY id`, name, limit))
	}
	return scanEvents(h.db.QueryContext(ctx, `SELECT `+eventCols+` FROM hub_inbox i JOIN hub_events e ON e.id=i.event_id
		WHERE i.agent=? AND i.read_at IS NULL ORDER BY e.id LIMIT ?`, name, limit))
}

// Unread counts the unread events of an agent (or the human).
func (h *Hub) Unread(ctx context.Context, name string) int {
	var n int
	_ = h.db.QueryRowContext(ctx, `SELECT count(*) FROM hub_inbox WHERE agent=? AND read_at IS NULL`, strings.ToLower(strings.TrimSpace(name))).Scan(&n)
	return n
}

// HumanInbox returns the unread events addressed to the user, oldest first.
func (h *Hub) HumanInbox(ctx context.Context) ([]Event, error) {
	return h.unread(ctx, Human, false, 50)
}

// HumanRead marks the user's events up to id as read.
func (h *Hub) HumanRead(ctx context.Context, upTo int64) error {
	return h.tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE hub_inbox SET read_at=? WHERE agent=? AND event_id<=? AND read_at IS NULL`, h.now().Unix(), Human, upTo)
		return err
	})
}

// Watch waits for unread events of an agent newer than after, without reading
// them. It serves watchers outside the session (the Claude Code hook), so it
// marks the agent as listening but not as active. known is false for an agent
// that never checked in: there is nothing to watch then.
func (h *Hub) Watch(ctx context.Context, agent string, after int64, wait time.Duration) (ev []Event, known bool, err error) {
	name, err := agentName(agent)
	if err != nil {
		return nil, false, err
	}
	a, err := h.getAgent(ctx, h.db, name)
	if err != nil || a == nil {
		return nil, false, err
	}
	wait = min(max(wait, 0), MaxWait)
	if wait > 0 {
		_, _ = h.db.ExecContext(ctx, `UPDATE hub_agents SET listen_to=? WHERE name=?`, h.now().Add(wait+5*time.Second).Unix(), name)
	}
	err = h.poll(ctx, wait, func() (bool, error) {
		var err error
		ev, err = scanEvents(h.db.QueryContext(ctx, `SELECT `+eventCols+` FROM hub_inbox i JOIN hub_events e ON e.id=i.event_id
			WHERE i.agent=? AND i.read_at IS NULL AND e.id>? ORDER BY e.id LIMIT 20`, name, after))
		return len(ev) > 0, err
	})
	if ctx.Err() != nil { // the watcher is gone, so nobody is listening any more
		_, _ = h.db.ExecContext(context.WithoutCancel(ctx), `UPDATE hub_agents SET listen_to=0 WHERE name=?`, name)
	}
	return ev, true, err
}
