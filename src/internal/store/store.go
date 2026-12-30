package store

import (
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite" // pure-Go SQLite driver (FTS5 included)
)

// Store is the SQLite-backed note storage and search index.
type Store struct {
	db *sql.DB
}

// DB exposes the connection for the search package.
func (s *Store) DB() *sql.DB { return s.db }

// Open opens (and migrates) the database at path.
func Open(path string) (*Store, error) {
	// '%', '?' and '#' are URI syntax in a SQLite file: name and must be escaped.
	dsn := "file:" + strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23").Replace(filepath.ToSlash(path)) + "?" + url.Values{
		"_pragma": {"busy_timeout(10000)", "journal_mode(WAL)", "foreign_keys(1)", "synchronous(NORMAL)"},
		"_txlock": {"immediate"},
	}.Encode()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

// Close flushes the WAL into the main database file (so a synced or copied
// memory.db is complete on its own) and closes the database.
func (s *Store) Close() error {
	_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	return s.db.Close()
}

const schema = `
CREATE TABLE IF NOT EXISTS notes(
  id         TEXT PRIMARY KEY,
  path       TEXT NOT NULL,
  type       TEXT NOT NULL,
  title      TEXT NOT NULL,
  summary    TEXT NOT NULL,
  aliases    TEXT NOT NULL DEFAULT '[]',
  body       TEXT NOT NULL,
  version    INTEGER NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  deleted_at INTEGER
);
CREATE UNIQUE INDEX IF NOT EXISTS notes_path_live ON notes(path) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS notes_updated ON notes(updated_at);

CREATE TABLE IF NOT EXISTS note_tags(
  note_id TEXT NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
  tag     TEXT NOT NULL,
  PRIMARY KEY(note_id, tag)
);

CREATE TABLE IF NOT EXISTS chunks(
  id           INTEGER PRIMARY KEY,
  note_id      TEXT NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
  ord          INTEGER NOT NULL,
  heading_path TEXT NOT NULL,
  anchor       TEXT NOT NULL,
  text         TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS chunks_note ON chunks(note_id);

CREATE VIRTUAL TABLE IF NOT EXISTS chunks_fts USING fts5(
  title_s, heading_s, summary_s, text_s, tags_s, aliases_s,
  tokenize = "unicode61 remove_diacritics 0 tokenchars '._'",
  prefix = '2 3 4'
);
CREATE VIRTUAL TABLE IF NOT EXISTS chunks_tri USING fts5(text_raw, tokenize = "trigram");
CREATE VIRTUAL TABLE IF NOT EXISTS chunks_vocab USING fts5vocab(chunks_fts, 'row');

CREATE TABLE IF NOT EXISTS events(
  id      INTEGER PRIMARY KEY,
  ts      INTEGER NOT NULL,
  client  TEXT NOT NULL DEFAULT '',
  tool    TEXT NOT NULL,
  path    TEXT NOT NULL DEFAULT '',
  query   TEXT NOT NULL DEFAULT '',
  stage   INTEGER NOT NULL DEFAULT 0,
  results INTEGER NOT NULL DEFAULT 0,
  bytes   INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS events_ts ON events(ts);

CREATE TABLE IF NOT EXISTS revisions(
  note_id  TEXT NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
  version  INTEGER NOT NULL,
  path     TEXT NOT NULL,
  type     TEXT NOT NULL,
  summary  TEXT NOT NULL,
  aliases  TEXT NOT NULL,
  tags     TEXT NOT NULL,
  body     TEXT NOT NULL,
  author   TEXT NOT NULL,
  saved_at INTEGER NOT NULL,
  PRIMARY KEY(note_id, version)
);
`

func (s *Store) migrate() error {
	if _, err := s.db.Exec(schema); err != nil {
		return err
	}
	// Columns added after the first release. Older binaries ignore them.
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('notes') WHERE name='author'`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		if _, err := s.db.Exec(`ALTER TABLE notes ADD COLUMN author TEXT NOT NULL DEFAULT ''`); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			return err
		}
	}
	return nil
}
