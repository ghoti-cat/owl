package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/ghoti-cat/owl/internal/cryptoutil"
	"github.com/google/uuid"
)

const (
	rawAPIKeyPrefix  = "owl_"
	apiKeyPrefixLen  = 12
	bootstrapKeyName = "bootstrap"
)

// IsAPIKeyToken reports whether raw carries the Owl API key prefix ("owl_")
// without being a browser/bearer session token ("owl_sess_").
func IsAPIKeyToken(raw string) bool {
	return strings.HasPrefix(raw, rawAPIKeyPrefix) && !strings.HasPrefix(raw, rawSessionPrefix)
}

func generateRawAPIKey() string {
	return rawAPIKeyPrefix + cryptoutil.RandomBase64URL(32)
}

func apiKeyPrefix(raw string) string {
	if len(raw) <= apiKeyPrefixLen {
		return raw
	}
	return raw[:apiKeyPrefixLen]
}

// EnsureBootstrapAPIKey registers raw as an admin API key when raw is non-empty
// and not already present. When raw is empty it is a no-op returning (false, nil).
func (s *Store) EnsureBootstrapAPIKey(ctx context.Context, raw string) (bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false, nil
	}
	var created bool
	err := s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM api_keys WHERE key_hash = ?`, cryptoutil.SHA256Hex(raw)).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		name, err := nextBootstrapKeyName(ctx, tx)
		if err != nil {
			return err
		}
		if _, err := s.insertAPIKey(ctx, tx, name, RoleAdmin, raw); err != nil {
			return err
		}
		created = true
		return nil
	})
	return created, err
}

func nextBootstrapKeyName(ctx context.Context, q querier) (string, error) {
	return nextUniqueName(bootstrapKeyName, func(candidate string) (bool, error) {
		var n int
		if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM api_keys WHERE LOWER(name) = LOWER(?)`, candidate).Scan(&n); err != nil {
			return false, err
		}
		return n > 0, nil
	})
}

// CreateAPIKey creates a new API key with the owl_ prefix and returns the
// persisted metadata alongside the one-time raw secret.
func (s *Store) CreateAPIKey(ctx context.Context, name, role string) (APIKey, string, error) {
	raw := generateRawAPIKey()
	var key APIKey
	err := s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		id, err := s.insertAPIKey(ctx, tx, name, role, raw)
		if err != nil {
			return err
		}
		key, err = getAPIKey(ctx, tx, id)
		return err
	})
	if err != nil {
		return APIKey{}, "", err
	}
	return key, raw, nil
}

func (s *Store) insertAPIKey(ctx context.Context, tx *sql.Tx, name, role, raw string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("%w: key name is required", ErrInvalid)
	}
	if !isValidRole(role) {
		return "", fmt.Errorf("%w: role %q", ErrInvalid, role)
	}
	var existing int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM api_keys WHERE LOWER(name) = LOWER(?)`, name).Scan(&existing); err != nil {
		return "", fmt.Errorf("check api key name: %w", err)
	}
	if existing > 0 {
		return "", fmt.Errorf("%w: key name %q already exists", ErrConflict, name)
	}
	id := uuid.NewString()
	_, err := tx.ExecContext(ctx,
		`INSERT INTO api_keys (id, name, key_prefix, key_hash, role, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		id, name, apiKeyPrefix(raw), cryptoutil.SHA256Hex(raw), role, toNanos(s.now()),
	)
	if err != nil {
		return "", fmt.Errorf("insert api key: %w", err)
	}
	return id, nil
}

// AuthenticateAPIKey resolves a raw API key, throttles last_used_at updates,
// and returns the key metadata. Unknown keys yield ErrNotFound.
func (s *Store) AuthenticateAPIKey(ctx context.Context, raw string) (APIKey, error) {
	if err := ctx.Err(); err != nil {
		return APIKey{}, err
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return APIKey{}, fmt.Errorf("api key: %w", ErrNotFound)
	}
	qCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), authQueryTimeout)
	defer cancel()

	key, err := scanAPIKey(s.db.QueryRowContext(qCtx,
		`SELECT id, name, key_prefix, role, last_used_at, created_at FROM api_keys WHERE key_hash = ?`,
		cryptoutil.SHA256Hex(raw),
	))
	if err != nil {
		return APIKey{}, notFound(err, "api key")
	}
	if err := s.touchAPIKeyLastUsed(qCtx, &key); err != nil {
		return APIKey{}, err
	}
	return key, nil
}

func (s *Store) touchAPIKeyLastUsed(ctx context.Context, key *APIKey) error {
	return s.keyUsed.touch(key.ID, &key.LastUsedAt, s.now(), func(ts time.Time) error {
		if _, err := s.db.ExecContext(ctx, `UPDATE api_keys SET last_used_at = ? WHERE id = ?`, toNanos(ts), key.ID); err != nil {
			return fmt.Errorf("update api key last_used_at: %w", err)
		}
		return nil
	})
}

func scanAPIKey(row interface{ Scan(...any) error }) (APIKey, error) {
	var k APIKey
	var lastUsed sql.NullInt64
	var created int64
	if err := row.Scan(&k.ID, &k.Name, &k.KeyPrefix, &k.Role, &lastUsed, &created); err != nil {
		return APIKey{}, err
	}
	k.LastUsedAt = fromNullNanos(lastUsed)
	k.CreatedAt = fromNanos(created)
	return k, nil
}

func getAPIKey(ctx context.Context, q querier, id string) (APIKey, error) {
	k, err := scanAPIKey(q.QueryRowContext(ctx,
		`SELECT id, name, key_prefix, role, last_used_at, created_at FROM api_keys WHERE id = ?`, id,
	))
	if err != nil {
		return APIKey{}, notFound(err, "api key "+id)
	}
	return k, nil
}

// GetAPIKey returns one API key by ID.
func (s *Store) GetAPIKey(ctx context.Context, id string) (APIKey, error) {
	return getAPIKey(ctx, s.db, id)
}

// ListAPIKeys returns all API keys ordered by creation time.
func (s *Store) ListAPIKeys(ctx context.Context) ([]APIKey, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, key_prefix, role, last_used_at, created_at FROM api_keys ORDER BY created_at ASC, id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer closeQuietly(rows)

	keys := []APIKey{}
	for rows.Next() {
		k, err := scanAPIKey(rows)
		if err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

// DeleteAPIKey revokes an API key by ID.
func (s *Store) DeleteAPIKey(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM api_keys WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete api key: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("api key %s: %w", id, ErrNotFound)
	}
	s.keyUsed.forget(id)
	return nil
}
