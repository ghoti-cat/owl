package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ghoti-cat/owl/internal/cryptoutil"
	"github.com/google/uuid"
)

const rawSessionPrefix = "owl_sess_"

func generateRawSessionToken() string {
	return rawSessionPrefix + cryptoutil.RandomBase64URL(32)
}

// CreateSession creates a new persisted user session with the given TTL and
// returns the session metadata alongside the one-time raw bearer token.
func (s *Store) CreateSession(ctx context.Context, userID string, ttl time.Duration) (UserSession, string, error) {
	if ttl <= 0 {
		return UserSession{}, "", fmt.Errorf("%w: session ttl must be positive", ErrInvalid)
	}
	raw := generateRawSessionToken()
	now := s.now()
	expiresAt := now.Add(ttl)
	sess := UserSession{
		ID:        uuid.NewString(),
		UserID:    userID,
		ExpiresAt: expiresAt,
		CreatedAt: now,
	}
	err := s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		u, err := getUser(ctx, tx, userID)
		if err != nil {
			return err
		}
		if u.Disabled {
			return fmt.Errorf("%w: user is disabled", ErrUnauthorized)
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO user_sessions (id, user_id, token_hash, expires_at, created_at) VALUES (?, ?, ?, ?, ?)`,
			sess.ID, sess.UserID, cryptoutil.SHA256Hex(raw), toNanos(sess.ExpiresAt), toNanos(sess.CreatedAt),
		)
		return err
	})
	if err != nil {
		return UserSession{}, "", err
	}
	return sess, raw, nil
}

// AuthenticateSession resolves rawToken to its active User and UserSession.
// Expired sessions and disabled users are rejected with ErrUnauthorized.
func (s *Store) AuthenticateSession(ctx context.Context, rawToken string) (User, UserSession, error) {
	if err := ctx.Err(); err != nil {
		return User{}, UserSession{}, err
	}
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return User{}, UserSession{}, ErrUnauthorized
	}
	qCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), authQueryTimeout)
	defer cancel()

	var sess UserSession
	var expiresNanos, createdNanos int64
	var lastSeen sql.NullInt64
	err := s.db.QueryRowContext(qCtx,
		`SELECT id, user_id, expires_at, last_seen_at, created_at FROM user_sessions WHERE token_hash = ?`,
		cryptoutil.SHA256Hex(rawToken),
	).Scan(&sess.ID, &sess.UserID, &expiresNanos, &lastSeen, &createdNanos)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return User{}, UserSession{}, ErrUnauthorized
		}
		return User{}, UserSession{}, err
	}
	sess.ExpiresAt = fromNanos(expiresNanos)
	sess.LastSeenAt = fromNullNanos(lastSeen)
	sess.CreatedAt = fromNanos(createdNanos)

	now := s.now()
	if now.After(sess.ExpiresAt) {
		_, _ = s.db.ExecContext(qCtx, `DELETE FROM user_sessions WHERE id = ?`, sess.ID)
		s.sessionSeen.forget(sess.ID)
		return User{}, UserSession{}, ErrUnauthorized
	}

	user, err := getUser(qCtx, s.db, sess.UserID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return User{}, UserSession{}, ErrUnauthorized
		}
		return User{}, UserSession{}, err
	}
	if user.Disabled {
		return User{}, UserSession{}, ErrUnauthorized
	}
	if err := s.touchSessionLastSeen(qCtx, &sess, now); err != nil {
		return User{}, UserSession{}, err
	}
	return user, sess, nil
}

func (s *Store) touchSessionLastSeen(ctx context.Context, sess *UserSession, now time.Time) error {
	return s.sessionSeen.touch(sess.ID, &sess.LastSeenAt, now, func(ts time.Time) error {
		if _, err := s.db.ExecContext(ctx, `UPDATE user_sessions SET last_seen_at = ? WHERE id = ?`, toNanos(ts), sess.ID); err != nil {
			return fmt.Errorf("update session last_seen_at: %w", err)
		}
		return nil
	})
}

// DeleteSession revokes a single session by its raw token.
func (s *Store) DeleteSession(ctx context.Context, rawToken string) error {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return nil
	}
	var id string
	hash := cryptoutil.SHA256Hex(rawToken)
	_ = s.db.QueryRowContext(ctx, `SELECT id FROM user_sessions WHERE token_hash = ?`, hash).Scan(&id)
	if _, err := s.db.ExecContext(ctx, `DELETE FROM user_sessions WHERE token_hash = ?`, hash); err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	if id != "" {
		s.sessionSeen.forget(id)
	}
	return nil
}

// DeleteUserSessions revokes all active sessions belonging to userID.
func (s *Store) DeleteUserSessions(ctx context.Context, userID string) error {
	var ids []string
	err := s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var err error
		ids, err = queryStrings(ctx, tx, `SELECT id FROM user_sessions WHERE user_id = ?`, userID)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_sessions WHERE user_id = ?`, userID); err != nil {
			return fmt.Errorf("delete user sessions: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.sessionSeen.forget(ids...)
	return nil
}

// PruneExpiredSessions removes all sessions whose expires_at is before now.
func (s *Store) PruneExpiredSessions(ctx context.Context, now time.Time) (int, error) {
	cutoff := toNanos(now)
	var ids []string
	var removed int
	err := s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var err error
		ids, err = queryStrings(ctx, tx, `SELECT id FROM user_sessions WHERE expires_at < ?`, cutoff)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM user_sessions WHERE expires_at < ?`, cutoff)
		if err != nil {
			return fmt.Errorf("prune expired sessions: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		removed = int(n)
		return nil
	})
	if err != nil {
		return 0, err
	}
	s.sessionSeen.forget(ids...)
	return removed, nil
}
