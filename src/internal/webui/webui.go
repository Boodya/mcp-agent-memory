// Package webui serves the browser interface of the memory: an embedded
// single-page app under /ui/ and a read-only JSON API under /ui/api/.
//
// For notes it is a read model: it never writes them and adds nothing to their
// schema, so the memory keeps exactly the flexibility the MCP tools give it.
// Only the agents section (hub.go) writes, and only to the hub tables.
package webui

import (
	"crypto/sha1"
	"embed"
	"encoding/hex"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/Boodya/mcp-agent-memory/internal/graph"
	"github.com/Boodya/mcp-agent-memory/internal/search"
	"github.com/Boodya/mcp-agent-memory/internal/store"
)

//go:embed all:static
var staticFS embed.FS

// Prefix is where the UI is mounted.
const Prefix = "/ui/"

// csp keeps the page self-contained. Images are limited to the server itself
// and data: URLs on purpose: an agent-written note must not be able to make
// the browser call out through an image URL when the note is opened.
const csp = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; " +
	"font-src 'self'; connect-src 'self'; manifest-src 'self'; worker-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

var contentTypes = map[string]string{
	".html":        "text/html; charset=utf-8",
	".js":          "text/javascript; charset=utf-8",
	".css":         "text/css; charset=utf-8",
	".svg":         "image/svg+xml",
	".json":        "application/json; charset=utf-8",
	".webmanifest": "application/manifest+json",
	".png":         "image/png",
}

// Server is the UI backend.
type Server struct {
	st      *store.Store
	eng     *search.Engine
	cache   graph.Cache
	auth    *auth
	hub     *hubUI // nil when the agents section is off
	version string
	files   fs.FS
	etags   map[string]string
}

// New creates the UI backend. An empty token disables authentication, which
// the caller only does for loopback listeners.
func New(st *store.Store, token, dataDir, version string) *Server {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(err) // the embedded tree is fixed at build time
	}
	s := &Server{st: st, eng: search.New(st), auth: newAuth(token, dataDir), version: version, files: sub, etags: map[string]string{}}
	_ = fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(sub, p)
		if err != nil {
			return err
		}
		sum := sha1.Sum(b)
		s.etags[p] = `"` + hex.EncodeToString(sum[:8]) + `"`
		return nil
	})
	return s
}

// Register mounts the UI on mux.
func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("/ui", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, Prefix, http.StatusMovedPermanently) })
	mux.HandleFunc(Prefix, s.serveStatic)

	api := func(p string, h http.HandlerFunc, protected bool) {
		var handler http.Handler = h
		if protected {
			handler = s.auth.require(h)
		}
		mux.Handle(Prefix+"api/"+p, secure(handler))
	}
	api("session", s.session, false)
	api("login", s.login, false)
	api("logout", s.logout, false)
	api("notes", s.notes, true)
	api("note", s.note, true)
	api("search", s.search, true)
	api("graph", s.graph, true)
	api("trash", s.trash, true)
	api("due", s.due, true)
	api("history", s.history, true)
	api("revision", s.revision, true)
	api("history/restore", sameOriginPost(s.historyRestore), true)
	api("note/mark", sameOriginPost(s.noteMark), true)
	api("capture", sameOriginPost(s.capture), true)
	api("note/save", sameOriginPost(s.noteSave), true)
	api("note/delete", sameOriginPost(s.noteDelete), true)
	api("trash/restore", sameOriginPost(s.trashRestore), true)
	if s.hub != nil {
		s.hub.register(api)
	}
}

func secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		if r.Method == http.MethodPost && r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "cross-site request refused", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// serveStatic serves the embedded app. Paths that are not assets fall back to
// index.html so the client-side router can handle them.
func (s *Server) serveStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(path.Clean(r.URL.Path), Prefix[:len(Prefix)-1])
	name = strings.TrimPrefix(name, "/")
	if name == "" {
		name = "index.html"
	}
	if _, ok := s.etags[name]; !ok {
		// A missing asset or API call is a 404; any other path (a note, a search) is a client-side route.
		for _, dir := range []string{"app/", "vendor/", "css/", "img/", "api/"} {
			if strings.HasPrefix(name, dir) {
				http.NotFound(w, r)
				return
			}
		}
		name = "index.html"
	}
	h := w.Header()
	h.Set("Content-Security-Policy", csp)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-cache")
	// Set explicitly: the OS mime database (the Windows registry) can map .js to text/plain, which module scripts reject.
	if ct, ok := contentTypes[path.Ext(name)]; ok {
		h.Set("Content-Type", ct)
	}
	h.Set("ETag", s.etags[name])
	if match := r.Header.Get("If-None-Match"); match != "" && match == s.etags[name] {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	f, err := s.files.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	rs, ok := f.(io.ReadSeeker)
	if !ok {
		http.Error(w, "cannot serve file", http.StatusInternalServerError)
		return
	}
	http.ServeContent(w, r, name, zeroTime, rs)
}
