package hub

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const maxAttempts = 5

// Dispatcher sends due deliveries. Only `serve` runs one; stdio processes just
// put deliveries into the shared database.
type Dispatcher struct {
	hub     *Hub
	secrets *Secrets
	client  *http.Client
	version string
	uiURL   string // public address of the web UI, "" if unknown
}

// NewDispatcher creates a dispatcher. publicURL is the configured public origin, if any.
func NewDispatcher(h *Hub, s *Secrets, version, publicURL string) *Dispatcher {
	d := &Dispatcher{hub: h, secrets: s, version: version, client: &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, // never forward a token elsewhere
	}}
	if publicURL != "" {
		d.uiURL = strings.TrimRight(publicURL, "/") + "/ui/agents"
	}
	return d
}

// Run processes deliveries until ctx ends.
func (d *Dispatcher) Run(ctx context.Context) {
	h := d.hub
	// Whether an interrupted request arrived is unknown, and firing twice starts two sessions: do not repeat it.
	_, _ = h.db.ExecContext(ctx, `UPDATE hub_deliveries SET status='failed', detail='the server stopped while sending' WHERE status='sending' AND due_at<?`, h.now().Add(-2*time.Minute).Unix())
	_, _ = h.db.ExecContext(ctx, `DELETE FROM hub_deliveries WHERE status IN ('sent','skipped','failed') AND due_at<?`, h.now().AddDate(0, 0, -30).Unix())
	for ctx.Err() == nil {
		if err := d.Step(ctx); err != nil && ctx.Err() == nil {
			log.Printf("hub triggers: %v", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

type job struct {
	Delivery
	Trigger Trigger
	Events  []Event
	Unread  int
}

// Step sends everything that is due now.
func (d *Dispatcher) Step(ctx context.Context) error {
	for {
		j, err := d.claim(ctx)
		if err != nil || j == nil {
			return err
		}
		d.finish(ctx, j, d.send(ctx, j))
	}
}

// claim takes one due delivery for sending. Deliveries that are not needed (the
// agent has read everything) or not wanted yet (it is active, or the hourly cap
// is reached) are settled here without a request.
func (d *Dispatcher) claim(ctx context.Context) (*job, error) {
	h := d.hub
	for {
		var n int
		now := h.now().Unix()
		// A cheap read first: the loop runs every second and is idle almost always.
		if err := h.db.QueryRowContext(ctx, `SELECT count(*) FROM hub_deliveries WHERE status='pending' AND due_at<=?`, now).Scan(&n); err != nil || n == 0 {
			return nil, err
		}
		var out *job
		again := false
		err := h.tx(ctx, func(tx *sql.Tx) error {
			j := &job{}
			t := &j.Trigger
			err := tx.QueryRowContext(ctx, `SELECT d.id, d.agent, d.event_id, d.attempts, t.id, t.name, t.kind, t.url, t.agent, t.enabled, t.idle_after, t.max_per_hour
				FROM hub_deliveries d JOIN hub_triggers t ON t.id=d.trigger_id WHERE d.status='pending' AND d.due_at<=? ORDER BY d.due_at, d.id LIMIT 1`, now).
				Scan(&j.ID, &j.Agent, &j.EventID, &j.Attempts, &t.ID, &t.Name, &t.Kind, &t.URL, &t.Agent, &t.Enabled, &t.IdleAfter, &t.MaxPerHour)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			again = true
			settle := func(status, detail string, due int64) error {
				_, err := tx.ExecContext(ctx, `UPDATE hub_deliveries SET status=?, detail=?, due_at=? WHERE id=?`, status, detail, due, j.ID)
				return err
			}
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM hub_inbox WHERE agent=? AND read_at IS NULL`, j.Agent).Scan(&j.Unread); err != nil {
				return err
			}
			if !t.Enabled {
				return settle("skipped", "trigger is off", now)
			}
			if j.Unread == 0 {
				return settle("skipped", "already read", now)
			}
			a, err := h.getAgent(ctx, tx, j.Agent)
			if err != nil {
				return err
			}
			if a != nil && a.Listening {
				return settle("pending", "the agent is listening", now+5)
			}
			if a != nil && now < a.SeenAt+t.IdleAfter {
				return settle("pending", "the agent is active", a.SeenAt+t.IdleAfter)
			}
			var sent, first int64
			if err := tx.QueryRowContext(ctx, `SELECT count(*), COALESCE(min(sent_at),0) FROM hub_deliveries WHERE trigger_id=? AND status='sent' AND sent_at>?`,
				t.ID, now-3600).Scan(&sent, &first); err != nil {
				return err
			}
			if sent >= t.MaxPerHour {
				return settle("pending", "hourly limit reached", first+3601)
			}
			if j.Events, err = scanEvents(tx.QueryContext(ctx, `SELECT `+eventCols+` FROM hub_inbox i JOIN hub_events e ON e.id=i.event_id
				WHERE i.agent=? AND i.read_at IS NULL ORDER BY e.id DESC LIMIT 10`, j.Agent)); err != nil {
				return err
			}
			j.Attempts++
			_, err = tx.ExecContext(ctx, `UPDATE hub_deliveries SET status='sending', attempts=?, due_at=? WHERE id=?`, j.Attempts, now, j.ID)
			out = j
			return err
		})
		if err != nil || out != nil || !again {
			return out, err
		}
	}
}

type outcome struct {
	ok      bool
	retry   bool
	after   time.Duration
	detail  string
	session string
}

func (d *Dispatcher) finish(ctx context.Context, j *job, o outcome) {
	h := d.hub
	ctx = context.WithoutCancel(ctx)
	now := h.now().Unix()
	status, due, sent := "failed", now, int64(0)
	switch {
	case o.ok:
		status, sent = "sent", now
	case o.retry && j.Attempts < maxAttempts:
		wait := o.after
		if wait <= 0 {
			wait = 10 * time.Second << (2 * (j.Attempts - 1)) // 10s, 40s, 160s, ~11m
		}
		status, due = "pending", now+int64(min(wait, time.Hour).Seconds())
	}
	set := func(status, detail string) error {
		return h.tx(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE hub_deliveries SET status=?, due_at=?, sent_at=?, detail=?, session=? WHERE id=?`, status, due, sent, detail, o.session, j.ID)
			return err
		})
	}
	if err := set(status, o.detail); err != nil {
		// A newer event already queued another delivery for this agent: that one takes over.
		if err = set("failed", o.detail+" (a newer delivery takes over)"); err != nil {
			log.Printf("hub triggers: %v", err)
		}
	}
}

// Test fires a trigger once, regardless of inboxes and limits.
func (d *Dispatcher) Test(ctx context.Context, id string) (ok bool, detail, session string, err error) {
	ts, err := d.hub.Triggers(ctx)
	if err != nil {
		return false, "", "", err
	}
	for _, t := range ts {
		if t.ID == id {
			agent := t.Agent
			if agent == AnyAgent {
				agent = "test"
			}
			o := d.send(ctx, &job{Trigger: t, Delivery: Delivery{Agent: agent}})
			return o.ok, o.detail, o.session, nil
		}
	}
	return false, "", "", errors.New("trigger not found")
}

func (d *Dispatcher) send(ctx context.Context, j *job) outcome {
	secret := d.secrets.Get(j.Trigger.ID)
	var body []byte
	hdr := http.Header{"Content-Type": {"application/json"}, "User-Agent": {"mcp-memory/" + d.version}}
	switch j.Trigger.Kind {
	case KindRoutine:
		if secret == "" {
			return outcome{detail: "no token: paste the token of the API trigger"}
		}
		body, _ = json.Marshal(map[string]string{"text": wakeText(j)})
		hdr.Set("Authorization", "Bearer "+secret)
		hdr.Set("anthropic-version", "2023-06-01")
		hdr.Set("anthropic-beta", "experimental-cc-routine-2026-04-01")
	default:
		id, ts := fmt.Sprintf("hub_%d_%d", j.ID, j.Attempts), strconv.FormatInt(d.hub.now().Unix(), 10)
		if j.ID == 0 {
			id = "hub_test_" + randHex(6)
		}
		ev := j.Events
		if ev == nil {
			ev = []Event{}
		}
		body, _ = json.Marshal(map[string]any{"type": "agent.unread", "agent": j.Agent, "unread": j.Unread, "events": ev, "text": wakeText(j), "ui": d.uiURL})
		hdr.Set("webhook-id", id)
		hdr.Set("webhook-timestamp", ts)
		if secret != "" {
			hdr.Set("webhook-signature", sign(secret, id, ts, body))
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, j.Trigger.URL, bytes.NewReader(body))
	if err != nil {
		return outcome{detail: "bad URL"}
	}
	req.Header = hdr
	resp, err := d.client.Do(req)
	if err != nil {
		var op *net.OpError
		dial := errors.As(err, &op) && op.Op == "dial"
		// After a timeout the session may exist: repeating the call would start a second one.
		return outcome{detail: shortErr(err), retry: dial || j.Trigger.Kind == KindWebhook}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		o := outcome{ok: true, detail: resp.Status}
		if j.Trigger.Kind == KindRoutine {
			var r struct {
				URL string `json:"claude_code_session_url"`
			}
			if json.Unmarshal(raw, &r) == nil && strings.HasPrefix(r.URL, "https://claude.ai/") {
				o.session = r.URL
			}
		}
		return o
	}
	o := outcome{detail: resp.Status, retry: resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500}
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &e) == nil && e.Error.Message != "" {
		o.detail += ": " + clip(e.Error.Message, 200)
	}
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
		o.after = time.Duration(s) * time.Second
	}
	return o
}

// wakeText only points at the inbox. Message contents stay in the hub: the
// woken session reads them itself, with the sender attached.
func wakeText(j *job) string {
	if j.ID == 0 {
		return fmt.Sprintf("Test from mcp-memory. agent: %s. This is only a connection test: there is nothing to do, stop here.", j.Agent)
	}
	return fmt.Sprintf("agent: %s\nunread: %d", j.Agent, j.Unread)
}

// sign makes a Standard Webhooks signature (https://www.standardwebhooks.com).
func sign(secret, id, ts string, body []byte) string {
	key := []byte(secret)
	if s, ok := strings.CutPrefix(secret, "whsec_"); ok {
		if b, err := base64.StdEncoding.DecodeString(s); err == nil {
			key = b
		}
	}
	m := hmac.New(sha256.New, key)
	m.Write([]byte(id + "." + ts + "."))
	m.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(m.Sum(nil))
}

func shortErr(err error) string {
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "timed out"
	}
	s := err.Error()
	if i := strings.LastIndex(s, ": "); i >= 0 {
		s = s[i+2:]
	}
	return clip(s, 200)
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}
