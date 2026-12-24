package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Boodya/mcp-agent-memory/internal/hub"
	"github.com/Boodya/mcp-agent-memory/internal/store"
)

func hubServer(t *testing.T) (*httptest.Server, *hub.Hub, *hub.Secrets) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h, err := hub.New(st)
	if err != nil {
		t.Fatal(err)
	}
	sec := hub.NewSecrets(dir)
	s := New(st, testToken, dir, "test")
	s.EnableHub(h, sec, hub.NewDispatcher(h, sec, "test", ""))
	mux := http.NewServeMux()
	s.Register(mux)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts, h, sec
}

func post(t *testing.T, ts *httptest.Server, path, body string, hdr map[string]string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/ui/api/hub/"+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&m)
	return resp.StatusCode, m
}

var bearer = map[string]string{"Authorization": "Bearer " + testToken}

func TestHubAPIAccess(t *testing.T) {
	ts, _, _ := hubServer(t)
	for _, p := range []string{"hub/state", "hub/task?id=1", "hub/watch?agent=a"} {
		if r, _ := get(t, ts, "/ui/api/"+p, nil); r.StatusCode != 401 {
			t.Fatalf("%s without login: %d", p, r.StatusCode)
		}
	}
	msg := `{"to":["a"],"text":"x"}`
	for name, c := range map[string]struct {
		hdr  map[string]string
		want int
	}{
		"no login":          {map[string]string{"Authorization": ""}, 401},
		"cross site":        {map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
		"sibling subdomain": {map[string]string{"Sec-Fetch-Site": "same-site"}, 403},
		"html form":         {map[string]string{"Content-Type": "text/plain"}, 415},
		"own page":          {map[string]string{"Sec-Fetch-Site": "same-origin"}, 400}, // passes the guards; there is no agent "a"
	} {
		if code, _ := post(t, ts, "send", msg, c.hdr); code != c.want {
			t.Errorf("%s: %d, want %d", name, code, c.want)
		}
	}
	if r, _ := get(t, ts, "/ui/api/hub/send", bearer); r.StatusCode != 405 {
		t.Fatalf("GET on a write call: %d", r.StatusCode)
	}
}

func TestHubStateIsLive(t *testing.T) {
	ts, h, _ := hubServer(t)
	ctx := context.Background()
	if _, _, _, err := h.CheckIn(ctx, hub.Checkin{Name: "a"}); err != nil {
		t.Fatal(err)
	}
	_, m := get(t, ts, "/ui/api/hub/state", bearer)
	rev := m["rev"].(float64)
	go func() {
		time.Sleep(50 * time.Millisecond)
		_, _ = h.Send(ctx, "a", hub.Message{To: []string{"human"}, Text: "which option?"})
	}()
	start := time.Now()
	b, _ := json.Marshal(rev)
	_, m = get(t, ts, "/ui/api/hub/state?wait=10&rev="+string(b), bearer)
	if d := time.Since(start); d < 40*time.Millisecond || d > 3*time.Second || len(m["inbox"].([]any)) != 1 {
		t.Fatalf("after %v: %v", d, m["inbox"])
	}
}

func TestTriggerSecretIsWriteOnly(t *testing.T) {
	ts, _, sec := hubServer(t)
	body := func(id, url, secret string) string {
		b, _ := json.Marshal(map[string]any{"id": id, "name": "n", "kind": "webhook", "url": url, "agent": "a", "enabled": true, "maxPerHour": 5, "secret": secret})
		return string(b)
	}
	code, m := post(t, ts, "trigger/save", body("", "https://one.example/x", "topsecret"), nil)
	if code != 200 || m["hasSecret"] != true {
		t.Fatalf("%d %v", code, m)
	}
	id := m["id"].(string)
	resp, _ := http.NewRequest(http.MethodGet, ts.URL+"/ui/api/hub/state", nil)
	resp.Header = http.Header{"Authorization": {"Bearer " + testToken}}
	r, err := http.DefaultClient.Do(resp)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	var raw json.RawMessage
	_ = json.NewDecoder(r.Body).Decode(&raw)
	if strings.Contains(string(raw), "topsecret") || !strings.Contains(string(raw), `"hasSecret":true`) {
		t.Fatalf("state: %s", raw)
	}
	if code, m := post(t, ts, "trigger/save", body(id, "https://two.example/x", ""), nil); code != 400 {
		t.Fatalf("the stored token would go to a new address: %d %v", code, m)
	}
	if code, _ := post(t, ts, "trigger/save", body(id, "https://one.example/x", ""), nil); code != 200 || sec.Get(id) != "topsecret" {
		t.Fatal("saving without a token must keep the stored one")
	}
	if code, _ := post(t, ts, "trigger/delete", `{"id":"`+id+`"}`, nil); code != 200 || sec.Get(id) != "" {
		t.Fatal("the token outlived its trigger")
	}
}
