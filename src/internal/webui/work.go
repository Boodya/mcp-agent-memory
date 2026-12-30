package webui

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Boodya/mcp-agent-memory/internal/memory"
)

func (s *Server) due(w http.ResponseWriter, r *http.Request) {
	if !onlyGet(w, r) {
		return
	}
	notes, err := s.st.All(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"due": memory.Due(notes)})
}

// capture keeps a quick thought as an open item of the inbox.
func (s *Server) capture(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text string `json:"text"`
	}
	if !readNoteJSON(w, r, &in) {
		return
	}
	text := strings.TrimSpace(in.Text)
	if text == "" {
		fail(w, http.StatusBadRequest, "text is empty")
		return
	}
	n, err := memory.Log(uiContext(r), s.st, memory.Entry{Path: memory.InboxPath, Text: "- [ ] " + strings.ReplaceAll(text, "\n", "\n  ")})
	if err != nil {
		writeError(w, err)
		return
	}
	s.logWrite(r, "ui_capture", n.Path)
	writeJSON(w, http.StatusOK, map[string]any{"path": n.Path})
}

func (s *Server) noteMark(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path       string `json:"path"`
		Outdated   bool   `json:"outdated"`
		ReplacedBy string `json:"replacedBy"`
	}
	if !readNoteJSON(w, r, &in) {
		return
	}
	n, err := memory.Mark(uiContext(r), s.st, in.Path, in.Outdated, in.ReplacedBy, time.Now())
	if err != nil {
		writeError(w, err)
		return
	}
	s.logWrite(r, "ui_mark", n.Path)
	writeJSON(w, http.StatusOK, map[string]any{"version": n.Version})
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	if !onlyGet(w, r) {
		return
	}
	all, err := s.st.History(r.Context(), r.URL.Query().Get("path"))
	if err != nil {
		writeError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(all))
	for _, v := range all {
		out = append(out, map[string]any{
			"version": v.Version, "author": v.Author, "saved": v.SavedAt.Unix(), "size": len(v.Body), "summary": v.Summary,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"versions": out})
}

// revision returns what changed from one version to the current one.
func (s *Server) revision(w http.ResponseWriter, r *http.Request) {
	if !onlyGet(w, r) {
		return
	}
	path := r.URL.Query().Get("path")
	version, _ := strconv.Atoi(r.URL.Query().Get("version"))
	old, err := s.st.Revision(r.Context(), path, version)
	if err != nil {
		writeError(w, err)
		return
	}
	cur, err := s.st.Get(r.Context(), path)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"body": old.Body, "diff": memory.Diff(old.Body, cur.Body)})
}

func (s *Server) historyRestore(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path      string `json:"path"`
		Version   int    `json:"version"`
		IfVersion int    `json:"ifVersion"`
	}
	if !readNoteJSON(w, r, &in) {
		return
	}
	n, err := s.st.Revert(uiContext(r), in.Path, in.Version, in.IfVersion)
	if err != nil {
		writeError(w, err)
		return
	}
	s.logWrite(r, "ui_revert", n.Path)
	writeJSON(w, http.StatusOK, map[string]any{"version": n.Version})
}
