package webui

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Boodya/mcp-agent-memory/internal/hub"
	"github.com/Boodya/mcp-agent-memory/internal/store"
)

// hubUI is the agents section. Unlike the notes it can write: here the user
// takes part as "human", manages tasks and sets up triggers.
type hubUI struct {
	hub     *hub.Hub
	secrets *hub.Secrets
	disp    *hub.Dispatcher
}

// EnableHub adds the agents section. Call it before Register.
func (s *Server) EnableHub(h *hub.Hub, secrets *hub.Secrets, d *hub.Dispatcher) {
	s.hub = &hubUI{hub: h, secrets: secrets, disp: d}
}

func (u *hubUI) register(api func(string, http.HandlerFunc, bool)) {
	api("hub/state", u.state, true)
	api("hub/task", u.task, true)
	api("hub/watch", u.watch, true)
	post := func(p string, h http.HandlerFunc) { api(p, sameOriginPost(h), true) }
	post("hub/send", u.send)
	post("hub/read", u.read)
	post("hub/task/create", u.taskCreate)
	post("hub/task/update", u.taskUpdate)
	post("hub/agent/remove", u.agentRemove)
	post("hub/trigger/save", u.triggerSave)
	post("hub/trigger/delete", u.triggerDelete)
	post("hub/trigger/test", u.triggerTest)
}

// sameOriginPost guards the write calls. The session cookie is SameSite=Strict,
// but a sibling subdomain counts as the same site, so the origin is checked too;
// the JSON content type keeps plain HTML forms out.
func sameOriginPost(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			fail(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
			fail(w, http.StatusForbidden, "cross-origin request refused")
			return
		}
		if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct != "application/json" {
			fail(w, http.StatusUnsupportedMediaType, "send application/json")
			return
		}
		next(w, r)
	}
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(v); err != nil {
		fail(w, http.StatusBadRequest, "bad request")
		return false
	}
	return true
}

func hubError(w http.ResponseWriter, err error) {
	var ue store.UserError
	if errors.As(err, &ue) {
		fail(w, http.StatusBadRequest, ue.Error())
		return
	}
	fail(w, http.StatusInternalServerError, err.Error())
}

// state returns everything the agents page shows. With ?rev=N&wait=S it blocks
// until something changes, so the page is live without busy polling.
func (u *hubUI) state(w http.ResponseWriter, r *http.Request) {
	if !onlyGet(w, r) {
		return
	}
	ctx, q := r.Context(), r.URL.Query()
	rev, _ := strconv.ParseInt(q.Get("rev"), 10, 64)
	wait, _ := strconv.Atoi(q.Get("wait"))
	cur, err := u.hub.WaitRev(ctx, rev, time.Duration(min(max(wait, 0), 25))*time.Second)
	if err != nil {
		if ctx.Err() == nil {
			hubError(w, err)
		}
		return
	}
	agents, err1 := u.hub.Agents(ctx)
	tasks, err2 := u.hub.Tasks(ctx, hub.TaskFilter{Limit: 150})
	events, err3 := u.hub.Events(ctx, 200)
	inbox, err4 := u.hub.HumanInbox(ctx)
	triggers, err5 := u.hub.Triggers(ctx)
	deliveries, err6 := u.hub.Deliveries(ctx, 40)
	if err := errors.Join(err1, err2, err3, err4, err5, err6); err != nil {
		if ctx.Err() == nil {
			hubError(w, err)
		}
		return
	}
	for i := range triggers {
		triggers[i].HasSecret = u.secrets.Get(triggers[i].ID) != ""
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"rev": cur, "now": time.Now().Unix(), "agents": agents, "tasks": tasks, "events": events,
		"inbox": inbox, "triggers": triggers, "deliveries": deliveries,
	})
}

// watch is used by `mcp-memory hook` on another machine, with the bearer token.
func (u *hubUI) watch(w http.ResponseWriter, r *http.Request) {
	if !onlyGet(w, r) {
		return
	}
	q := r.URL.Query()
	after, _ := strconv.ParseInt(q.Get("after"), 10, 64)
	wait, _ := strconv.Atoi(q.Get("wait"))
	ev, known, err := u.hub.Watch(r.Context(), q.Get("agent"), after, time.Duration(wait)*time.Second)
	if err != nil {
		if r.Context().Err() == nil {
			hubError(w, err)
		}
		return
	}
	if ev == nil {
		ev = []hub.Event{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"known": known, "events": ev})
}

func (u *hubUI) task(w http.ResponseWriter, r *http.Request) {
	if !onlyGet(w, r) {
		return
	}
	id, _ := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
	t, log, err := u.hub.Task(r.Context(), id)
	if err != nil {
		hubError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": t, "log": log})
}

func (u *hubUI) send(w http.ResponseWriter, r *http.Request) {
	var in struct {
		To      []string `json:"to"`
		Text    string   `json:"text"`
		Task    int64    `json:"task"`
		ReplyTo int64    `json:"replyTo"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	res, err := u.hub.SendAsHuman(r.Context(), hub.Message{To: in.To, Text: in.Text, TaskID: in.Task, ReplyTo: in.ReplyTo})
	if err != nil {
		hubError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": res.ID})
}

func (u *hubUI) read(w http.ResponseWriter, r *http.Request) {
	var in struct {
		UpTo int64 `json:"upTo"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	u.done(w, u.hub.HumanRead(r.Context(), in.UpTo))
}

func (u *hubUI) done(w http.ResponseWriter, err error) {
	if err != nil {
		hubError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (u *hubUI) taskCreate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title, Body, Channel, Assignee string
		DependsOn                      []int64
	}
	if !readJSON(w, r, &in) {
		return
	}
	t, err := u.hub.CreateTask(r.Context(), "", true, hub.NewTask{Title: in.Title, Body: in.Body, Channel: in.Channel, Assignee: in.Assignee, DependsOn: in.DependsOn})
	if err != nil {
		hubError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (u *hubUI) taskUpdate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID                     int64
		Status, Note, Assignee string
	}
	if !readJSON(w, r, &in) {
		return
	}
	t, err := u.hub.UpdateTask(r.Context(), "", true, in.ID, hub.TaskChange{Status: in.Status, Note: in.Note, Assignee: in.Assignee})
	if err != nil {
		hubError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (u *hubUI) agentRemove(w http.ResponseWriter, r *http.Request) {
	var in struct{ Name string }
	if readJSON(w, r, &in) {
		u.done(w, u.hub.RemoveAgent(r.Context(), in.Name))
	}
}

// triggerSave stores a trigger. The secret is write-only: it is never sent back
// to the browser, and an empty one keeps what is stored.
func (u *hubUI) triggerSave(w http.ResponseWriter, r *http.Request) {
	var in struct {
		hub.Trigger
		Secret string `json:"secret"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	secret := strings.TrimSpace(in.Secret)
	if strings.ContainsAny(secret, "\r\n\t ") || len(secret) > 4096 {
		fail(w, http.StatusBadRequest, "the token must be one line without spaces")
		return
	}
	// A stored token belongs to the address it was entered for: with a new
	// address it must be entered again, otherwise an edit could send it elsewhere.
	if in.ID != "" && secret == "" {
		old, err := u.hub.Triggers(r.Context())
		if err != nil {
			hubError(w, err)
			return
		}
		for _, t := range old {
			if t.ID == in.ID && t.URL != strings.TrimSpace(in.URL) && u.secrets.Get(t.ID) != "" {
				fail(w, http.StatusBadRequest, "the address changed: enter the token again")
				return
			}
		}
	}
	t, err := u.hub.SaveTrigger(r.Context(), in.Trigger)
	if err != nil {
		hubError(w, err)
		return
	}
	if secret != "" {
		if err := u.secrets.Set(t.ID, secret); err != nil {
			hubError(w, err)
			return
		}
	}
	t.HasSecret = u.secrets.Get(t.ID) != ""
	writeJSON(w, http.StatusOK, t)
}

func (u *hubUI) triggerDelete(w http.ResponseWriter, r *http.Request) {
	var in struct{ ID string }
	if !readJSON(w, r, &in) {
		return
	}
	if err := u.hub.DeleteTrigger(r.Context(), in.ID); err != nil {
		hubError(w, err)
		return
	}
	u.done(w, u.secrets.Set(in.ID, ""))
}

func (u *hubUI) triggerTest(w http.ResponseWriter, r *http.Request) {
	var in struct{ ID string }
	if !readJSON(w, r, &in) {
		return
	}
	ok, detail, session, err := u.disp.Test(r.Context(), in.ID)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": ok, "detail": detail, "session": session})
}
