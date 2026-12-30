package webui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Boodya/mcp-agent-memory/internal/store"
)

// The write calls for notes. They go through the same store methods as the MCP
// tools, so validation, secret detection and optimistic locking apply to the
// person in the browser exactly as to an agent.

const (
	maxTrashListed = 200
	uiAuthor       = "web-ui"
)

// uiContext names the browser as the author of the versions it writes.
func uiContext(r *http.Request) context.Context { return store.WithAuthor(r.Context(), uiAuthor) }

// readNoteJSON allows for a full-size note body with every character escaped.
func readNoteJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*store.MaxBodyBytes)).Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			fail(w, http.StatusRequestEntityTooLarge, "note too large")
			return false
		}
		fail(w, http.StatusBadRequest, "bad request")
		return false
	}
	return true
}

func (s *Server) logWrite(r *http.Request, tool, path string) {
	s.st.LogEvent(r.Context(), store.Event{Client: uiAuthor, Tool: tool, Path: path})
}

// writeError maps store errors to statuses. A conflict carries the current note
// so the editor can show what changed and let the person decide.
func writeError(w http.ResponseWriter, err error) {
	var ce *store.ConflictError
	var ue store.UserError
	switch {
	case errors.As(err, &ce):
		n := ce.Current
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "the note was changed while you were editing it",
			"current": map[string]any{
				"path": n.Path, "type": n.Type, "summary": n.Summary, "tags": nonNil(n.Tags),
				"aliases": nonNil(n.Aliases), "body": n.Body, "version": n.Version, "updated": n.UpdatedAt.Unix(),
			},
		})
	case errors.Is(err, store.ErrNotFound):
		fail(w, http.StatusNotFound, "note not found: it was deleted or moved")
	case errors.As(err, &ue):
		fail(w, http.StatusBadRequest, ue.Error())
	default:
		fail(w, http.StatusInternalServerError, err.Error())
	}
}

// noteSave creates a note (version 0), replaces it, or moves it (from != path).
// Absent tags or aliases keep the stored ones; empty lists clear them.
func (s *Server) noteSave(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path    string   `json:"path"`
		From    string   `json:"from"`
		Body    string   `json:"body"`
		Summary string   `json:"summary"`
		Type    string   `json:"type"`
		Tags    []string `json:"tags"`
		Aliases []string `json:"aliases"`
		Version int      `json:"version"`
	}
	if !readNoteJSON(w, r, &in) {
		return
	}
	// An edit of a note that is gone must not turn into "create" or a vague error.
	if in.Version != 0 {
		cur := in.From
		if cur == "" {
			cur = in.Path
		}
		if _, err := s.st.Get(r.Context(), cur); err != nil {
			writeError(w, err)
			return
		}
	}
	n, created, err := s.st.Put(uiContext(r), store.PutParams{
		Path: in.Path, From: in.From, Body: in.Body, Summary: in.Summary, Type: in.Type,
		Tags: in.Tags, Aliases: in.Aliases, IfVersion: in.Version,
	})
	if err != nil {
		// "new" over an existing note: say so instead of reporting a conflict.
		var ce *store.ConflictError
		if in.Version == 0 && errors.As(err, &ce) {
			fail(w, http.StatusBadRequest, "a note already exists at "+ce.Current.Path)
			return
		}
		writeError(w, err)
		return
	}
	s.logWrite(r, "ui_save", n.Path)
	writeJSON(w, http.StatusOK, map[string]any{"path": n.Path, "version": n.Version, "created": created})
}

func (s *Server) noteDelete(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path    string `json:"path"`
		Version int    `json:"version"`
	}
	if !readNoteJSON(w, r, &in) {
		return
	}
	if err := s.st.Delete(r.Context(), in.Path, in.Version); err != nil {
		writeError(w, err)
		return
	}
	s.logWrite(r, "ui_delete", in.Path)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) trash(w http.ResponseWriter, r *http.Request) {
	if !onlyGet(w, r) {
		return
	}
	list, err := s.st.Trash(r.Context(), maxTrashListed)
	if err != nil {
		writeError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(list))
	for _, d := range list {
		out = append(out, map[string]any{
			"id": d.ID, "path": d.Path, "type": d.Type, "title": d.Title, "summary": d.Summary, "deleted": d.DeletedAt.Unix(),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"notes": out})
}

func (s *Server) trashRestore(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	if !readNoteJSON(w, r, &in) {
		return
	}
	n, err := s.st.Restore(r.Context(), in.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	s.logWrite(r, "ui_restore", n.Path)
	writeJSON(w, http.StatusOK, map[string]any{"path": n.Path, "version": n.Version})
}
