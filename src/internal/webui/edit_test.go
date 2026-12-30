package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func call(t *testing.T, ts *httptest.Server, method, path, body string, hdr map[string]string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, ts.URL+"/ui/api/"+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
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

func TestNoteEditing(t *testing.T) {
	ts, _, _ := hubServer(t)
	do := func(method, path, body string, want int) map[string]any {
		t.Helper()
		code, m := call(t, ts, method, path, body, nil)
		if code != want {
			t.Fatalf("%s %s %s: %d %v, want %d", method, path, body, code, m, want)
		}
		return m
	}
	get := func(p string) map[string]any { return do("GET", "note?path="+p, "", 200) }
	hits := func(q string) int { return len(do("GET", "search?q="+q, "", 200)["hits"].([]any)) }

	do("POST", "note/save", `{"path":"/topics/a.md","body":"# Alpha\n\nzebra","summary":"first","tags":["x","y"],"aliases":["al"],"version":0}`, 200)
	do("POST", "note/save", `{"path":"/topics/a.md","body":"# Other","summary":"s","version":0}`, 400) // already exists

	// absent lists are kept, empty lists clear
	do("POST", "note/save", `{"path":"/topics/a.md","body":"# Alpha\n\nzebra","summary":"second","type":"idea","version":1}`, 200)
	if n := get("/topics/a.md"); len(n["tags"].([]any)) != 2 || n["type"] != "idea" || n["summary"] != "second" {
		t.Fatalf("after edit: %v", n)
	}
	do("POST", "note/save", `{"path":"/topics/a.md","body":"# Alpha\n\nzebra","summary":"second","tags":[],"aliases":[],"version":2}`, 200)
	if n := get("/topics/a.md"); len(n["tags"].([]any))+len(n["aliases"].([]any)) != 0 {
		t.Fatalf("lists not cleared: %v", n)
	}

	// a stale version gets the current note back and changes nothing
	m := do("POST", "note/save", `{"path":"/topics/a.md","body":"# Lost","summary":"s","version":1}`, 409)
	if cur := m["current"].(map[string]any); cur["version"] != float64(3) || cur["summary"] != "second" {
		t.Fatalf("conflict payload: %v", m)
	}
	do("POST", "note/delete", `{"path":"/topics/a.md","version":1}`, 409)
	do("POST", "note/save", `{"path":"/topics/a.md","body":"# A","summary":"s","version":3,"tags":["password: hunter2222"]}`, 400)
	do("POST", "note/save", `{"path":"/topics/a.md","body":"`+strings.Repeat("a", 30000)+`","summary":"s","version":3}`, 400)

	// move
	do("POST", "note/save", `{"path":"/topics/b.md","body":"# Beta","summary":"b","version":0}`, 200)
	do("POST", "note/save", `{"path":"/topics/b.md","from":"/topics/a.md","body":"# Alpha","summary":"s","version":3}`, 400)
	do("POST", "note/save", `{"path":"/ideas/c.md","from":"/topics/a.md","body":"# Alpha\n\nzebra","summary":"s","version":3}`, 200)
	do("GET", "note?path=/topics/a.md", "", 404)
	if n := get("/ideas/c.md"); n["version"] != float64(4) || n["type"] != "idea" {
		t.Fatalf("after move: %v", n)
	}
	do("POST", "note/save", `{"path":"/topics/a.md","body":"# A","summary":"s","version":3}`, 404)

	// delete, trash, restore
	do("POST", "note/delete", `{"path":"/ideas/c.md","version":4}`, 200)
	do("GET", "note?path=/ideas/c.md", "", 404)
	if hits("zebra") != 0 {
		t.Fatal("a deleted note is still found")
	}
	trash := do("GET", "trash", "", 200)["notes"].([]any)
	if len(trash) != 1 {
		t.Fatalf("trash: %v", trash)
	}
	restore := `{"id":"` + trash[0].(map[string]any)["id"].(string) + `"}`
	do("POST", "note/save", `{"path":"/ideas/c.md","body":"# Squatter","summary":"s","version":0}`, 200)
	do("POST", "trash/restore", restore, 400) // the path is taken
	do("POST", "note/delete", `{"path":"/ideas/c.md","version":1}`, 200)
	do("POST", "trash/restore", restore, 200)
	if n := get("/ideas/c.md"); n["title"] != "Alpha" || hits("zebra") != 1 {
		t.Fatalf("restored: %v", n)
	}
	do("POST", "trash/restore", restore, 404)
	if len(do("GET", "notes", "", 200)["notes"].([]any)) != 2 {
		t.Fatal("note list after restore")
	}
}

func TestNoteWritesAreGuarded(t *testing.T) {
	ts, _, _ := hubServer(t)
	for _, p := range []string{"note/save", "note/delete", "trash/restore", "note/mark", "history/restore", "capture"} {
		for name, c := range map[string]struct {
			method string
			hdr    map[string]string
			want   int
		}{
			"no login":          {"POST", map[string]string{"Authorization": ""}, 401},
			"cross site":        {"POST", map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
			"sibling subdomain": {"POST", map[string]string{"Sec-Fetch-Site": "same-site"}, 403},
			"html form":         {"POST", map[string]string{"Content-Type": "text/plain"}, 415},
			"get":               {"GET", nil, 405},
		} {
			if code, _ := call(t, ts, c.method, p, `{}`, c.hdr); code != c.want {
				t.Errorf("%s %s: %d, want %d", p, name, code, c.want)
			}
		}
	}
	if code, _ := call(t, ts, "GET", "trash", "", map[string]string{"Authorization": ""}); code != 401 {
		t.Errorf("trash without login: %d", code)
	}
}

func TestHistoryMarkAndCapture(t *testing.T) {
	ts, _, _ := hubServer(t)
	do := func(method, path, body string, want int) map[string]any {
		t.Helper()
		code, m := call(t, ts, method, path, body, nil)
		if code != want {
			t.Fatalf("%s %s %s: %d %v, want %d", method, path, body, code, m, want)
		}
		return m
	}
	do("POST", "note/save", `{"path":"/a.md","body":"# A\n\nold due:2027-01-05","summary":"s","version":0}`, 200)
	do("POST", "note/save", `{"path":"/a.md","body":"# A\n\nnew","summary":"s","version":1}`, 200)
	v := do("GET", "history?path=/a.md", "", 200)["versions"].([]any)
	if len(v) != 2 || v[1].(map[string]any)["author"] != "web-ui" {
		t.Fatalf("history: %v", v)
	}
	if d := do("GET", "revision?path=/a.md&version=1", "", 200); !strings.Contains(d["diff"].(string), "+new") {
		t.Fatalf("diff: %v", d)
	}
	do("GET", "revision?path=/a.md&version=9", "", 400)
	do("POST", "history/restore", `{"path":"/a.md","version":1,"ifVersion":1}`, 409)
	do("POST", "history/restore", `{"path":"/a.md","version":1,"ifVersion":2}`, 200)
	if due := do("GET", "due", "", 200)["due"].([]any); len(due) != 1 {
		t.Fatalf("due: %v", due)
	}
	do("POST", "note/mark", `{"path":"/a.md","outdated":true}`, 200)
	if due := do("GET", "due", "", 200)["due"].([]any); len(due) != 0 {
		t.Fatalf("due of an outdated note: %v", due)
	}
	do("POST", "capture", `{"text":""}`, 400)
	do("POST", "capture", `{"text":"buy a boat"}`, 200)
	if n := do("GET", "note?path=/inbox.md", "", 200); !strings.Contains(n["body"].(string), "- [ ] buy a boat") {
		t.Fatalf("inbox: %v", n)
	}
}
