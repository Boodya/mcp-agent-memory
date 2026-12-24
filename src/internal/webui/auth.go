package webui

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	cookieName  = "mcpmem_ui"
	sessionTTL  = 14 * 24 * time.Hour
	maxFailures = 6                // failed logins per client within failWindow
	failWindow  = 15 * time.Minute // ... before it is locked out for the rest of the window
)

// auth decides who may use the UI.
//
// With a login file (user + password hash) the UI accepts only that login.
// Without one it falls back to the server's bearer token. Either way a
// successful login yields a signed cookie: an expiry time, signed with a key
// derived from the token and the current credentials, so there is no server
// state and changing the token or the password ends every session.
type auth struct {
	token string
	creds *credsCache

	mu    sync.Mutex
	fails map[string][]time.Time
	hash  chan struct{} // limits concurrent password hashing (CPU)
}

func newAuth(token, dataDir string) *auth {
	a := &auth{token: token, fails: map[string][]time.Time{}, hash: make(chan struct{}, 2)}
	if dataDir != "" {
		a.creds = &credsCache{path: filepath.Join(dataDir, CredsFile)}
	}
	return a
}

func (a *auth) open() bool { return a.token == "" }

func (a *auth) passwordMode() bool { return !a.open() && a.creds.get() != nil }

func (a *auth) key() []byte {
	m := hmac.New(sha256.New, []byte(a.token))
	m.Write([]byte("mcp-memory ui session v2"))
	if c := a.creds.get(); c != nil {
		m.Write([]byte(c.Fingerprint()))
	}
	return m.Sum(nil)
}

func (a *auth) sign(expiry int64) string {
	exp := strconv.FormatInt(expiry, 10)
	m := hmac.New(sha256.New, a.key())
	m.Write([]byte(exp))
	return exp + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (a *auth) validCookie(v string) bool {
	exp, _, ok := strings.Cut(v, ".")
	if !ok {
		return false
	}
	n, err := strconv.ParseInt(exp, 10, 64)
	if err != nil || time.Now().Unix() > n {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(v), []byte(a.sign(n))) == 1
}

func (a *auth) bearerOK(r *http.Request) bool {
	want := []byte("Bearer " + a.token)
	return subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) == 1
}

// authenticated reports whether the request carries a valid session or the bearer token.
func (a *auth) authenticated(r *http.Request) bool {
	if a.open() {
		return true
	}
	if c, err := r.Cookie(cookieName); err == nil && a.validCookie(c.Value) {
		return true
	}
	return a.bearerOK(r)
}

func (a *auth) require(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.authenticated(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		next(w, r)
	})
}

// clientIP is the caller's address. Behind a reverse proxy on the same machine
// (Caddy sets X-Forwarded-For) the proxy's own address is useless for rate limiting.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			if last := strings.TrimSpace(parts[len(parts)-1]); last != "" {
				return last
			}
		}
	}
	return host
}

// locked reports whether the client has used up its failed attempts.
func (a *auth) locked(ip string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	cut := time.Now().Add(-failWindow)
	kept := a.fails[ip][:0]
	for _, t := range a.fails[ip] {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(a.fails, ip)
	} else {
		a.fails[ip] = kept
	}
	return len(kept) >= maxFailures
}

func (a *auth) fail(ip string) {
	a.mu.Lock()
	a.fails[ip] = append(a.fails[ip], time.Now())
	if len(a.fails) > 10000 { // never let an attacker grow this without bound
		for k := range a.fails {
			delete(a.fails, k)
			break
		}
	}
	a.mu.Unlock()
}

func secureRequest(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func (s *Server) session(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": s.auth.authenticated(r),
		"authRequired":  !s.auth.open(),
		"passwordLogin": s.auth.passwordMode(),
		"version":       s.version,
		"hub":           s.hub != nil,
	})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.auth.open() {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	ip := clientIP(r)
	if s.auth.locked(ip) {
		w.Header().Set("Retry-After", strconv.Itoa(int(failWindow.Seconds())))
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many failed attempts, try again later"})
		return
	}
	var in struct {
		User     string `json:"user"`
		Password string `json:"password"`
		Token    string `json:"token"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
		return
	}
	ok := false
	if c := s.auth.creds.get(); c != nil {
		// A login is configured: it is the only way in (the token is for MCP clients).
		s.auth.hash <- struct{}{}
		ok = c.Verify(in.User, in.Password)
		<-s.auth.hash
	} else {
		ok = subtle.ConstantTimeCompare([]byte(strings.TrimSpace(in.Token)), []byte(s.auth.token)) == 1
	}
	if !ok {
		s.auth.fail(ip)
		time.Sleep(250 * time.Millisecond)
		msg := "wrong token"
		if s.auth.passwordMode() {
			msg = "wrong login or password"
		}
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": msg})
		return
	}
	exp := time.Now().Add(sessionTTL)
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: s.auth.sign(exp.Unix()), Path: Prefix, Expires: exp,
		HttpOnly: true, Secure: secureRequest(r), SameSite: http.SameSiteStrictMode,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: "", Path: Prefix, MaxAge: -1,
		HttpOnly: true, Secure: secureRequest(r), SameSite: http.SameSiteStrictMode,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
