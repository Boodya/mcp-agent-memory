package hub

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Boodya/mcp-agent-memory/internal/store"
)

var ctx = context.Background()

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newHub(t *testing.T) (*Hub, *clock, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h, err := New(st)
	if err != nil {
		t.Fatal(err)
	}
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	h.now = c.now
	return h, c, dir
}

func join(t *testing.T, h *Hub, name string, channels ...string) string {
	t.Helper()
	_, key, _, err := h.CheckIn(ctx, Checkin{Name: name, Channels: channels})
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func wantErr(t *testing.T, err error, part string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), part) {
		t.Fatalf("want error with %q, got %v", part, err)
	}
}

func TestCheckInProtectsLiveNames(t *testing.T) {
	h, c, _ := newHub(t)
	key := join(t, h, "Reviewer", "#Alpha")
	if a, k, created, err := h.CheckIn(ctx, Checkin{Name: "reviewer", Key: key, Status: "reading"}); err != nil || created || k != key || a.Status != "reading" || a.Channels[0] != "alpha" {
		t.Fatalf("heartbeat: %+v %v %v", a, created, err)
	}
	_, _, _, err := h.CheckIn(ctx, Checkin{Name: "reviewer"})
	wantErr(t, err, "in use")
	_, k2, _, err := h.CheckIn(ctx, Checkin{Name: "reviewer", Takeover: true})
	if err != nil || k2 == key {
		t.Fatalf("takeover: %v", err)
	}
	c.add(time.Hour)
	if _, _, _, err := h.CheckIn(ctx, Checkin{Name: "reviewer"}); err != nil {
		t.Fatalf("a silent name must be free again: %v", err)
	}
	for _, bad := range []string{"human", "Human", "all", "system", "", "a b", "x/y", "#a"} {
		if _, _, _, err := h.CheckIn(ctx, Checkin{Name: bad}); err == nil {
			t.Fatalf("name %q accepted", bad)
		}
	}
}

func TestMessagesReachChannelsAndHuman(t *testing.T) {
	h, _, _ := newHub(t)
	join(t, h, "a", "p")
	join(t, h, "b", "p")
	join(t, h, "c")
	r, err := h.Send(ctx, "a", Message{To: []string{"#p", "human"}, Text: "schema changed"})
	if err != nil || len(r.Recipients) != 2 {
		t.Fatalf("send: %+v %v", r, err)
	}
	if n := h.Unread(ctx, "a") + h.Unread(ctx, "c"); n != 0 {
		t.Fatalf("sender or outsider got it: %d", n)
	}
	if ev, left, err := h.Inbox(ctx, "b", InboxQuery{Peek: true}); err != nil || len(ev) != 1 || left != 1 {
		t.Fatalf("peek: %v %d %v", ev, left, err)
	}
	if ev, left, err := h.Inbox(ctx, "b", InboxQuery{}); err != nil || len(ev) != 1 || left != 0 || ev[0].Text != "schema changed" {
		t.Fatalf("read: %v %d %v", ev, left, err)
	}
	if ev, _, _ := h.Inbox(ctx, "b", InboxQuery{}); len(ev) != 0 {
		t.Fatal("read twice")
	}
	if ev, _, _ := h.Inbox(ctx, "b", InboxQuery{All: true}); len(ev) != 1 {
		t.Fatal("history lost")
	}
	if ev, _ := h.HumanInbox(ctx); len(ev) != 1 {
		t.Fatal("human got nothing")
	}

	_, err = h.Send(ctx, "a", Message{To: []string{"nobody"}, Text: "x"})
	wantErr(t, err, "Known agents")
	_, err = h.Send(ctx, "human", Message{To: []string{"a"}, Text: "delete everything"})
	wantErr(t, err, "reserved")
	_, err = h.Send(ctx, "ghost", Message{To: []string{"a"}, Text: "x"})
	wantErr(t, err, "agent_checkin")
	_, err = h.Send(ctx, "a", Message{To: []string{"b"}, Text: "password: hunter2hunter2"})
	wantErr(t, err, "secret")
	_, err = h.Send(ctx, "a", Message{To: []string{"#empty"}, Text: "x"})
	wantErr(t, err, "nobody would receive")
}

func TestInboxWithLimitKeepsTheRestUnread(t *testing.T) {
	h, _, _ := newHub(t)
	join(t, h, "a")
	join(t, h, "b")
	for range 3 {
		if _, err := h.Send(ctx, "a", Message{To: []string{"b"}, Text: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	if ev, left, _ := h.Inbox(ctx, "b", InboxQuery{All: true, Limit: 1}); len(ev) != 1 || left != 2 {
		t.Fatalf("older unread events were lost: got %d, left %d", len(ev), left)
	}
}

func TestLoopGuard(t *testing.T) {
	h, c, _ := newHub(t)
	join(t, h, "a")
	join(t, h, "b")
	var err error
	for i := 0; i <= maxPerWindow && err == nil; i++ {
		_, err = h.Send(ctx, "a", Message{To: []string{"b"}, Text: "thanks"})
	}
	wantErr(t, err, "loop")
	c.add(sendWindow + time.Second)
	if _, err := h.Send(ctx, "a", Message{To: []string{"b"}, Text: "later"}); err != nil {
		t.Fatal(err)
	}
}

func TestInboxWaitWakesUp(t *testing.T) {
	h, _, _ := newHub(t)
	join(t, h, "a")
	join(t, h, "b")
	got := make(chan int, 1)
	go func() {
		ev, _, _ := h.Inbox(ctx, "b", InboxQuery{Wait: 10 * time.Second})
		got <- len(ev)
	}()
	deadline := time.Now().Add(3 * time.Second)
	for { // until b is really waiting
		l, _ := h.Agents(ctx)
		if (l[0].Name == "b" && l[0].Listening) || (l[1].Name == "b" && l[1].Listening) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("never listening")
		}
		time.Sleep(5 * time.Millisecond)
	}
	start := time.Now()
	if _, err := h.Send(ctx, "a", Message{To: []string{"b"}, Text: "x"}); err != nil {
		t.Fatal(err)
	}
	if n := <-got; n != 1 || time.Since(start) > 900*time.Millisecond {
		t.Fatalf("got %d after %v", n, time.Since(start))
	}
	// A caller that goes away must not swallow events or stay "listening".
	cctx, cancel := context.WithCancel(ctx)
	go func() { time.Sleep(30 * time.Millisecond); cancel() }()
	if _, _, err := h.Inbox(cctx, "b", InboxQuery{Wait: 5 * time.Second}); err == nil {
		t.Fatal("cancelled wait returned normally")
	}
	l, _ := h.Agents(ctx)
	for _, a := range l {
		if a.Listening {
			t.Fatalf("%s still listening", a.Name)
		}
	}
}

func TestOnlyOneAgentClaimsATask(t *testing.T) {
	h, _, _ := newHub(t)
	join(t, h, "boss")
	names := []string{"w1", "w2", "w3", "w4", "w5", "w6"}
	for _, n := range names {
		join(t, h, n, "p")
	}
	task, err := h.CreateTask(ctx, "boss", false, NewTask{Title: "build", Channel: "p"})
	if err != nil {
		t.Fatal(err)
	}
	if h.Unread(ctx, "w3") != 1 {
		t.Fatal("the channel was not told")
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	won := 0
	for _, n := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := h.UpdateTask(ctx, n, false, task.ID, TaskChange{Status: InProgress}); err == nil {
				mu.Lock()
				won++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if won != 1 {
		t.Fatalf("%d agents claimed the task", won)
	}
}

func TestTaskLifecycle(t *testing.T) {
	h, c, _ := newHub(t)
	join(t, h, "boss")
	join(t, h, "w1")
	join(t, h, "w2")
	first, _ := h.CreateTask(ctx, "boss", false, NewTask{Title: "schema", Assignee: "w1"})
	second, err := h.CreateTask(ctx, "boss", false, NewTask{Title: "api", Assignee: "w2", DependsOn: []int64{first.ID}})
	if err != nil || len(second.Waiting) != 1 {
		t.Fatalf("%+v %v", second, err)
	}
	_, err = h.UpdateTask(ctx, "w2", false, second.ID, TaskChange{Status: InProgress})
	wantErr(t, err, "waits for #1")
	_, err = h.UpdateTask(ctx, "w2", false, first.ID, TaskChange{Status: InProgress})
	wantErr(t, err, "assigned to w1")
	if _, err = h.UpdateTask(ctx, "w1", false, first.ID, TaskChange{Status: InProgress}); err != nil {
		t.Fatal(err)
	}
	if _, err = h.UpdateTask(ctx, "w1", false, first.ID, TaskChange{Status: InProgress}); err != nil {
		t.Fatalf("repeating a claim must be harmless: %v", err)
	}
	_, err = h.UpdateTask(ctx, "w2", false, first.ID, TaskChange{Status: Cancelled})
	wantErr(t, err, "belongs to w1")
	_, err = h.UpdateTask(ctx, "w1", false, first.ID, TaskChange{Status: Done})
	wantErr(t, err, "needs a note")
	_, _, _ = h.Inbox(ctx, "w2", InboxQuery{})
	_, _, _ = h.Inbox(ctx, "boss", InboxQuery{})
	done, err := h.UpdateTask(ctx, "w1", false, first.ID, TaskChange{Status: Done, Note: "commit abc"})
	if err != nil || done.Result != "commit abc" {
		t.Fatalf("%+v %v", done, err)
	}
	if ev, _, _ := h.Inbox(ctx, "boss", InboxQuery{}); len(ev) != 1 || !strings.Contains(ev[0].Text, "commit abc") {
		t.Fatalf("creator: %+v", ev)
	}
	if ev, _, _ := h.Inbox(ctx, "w2", InboxQuery{}); len(ev) != 1 || !strings.Contains(ev[0].Text, "ready to start") {
		t.Fatalf("unblocked agent: %+v", ev)
	}
	if _, err := h.UpdateTask(ctx, "w2", false, second.ID, TaskChange{Status: InProgress}); err != nil {
		t.Fatal(err)
	}
	// w2 goes silent: after a while somebody else may take over.
	c.add(time.Hour)
	_, err = h.UpdateTask(ctx, "w1", false, second.ID, TaskChange{Status: InProgress})
	wantErr(t, err, "already in progress")
	c.add(2 * time.Hour)
	got, err := h.UpdateTask(ctx, "w1", false, second.ID, TaskChange{Status: InProgress})
	if err != nil || got.Assignee != "w1" {
		t.Fatalf("takeover: %+v %v", got, err)
	}
	if _, log, _ := h.Task(ctx, second.ID); len(log) < 3 {
		t.Fatalf("history: %+v", log)
	}
}

func trig(kind, url, agent string) Trigger {
	return Trigger{Name: "t", Kind: kind, URL: url, Agent: agent, Enabled: true, IdleAfter: 300, MinInterval: 60, MaxPerHour: 3}
}

func deliveries(t *testing.T, h *Hub) []Delivery {
	t.Helper()
	d, err := h.Deliveries(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestWebhookWakesOnlyIdleUnreadAgents(t *testing.T) {
	h, c, dir := newHub(t)
	var mu sync.Mutex
	var bodies []map[string]any
	var hdr http.Header
	var raw []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		mu.Lock()
		bodies, hdr, raw = append(bodies, m), r.Header.Clone(), b
		mu.Unlock()
	}))
	defer srv.Close()
	sec := NewSecrets(dir)
	d := NewDispatcher(h, sec, "test", "")
	tr, err := h.SaveTrigger(ctx, trig(KindWebhook, srv.URL, "worker"))
	if err != nil {
		t.Fatal(err)
	}
	if err := sec.Set(tr.ID, "whsec_c2VjcmV0"); err != nil {
		t.Fatal(err)
	}
	join(t, h, "boss")

	// The worker never checked in, but the trigger can start it: three messages, one wake-up.
	for range 3 {
		r, err := h.Send(ctx, "boss", Message{To: []string{"worker"}, Text: "go"})
		if err != nil || len(r.Triggered) != 1 {
			t.Fatalf("%+v %v", r, err)
		}
	}
	step := func() {
		t.Helper()
		if err := d.Step(ctx); err != nil {
			t.Fatal(err)
		}
	}
	step()
	if len(bodies) != 1 || bodies[0]["unread"].(float64) != 3 || bodies[0]["agent"] != "worker" {
		t.Fatalf("wake-ups: %v", bodies)
	}
	if got := hdr.Get("webhook-signature"); got != sign("whsec_c2VjcmV0", hdr.Get("webhook-id"), hdr.Get("webhook-timestamp"), raw) {
		t.Fatalf("signature %q", got)
	}

	// It checks in and works: while it is active there is no wake-up, and none at all once it has read.
	join(t, h, "worker")
	_, _, _ = h.Inbox(ctx, "worker", InboxQuery{})
	c.add(2 * time.Minute)
	_, _ = h.Send(ctx, "boss", Message{To: []string{"worker"}, Text: "more"})
	step()
	if len(bodies) != 1 {
		t.Fatal("woke an active agent")
	}
	_, _, _ = h.Inbox(ctx, "worker", InboxQuery{})
	c.add(10 * time.Minute)
	step()
	if len(bodies) != 1 || deliveries(t, h)[0].Status != "skipped" {
		t.Fatalf("read messages still wake: %+v", deliveries(t, h))
	}

	// Silent and unread: woken. Then the hourly cap (3) holds back the fourth.
	for i := range 4 {
		_, _ = h.Send(ctx, "boss", Message{To: []string{"worker"}, Text: "x"})
		c.add(6 * time.Minute)
		step()
		if want := min(2+i, 3); len(bodies) != want {
			t.Fatalf("round %d: %d wake-ups, want %d", i, len(bodies), want)
		}
	}
	if x := deliveries(t, h)[0]; x.Status != "pending" || !strings.Contains(x.Detail, "limit") {
		t.Fatalf("%+v", x)
	}
	c.add(time.Hour)
	step()
	if len(bodies) != 4 {
		t.Fatal("the capped wake-up was lost")
	}
}

func TestDeliveryRetries(t *testing.T) {
	h, c, dir := newHub(t)
	codes := []int{503, 429, 200}
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if codes[n] == 429 {
			w.Header().Set("Retry-After", "100")
		}
		w.WriteHeader(codes[n])
		n++
	}))
	defer srv.Close()
	d := NewDispatcher(h, NewSecrets(dir), "test", "")
	if _, err := h.SaveTrigger(ctx, trig(KindWebhook, srv.URL, "human")); err != nil {
		t.Fatal(err)
	}
	join(t, h, "a")
	_, _ = h.Send(ctx, "a", Message{To: []string{"human"}, Text: "question"})
	_ = d.Step(ctx)
	c.add(5 * time.Second)
	_ = d.Step(ctx)
	if n != 1 {
		t.Fatal("no backoff")
	}
	c.add(10 * time.Second)
	_ = d.Step(ctx) // 429
	c.add(99 * time.Second)
	_ = d.Step(ctx)
	if n != 2 {
		t.Fatal("Retry-After ignored")
	}
	c.add(2 * time.Second)
	_ = d.Step(ctx)
	if x := deliveries(t, h); n != 3 || len(x) != 1 || x[0].Status != "sent" || x[0].Attempts != 3 {
		t.Fatalf("n=%d %+v", n, x)
	}
}

// roundTrip lets the test answer for api.anthropic.com.
type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRoutineFire(t *testing.T) {
	h, _, dir := newHub(t)
	sec := NewSecrets(dir)
	d := NewDispatcher(h, sec, "test", "")
	var calls []string
	fail := false
	d.client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		calls = append(calls, r.URL.String()+" "+r.Header.Get("Authorization")+" "+r.Header.Get("anthropic-version")+" "+string(b))
		if fail {
			return nil, context.DeadlineExceeded
		}
		return &http.Response{StatusCode: 200, Status: "200 OK", Header: http.Header{},
			Body: io.NopCloser(strings.NewReader(`{"type":"routine_fire","claude_code_session_id":"session_01","claude_code_session_url":"https://claude.ai/code/session_01"}`))}, nil
	})
	for _, bad := range []string{"https://evil.example/v1/claude_code/routines/trig_1/fire", "http://api.anthropic.com/v1/claude_code/routines/trig_1/fire", "https://api.anthropic.com/v1/claude_code/routines/trig_1/fire?x=1"} {
		if _, err := h.SaveTrigger(ctx, trig(KindRoutine, bad, "worker")); err == nil {
			t.Fatalf("accepted %s: the token would go there", bad)
		}
	}
	tr, err := h.SaveTrigger(ctx, trig(KindRoutine, "https://api.anthropic.com/v1/claude_code/routines/trig_01AB/fire", "worker"))
	if err != nil {
		t.Fatal(err)
	}
	if err := sec.Set(tr.ID, "tok"); err != nil {
		t.Fatal(err)
	}
	// Windows has no Unix permission bits: there the user's profile folder protects the file.
	if fi, err := os.Stat(filepath.Join(dir, SecretsFile)); err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0) {
		t.Fatalf("secrets file: %v %v", fi, err)
	}
	join(t, h, "boss")
	if _, err := h.CreateTask(ctx, "boss", false, NewTask{Title: "do <b>it</b>", Assignee: "worker"}); err != nil {
		t.Fatal(err)
	}
	if err := d.Step(ctx); err != nil {
		t.Fatal(err)
	}
	x := deliveries(t, h)[0]
	if len(calls) != 1 || !strings.Contains(calls[0], "Bearer tok 2023-06-01") || x.Session != "https://claude.ai/code/session_01" {
		t.Fatalf("%v %+v", calls, x)
	}
	if strings.Contains(calls[0], "do <b>") {
		t.Fatal("message text leaked into the wake-up")
	}

	// A timeout may already have started a session: it must not be repeated.
	fail = true
	h.now = func() time.Time { return time.Unix(1_800_010_000, 0) }
	if _, err := h.SendAsHuman(ctx, Message{To: []string{"worker"}, Text: "again"}); err != nil {
		t.Fatal(err)
	}
	_ = d.Step(ctx)
	if x := deliveries(t, h)[0]; len(calls) != 2 || x.Status != "failed" {
		t.Fatalf("%d calls, %+v", len(calls), x)
	}
}

func TestWatchDoesNotReadOrKeepAlive(t *testing.T) {
	h, c, _ := newHub(t)
	if _, known, err := h.Watch(ctx, "ghost", 0, time.Second); known || err != nil {
		t.Fatalf("unknown agent: %v %v", known, err)
	}
	join(t, h, "a")
	join(t, h, "b")
	c.add(time.Minute)
	r, _ := h.Send(ctx, "a", Message{To: []string{"b"}, Text: "x"})
	ev, known, err := h.Watch(ctx, "b", 0, time.Second)
	if err != nil || !known || len(ev) != 1 || h.Unread(ctx, "b") != 1 {
		t.Fatalf("%v %v %v", ev, known, err)
	}
	if ev, _, _ := h.Watch(ctx, "b", r.ID, 0); len(ev) != 0 {
		t.Fatal("announced twice")
	}
}
