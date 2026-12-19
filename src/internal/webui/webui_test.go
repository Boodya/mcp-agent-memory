package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Boodya/mcp-agent-memory/internal/store"
)

const testToken = "secret-token-for-tests"

func newTestServer(t *testing.T, token string) (*httptest.Server, *store.Store) {
	ts, st, _ := newTestServerDir(t, token)
	return ts, st
}

func newTestServerDir(t *testing.T, token string) (*httptest.Server, *store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	put := func(p, body, summary, typ string, tags ...string) {
		if _, _, err := st.Put(ctx, store.PutParams{Path: p, Body: body, Summary: summary, Type: typ, Tags: tags}); err != nil {
			t.Fatal(err)
		}
	}
	put("/projects/alpha.md", "# Alpha\nUses [beta](/topics/beta.md#setup) and [[Gamma]].\n", "Alpha project", "project", "go")
	put("/topics/beta.md", "# Beta\n## Setup\nInstall the database driver.\n", "Beta topic", "topic", "go", "db")
	put("/topics/gamma.md", "# Gamma\nPostgres tuning notes.\n", "Gamma topic", "topic", "db")

	mux := http.NewServeMux()
	New(st, token, dir, "test").Register(mux)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts, st, dir
}

func get(t *testing.T, ts *httptest.Server, path string, hdr map[string]string, cookies ...*http.Cookie) (*http.Response, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, ts.URL+path, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp, out
}

func TestAPIRequiresAuth(t *testing.T) {
	ts, _ := newTestServer(t, testToken)
	for _, p := range []string{"/ui/api/notes", "/ui/api/note?path=/projects/alpha.md", "/ui/api/search?q=beta", "/ui/api/graph"} {
		if resp, _ := get(t, ts, p, nil); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s without credentials: %d, want 401", p, resp.StatusCode)
		}
		if resp, _ := get(t, ts, p, map[string]string{"Authorization": "Bearer nope"}); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s with a wrong token: %d, want 401", p, resp.StatusCode)
		}
	}
	if resp, out := get(t, ts, "/ui/api/session", nil); resp.StatusCode != 200 || out["authenticated"] != false || out["authRequired"] != true {
		t.Errorf("session = %v", out)
	}
}

func TestLoginCookieFlow(t *testing.T) {
	ts, _ := newTestServer(t, testToken)

	bad, _ := http.Post(ts.URL+"/ui/api/login", "application/json", strings.NewReader(`{"token":"wrong"}`))
	if bad.StatusCode != http.StatusUnauthorized || len(bad.Cookies()) != 0 {
		t.Fatalf("wrong token: %d cookies=%v", bad.StatusCode, bad.Cookies())
	}
	ok, _ := http.Post(ts.URL+"/ui/api/login", "application/json", strings.NewReader(`{"token":"`+testToken+`"}`))
	if ok.StatusCode != 200 || len(ok.Cookies()) != 1 {
		t.Fatalf("login: %d cookies=%v", ok.StatusCode, ok.Cookies())
	}
	c := ok.Cookies()[0]
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/ui/" {
		t.Errorf("cookie flags: %+v", c)
	}
	if resp, out := get(t, ts, "/ui/api/notes", nil, c); resp.StatusCode != 200 || out["notes"] == nil {
		t.Fatalf("cookie should authenticate: %d %v", resp.StatusCode, out)
	}
	forged := &http.Cookie{Name: c.Name, Value: "9999999999.AAAA"}
	if resp, _ := get(t, ts, "/ui/api/notes", nil, forged); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("forged cookie accepted: %d", resp.StatusCode)
	}
	expired := &http.Cookie{Name: c.Name, Value: newAuth(testToken, "").sign(1)}
	if resp, _ := get(t, ts, "/ui/api/notes", nil, expired); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("expired cookie accepted: %d", resp.StatusCode)
	}
	// a cookie issued under another token must stop working after rotation
	other := &http.Cookie{Name: c.Name, Value: newAuth("rotated", "").sign(9999999999)}
	if resp, _ := get(t, ts, "/ui/api/notes", nil, other); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("cookie from another token accepted: %d", resp.StatusCode)
	}
	cross, _ := http.NewRequest(http.MethodPost, ts.URL+"/ui/api/login", strings.NewReader(`{"token":"`+testToken+`"}`))
	cross.Header.Set("Sec-Fetch-Site", "cross-site")
	if resp, _ := http.DefaultClient.Do(cross); resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site login should be refused: %d", resp.StatusCode)
	}
}

func TestNotesNoteSearchGraph(t *testing.T) {
	ts, _ := newTestServer(t, testToken)
	h := map[string]string{"Authorization": "Bearer " + testToken}

	_, out := get(t, ts, "/ui/api/notes", h)
	if got := len(out["notes"].([]any)); got != 3 {
		t.Fatalf("notes = %d", got)
	}
	if _, bodyLeaked := out["notes"].([]any)[0].(map[string]any)["body"]; bodyLeaked {
		t.Error("the list must not carry note bodies")
	}

	resp, n := get(t, ts, "/ui/api/note?path=/topics/beta.md", h)
	if resp.StatusCode != 200 || n["title"] != "Beta" {
		t.Fatalf("note: %d %v", resp.StatusCode, n)
	}
	back := n["backlinks"].([]any)
	if len(back) != 1 || back[0].(map[string]any)["path"] != "/projects/alpha.md" {
		t.Errorf("backlinks = %v", back)
	}
	if ctxs := back[0].(map[string]any)["contexts"].([]any); len(ctxs) == 0 {
		t.Error("backlink context missing")
	}
	_, a := get(t, ts, "/ui/api/note?path=/projects/alpha.md", h)
	if refs := a["refs"].(map[string]any); refs["w:Gamma"] != "/topics/gamma.md" {
		t.Errorf("refs = %v", refs)
	}
	if resp, _ := get(t, ts, "/ui/api/note?path=/nope.md", h); resp.StatusCode != 404 {
		t.Errorf("missing note: %d", resp.StatusCode)
	}

	_, s := get(t, ts, "/ui/api/search?q=database+driver", h)
	hits := s["hits"].([]any)
	if len(hits) == 0 || hits[0].(map[string]any)["path"] != "/topics/beta.md" || hits[0].(map[string]any)["title"] != "Beta" {
		t.Errorf("search hits = %v", hits)
	}
	if _, s := get(t, ts, "/ui/api/search?q=", h); len(s["hits"].([]any)) != 0 {
		t.Error("empty query should give no hits")
	}

	_, g := get(t, ts, "/ui/api/graph", h)
	if len(g["nodes"].([]any)) != 3 || len(g["edges"].([]any)) != 2 {
		t.Errorf("graph = %v", g)
	}
}

func TestStaticAndHeaders(t *testing.T) {
	ts, _ := newTestServer(t, testToken)
	resp, err := http.Get(ts.URL + "/ui/note/projects/alpha.md") // client-side route: falls back to the app shell
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		t.Errorf("spa fallback: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	csp := resp.Header.Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'none'", "script-src 'self'", "img-src 'self' data:", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP lacks %q: %s", want, csp)
		}
	}
	if m, _ := http.Get(ts.URL + "/ui/app/missing.js"); m.StatusCode != 404 {
		t.Errorf("missing asset: %d", m.StatusCode)
	}
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/ui/", nil)
	req.Header.Set("If-None-Match", resp.Header.Get("ETag"))
	if r2, _ := http.DefaultClient.Do(req); r2.StatusCode != http.StatusNotModified {
		t.Errorf("etag revalidation: %d", r2.StatusCode)
	}
}

func TestInstallable(t *testing.T) {
	ts, _ := newTestServer(t, testToken)
	// The browser fetches the manifest, the service worker and the icons without credentials.
	resp, err := http.Get(ts.URL + "/ui/manifest.webmanifest")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/manifest+json" {
		t.Fatalf("manifest: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	var m struct {
		StartURL string `json:"start_url"`
		Scope    string `json:"scope"`
		Display  string `json:"display"`
		Icons    []struct {
			Src, Sizes, Purpose string
		} `json:"icons"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		t.Fatal(err)
	}
	if m.Display != "standalone" || !strings.HasPrefix(m.StartURL, m.Scope) || m.Scope != "/ui/" {
		t.Errorf("manifest: %+v", m)
	}
	var has192, has512, hasMask bool
	for _, ic := range m.Icons {
		r, err := http.Get(ts.URL + ic.Src)
		if err != nil || r.StatusCode != 200 {
			t.Errorf("icon %s not served", ic.Src)
			continue
		}
		r.Body.Close()
		has192 = has192 || ic.Sizes == "192x192"
		has512 = has512 || ic.Sizes == "512x512"
		hasMask = hasMask || ic.Purpose == "maskable"
	}
	if !has192 || !has512 || !hasMask {
		t.Errorf("icons: 192=%v 512=%v maskable=%v", has192, has512, hasMask)
	}
	sw, err := http.Get(ts.URL + "/ui/sw.js")
	if err != nil {
		t.Fatal(err)
	}
	sw.Body.Close()
	if sw.StatusCode != 200 || !strings.HasPrefix(sw.Header.Get("Content-Type"), "text/javascript") {
		t.Errorf("service worker: %d %s", sw.StatusCode, sw.Header.Get("Content-Type"))
	}
	for _, want := range []string{"manifest-src 'self'", "worker-src 'self'"} {
		if !strings.Contains(sw.Header.Get("Content-Security-Policy"), want) {
			t.Errorf("CSP lacks %q", want)
		}
	}
}

func TestNoAuthMode(t *testing.T) {
	ts, _ := newTestServer(t, "")
	if resp, out := get(t, ts, "/ui/api/notes", nil); resp.StatusCode != 200 || out["notes"] == nil {
		t.Errorf("open mode should not need a token: %d", resp.StatusCode)
	}
}

func postLogin(t *testing.T, ts *httptest.Server, body string, hdr map[string]string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/ui/api/login", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func TestPasswordLogin(t *testing.T) {
	ts, _, dir := newTestServerDir(t, testToken)
	cr, err := NewCredentials("Debs", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveCredentials(dir, cr); err != nil {
		t.Fatal(err)
	}
	if _, out := get(t, ts, "/ui/api/session", nil); out["passwordLogin"] != true {
		t.Fatalf("session should advertise password login: %v", out)
	}

	// the token no longer opens the UI login, a wrong password does not either
	for _, body := range []string{`{"token":"` + testToken + `"}`, `{"user":"debs","password":"nope"}`, `{"user":"someone","password":"correct horse battery"}`, `{}`} {
		if r := postLogin(t, ts, body, nil); r.StatusCode != http.StatusUnauthorized || len(r.Cookies()) != 0 {
			t.Errorf("login %s: %d, want 401 without a cookie", body, r.StatusCode)
		}
	}
	// user names are case-insensitive, the password is not
	if r := postLogin(t, ts, `{"user":"debs","password":"Correct horse battery"}`, map[string]string{"X-Forwarded-For": "203.0.113.9"}); r.StatusCode != 401 {
		t.Errorf("password must be case-sensitive: %d", r.StatusCode)
	}
	ok := postLogin(t, ts, `{"user":"  DEBS ","password":"correct horse battery"}`, map[string]string{"X-Forwarded-For": "203.0.113.50"})
	if ok.StatusCode != 200 || len(ok.Cookies()) != 1 {
		t.Fatalf("valid login: %d %v", ok.StatusCode, ok.Cookies())
	}
	c := ok.Cookies()[0]
	if resp, _ := get(t, ts, "/ui/api/notes", nil, c); resp.StatusCode != 200 {
		t.Fatalf("cookie should work: %d", resp.StatusCode)
	}

	// changing the password ends existing sessions
	cr2, _ := NewCredentials("debs", "another long password")
	if err := SaveCredentials(dir, cr2); err != nil {
		t.Fatal(err)
	}
	if resp, _ := get(t, ts, "/ui/api/notes", nil, c); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("session survived a password change: %d", resp.StatusCode)
	}
	// removing the login falls back to the token
	if err := ClearCredentials(dir); err != nil {
		t.Fatal(err)
	}
	if r := postLogin(t, ts, `{"token":"`+testToken+`"}`, map[string]string{"X-Forwarded-For": "203.0.113.77"}); r.StatusCode != 200 {
		t.Errorf("token login after clearing the password: %d", r.StatusCode)
	}
}

func TestLoginLockoutIsPerClient(t *testing.T) {
	ts, _, dir := newTestServerDir(t, testToken)
	cr, _ := NewCredentials("debs", "correct horse battery")
	_ = SaveCredentials(dir, cr)
	attacker := map[string]string{"X-Forwarded-For": "198.51.100.7"}
	for i := 0; i < maxFailures; i++ {
		if r := postLogin(t, ts, `{"user":"debs","password":"guess`+strings.Repeat("x", i)+`"}`, attacker); r.StatusCode != 401 {
			t.Fatalf("attempt %d: %d", i, r.StatusCode)
		}
	}
	// locked out, even with the right password
	r := postLogin(t, ts, `{"user":"debs","password":"correct horse battery"}`, attacker)
	if r.StatusCode != http.StatusTooManyRequests || r.Header.Get("Retry-After") == "" {
		t.Fatalf("attacker should be locked out: %d", r.StatusCode)
	}
	// the owner, from another address, is not affected
	if r := postLogin(t, ts, `{"user":"debs","password":"correct horse battery"}`, map[string]string{"X-Forwarded-For": "192.0.2.10"}); r.StatusCode != 200 {
		t.Errorf("another client must still be able to sign in: %d", r.StatusCode)
	}
}

func TestCredentialsFile(t *testing.T) {
	if _, err := NewCredentials("debs", "short"); err == nil {
		t.Error("short password accepted")
	}
	if _, err := NewCredentials("  ", "long enough password"); err == nil {
		t.Error("empty user accepted")
	}
	dir := t.TempDir()
	cr, _ := NewCredentials("debs", "long enough password")
	if err := SaveCredentials(dir, cr); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, CredsFile))
	if strings.Contains(string(b), "long enough password") {
		t.Error("the password must never be written to disk")
	}
	cc := &credsCache{path: filepath.Join(dir, CredsFile)}
	got := cc.get()
	if got == nil || !got.Verify("debs", "long enough password") || got.Verify("debs", "long enough passworD") {
		t.Fatalf("verify failed: %+v", got)
	}
}
