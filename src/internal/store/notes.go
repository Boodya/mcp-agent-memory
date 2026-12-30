package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Boodya/mcp-agent-memory/internal/analyzer"
	"github.com/Boodya/mcp-agent-memory/internal/chunker"
	"github.com/Boodya/mcp-agent-memory/internal/secrets"
)

// Limits enforced on every write.
const (
	MaxBodyBytes   = 20 * 1024
	MaxSummaryLen  = 150
	MaxProfileWord = 300
	maxTags        = 10
	maxAliases     = 10
)

// NoteTypes are the allowed note types.
var NoteTypes = []string{"profile", "project", "area", "topic", "person", "list", "idea"}

// Note is a markdown note with metadata.
type Note struct {
	ID        string
	Path      string
	Type      string
	Title     string
	Summary   string
	Tags      []string
	Aliases   []string
	Body      string
	Version   int
	CreatedAt time.Time
	UpdatedAt time.Time
}

// UserError is a validation problem the caller can fix.
type UserError string

func (e UserError) Error() string { return string(e) }

// ErrNotFound is returned when a note does not exist.
var ErrNotFound = errors.New("note not found")

// ConflictError reports an optimistic locking failure.
type ConflictError struct {
	Current *Note
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf("version conflict: %s is at v%d", e.Current.Path, e.Current.Version)
}

var pathRe = regexp.MustCompile(`^[\p{L}\p{N}_./-]+$`)

// NormalizePath turns user input into a canonical note path like /a/b.md.
func NormalizePath(p string) (string, error) {
	p = strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
	p = strings.ToLower(strings.Join(strings.Fields(p), "-"))
	if p == "" {
		return "", UserError("path is empty")
	}
	if !strings.HasSuffix(p, ".md") {
		p += ".md"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	for strings.Contains(p, "//") {
		p = strings.ReplaceAll(p, "//", "/")
	}
	if utf8.RuneCountInString(p) > 200 || !pathRe.MatchString(p) {
		return "", UserError("invalid path: use letters, digits, '-', '_', '.', '/' (max 200 chars)")
	}
	for _, seg := range strings.Split(p[1:], "/") {
		if seg == "" || seg == "." || seg == ".." || seg == ".md" {
			return "", UserError("invalid path segment in " + p)
		}
	}
	return p, nil
}

// PutParams describes a full create or replace. Nil Tags/Aliases/empty Type keep existing values.
type PutParams struct {
	Path      string
	From      string // current path when the note is being moved to Path; empty otherwise
	Body      string
	Summary   string
	Type      string
	Tags      []string
	Aliases   []string
	IfVersion int       // 0 means the note must not exist yet
	At        time.Time // optional created/updated time, for imports; defaults to now
}

func newID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%012x%s", time.Now().UnixMilli(), hex.EncodeToString(b[:]))
}

type queryer interface {
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
}

func scanNote(row *sql.Row) (*Note, error) {
	var n Note
	var aliases string
	var created, updated int64
	err := row.Scan(&n.ID, &n.Path, &n.Type, &n.Title, &n.Summary, &aliases, &n.Body, &n.Version, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(aliases), &n.Aliases)
	n.CreatedAt, n.UpdatedAt = time.Unix(created, 0), time.Unix(updated, 0)
	return &n, nil
}

const noteCols = `id, path, type, title, summary, aliases, body, version, created_at, updated_at`

func loadTags(ctx context.Context, q queryer, n *Note) error {
	rows, err := q.QueryContext(ctx, `SELECT tag FROM note_tags WHERE note_id=? ORDER BY tag`, n.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	n.Tags = nil
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return err
		}
		n.Tags = append(n.Tags, t)
	}
	return rows.Err()
}

func getLive(ctx context.Context, q queryer, path string) (*Note, error) {
	n, err := scanNote(q.QueryRowContext(ctx, `SELECT `+noteCols+` FROM notes WHERE path=? AND deleted_at IS NULL`, path))
	if err != nil {
		return nil, err
	}
	return n, loadTags(ctx, q, n)
}

// Get returns a live note by path.
func (s *Store) Get(ctx context.Context, path string) (*Note, error) {
	p, err := NormalizePath(path)
	if err != nil {
		return nil, err
	}
	return getLive(ctx, s.db, p)
}

func cleanList(in []string, max, maxLen int, lower bool) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, v := range in {
		v = strings.Join(strings.Fields(v), " ")
		if lower {
			v = strings.ToLower(v)
		}
		if v == "" || seen[v] {
			continue
		}
		if utf8.RuneCountInString(v) > maxLen {
			return nil, UserError(fmt.Sprintf("%q is longer than %d chars", v, maxLen))
		}
		seen[v] = true
		out = append(out, v)
	}
	if len(out) > max {
		return nil, UserError(fmt.Sprintf("at most %d entries allowed", max))
	}
	return out, nil
}

func validType(t string) bool {
	for _, x := range NoteTypes {
		if x == t {
			return true
		}
	}
	return false
}

func validateBody(typ, body string) error {
	if strings.TrimSpace(body) == "" {
		return UserError("body is empty")
	}
	if len(body) > MaxBodyBytes {
		return UserError(fmt.Sprintf("note too large: %d bytes, max %d. Split it into several notes", len(body), MaxBodyBytes))
	}
	if typ == "profile" && len(strings.Fields(body)) > MaxProfileWord {
		return UserError(fmt.Sprintf("profile too long: max %d words", MaxProfileWord))
	}
	if name := secrets.Find(body); name != "" {
		return UserError("refused: text looks like a secret (" + name + "). Do not store credentials")
	}
	return nil
}

func deriveTitle(path, body string) string {
	for _, s := range chunker.Sections(body) {
		if s.Level == 1 {
			return s.Title
		}
	}
	base := path[strings.LastIndex(path, "/")+1:]
	base = strings.TrimSuffix(base, ".md")
	return strings.TrimSpace(strings.NewReplacer("-", " ", "_", " ").Replace(base))
}

// Put creates a note or replaces an existing one under optimistic locking.
func (s *Store) Put(ctx context.Context, p PutParams) (*Note, bool, error) {
	path, err := NormalizePath(p.Path)
	if err != nil {
		return nil, false, err
	}
	from := path
	if p.From != "" {
		if from, err = NormalizePath(p.From); err != nil {
			return nil, false, err
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()

	cur, err := getLive(ctx, tx, from)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, false, err
	}
	created := cur == nil
	if created && from != path {
		return nil, false, ErrNotFound
	}
	if created && p.IfVersion != 0 {
		return nil, false, UserError("note does not exist yet: use if_version=\"new\"")
	}
	if !created && p.IfVersion != cur.Version {
		return nil, false, &ConflictError{Current: cur}
	}

	if from != path {
		if _, err := getLive(ctx, tx, path); err == nil {
			return nil, false, UserError("a note already exists at " + path)
		} else if !errors.Is(err, ErrNotFound) {
			return nil, false, err
		}
	}

	n := Note{Path: path, Body: p.Body, Version: 1}
	now := time.Now()
	if !p.At.IsZero() {
		now = p.At
	}
	n.CreatedAt, n.UpdatedAt = now, now
	n.Type, n.Tags, n.Aliases = "topic", nil, nil
	if !created {
		n.ID, n.Type, n.Tags, n.Aliases = cur.ID, cur.Type, cur.Tags, cur.Aliases
		n.CreatedAt, n.Version = cur.CreatedAt, cur.Version+1
	} else {
		n.ID = newID()
	}
	if p.Type != "" {
		n.Type = strings.ToLower(strings.TrimSpace(p.Type))
	}
	if !validType(n.Type) {
		return nil, false, UserError("type must be one of: " + strings.Join(NoteTypes, ", "))
	}
	if p.Tags != nil {
		if n.Tags, err = cleanList(p.Tags, maxTags, 40, true); err != nil {
			return nil, false, err
		}
	}
	if p.Aliases != nil {
		if n.Aliases, err = cleanList(p.Aliases, maxAliases, 80, false); err != nil {
			return nil, false, err
		}
	}
	n.Summary = strings.Join(strings.Fields(p.Summary), " ")
	if n.Summary == "" {
		return nil, false, UserError("summary is required (one line, max 150 chars)")
	}
	if utf8.RuneCountInString(n.Summary) > MaxSummaryLen {
		return nil, false, UserError(fmt.Sprintf("summary too long: max %d chars", MaxSummaryLen))
	}
	if err := validateBody(n.Type, n.Body); err != nil {
		return nil, false, err
	}
	if name := secrets.Find(n.Summary + " " + strings.Join(n.Aliases, " ") + " " + strings.Join(n.Tags, " ")); name != "" {
		return nil, false, UserError("refused: text looks like a secret (" + name + ")")
	}
	n.Title = deriveTitle(n.Path, n.Body)

	if err := saveNote(ctx, tx, &n, created); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return &n, created, nil
}

// Mutate rewrites the body of a note under optimistic locking.
func (s *Store) Mutate(ctx context.Context, path string, ifVersion int, fn func(body string) (string, error)) (*Note, error) {
	p, err := NormalizePath(path)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	n, err := getLive(ctx, tx, p)
	if err != nil {
		return nil, err
	}
	if n.Version != ifVersion {
		return nil, &ConflictError{Current: n}
	}
	body, err := fn(n.Body)
	if err != nil {
		return nil, err
	}
	if err := validateBody(n.Type, body); err != nil {
		return nil, err
	}
	n.Body, n.Version, n.UpdatedAt = body, n.Version+1, time.Now()
	n.Title = deriveTitle(n.Path, n.Body)
	if err := saveNote(ctx, tx, n, false); err != nil {
		return nil, err
	}
	return n, tx.Commit()
}

// Delete soft-deletes a note under optimistic locking.
func (s *Store) Delete(ctx context.Context, path string, ifVersion int) error {
	p, err := NormalizePath(path)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	n, err := getLive(ctx, tx, p)
	if err != nil {
		return err
	}
	if n.Version != ifVersion {
		return &ConflictError{Current: n}
	}
	if err := dropChunks(ctx, tx, n.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE notes SET deleted_at=?, updated_at=?, version=version+1 WHERE id=?`,
		time.Now().Unix(), time.Now().Unix(), n.ID); err != nil {
		return err
	}
	return tx.Commit()
}

func saveNote(ctx context.Context, tx queryer, n *Note, created bool) error {
	aliases, _ := json.Marshal(append([]string{}, n.Aliases...))
	var err error
	if !created {
		if err := keepRevision(ctx, tx, n.ID); err != nil {
			return err
		}
	}
	if created {
		_, err = tx.ExecContext(ctx, `INSERT INTO notes(`+noteCols+`) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			n.ID, n.Path, n.Type, n.Title, n.Summary, string(aliases), n.Body, n.Version, n.CreatedAt.Unix(), n.UpdatedAt.Unix())
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE notes SET path=?, type=?, title=?, summary=?, aliases=?, body=?, version=?, updated_at=? WHERE id=?`,
			n.Path, n.Type, n.Title, n.Summary, string(aliases), n.Body, n.Version, n.UpdatedAt.Unix(), n.ID)
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE notes SET author=? WHERE id=?`, authorFrom(ctx), n.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM note_tags WHERE note_id=?`, n.ID); err != nil {
		return err
	}
	for _, t := range n.Tags {
		if _, err := tx.ExecContext(ctx, `INSERT INTO note_tags(note_id, tag) VALUES(?,?)`, n.ID, t); err != nil {
			return err
		}
	}
	return reindex(ctx, tx, n)
}

func dropChunks(ctx context.Context, tx queryer, noteID string) error {
	for _, q := range []string{
		`DELETE FROM chunks_fts WHERE rowid IN (SELECT id FROM chunks WHERE note_id=?)`,
		`DELETE FROM chunks_tri WHERE rowid IN (SELECT id FROM chunks WHERE note_id=?)`,
		`DELETE FROM chunks WHERE note_id=?`,
	} {
		if _, err := tx.ExecContext(ctx, q, noteID); err != nil {
			return err
		}
	}
	return nil
}

func reindex(ctx context.Context, tx queryer, n *Note) error {
	if err := dropChunks(ctx, tx, n.ID); err != nil {
		return err
	}
	pathWords := strings.NewReplacer("/", " ", "-", " ", "_", " ").Replace(strings.TrimSuffix(n.Path, ".md"))
	titleS := analyzer.IndexText(n.Title + " " + pathWords)
	summaryS := analyzer.IndexText(n.Summary)
	tagsS := analyzer.IndexText(strings.Join(n.Tags, " "))
	aliasesS := analyzer.IndexText(strings.Join(n.Aliases, " "))
	for _, c := range chunker.Split(n.Body) {
		res, err := tx.ExecContext(ctx, `INSERT INTO chunks(note_id, ord, heading_path, anchor, text) VALUES(?,?,?,?,?)`,
			n.ID, c.Ord, c.HeadingPath, c.Anchor, c.Text)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO chunks_fts(rowid, title_s, heading_s, summary_s, text_s, tags_s, aliases_s) VALUES(?,?,?,?,?,?,?)`,
			id, titleS, analyzer.IndexText(c.HeadingPath), summaryS, analyzer.IndexText(c.Text), tagsS, aliasesS); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO chunks_tri(rowid, text_raw) VALUES(?,?)`, id, c.Text); err != nil {
			return err
		}
	}
	return nil
}

// Filter narrows note listings and searches.
type Filter struct {
	Type       string
	Tags       []string
	PathPrefix string
	Since      time.Time
}

// Where renders the filter as SQL over a notes table aliased "n".
func (f Filter) Where() (string, []any) {
	clause := "n.deleted_at IS NULL"
	var args []any
	if f.Type != "" {
		clause += " AND n.type=?"
		args = append(args, strings.ToLower(f.Type))
	}
	if f.PathPrefix != "" {
		pre := strings.ToLower(strings.ReplaceAll(f.PathPrefix, "\\", "/"))
		if !strings.HasPrefix(pre, "/") {
			pre = "/" + pre
		}
		clause += " AND n.path LIKE ? ESCAPE '\\'"
		args = append(args, strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(pre)+"%")
	}
	if !f.Since.IsZero() {
		clause += " AND n.updated_at>=?"
		args = append(args, f.Since.Unix())
	}
	for _, t := range f.Tags {
		clause += " AND EXISTS(SELECT 1 FROM note_tags t WHERE t.note_id=n.id AND t.tag=?)"
		args = append(args, strings.ToLower(strings.TrimSpace(t)))
	}
	return clause, args
}

// NoteInfo is a compact listing entry.
type NoteInfo struct {
	Path      string
	Type      string
	Summary   string
	UpdatedAt time.Time
}

// List returns notes matching f, newest first.
func (s *Store) List(ctx context.Context, f Filter, limit int) ([]NoteInfo, error) {
	where, args := f.Where()
	rows, err := s.db.QueryContext(ctx,
		`SELECT n.path, n.type, n.summary, n.updated_at FROM notes n WHERE `+where+` ORDER BY n.updated_at DESC, n.path LIMIT ?`,
		append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NoteInfo
	for rows.Next() {
		var i NoteInfo
		var u int64
		if err := rows.Scan(&i.Path, &i.Type, &i.Summary, &u); err != nil {
			return nil, err
		}
		i.UpdatedAt = time.Unix(u, 0)
		out = append(out, i)
	}
	return out, rows.Err()
}

// All returns every live note with its tags, ordered by path.
func (s *Store) All(ctx context.Context) ([]*Note, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+noteCols+` FROM notes WHERE deleted_at IS NULL ORDER BY path`)
	if err != nil {
		return nil, err
	}
	var notes []*Note
	for rows.Next() {
		var n Note
		var aliases string
		var c, u int64
		if err := rows.Scan(&n.ID, &n.Path, &n.Type, &n.Title, &n.Summary, &aliases, &n.Body, &n.Version, &c, &u); err != nil {
			rows.Close()
			return nil, err
		}
		_ = json.Unmarshal([]byte(aliases), &n.Aliases)
		n.CreatedAt, n.UpdatedAt = time.Unix(c, 0), time.Unix(u, 0)
		notes = append(notes, &n)
	}
	rows.Close()
	for _, n := range notes {
		if err := loadTags(ctx, s.db, n); err != nil {
			return nil, err
		}
	}
	sort.SliceStable(notes, func(i, j int) bool { return notes[i].Path < notes[j].Path })
	return notes, nil
}

// Backup writes a consistent copy of the database to dest (which must not exist).
func (s *Store) Backup(ctx context.Context, dest string) error {
	_, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, dest)
	return err
}
