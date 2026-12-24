package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Boodya/mcp-agent-memory/internal/store"
)

// Task statuses.
const (
	Open       = "open"
	InProgress = "in_progress"
	Blocked    = "blocked"
	Done       = "done"
	Cancelled  = "cancelled"
)

// Statuses lists the task statuses in board order.
var Statuses = []string{Open, InProgress, Blocked, Done, Cancelled}

// Task is a unit of shared work.
type Task struct {
	ID        int64   `json:"id"`
	Title     string  `json:"title"`
	Body      string  `json:"body"`
	Channel   string  `json:"channel"`
	Status    string  `json:"status"`
	Assignee  string  `json:"assignee"`
	CreatedBy string  `json:"createdBy"`
	DependsOn []int64 `json:"dependsOn"`
	Result    string  `json:"result"`
	CreatedAt int64   `json:"created"`
	UpdatedAt int64   `json:"updated"`
	Waiting   []int64 `json:"waiting"` // dependencies that are not done yet
	Stale     bool    `json:"stale"`   // in progress, but its agent has been silent for hours
}

const taskCols = `t.id, t.title, t.body, t.channel, t.status, t.assignee, t.created_by, t.depends_on, t.result, t.created_at, t.updated_at,
  COALESCE((SELECT max(a.seen_at, a.listen_to) FROM hub_agents a WHERE a.name=t.assignee), 0)`

func (h *Hub) scanTask(scan func(...any) error) (*Task, error) {
	var t Task
	var deps string
	var seen int64
	if err := scan(&t.ID, &t.Title, &t.Body, &t.Channel, &t.Status, &t.Assignee, &t.CreatedBy, &deps, &t.Result, &t.CreatedAt, &t.UpdatedAt, &seen); err != nil {
		return nil, err
	}
	t.DependsOn, t.Waiting = []int64{}, []int64{}
	_ = json.Unmarshal([]byte(deps), &t.DependsOn)
	t.Stale = t.Status == InProgress && t.Assignee != Human && h.now().Sub(time.Unix(max(seen, t.UpdatedAt), 0)) > staleAfter
	return &t, nil
}

func (h *Hub) fillWaiting(ctx context.Context, q queryer, t *Task) error {
	for _, d := range t.DependsOn {
		var s string
		err := q.QueryRowContext(ctx, `SELECT status FROM hub_tasks WHERE id=?`, d).Scan(&s)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if s != Done && s != Cancelled {
			t.Waiting = append(t.Waiting, d)
		}
	}
	return nil
}

func (h *Hub) getTask(ctx context.Context, q queryer, id int64) (*Task, error) {
	t, err := h.scanTask(q.QueryRowContext(ctx, `SELECT `+taskCols+` FROM hub_tasks t WHERE t.id=?`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, store.UserError(fmt.Sprintf("task %d does not exist", id))
	}
	if err != nil {
		return nil, err
	}
	return t, h.fillWaiting(ctx, q, t)
}

// Task returns one task and its history.
func (h *Hub) Task(ctx context.Context, id int64) (*Task, []Event, error) {
	t, err := h.getTask(ctx, h.db, id)
	if err != nil {
		return nil, nil, err
	}
	log, err := scanEvents(h.db.QueryContext(ctx, `SELECT * FROM (SELECT `+eventCols+` FROM hub_events e WHERE e.task_id=? ORDER BY e.id DESC LIMIT 100) ORDER BY id`, id))
	return t, log, err
}

// TaskFilter selects tasks. Empty fields match everything.
type TaskFilter struct {
	Status   string // a status, or "active" (open, in_progress, blocked)
	Channel  string
	Assignee string
	Limit    int
}

// Tasks lists tasks: active ones first, then the most recently updated.
func (h *Hub) Tasks(ctx context.Context, f TaskFilter) ([]Task, error) {
	where, args := []string{"1=1"}, []any{}
	switch f.Status {
	case "":
	case "active":
		where = append(where, `t.status IN ('open','in_progress','blocked')`)
	default:
		if !contains(Statuses, f.Status) {
			return nil, store.UserError("unknown status: use active, " + strings.Join(Statuses, ", "))
		}
		where, args = append(where, `t.status=?`), append(args, f.Status)
	}
	if f.Channel != "" {
		ch, err := cleanChannel(f.Channel)
		if err != nil {
			return nil, err
		}
		where, args = append(where, `t.channel=?`), append(args, ch)
	}
	if f.Assignee != "" {
		where, args = append(where, `t.assignee=?`), append(args, strings.ToLower(f.Assignee))
	}
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 30
	}
	rows, err := h.db.QueryContext(ctx, `SELECT `+taskCols+` FROM hub_tasks t WHERE `+strings.Join(where, " AND ")+
		` ORDER BY t.status IN ('done','cancelled'), t.updated_at DESC, t.id DESC LIMIT ?`, append(args, f.Limit)...)
	if err != nil {
		return nil, err
	}
	out := []Task{}
	for rows.Next() {
		t, err := h.scanTask(rows.Scan)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, *t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if err := h.fillWaiting(ctx, h.db, &out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// NewTask describes a task to create.
type NewTask struct {
	Title     string
	Body      string
	Channel   string
	Assignee  string
	DependsOn []int64
}

// actor resolves who is acting: the human (UI only) or a registered agent.
func (h *Hub) actor(ctx context.Context, tx *sql.Tx, by string, human bool) (string, error) {
	if human {
		return Human, nil
	}
	return h.touch(ctx, tx, by)
}

// members lists the agents of a channel.
func (h *Hub) members(ctx context.Context, q queryer, channel string) ([]string, error) {
	if channel == "" {
		return nil, nil
	}
	agents, err := h.listAgents(ctx, q)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, a := range agents {
		if contains(a.Channels, channel) {
			out = append(out, a.Name)
		}
	}
	return out, nil
}

// CreateTask adds a task and tells the assignee, or the channel if there is none.
// human is true only for calls from the authenticated web UI.
func (h *Hub) CreateTask(ctx context.Context, by string, human bool, n NewTask) (*Task, error) {
	title, err := cleanText("title", strings.Join(strings.Fields(n.Title), " "), MaxTitle*4)
	if err != nil {
		return nil, err
	}
	if title == "" || len([]rune(title)) > MaxTitle {
		return nil, store.UserError(fmt.Sprintf("title must have 1 to %d characters", MaxTitle))
	}
	body, err := cleanText("body", n.Body, MaxText)
	if err != nil {
		return nil, err
	}
	channel := ""
	if n.Channel != "" {
		if channel, err = cleanChannel(n.Channel); err != nil {
			return nil, err
		}
	}
	assignee := ""
	if n.Assignee != "" {
		if assignee, err = cleanName(n.Assignee); err != nil {
			return nil, err
		}
	}
	var id int64
	err = h.tx(ctx, func(tx *sql.Tx) error {
		if by, err = h.actor(ctx, tx, by, human); err != nil {
			return err
		}
		for _, d := range n.DependsOn {
			if err := checkRef(ctx, tx, "hub_tasks", d); err != nil {
				return err
			}
			if d == 0 {
				return store.UserError("depends_on contains 0")
			}
		}
		notify := []string{assignee}
		if assignee != "" {
			agents, err := h.listAgents(ctx, tx)
			if err != nil {
				return err
			}
			if err := h.known(ctx, tx, assignee, agents); err != nil {
				return err
			}
		} else if notify, err = h.members(ctx, tx, channel); err != nil {
			return err
		}
		now := h.now().Unix()
		res, err := tx.ExecContext(ctx, `INSERT INTO hub_tasks(title,body,channel,status,assignee,created_by,depends_on,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`,
			title, body, channel, Open, assignee, by, mustJSON(n.DependsOn), now, now)
		if err != nil {
			return err
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
		target := assignee
		if target == "" && channel != "" {
			target = "#" + channel
		}
		_, err = h.event(ctx, tx, Event{Kind: "task_created", Actor: by, Target: target, TaskID: id, Text: title}, notify...)
		return err
	})
	if err != nil {
		return nil, err
	}
	return h.getTask(ctx, h.db, id)
}

// TaskChange describes an update. Empty fields keep their value.
type TaskChange struct {
	Status   string // in_progress claims the task for the caller
	Note     string // comment; with done it becomes the result
	Assignee string // hand over to another agent; "none" clears
}

// UpdateTask changes a task atomically: of two agents claiming it at once, one gets an error.
func (h *Hub) UpdateTask(ctx context.Context, by string, human bool, id int64, c TaskChange) (*Task, error) {
	note, err := cleanText("note", c.Note, MaxText)
	if err != nil {
		return nil, err
	}
	if c.Status != "" && !contains(Statuses, c.Status) {
		return nil, store.UserError("unknown status: use " + strings.Join(Statuses, ", "))
	}
	if c.Status == "" && note == "" && c.Assignee == "" {
		return nil, store.UserError("nothing to change: pass status, note or assignee")
	}
	if c.Status == Done && note == "" && !human {
		return nil, store.UserError("done needs a note with the result: what was done, where it is (commit, note path, link)")
	}
	err = h.tx(ctx, func(tx *sql.Tx) error {
		if by, err = h.actor(ctx, tx, by, human); err != nil {
			return err
		}
		t, err := h.getTask(ctx, tx, id)
		if err != nil {
			return err
		}
		old := *t
		mine := human || t.Assignee == by || t.CreatedBy == by
		var what []string

		if c.Assignee != "" {
			to := ""
			if c.Assignee != "none" {
				if to, err = cleanName(c.Assignee); err != nil {
					return err
				}
				agents, err := h.listAgents(ctx, tx)
				if err != nil {
					return err
				}
				if err := h.known(ctx, tx, to, agents); err != nil {
					return err
				}
			}
			if !mine && t.Assignee != "" {
				return store.UserError(fmt.Sprintf("task %d belongs to %s: ask %s or the creator %s", id, t.Assignee, t.Assignee, t.CreatedBy))
			}
			if to != t.Assignee {
				t.Assignee = to
				if t.Status == InProgress && c.Status == "" {
					t.Status = Open // the new assignee has not started yet
				}
				what = append(what, "assigned to "+orNobody(to))
			}
		}
		if s := c.Status; s != "" && s != t.Status {
			switch s {
			case InProgress:
				if c.Assignee == "" {
					if t.Assignee != "" && t.Assignee != by && !old.Stale && !(human && t.Assignee == Human) {
						return store.UserError(fmt.Sprintf("task %d is already assigned to %s (%s)", id, t.Assignee, t.Status))
					}
					t.Assignee = by
				}
				if len(t.Waiting) > 0 && !human {
					return store.UserError(fmt.Sprintf("task %d waits for %s", id, ids(t.Waiting)))
				}
				if old.Status == Done || old.Status == Cancelled {
					t.Result = ""
				}
			default:
				if !mine && t.Assignee != "" && !old.Stale {
					return store.UserError(fmt.Sprintf("task %d belongs to %s: only %s, the creator or the user can set it to %s", id, t.Assignee, t.Assignee, s))
				}
				if s == Open {
					if c.Assignee == "" {
						t.Assignee = ""
					}
					t.Result = ""
				}
			}
			t.Status = s
			what = append(what, "status "+s)
		} else if s == InProgress && t.Assignee != by && c.Assignee == "" {
			// already in progress under someone else: allow a takeover only when that agent went silent
			if !old.Stale {
				return store.UserError(fmt.Sprintf("task %d is already in progress by %s", id, t.Assignee))
			}
			t.Assignee = by
			what = append(what, "taken over from "+old.Assignee)
		}
		if t.Status == Done && note != "" {
			t.Result = note
		}
		if len(what) == 0 && note == "" {
			return nil // already in the requested state: repeating a call is harmless
		}
		if _, err := tx.ExecContext(ctx, `UPDATE hub_tasks SET status=?, assignee=?, result=?, updated_at=? WHERE id=?`,
			t.Status, t.Assignee, t.Result, h.now().Unix(), id); err != nil {
			return err
		}
		text := strings.Join(what, ", ")
		if note != "" {
			if text != "" {
				text += ": "
			}
			text += note
		}
		if _, err := h.event(ctx, tx, Event{Kind: "task_updated", Actor: by, Target: t.Assignee, TaskID: id, Text: text},
			t.CreatedBy, t.Assignee, old.Assignee); err != nil {
			return err
		}
		if (t.Status == Done || t.Status == Cancelled) && old.Status != t.Status {
			return h.unblock(ctx, tx, id)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return h.getTask(ctx, h.db, id)
}

// unblock tells the owners of tasks that were waiting only for id that they can start.
func (h *Hub) unblock(ctx context.Context, tx *sql.Tx, id int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT t.id FROM hub_tasks t, json_each(t.depends_on) d WHERE d.value=? AND t.status IN ('open','blocked')`, id)
	if err != nil {
		return err
	}
	var next []int64
	for rows.Next() {
		var n int64
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		next = append(next, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, n := range next {
		t, err := h.getTask(ctx, tx, n)
		if err != nil {
			return err
		}
		if len(t.Waiting) > 0 {
			continue
		}
		who := []string{t.Assignee}
		if t.Assignee == "" {
			if who, err = h.members(ctx, tx, t.Channel); err != nil {
				return err
			}
			who = append(who, t.CreatedBy)
		}
		if _, err := h.event(ctx, tx, Event{Kind: "task_updated", Actor: "system", Target: t.Assignee, TaskID: n, Text: "ready to start: everything it waited for is finished"}, who...); err != nil {
			return err
		}
	}
	return nil
}

func ids(l []int64) string {
	s := make([]string, len(l))
	for i, x := range l {
		s[i] = fmt.Sprintf("#%d", x)
	}
	return strings.Join(s, ", ")
}

func orNobody(s string) string {
	if s == "" {
		return "nobody"
	}
	return s
}
