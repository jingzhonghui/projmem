package projmem

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const schemaVersion = 1

var schemaStatements = []string{
	`CREATE TABLE IF NOT EXISTS entries (
		id TEXT PRIMARY KEY,
		category TEXT NOT NULL,
		text TEXT NOT NULL,
		text_norm TEXT NOT NULL,
		search_text TEXT NOT NULL,
		tags TEXT NOT NULL DEFAULT '[]',
		origin TEXT NOT NULL DEFAULT '',
		source TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		supersedes TEXT NOT NULL DEFAULT '',
		superseded_by TEXT NOT NULL DEFAULT '',
		superseded_reason TEXT NOT NULL DEFAULT '',
		retired_reason TEXT NOT NULL DEFAULT '',
		provenance TEXT NOT NULL DEFAULT '[]'
	)`,
	`CREATE INDEX IF NOT EXISTS idx_entries_status_category ON entries(status, category)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_entries_active_text_norm ON entries(text_norm) WHERE status = 'active'`,
}

const entryColumns = `id, category, text, tags, origin, source, status, created_at, updated_at, supersedes, superseded_by, superseded_reason, retired_reason, provenance`

type MigrationResult struct {
	ProjectKey string `json:"project_key"`
	Name       string `json:"name"`
	Migrated   bool   `json:"migrated"`
	Entries    int    `json:"entries"`
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (s *Store) dbPath(key string) string {
	return filepath.Join(s.ProjectDir(key), "memory.db")
}

// DBPath returns the SQLite database path for a project.
func (s *Store) DBPath(key string) string { return s.dbPath(key) }

func (s *Store) legacyEntriesPath(key string) string {
	return filepath.Join(s.ProjectDir(key), "memories.json")
}

func openSQLite(path string) (*sql.DB, error) {
	u := &url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func readSchemaVersion(db *sql.DB) (int, error) {
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return 0, err
	}
	return v, nil
}

func schemaReady(dbPath string) (bool, error) {
	db, err := openSQLite(dbPath)
	if err != nil {
		return false, err
	}
	defer db.Close()
	v, err := readSchemaVersion(db)
	if err != nil {
		return false, err
	}
	return v >= schemaVersion, nil
}

// ensureStorage initializes (and migrates legacy JSON into) the project
// SQLite database when needed. When create is false and no storage exists yet,
// it returns false without creating files.
func (s *Store) ensureStorage(key string, create bool) (bool, error) {
	if err := s.EnsureRoot(); err != nil {
		return false, err
	}
	dir := s.ProjectDir(key)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return false, err
	}
	dbPath := s.dbPath(key)
	legacyPath := s.legacyEntriesPath(key)
	hasDB := fileExists(dbPath)
	hasLegacy := fileExists(legacyPath)
	if !create && !hasDB && !hasLegacy {
		return false, nil
	}
	if hasDB && !hasLegacy {
		if ok, err := schemaReady(dbPath); err == nil && ok {
			return true, nil
		}
	}
	lock := filepath.Join(dir, ".lock")
	if err := withFileLock(lock, func() error {
		return s.initStorageLocked(key)
	}); err != nil {
		return false, err
	}
	return fileExists(dbPath), nil
}

func (s *Store) initStorageLocked(key string) error {
	dbPath := s.dbPath(key)
	legacyPath := s.legacyEntriesPath(key)
	legacyExists := fileExists(legacyPath)

	if fileExists(dbPath) {
		db, err := openSQLite(dbPath)
		if err != nil {
			return err
		}
		version, verr := readSchemaVersion(db)
		_ = db.Close()
		if verr != nil {
			return fmt.Errorf("inspect memory database: %w", verr)
		}
		if version >= schemaVersion {
			if legacyExists {
				return archiveLegacyFile(legacyPath)
			}
			return nil
		}
		if version != 0 {
			return fmt.Errorf("unsupported memory database schema version %d", version)
		}
	}

	var legacy *EntriesFile
	if legacyExists {
		b, err := os.ReadFile(legacyPath)
		if err != nil {
			return err
		}
		var f EntriesFile
		if err := json.Unmarshal(b, &f); err != nil {
			return fmt.Errorf("decode legacy memories: %w", err)
		}
		legacy = &f
	}

	if !fileExists(dbPath) {
		f, err := os.OpenFile(dbPath, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		if err := os.Chmod(dbPath, 0600); err != nil {
			return err
		}
	}
	db, err := openSQLite(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for _, stmt := range schemaStatements {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("initialize memory database: %w", err)
		}
	}
	if legacy != nil {
		var count int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM entries`).Scan(&count); err != nil {
			return err
		}
		if count > 0 {
			return errors.New("legacy memories.json exists but memory.db is not empty")
		}
		for _, e := range legacy.Entries {
			if err := insertEntry(tx, e); err != nil {
				return fmt.Errorf("migrate legacy entry %s: %w", e.ID, err)
			}
		}
	}
	if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, schemaVersion)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if err := os.Chmod(dbPath, 0600); err != nil {
		return err
	}
	if legacyExists {
		return archiveLegacyFile(legacyPath)
	}
	return nil
}

func archiveLegacyFile(path string) error {
	dst := path + ".migrated"
	for i := 1; fileExists(dst); i++ {
		dst = fmt.Sprintf("%s.migrated.%d", path, i)
	}
	return os.Rename(path, dst)
}

func (s *Store) openReadDB(key string) (*sql.DB, error) {
	exists, err := s.ensureStorage(key, false)
	if err != nil || !exists {
		return nil, err
	}
	return openSQLite(s.dbPath(key))
}

func (s *Store) withWriteTx(key string, fn func(*sql.Tx) error) error {
	if _, err := s.ensureStorage(key, true); err != nil {
		return err
	}
	dir := s.ProjectDir(key)
	lock := filepath.Join(dir, ".lock")
	return withFileLock(lock, func() error {
		db, err := openSQLite(s.dbPath(key))
		if err != nil {
			return err
		}
		defer db.Close()
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err := fn(tx); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		return os.Chmod(s.dbPath(key), 0600)
	})
}

// MigrateAll converts every project that still has a legacy memories.json file
// into its SQLite database. It also reports current entry counts.
func (s *Store) MigrateAll() ([]MigrationResult, error) {
	projects, err := s.ListProjects()
	if err != nil {
		return nil, err
	}
	results := make([]MigrationResult, 0, len(projects))
	for _, p := range projects {
		legacyPath := s.legacyEntriesPath(p.Key)
		hadLegacy := fileExists(legacyPath)
		exists, err := s.ensureStorage(p.Key, false)
		if err != nil {
			return results, fmt.Errorf("project %s: %w", p.Key, err)
		}
		count := 0
		if exists {
			db, err := openSQLite(s.dbPath(p.Key))
			if err != nil {
				return results, err
			}
			err = db.QueryRow(`SELECT COUNT(*) FROM entries`).Scan(&count)
			_ = db.Close()
			if err != nil {
				return results, fmt.Errorf("project %s: %w", p.Key, err)
			}
		}
		results = append(results, MigrationResult{
			ProjectKey: p.Key,
			Name:       p.Name,
			Migrated:   hadLegacy && !fileExists(legacyPath),
			Entries:    count,
		})
	}
	return results, nil
}

func formatTimestamp(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTimestamp(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339Nano, s)
}

func searchText(e Entry) string {
	return strings.ToLower(e.ID + " " + e.Category + " " + e.Text + " " + strings.Join(e.Tags, " "))
}

func nonNilSlice(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func nonNilProvenance(v []Provenance) []Provenance {
	if v == nil {
		return []Provenance{}
	}
	return v
}

func insertEntry(tx *sql.Tx, e Entry) error {
	tags, err := json.Marshal(nonNilSlice(e.Tags))
	if err != nil {
		return err
	}
	provenance, err := json.Marshal(nonNilProvenance(e.Provenance))
	if err != nil {
		return err
	}
	_, err = tx.Exec(
		`INSERT INTO entries
			(id, category, text, text_norm, search_text, tags, origin, source, status,
			 created_at, updated_at, supersedes, superseded_by, superseded_reason,
			 retired_reason, provenance)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ID, e.Category, e.Text, normalizeText(e.Text), searchText(e), string(tags),
		e.Origin, e.Source, e.Status, formatTimestamp(e.CreatedAt), formatTimestamp(e.UpdatedAt),
		e.Supersedes, e.SupersededBy, e.SupersededReason, e.RetiredReason, string(provenance),
	)
	return err
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanEntry(sc rowScanner) (Entry, error) {
	var e Entry
	var tags, provenance, created, updated string
	err := sc.Scan(
		&e.ID, &e.Category, &e.Text, &tags, &e.Origin, &e.Source, &e.Status,
		&created, &updated, &e.Supersedes, &e.SupersededBy, &e.SupersededReason,
		&e.RetiredReason, &provenance,
	)
	if err != nil {
		return Entry{}, err
	}
	if tags != "" && tags != "null" {
		if err := json.Unmarshal([]byte(tags), &e.Tags); err != nil {
			return Entry{}, fmt.Errorf("decode tags for %s: %w", e.ID, err)
		}
	}
	if provenance != "" && provenance != "null" {
		if err := json.Unmarshal([]byte(provenance), &e.Provenance); err != nil {
			return Entry{}, fmt.Errorf("decode provenance for %s: %w", e.ID, err)
		}
	}
	if e.CreatedAt, err = parseTimestamp(created); err != nil {
		return Entry{}, fmt.Errorf("decode created_at for %s: %w", e.ID, err)
	}
	if e.UpdatedAt, err = parseTimestamp(updated); err != nil {
		return Entry{}, fmt.Errorf("decode updated_at for %s: %w", e.ID, err)
	}
	return e, nil
}
