// Package store is the authoritative SQLite catalog for Owl users, sessions,
// API keys, cameras, recording segments, events, and audit logs.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/golang-lru/v2/expirable"
	_ "modernc.org/sqlite" // SQLite driver.
)

const schema = `
CREATE TABLE IF NOT EXISTS users (
	id            TEXT PRIMARY KEY,
	username      TEXT NOT NULL,
	display_name  TEXT NOT NULL DEFAULT '',
	email         TEXT NOT NULL DEFAULT '',
	role          TEXT NOT NULL,
	auth_provider TEXT NOT NULL,
	oauth_subject TEXT NOT NULL DEFAULT '',
	password_hash TEXT NOT NULL DEFAULT '',
	disabled      INTEGER NOT NULL DEFAULT 0,
	last_login_at INTEGER,
	created_at    INTEGER NOT NULL,
	updated_at    INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS users_username_unique ON users(LOWER(username));
CREATE UNIQUE INDEX IF NOT EXISTS users_oauth_subject_unique ON users(auth_provider, oauth_subject) WHERE oauth_subject != '';

CREATE TABLE IF NOT EXISTS user_sessions (
	id           TEXT PRIMARY KEY,
	user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	token_hash   TEXT NOT NULL UNIQUE,
	expires_at   INTEGER NOT NULL,
	last_seen_at INTEGER,
	created_at   INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS user_sessions_user ON user_sessions(user_id);
CREATE INDEX IF NOT EXISTS user_sessions_expires ON user_sessions(expires_at);

CREATE TABLE IF NOT EXISTS api_keys (
	id           TEXT PRIMARY KEY,
	name         TEXT NOT NULL,
	key_prefix   TEXT NOT NULL,
	key_hash     TEXT NOT NULL UNIQUE,
	role         TEXT NOT NULL,
	last_used_at INTEGER,
	created_at   INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS api_keys_name_unique ON api_keys(LOWER(name));

CREATE TABLE IF NOT EXISTS cameras (
	id                    TEXT PRIMARY KEY,
	name                  TEXT NOT NULL,
	slug                  TEXT NOT NULL UNIQUE,
	protocol              TEXT NOT NULL,
	mode                  TEXT NOT NULL,
	host                  TEXT NOT NULL DEFAULT '',
	onvif_port            INTEGER NOT NULL DEFAULT 0,
	tapo_port             INTEGER NOT NULL DEFAULT 0,
	main_stream_url       TEXT NOT NULL DEFAULT '',
	sub_stream_url        TEXT NOT NULL DEFAULT '',
	snapshot_url          TEXT NOT NULL DEFAULT '',
	rtsp_transport        TEXT NOT NULL DEFAULT 'tcp',
	username              TEXT NOT NULL DEFAULT '',
	password              TEXT NOT NULL DEFAULT '',
	tapo_password         TEXT NOT NULL DEFAULT '',
	onvif_profile_main    TEXT NOT NULL DEFAULT '',
	onvif_profile_sub     TEXT NOT NULL DEFAULT '',
	retention_days               INTEGER NOT NULL DEFAULT 0,
	storage_path                 TEXT NOT NULL DEFAULT '',
	max_storage_bytes            INTEGER NOT NULL DEFAULT 0,
	video_transcode              TEXT NOT NULL DEFAULT 'copy',
	audio_transcode              TEXT NOT NULL DEFAULT 'copy',
	target_width                 INTEGER NOT NULL DEFAULT 0,
	target_height                INTEGER NOT NULL DEFAULT 0,
	target_bitrate_kbps          INTEGER NOT NULL DEFAULT 0,
	native_events_enabled        INTEGER NOT NULL DEFAULT 1,
	ai_detect_enabled            INTEGER NOT NULL DEFAULT 0,
	ai_min_confidence            REAL NOT NULL DEFAULT 0,
	ai_labels_json               TEXT NOT NULL DEFAULT '[]',
	backup_enabled               INTEGER NOT NULL DEFAULT 1,
	backup_mode                  TEXT NOT NULL DEFAULT 'inherit',
	backup_target_ids_json       TEXT NOT NULL DEFAULT '[]',
	event_snapshot_mode          TEXT NOT NULL DEFAULT 'inherit',
	event_snapshot_interval_sec  INTEGER NOT NULL DEFAULT 0,
	capabilities_json            TEXT NOT NULL DEFAULT '{}',
	device_info_json             TEXT NOT NULL DEFAULT '{}',
	stream_info_json             TEXT NOT NULL DEFAULT '{}',
	created_at                   INTEGER NOT NULL,
	updated_at                   INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS recordings (
	id          TEXT PRIMARY KEY,
	camera_id   TEXT NOT NULL REFERENCES cameras(id) ON DELETE CASCADE,
	path        TEXT NOT NULL UNIQUE,
	trigger     TEXT NOT NULL DEFAULT 'continuous',
	status      TEXT NOT NULL,
	video_codec TEXT NOT NULL DEFAULT '',
	audio_codec TEXT NOT NULL DEFAULT '',
	width       INTEGER NOT NULL DEFAULT 0,
	height      INTEGER NOT NULL DEFAULT 0,
	started_at  INTEGER NOT NULL,
	ended_at    INTEGER,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	size_bytes  INTEGER NOT NULL DEFAULT 0,
	created_at  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS recordings_camera_started ON recordings(camera_id, started_at DESC);
CREATE INDEX IF NOT EXISTS recordings_status_started ON recordings(status, started_at ASC);

CREATE TABLE IF NOT EXISTS recording_playback (
	recording_id TEXT PRIMARY KEY REFERENCES recordings(id) ON DELETE CASCADE,
	seek_index   BLOB NOT NULL
);

CREATE TABLE IF NOT EXISTS events (
	id              TEXT PRIMARY KEY,
	camera_id       TEXT NOT NULL REFERENCES cameras(id) ON DELETE CASCADE,
	type            TEXT NOT NULL,
	source          TEXT NOT NULL DEFAULT 'system',
	summary         TEXT NOT NULL DEFAULT '',
	snapshot_path   TEXT NOT NULL DEFAULT '',
	recording_id    TEXT NOT NULL DEFAULT '',
	detections_json TEXT NOT NULL DEFAULT '[]',
	occurred_at     INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS events_camera_occurred ON events(camera_id, occurred_at DESC);
CREATE INDEX IF NOT EXISTS events_occurred ON events(occurred_at DESC);
CREATE INDEX IF NOT EXISTS events_recording ON events(recording_id) WHERE recording_id != '';

CREATE TABLE IF NOT EXISTS backup_targets (
	id                TEXT PRIMARY KEY,
	name              TEXT NOT NULL,
	type              TEXT NOT NULL,
	enabled           INTEGER NOT NULL DEFAULT 1,
	endpoint          TEXT NOT NULL DEFAULT '',
	prefix            TEXT NOT NULL DEFAULT 'owl',
	s3_region         TEXT NOT NULL DEFAULT '',
	s3_bucket         TEXT NOT NULL DEFAULT '',
	s3_access_key     TEXT NOT NULL DEFAULT '',
	s3_secret_key     TEXT NOT NULL DEFAULT '',
	s3_use_path_style INTEGER NOT NULL DEFAULT 0,
	octopus_pool      TEXT NOT NULL DEFAULT '',
	octopus_api_key   TEXT NOT NULL DEFAULT '',
	uploaded_count    INTEGER NOT NULL DEFAULT 0,
	uploaded_bytes    INTEGER NOT NULL DEFAULT 0,
	created_at        INTEGER NOT NULL,
	updated_at        INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS backup_targets_name_unique ON backup_targets(LOWER(name));

CREATE TABLE IF NOT EXISTS recording_backups (
	id              TEXT PRIMARY KEY,
	recording_id    TEXT NOT NULL REFERENCES recordings(id) ON DELETE CASCADE,
	target_id       TEXT NOT NULL REFERENCES backup_targets(id) ON DELETE CASCADE,
	remote_key      TEXT NOT NULL,
	status          TEXT NOT NULL DEFAULT 'pending',
	attempts        INTEGER NOT NULL DEFAULT 0,
	size_bytes      INTEGER NOT NULL DEFAULT 0,
	last_error      TEXT NOT NULL DEFAULT '',
	next_attempt_at INTEGER,
	uploaded_at     INTEGER,
	created_at      INTEGER NOT NULL,
	updated_at      INTEGER NOT NULL,
	UNIQUE(recording_id, target_id)
);
CREATE INDEX IF NOT EXISTS recording_backups_status_next ON recording_backups(status, next_attempt_at ASC, created_at ASC);
CREATE INDEX IF NOT EXISTS recording_backups_recording_status ON recording_backups(recording_id, status);
CREATE INDEX IF NOT EXISTS recording_backups_target_status ON recording_backups(target_id, status);

CREATE TABLE IF NOT EXISTS operation_logs (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	actor_id    TEXT NOT NULL DEFAULT '',
	actor_name  TEXT NOT NULL DEFAULT '',
	action      TEXT NOT NULL,
	target_type TEXT NOT NULL DEFAULT '',
	target_id   TEXT NOT NULL DEFAULT '',
	status      TEXT NOT NULL DEFAULT 'succeeded',
	detail      TEXT NOT NULL DEFAULT '',
	created_at  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS operation_logs_created ON operation_logs(created_at DESC, id DESC);

CREATE TABLE IF NOT EXISTS system_settings (
	key        TEXT PRIMARY KEY,
	value      TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);
`

const (
	txTimeout          = 30 * time.Second
	authQueryTimeout   = 5 * time.Second
	touchThrottle      = time.Minute
	touchCacheCapacity = 4096
)

type touchCache struct {
	mu  sync.Mutex
	lru *expirable.LRU[string, time.Time]
}

func newTouchCache(ttl time.Duration) *touchCache {
	return &touchCache{
		lru: expirable.NewLRU[string, time.Time](touchCacheCapacity, nil, ttl),
	}
}

func (c *touchCache) touch(id string, current **time.Time, now time.Time, persist func(time.Time) error) error {
	c.mu.Lock()
	last, ok := c.lru.Get(id)
	if !ok && *current != nil {
		last = **current
		ok = true
	}
	if ok && now.Sub(last) < touchThrottle {
		c.lru.Add(id, last)
		c.mu.Unlock()
		if *current == nil {
			t := last
			*current = &t
		}
		return nil
	}
	c.mu.Unlock()

	if err := persist(now); err != nil {
		return err
	}
	c.mu.Lock()
	if prev, exists := c.lru.Get(id); !exists || now.After(prev) {
		c.lru.Add(id, now)
	}
	c.mu.Unlock()
	t := now
	*current = &t
	return nil
}

func (c *touchCache) forget(ids ...string) {
	if len(ids) == 0 {
		return
	}
	c.mu.Lock()
	for _, id := range ids {
		c.lru.Remove(id)
	}
	c.mu.Unlock()
}

func (c *touchCache) contains(id string) bool {
	c.mu.Lock()
	ok := c.lru.Contains(id)
	c.mu.Unlock()
	return ok
}

// Store wraps the SQLite catalog database.
type Store struct {
	db  *sql.DB
	now func() time.Time

	keyUsed     *touchCache
	sessionSeen *touchCache

	storageRootsMu    sync.Mutex
	storageRootsGen   uint64
	storageRootsValid bool
	storageRoots      []string
}

func (s *Store) invalidateStorageRoots() {
	s.storageRootsMu.Lock()
	s.storageRootsGen++
	s.storageRootsValid = false
	s.storageRoots = nil
	s.storageRootsMu.Unlock()
}

func resolveCameraID(ctx context.Context, q querier, ref string) (string, bool, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT id FROM cameras WHERE id = ? OR slug = ? LIMIT 1`, ref, ref).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return id, true, nil
}

// querier is implemented by *sql.DB and *sql.Tx.
type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// sqliteDSN builds a modernc.org/sqlite URI so every opened or recycled
// connection inherits the required per-connection PRAGMAs.
func sqliteDSN(path string) string {
	const pragmas = "_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	if path == ":memory:" {
		return ":memory:?" + pragmas
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	u := url.URL{
		Scheme:   "file",
		Path:     filepath.ToSlash(abs),
		RawQuery: pragmas,
	}
	return u.String()
}

// Open opens (creating if needed) the SQLite catalog at path in WAL mode and
// applies the schema. A single connection serializes all access.
func Open(ctx context.Context, path string) (*Store, error) {
	if path != ":memory:" {
		if dir := filepath.Dir(path); dir != "" {
			if err := os.MkdirAll(dir, 0o750); err != nil {
				return nil, fmt.Errorf("create database dir: %w", err)
			}
		}
	}
	db, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init sqlite schema: %w", err)
	}
	if err := migrateSchema(ctx, db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate sqlite schema: %w", err)
	}
	return &Store{
		db:          db,
		now:         func() time.Time { return time.Now().UTC() },
		keyUsed:     newTouchCache(touchThrottle),
		sessionSeen: newTouchCache(touchThrottle),
	}, nil
}

func migrateSchema(ctx context.Context, db *sql.DB) error {
	migrations := []struct {
		table  string
		column string
		def    string
	}{
		{"cameras", "video_transcode", "TEXT NOT NULL DEFAULT 'copy'"},
		{"cameras", "audio_transcode", "TEXT NOT NULL DEFAULT 'copy'"},
		{"cameras", "target_width", "INTEGER NOT NULL DEFAULT 0"},
		{"cameras", "target_height", "INTEGER NOT NULL DEFAULT 0"},
		{"cameras", "target_bitrate_kbps", "INTEGER NOT NULL DEFAULT 0"},
		{"cameras", "native_events_enabled", "INTEGER NOT NULL DEFAULT 1"},
		{"cameras", "ai_detect_enabled", "INTEGER NOT NULL DEFAULT 0"},
		{"cameras", "backup_enabled", "INTEGER NOT NULL DEFAULT 1"},
		{"cameras", "stream_info_json", "TEXT NOT NULL DEFAULT '{}'"},
		{"cameras", "storage_path", "TEXT NOT NULL DEFAULT ''"},
		{"cameras", "max_storage_bytes", "INTEGER NOT NULL DEFAULT 0"},
		{"cameras", "backup_mode", "TEXT NOT NULL DEFAULT 'inherit'"},
		{"cameras", "backup_target_ids_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"cameras", "event_snapshot_mode", "TEXT NOT NULL DEFAULT 'inherit'"},
		{"cameras", "event_snapshot_interval_sec", "INTEGER NOT NULL DEFAULT 0"},
		{"cameras", "ai_min_confidence", "REAL NOT NULL DEFAULT 0"},
		{"cameras", "ai_labels_json", "TEXT NOT NULL DEFAULT '[]'"},
		{"events", "detections_json", "TEXT NOT NULL DEFAULT '[]'"},
	}
	for _, m := range migrations {
		if err := ensureColumn(ctx, db, m.table, m.column, m.def); err != nil {
			return err
		}
	}
	if _, err := db.ExecContext(ctx, `UPDATE cameras SET backup_mode = 'disabled' WHERE backup_enabled = 0 AND backup_mode = 'inherit'`); err != nil {
		return fmt.Errorf("sync legacy camera backup_mode: %w", err)
	}
	return nil
}

func ensureColumn(ctx context.Context, db *sql.DB, table, column, definition string) error {
	rows, err := db.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return fmt.Errorf("pragma table_info(%s): %w", table, err)
	}
	defer closeQuietly(rows)

	for rows.Next() {
		var (
			cid       int
			name      string
			colType   string
			notNull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dfltValue, &pk); err != nil {
			return fmt.Errorf("scan table_info(%s): %w", table, err)
		}
		if strings.EqualFold(name, column) {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate table_info(%s): %w", table, err)
	}
	if _, err := db.ExecContext(ctx, fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, definition)); err != nil {
		return fmt.Errorf("add column %s.%s: %w", table, column, err)
	}
	return nil
}

// Close closes the underlying SQLite database connection.
func (s *Store) Close() error {
	return s.db.Close()
}

// withTx runs fn inside a transaction, committing on success. The transaction
// runs under a detached bounded context so an HTTP client disconnect cannot
// cancel SQLite mid-statement or mid-commit and leave a dangling transaction
// on the single connection.
func (s *Store) withTx(ctx context.Context, fn func(ctx context.Context, tx *sql.Tx) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	txCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), txTimeout)
	defer cancel()

	tx, err := s.db.BeginTx(txCtx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	if err := fn(txCtx, tx); err != nil {
		if rbErr := tx.Rollback(); rbErr != nil {
			s.resetDanglingTx()
		}
		return err
	}
	if err := tx.Commit(); err != nil {
		s.resetDanglingTx()
		return fmt.Errorf("commit tx: %w", err)
	}
	return nil
}

func (s *Store) resetDanglingTx() {
	_, _ = s.db.ExecContext(context.Background(), "ROLLBACK")
}

func toNanos(t time.Time) int64 {
	return t.UTC().UnixNano()
}

func fromNanos(n int64) time.Time {
	return time.Unix(0, n).UTC()
}

func fromNullNanos(n sql.NullInt64) *time.Time {
	if !n.Valid {
		return nil
	}
	t := fromNanos(n.Int64)
	return &t
}

func toNullNanos(t *time.Time) sql.NullInt64 {
	if t == nil || t.IsZero() {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: toNanos(*t), Valid: true}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func notFound(err error, what string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%s: %w", what, ErrNotFound)
	}
	return err
}

func closeQuietly(c io.Closer) {
	_ = c.Close()
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func isValidRole(role string) bool {
	switch role {
	case RoleAdmin, RoleViewer, RoleRelay:
		return true
	default:
		return false
	}
}

func applyPtr[T any](dst *T, src *T) {
	if src != nil {
		*dst = *src
	}
}

func queryStrings(ctx context.Context, q querier, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer closeQuietly(rows)

	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func nextUniqueName(base string, exists func(candidate string) (bool, error)) (string, error) {
	candidate := base
	for i := 2; ; i++ {
		taken, err := exists(candidate)
		if err != nil {
			return "", err
		}
		if !taken {
			return candidate, nil
		}
		candidate = fmt.Sprintf("%s-%d", base, i)
	}
}
